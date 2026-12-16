package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"strings"
	"time"

	"golang.org/x/net/proxy"
)

type telegram struct {
	telegramConfig
	client *http.Client
	base   string

	notBefore time.Time // Only the delivery worker uses this field.
}

const telegramTimeout = 10 * time.Second

func newTelegram(cfg telegramConfig) *telegram {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	if cfg.proxy != nil {
		dialer, err := proxy.FromURL(cfg.proxy, &net.Dialer{KeepAlive: 30 * time.Second})
		contextDialer, ok := dialer.(proxy.ContextDialer)
		transport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			if err != nil || !ok {
				return nil, errors.New("cannot initialize Telegram SOCKS proxy")
			}
			// The HTTP transport may keep dialing after a request is canceled.
			ctx, cancel := context.WithTimeout(ctx, telegramTimeout)
			defer cancel()
			return contextDialer.DialContext(ctx, network, addr)
		}
	}
	return &telegram{
		telegramConfig: cfg, base: "https://api.telegram.org",
		client: &http.Client{Transport: transport, Timeout: telegramTimeout, CheckRedirect: rejectRedirect},
	}
}

func (t *telegram) payload(message string) ([]byte, error) {
	return t.encode(message, "")
}

func (t *telegram) encode(text, mode string) ([]byte, error) {
	return json.Marshal(struct {
		Chat           string `json:"chat_id"`
		Thread         int    `json:"message_thread_id,omitempty"`
		Text           string `json:"text"`
		Mode           string `json:"parse_mode,omitempty"`
		DisablePreview bool   `json:"disable_web_page_preview"`
	}{t.chat, t.thread, text, mode, true})
}

func (t *telegram) sendRenderedOnce(ctx context.Context, m rendered) (int, time.Duration) {
	if m.HTML != "" {
		body, err := t.encode(m.HTML, "HTML")
		if err != nil {
			return 0, 0
		}
		code, after, rejected := t.post(ctx, body)
		if !rejected || ctx.Err() != nil {
			return code, after
		}
	}
	body, err := t.payload(m.Plain)
	if err != nil {
		return 0, 0
	}
	return t.sendOnce(ctx, body)
}

func (t *telegram) send(ctx context.Context, message string) error {
	return t.sendRendered(ctx, rendered{Plain: message})
}

func (t *telegram) sendRendered(ctx context.Context, m rendered) error {
	for attempt := 0; attempt < 4; attempt++ {
		if err := waitUntil(ctx, t.notBefore); err != nil {
			return err
		}
		code, retryAfter := t.sendRenderedOnce(ctx, m)
		now := time.Now()
		t.notBefore = now.Add(time.Second)
		if code == http.StatusOK {
			return nil
		}
		if code != 0 && code != http.StatusTooManyRequests && code != http.StatusRequestTimeout && code < 500 {
			return fmt.Errorf("Telegram rejected sendMessage (code %d)", code)
		}
		delay := time.Second<<attempt + rand.N(250*time.Millisecond)
		t.notBefore = now.Add(max(delay, retryAfter))
	}
	return errors.New("Telegram retry limit reached")
}

func waitUntil(ctx context.Context, deadline time.Time) error {
	if wait := time.Until(deadline); wait > 0 {
		timer := time.NewTimer(wait)
		defer timer.Stop()
		select {
		case <-ctx.Done():
		case <-timer.C:
		}
	}
	return ctx.Err()
}

// Status zero denotes a temporary network or response decoding error.
func (t *telegram) sendOnce(ctx context.Context, body []byte) (int, time.Duration) {
	code, after, _ := t.post(ctx, body)
	return code, after
}

// Only an explicit Bot API rejection can justify a second, plain request.
// A connection error or an ambiguous response may follow successful delivery.
func (t *telegram) post(ctx context.Context, body []byte) (int, time.Duration, bool) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.base+"/bot"+t.token+"/sendMessage", bytes.NewReader(body))
	if err != nil {
		return 0, 0, false
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := t.client.Do(req)
	if err != nil {
		return 0, 0, false // The transport error may contain the token-bearing URL.
	}
	defer resp.Body.Close()
	var result struct {
		Description string `json:"description"`
		OK          *bool  `json:"ok"`
		Code        int    `json:"error_code"`
		Parameters  struct {
			RetryAfter int32 `json:"retry_after"`
		}
	}
	limited := &io.LimitedReader{R: resp.Body, N: (64 << 10) + 1}
	decoder := json.NewDecoder(limited)
	decodeErr := decoder.Decode(&result)
	if resp.StatusCode == http.StatusTooManyRequests || result.Code == http.StatusTooManyRequests {
		return http.StatusTooManyRequests, time.Duration(result.Parameters.RetryAfter) * time.Second, false
	}
	if decodeErr == nil && result.OK != nil && !*result.OK && result.Code == 400 &&
		(resp.StatusCode == 400 || resp.StatusCode == 200) && strings.HasPrefix(result.Description, "Bad Request: can't parse entities:") &&
		decoder.Decode(new(any)) == io.EOF && limited.N > 0 {
		return 400, 0, true
	}
	if resp.StatusCode != http.StatusOK {
		return resp.StatusCode, 0, false
	}
	if decodeErr == nil && result.OK != nil && *result.OK {
		return http.StatusOK, 0, false
	}
	if result.Code >= 400 && result.Code <= 599 {
		return result.Code, 0, false
	}
	return 0, 0, false
}
