package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"net/http"
	"time"
)

type telegram struct {
	telegramConfig
	client    *http.Client
	base      string
	queue     chan string
	notBefore time.Time // Only the delivery worker uses this field.
}

func newTelegram(cfg telegramConfig) *telegram {
	return &telegram{
		telegramConfig: cfg, base: "https://api.telegram.org",
		client: &http.Client{Timeout: 10 * time.Second, CheckRedirect: rejectRedirect},
		queue:  make(chan string, 64),
	}
}

func (t *telegram) enqueue(message string) {
	select {
	case t.queue <- message:
	default:
		log.Print("Telegram queue full; notification dropped")
	}
}

func (t *telegram) run(ctx context.Context) {
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case message := <-t.queue:
			if err := t.send(ctx, message); err != nil && ctx.Err() == nil {
				log.Printf("Telegram notification failed: %v", err)
			}
		}
	}
}

func (t *telegram) send(ctx context.Context, message string) error {
	body, err := json.Marshal(struct {
		Chat   string `json:"chat_id"`
		Thread int    `json:"message_thread_id,omitempty"`
		Text   string `json:"text"`
	}{t.chat, t.thread, message})
	if err != nil {
		return errors.New("cannot encode Telegram message")
	}
	for attempt := 0; attempt < 4; attempt++ {
		if err := waitUntil(ctx, t.notBefore); err != nil {
			return err
		}
		code, retryAfter := t.sendOnce(ctx, body)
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
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.base+"/bot"+t.token+"/sendMessage", bytes.NewReader(body))
	if err != nil {
		return 0, 0
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := t.client.Do(req)
	if err != nil {
		return 0, 0 // The transport error may contain the token-bearing URL.
	}
	defer resp.Body.Close()
	var result struct {
		OK         bool `json:"ok"`
		Code       int  `json:"error_code"`
		Parameters struct {
			RetryAfter int32 `json:"retry_after"`
		}
	}
	decodeErr := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&result)
	if resp.StatusCode == http.StatusTooManyRequests || result.Code == http.StatusTooManyRequests {
		return http.StatusTooManyRequests, time.Duration(result.Parameters.RetryAfter) * time.Second
	}
	if resp.StatusCode != http.StatusOK {
		return resp.StatusCode, 0
	}
	if decodeErr == nil && result.OK {
		return http.StatusOK, 0
	}
	if result.Code >= 400 && result.Code <= 599 {
		return result.Code, 0
	}
	return 0, 0
}
