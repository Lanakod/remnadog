package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestTelegramDelivery(t *testing.T) {
	const token = "1234:fixture"
	var (
		mu    sync.Mutex
		calls = map[string][]time.Time{}
	)
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Chat   string `json:"chat_id"`
			Thread int    `json:"message_thread_id"`
			Text   string `json:"text"`
		}
		if r.Method != http.MethodPost || r.URL.Path != "/bot"+token+"/sendMessage" || json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Error("expected only POST sendMessage with JSON")
			w.WriteHeader(400)
			return
		}
		mu.Lock()
		calls[body.Text] = append(calls[body.Text], time.Now())
		count := len(calls[body.Text])
		mu.Unlock()
		if body.Thread != 42 || body.Chat != "-10012345" {
			t.Error("configured chat and topic must be sent on every request")
		}
		switch {
		case body.Text == "node A" && count == 1:
			w.WriteHeader(429)
			fmt.Fprint(w, `{"ok":false,"error_code":429,"parameters":{"retry_after":2}}`)
		case body.Text == "invalid topic":
			w.WriteHeader(400)
			fmt.Fprint(w, `{"ok":false,"error_code":400,"description":"fixture secret must not escape"}`)
		default:
			fmt.Fprint(w, `{"ok":true}`)
		}
	}))
	defer mock.Close()

	makeSender := func() *telegram {
		sender := newTelegram(telegramConfig{token: token, chat: "-10012345", thread: 42})
		sender.base = mock.URL
		return sender
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var group sync.WaitGroup
	for _, name := range []string{"node A", "node B"} {
		group.Go(func() {
			if err := makeSender().send(ctx, name); err != nil {
				t.Errorf("send: %v", err)
			}
		})
	}
	group.Wait()
	if err := makeSender().send(ctx, "invalid topic"); err == nil || strings.Contains(err.Error(), "fixture secret") {
		t.Errorf("invalid topic should fail with a sanitized error, got %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(calls["node A"]) != 2 || calls["node A"][1].Sub(calls["node A"][0]) < 2*time.Second {
		t.Fatalf("retry_after not respected: %v", calls["node A"])
	}
	if len(calls["node B"]) != 1 || len(calls["invalid topic"]) != 1 {
		t.Fatalf("unexpected retries or fallback: %v", calls)
	}
}
