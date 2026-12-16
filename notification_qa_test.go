package main

import (
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
	"unicode/utf8"
)

type notificationTransport func(*http.Request) (*http.Response, error)

func (f notificationTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestNotificationTelegramFallback(t *testing.T) {
	const entities = `{"ok":false,"error_code":400,"description":"Bad Request: can't parse entities: invalid tag"}`
	const topic = `{"ok":false,"error_code":400,"description":"Bad Request: message thread not found"}`
	for _, tc := range []struct {
		name     string
		status   int
		reply    string
		code     int
		after    time.Duration
		fallback bool
	}{
		{name: "accepted", status: 200, reply: `{"ok":true}`, code: 200},
		{name: "entity error", status: 400, reply: entities, code: 200, fallback: true},
		{name: "entity error in successful HTTP response", status: 200, reply: entities, code: 200, fallback: true},
		{name: "invalid topic", status: 400, reply: topic, code: 400},
		{name: "forbidden", status: 403, reply: `{"ok":false,"error_code":403}`, code: 403},
		{name: "ambiguous connection loss"},
		{name: "invalid JSON", status: 200, reply: `{"ok":`},
		{name: "invalid JSON mentioning entities", status: 400, reply: `Bad Request: can't parse entities:`, code: 400},
		{name: "trailing JSON after entity rejection", status: 400, reply: entities + `{"ok":true}`, code: 400},
		{name: "contradictory HTTP response", status: 503, reply: entities, code: 503},
		{name: "rate limited", status: 429, reply: `{"ok":false,"error_code":429,"parameters":{"retry_after":7}}`, code: 429, after: 7 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const token, chat, thread = "1234:fixture-sensitive-token", "-10012345", 97
			sender := newTelegram(telegramConfig{token: token, chat: chat, thread: thread})
			m := rendered{HTML: "<b>🟢 Пример &amp; текст</b>", Plain: "🟢 Пример & текст https://example.invalid"}
			var modes []string
			sender.client.Transport = notificationTransport(func(req *http.Request) (*http.Response, error) {
				defer req.Body.Close()
				var payload struct {
					Chat           string `json:"chat_id"`
					Thread         int    `json:"message_thread_id"`
					Text           string `json:"text"`
					Mode           string `json:"parse_mode"`
					DisablePreview bool   `json:"disable_web_page_preview"`
				}
				if req.Method != http.MethodPost || req.URL.Path != "/bot"+token+"/sendMessage" || json.NewDecoder(req.Body).Decode(&payload) != nil {
					t.Fatal("expected a POST to sendMessage with a valid JSON payload")
				}
				if payload.Chat != chat || payload.Thread != thread || !payload.DisablePreview {
					t.Fatalf("destination or link preview setting lost on request %d", len(modes)+1)
				}
				if strings.Contains(payload.Text, token) || strings.Contains(payload.Text, chat) {
					t.Fatal("credential leaked into message text")
				}
				modes = append(modes, payload.Mode)
				status, reply := tc.status, tc.reply
				wantText := m.HTML
				if len(modes) > 1 {
					status, reply, wantText = 200, `{"ok":true}`, m.Plain
				}
				if payload.Text != wantText {
					t.Fatalf("request %d text = %q, want %q", len(modes), payload.Text, wantText)
				}
				if status == 0 {
					return nil, errors.New("connection lost after writing request")
				}
				return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(reply))}, nil
			})
			code, after := sender.sendRenderedOnce(t.Context(), m)
			wantModes := []string{"HTML"}
			if tc.fallback {
				wantModes = append(wantModes, "")
			}
			if code != tc.code || after != tc.after || !slices.Equal(modes, wantModes) {
				t.Fatalf("got (%d, %s, %q), want (%d, %s, %q)", code, after, modes, tc.code, tc.after, wantModes)
			}
		})
	}
}

func notificationQALegacy(node, key, level, detail string) string {
	return fmt.Sprintf("ShadowCDN | %s\n%s: %s\n%s\n16.12.2026 16:17:30 MSK", node, key, level, detail)
}

func TestNotificationOutboxHistory(t *testing.T) {
	const node = "nld-shadowcdn"
	for _, tc := range []struct {
		name, key, first, final, heading, previousLevel string
	}{
		{"down to recovered", "DNS", bad, "RECOVERED", "РАБОТА ВОССТАНОВЛЕНА", "DOWN"},
		{"down to degraded", "DNS", bad, warn, "ДЕГРАДАЦИЯ", "DOWN"},
		{"unknown to recovered", "Docker API", unknown, "RECOVERED", "РАБОТА ВОССТАНОВЛЕНА", "UNKNOWN"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			sender := newTelegram(telegramConfig{token: "1234:secret-token", chat: "private-chat"})
			q := newOutbox(dir, node, sender)
			if !q.enqueue(tc.key, notificationQALegacy(node, tc.key, tc.first, "Исходная причина")) {
				t.Fatal("initial incident rejected")
			}
			later := time.Now().Add(time.Minute)
			original, _ := q.batch(later)
			if len(original) != 1 {
				t.Fatalf("initial batch length = %d", len(original))
			}
			if !q.enqueue(tc.key, notificationQALegacy(node, tc.key, tc.final, "Последнее состояние")) {
				t.Fatal("transition rejected")
			}
			q.complete(original, true, time.Time{})
			state, err := os.ReadFile(q.path())
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(state), sender.token) || strings.Contains(string(state), sender.chat) {
				t.Fatal("credential leaked into outbox state")
			}
			q = newOutbox(dir, node, sender)
			batch, _ := q.batch(later)
			if len(batch) != 1 {
				t.Fatalf("reopened batch length = %d, want the newer transition", len(batch))
			}
			m := renderBatch(batch)
			for _, body := range []string{m.HTML, m.Plain} {
				current, previous := strings.Index(body, "Последнее состояние"), strings.Index(body, "Исходная причина")
				if current < 0 || previous <= current || strings.Count(body, "Исходная причина") != 1 ||
					!strings.Contains(body, tc.heading) || !strings.Contains(body, tc.previousLevel) {
					t.Errorf("current transition or previous incident missing or duplicated: %q", body)
				}
			}
			q.complete(batch, true, time.Time{})
			reopened := newOutbox(dir, node, sender)
			if remaining, _ := reopened.batch(later); len(remaining) != 0 {
				t.Fatal("confirmed message restored as pending")
			}
		})
	}
}

func TestNotificationDNSBatch(t *testing.T) {
	const node = "msk-shadowcdn"
	t.Setenv("AGH_CONTAINER", "custom<&>dns")
	q := newOutbox(t.TempDir(), node, newTelegram(telegramConfig{}))
	for _, tc := range []struct{ key, level, detail string }{
		{"DNS", bad, "DNS не отвечает"},
		{"Docker:custom<&>dns", bad, "Контейнер остановлен"},
		{"TLS", warn, "Сертификат истекает"},
	} {
		if !q.enqueue(tc.key, notificationQALegacy(node, tc.key, tc.level, tc.detail)) {
			t.Fatalf("could not enqueue %q", tc.key)
		}
	}
	later := time.Now().Add(time.Minute)
	batch, _ := q.batch(later)
	if len(batch) != 2 || batch[0].Key != "DNS" || batch[1].Key != "Docker:custom<&>dns" {
		t.Fatalf("DNS components did not group independently of TLS: %+v", batch)
	}
	m := renderBatch(batch)
	for _, body := range []string{m.HTML, m.Plain} {
		if strings.Count(body, "MSK · ShadowCDN") != 1 || !strings.Contains(body, "DNS не отвечает") ||
			!strings.Contains(body, "Контейнер остановлен") || strings.Contains(body, "Сертификат истекает") {
			t.Errorf("grouped details lost or repeated: %q", body)
		}
	}
	if strings.Contains(m.HTML, "custom<&>dns") || !strings.Contains(m.Plain, "custom<&>dns") {
		t.Errorf("custom container name escaped incorrectly, HTML = %q, plain = %q", m.HTML, m.Plain)
	}
	q.complete(batch, true, time.Time{})
	batch, _ = q.batch(later)
	if len(batch) != 1 || batch[0].Key != "TLS" {
		t.Fatalf("independent incident lost: %+v", batch)
	}
}

func TestNotificationPreviewRunsWithoutConfiguration(t *testing.T) {
	if os.Getenv("REMNADOG_TEST_PREVIEW_CHILD") == "1" {
		args := os.Args[slices.Index(os.Args, "--")+1:]
		if err := run(t.Context(), args); err != nil {
			t.Fatal(err)
		}
		return
	}
	dir := t.TempDir()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, format := range []string{"plain", "html"} {
		t.Run(format, func(t *testing.T) {
			args := []string{"-test.run=^TestNotificationPreviewRunsWithoutConfiguration$", "--", "preview-notifications"}
			if format == "html" {
				args = append(args, "--html")
			}
			cmd := exec.CommandContext(t.Context(), binary, args...)
			cmd.Env = append(os.Environ(),
				"REMNADOG_TEST_PREVIEW_CHILD=1",
				"TELEGRAM_BOT_TOKEN=",
				"TELEGRAM_CHAT_ID=",
				"TELEGRAM_BOT_TOKEN_FILE="+dir+"/missing-token",
				"STATE_DIR="+dir,
				"DOCKER_SOCKET="+dir+"/missing-socket",
			)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("preview failed in an unconfigured process: %s: %v", out, err)
			}
			body := string(out)
			for _, label := range []string{"ПРИМЕР", "КРИТИЧЕСКИЙ СБОЙ", "РАБОТА ВОССТАНОВЛЕНА", "ПРОВЕРКА УВЕДОМЛЕНИЙ"} {
				if !strings.Contains(strings.ToUpper(body), label) {
					t.Errorf("preview missing %q in %q", label, body)
				}
			}
			if (strings.Contains(body, "<b>")) != (format == "html") {
				t.Errorf("unexpected formatting for %s preview", format)
			}
			if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
				t.Fatalf("preview touched state: %v, %v", files, err)
			}
		})
	}
}

func TestNotificationHTMLLimitsAndEscaping(t *testing.T) {
	const node = "узел <b>тест</b> & 🛰️"
	const detail = `Проверка <a href="https://example.invalid">пример</a> & 📡`
	for _, tc := range []struct {
		name, details string
	}{
		{"special characters", detail},
		{"large entity expansion", detail + "\n" + strings.Repeat("&", 4100)},
		{"oversize mixed Unicode", detail + "\n" + strings.Repeat("Русский 📡👩‍💻 é <> & ", 500) + " discard-me"},
		{"invalid UTF-8 detail", detail + "\n" + "\xff"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := renderBatch([]notice{{Key: "Probe:VLESS", Message: notificationQALegacy(node, "Probe:VLESS", bad, tc.details)}})
			if m.HTML == "" || !utf8.ValidString(m.HTML) || !utf8.ValidString(m.Plain) {
				t.Fatal("expected valid UTF-8 HTML and plain text")
			}
			var visible strings.Builder
			d := xml.NewDecoder(strings.NewReader("<message>" + m.HTML + "</message>"))
			for {
				token, err := d.Token()
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Fatalf("malformed Telegram markup: %v", err)
				}
				switch v := token.(type) {
				case xml.StartElement:
					if v.Name.Local == "a" || len(v.Attr) > 0 {
						t.Fatalf("unexpected markup from dynamic data: %+v", v)
					}
				case xml.CharData:
					visible.Write(v)
				}
			}
			for _, body := range []string{visible.String(), m.Plain} {
				size := len(utf16.Encode([]rune(body)))
				if size > 4096 || tc.name == "large entity expansion" && size != 4096 {
					t.Errorf("unexpected rendered length: %d UTF-16 code units", size)
				}
				if !strings.Contains(body, node) || !strings.Contains(body, detail) || strings.Contains(body, " discard-me") {
					t.Error("content was interpreted as markup or essential diagnostic text was lost")
				}
			}
			if tc.name == "large entity expansion" && len(m.HTML) <= 4096 {
				t.Error("escaped byte count constrained the display text")
			}
		})
	}
}

func TestNotificationHealthyStartupIsSilent(t *testing.T) {
	dir := t.TempDir()
	cfg := watchConfig{node: "nld-shadowcdn", stateDir: dir, failures: 1}
	cfg.recoveries = 1
	cfg.agh = "127.0.0.1:1053"
	w := newWatchdog(cfg, nil, nil)
	q := newOutbox(dir, cfg.node, newTelegram(telegramConfig{}))
	q.attach(w)
	w.prepare()
	w.ready = time.Now().Add(-time.Second)
	healthy := []reading{{name: "DNS", value: result{level: ok, detail: "DNS отвечает"}}}
	w.apply(healthy)
	w.apply(healthy)
	if batch, _ := q.batch(time.Now().Add(time.Minute)); len(batch) != 0 {
		t.Fatalf("healthy startup or repeated healthy observation queued a notification: %+v", batch)
	}
}

func TestNotificationQueueTruncatesAtUnicodeBoundary(t *testing.T) {
	const prefix = "ShadowCDN | nld-shadowcdn\nDNS: DOWN\n"
	for _, tc := range []struct {
		name, cluster string
		inside        int
	}{
		{"flag", "🇷🇺", 1},
		{"joined emoji", "👩‍💻", 2},
		{"combining mark", "é", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := prefix + strings.Repeat("x", 3899-utf8.RuneCountInString(prefix)-tc.inside)
			q := newOutbox(t.TempDir(), "nld-shadowcdn", newTelegram(telegramConfig{}))
			if !q.enqueue("DNS", base+tc.cluster+" продолжение") {
				t.Fatal("long incident rejected")
			}
			batch, _ := q.batch(time.Now().Add(time.Minute))
			if len(batch) != 1 || batch[0].Message != base+"…" {
				t.Fatal("queue split a Unicode sequence while truncating an incident")
			}
		})
	}
}
