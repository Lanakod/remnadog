package main

import (
	"testing"
	"time"
)

func TestNotificationFormatting(t *testing.T) {
	if got := notificationNode("deu-shadowcdn"); got != "🇩🇪 DEU · ShadowCDN" {
		t.Fatal(got)
	}
	if got := notificationNode("custom"); got != "🌐 custom · ShadowCDN" {
		t.Fatal(got)
	}
	if got := notificationComponent("Probe:CADDY_TCP"); got != "📡 Caddy HTTPS Listener · TCP" {
		t.Fatal(got)
	}
	if got := notificationSeverity("UNKNOWN"); got != "⚪ СОСТОЯНИЕ НЕИЗВЕСТНО" {
		t.Fatal(got)
	}
	if got := notificationTime(time.Date(2026, 12, 16, 13, 17, 30, 0, time.UTC)); got != "16.12.2026 · 16:17:30 МСК" {
		t.Fatal(got)
	}
	for d, want := range map[time.Duration]string{47 * time.Second: "47 сек", 3*time.Minute + 47*time.Second: "3 мин 47 сек", 2*time.Hour + 15*time.Minute: "2 ч 15 мин", 28*time.Hour + 12*time.Minute: "1 д 4 ч 12 мин"} {
		if got := notificationDuration(d); got != want {
			t.Errorf("%v: %s", d, got)
		}
	}
}

func TestGenericProbeDoesNotAssumeTCP(t *testing.T) {
	for _, key := range []string{"Probe:REMNANODE", "Probe:CADDY"} {
		if got := notificationComponent(key); got != "📡 "+key[6:]+" · локальная проверка" {
			t.Fatal(got)
		}
	}
}
