package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestOutboxRestartAndReplacement(t *testing.T) {
	dir := t.TempDir()
	sender := newTelegram(telegramConfig{token: "secret", chat: "privatechat"})
	q := newOutbox(dir, "NLD", sender)
	if !q.enqueue("DNS", "DNS: DOWN\n") || !q.enqueue("Docker:adguardhome", "AGH") {
		t.Fatal("enqueue")
	}
	b, e := os.ReadFile(q.path())
	if e != nil || strings.Contains(string(b), "secret") || strings.Contains(string(b), "privatechat") {
		t.Fatal("secret in queue")
	}
	q = newOutbox(dir, "NLD", sender)
	now := time.Now().Add(time.Minute)
	batch, _ := q.batch(now)
	if len(batch) != 2 {
		t.Fatal(batch)
	}
	q.complete(batch, false, now.Add(time.Minute))
	q = newOutbox(dir, "NLD", sender)
	if v, _ := q.batch(now); len(v) > 0 {
		t.Fatal("retry_after lost")
	}
	batch, _ = q.batch(now.Add(time.Hour))
	if len(batch) != 2 {
		t.Fatal("lost batch after restart")
	}
	if !q.enqueue("DNS", "DNS: RECOVERED\n") {
		t.Fatal("update")
	}
	q.complete(batch, true, now)
	q = newOutbox(dir, "NLD", sender)
	v, _ := q.batch(now)
	if len(v) != 1 || !strings.Contains(v[0].Message, "RECOVERED") || !strings.Contains(v[0].Message, "DOWN") {
		t.Fatal("latest missing", v)
	}
	if len(newOutbox(dir, "MSK", sender).data.Items) != 0 {
		t.Fatal("wrong node")
	}
	q.complete(v, true, now)
	if len(newOutbox(dir, "NLD", sender).data.Items) != 0 {
		t.Fatal("ack not saved")
	}
}

func TestOutboxRetry(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch calls.Add(1) {
		case 1:
			w.WriteHeader(503)
		case 2:
			w.WriteHeader(429)
			fmt.Fprint(w, `{"parameters":{"retry_after":1}}`)
		default:
			fmt.Fprint(w, `{"ok":true}`)
		}
	}))
	defer server.Close()
	sender := newTelegram(telegramConfig{})
	sender.base = server.URL
	q := newOutbox(t.TempDir(), "NLD", sender)
	if !q.enqueue("TLS", "down") {
		t.Fatal("enqueue")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	done := make(chan struct{})
	go func() { defer close(done); q.run(ctx) }()
	defer func() { cancel(); <-done }()
	for ctx.Err() == nil {
		q.mu.Lock()
		n := len(q.data.Items)
		q.mu.Unlock()
		if n == 0 {
			if calls.Load() != 3 {
				t.Fatal("lost alert")
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("no successful delivery")
}

func TestOutboxCapacity(t *testing.T) {
	q := newOutbox(t.TempDir(), "NLD", newTelegram(telegramConfig{}))
	for i := range maxPending {
		q.data.Items = append(q.data.Items, notice{Key: fmt.Sprint(i), Message: "pending"})
	}
	if q.enqueue("extra", "bad") || !q.enqueue("0", "update") || len(q.data.Items) != maxPending {
		t.Fatal("capacity")
	}
}

func TestOutboxChangedScope(t *testing.T) {
	dir := t.TempDir()
	sender := newTelegram(telegramConfig{})
	q := newOutbox(dir, "NLD", sender)
	q.restrict(map[string]string{"DNS": "old", "TLS": "same", "disabled": "x"})
	for _, k := range []string{"DNS", "TLS", "disabled"} {
		if !q.enqueue(k, "alert") {
			t.Fatal("enqueue")
		}
	}
	q = newOutbox(dir, "NLD", sender)
	q.restrict(map[string]string{"DNS": "new", "TLS": "same"})
	q = newOutbox(dir, "NLD", sender)
	if len(q.data.Items) != 1 || q.data.Items[0].Key != "TLS" {
		t.Fatal("scope")
	}
}

func TestOutboxDiskFailure(t *testing.T) {
	dir := t.TempDir() + "/missing"
	q := newOutbox(dir, "NLD", newTelegram(telegramConfig{}))
	if !q.enqueue("DNS", "incident") || q.durable() {
		t.Fatal("expected volatile acceptance")
	}
	now := time.Now().Add(2 * time.Second)
	batch, _ := q.batch(now)
	if len(batch) != 1 {
		t.Fatal("lost while disk unavailable")
	}
	q.complete(batch, true, now)
	if more, next := q.batch(now); len(more) != 0 || next.IsZero() {
		t.Fatal("duplicate or no flush scheduled")
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if more, _ := q.batch(now.Add(time.Minute)); len(more) != 0 || !q.durable() {
		t.Fatal("could not persist ack")
	}
	if _, err := os.Stat(q.path()); err != nil {
		t.Fatal(err)
	}
}

func TestLostOutboxReconfirmsOnlyActiveIncidents(t *testing.T) {
	for _, mode := range []string{"missing", "corrupt", "valid"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			sender := newTelegram(telegramConfig{chat: "test"})
			cfg := watchConfig{node: "NLD", stateDir: dir, failures: 1}
			cfg.sni = "test.invalid"
			cfg.agh = "127.0.0.1:1053"
			cfg.recoveries = 1
			w := newWatchdog(cfg, nil, nil)
			q := newOutbox(dir, cfg.node, sender)
			q.attach(w)
			w.prepare()
			w.apply([]reading{{name: "TLS", value: result{level: ok}}, {name: "DNS", value: result{level: bad}}})
			switch mode {
			case "missing":
				if err := os.Remove(q.path()); err != nil {
					t.Fatal(err)
				}
			case "corrupt":
				if err := os.WriteFile(q.path(), []byte("{"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			w = newWatchdog(cfg, nil, nil)
			q = newOutbox(dir, cfg.node, sender)
			q.attach(w)
			w.prepare()
			if w.records["TLS"].Level != ok {
				t.Fatal("healthy state lost")
			}
			if (w.records["DNS"].Level == start) != (mode != "valid") {
				t.Fatal("wrong reset")
			}
			w.apply([]reading{{name: "DNS", value: result{level: bad}}})
			if len(q.data.Items) != 1 || !strings.Contains(q.data.Items[0].Message, "DNS: DOWN") {
				t.Fatal("incident not queued")
			}
		})
	}
}

func TestOutboxRetainsOutageThroughPartialRecovery(t *testing.T) {
	q := newOutbox(t.TempDir(), "NLD", newTelegram(telegramConfig{}))
	for _, level := range []string{bad, warn, warn, "RECOVERED"} {
		if !q.enqueue("DNS", "DNS: "+level+"\n") {
			t.Fatal(level)
		}
	}
	msg := q.data.Items[0].Message
	if !strings.Contains(msg, "RECOVERED") || strings.Count(msg, "DNS: DOWN") != 1 || strings.Count(msg, previousAlert) != 1 {
		t.Fatal(msg)
	}
}

func TestOutboxInvalidDeadlines(t *testing.T) {
	dir := t.TempDir()
	sender := newTelegram(telegramConfig{})
	q := newOutbox(dir, "NLD", sender)
	q.enqueue("DNS", "DNS: DOWN\n")
	future := time.Now().AddDate(50, 0, 0)
	q.data.RetryAfter = future
	q.data.Items[0].Ready = future
	q.save()
	q = newOutbox(dir, "NLD", sender)
	if b, _ := q.batch(time.Now().Add(2 * time.Minute)); len(b) != 1 {
		t.Fatal("blocked by invalid deadlines")
	}
}

func TestCheckConfigRequiresSocketForDocker(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("STATE_DIR", dir)
	t.Setenv("CONTAINERS", "node")
	t.Setenv("DOCKER_SOCKET", dir)
	if err := run(t.Context(), []string{"check-config"}); err == nil || !strings.Contains(err.Error(), "DOCKER_SOCKET") {
		t.Fatal(err)
	}
	t.Setenv("CONTAINERS", "-")
	t.Setenv("TLS_SNI", "node.invalid")
	if err := run(t.Context(), []string{"check-config"}); err != nil {
		t.Fatal(err)
	}
}
