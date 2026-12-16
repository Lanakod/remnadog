package main

import (
	"html"
	"strings"
	"testing"
	"time"
)

func TestNotificationGoldens(t *testing.T) {
	tests := []struct {
		name  string
		batch []notice
		html  string
	}{
		{
			name:  "critical container outage",
			batch: []notice{{Key: "Docker:remnanode", Message: "ShadowCDN | deu-shadowcdn\nDocker:remnanode: DOWN\nСостояние контейнера: exited\n16.12.2026 16:24:30 MSK"}},
			html: `<b>🔴 КРИТИЧЕСКИЙ СБОЙ</b>
<b>🇩🇪 DEU · ShadowCDN</b>
━━━━━━━━━━━━━━━━━
<b>📦 RemnaNode · контейнер</b>
Контейнер остановлен (exited)
🕒 16.12.2026 · 16:24:30 МСК`,
		},
		{
			name:  "legacy recovery",
			batch: []notice{{Key: "Docker API", Message: "ShadowCDN | lowsk-shadowcdn\nDocker API: RECOVERED\nDocker API отвечает\nПродолжительность: 3m47s\n16.12.2026 16:17 MSK"}},
			html: `<b>🟢 РАБОТА ВОССТАНОВЛЕНА</b>
<b>🌐 LOWSK · ShadowCDN</b>
━━━━━━━━━━━━━━━━━
<b>🐳 Docker API</b>
Docker API снова отвечает.
⏱ Длительность: 3 мин 47 сек
🕒 16.12.2026 · 16:17 МСК`,
		},
		{
			name:  "unknown Docker API",
			batch: []notice{{Key: "Docker API", Message: "ShadowCDN | lowsk-shadowcdn\nDocker API: UNKNOWN\nОшибка Docker inspect\n16.12.2026 16:14:13 MSK"}},
			html: `<b>⚪ СОСТОЯНИЕ НЕИЗВЕСТНО</b>
<b>🌐 LOWSK · ShadowCDN</b>
━━━━━━━━━━━━━━━━━
<b>🐳 Docker API</b>
Не удалось выполнить Docker inspect. Состояние контейнеров не подтверждено.
🕒 16.12.2026 · 16:14:13 МСК`,
		},
		{
			name: "DNS grouped with traffic and prior outage",
			batch: []notice{
				{Key: "DNS", Message: "ShadowCDN | fin-shadowcdn\nDNS: DEGRADED\nAGH DOWN tcp aghexample.test (ожидается NXDOMAIN): тайм-аут\ndnsdist HEALTHY 1ms\nPrimary DOWN, Public-1 UP, Public-2 UP\nРост запросов: Public-1\n16.12.2026 16:26:10 MSK" + previousAlert + "ShadowCDN | fin-shadowcdn\nDNS: DOWN\nОшибка разрешения\n16.12.2026 16:20 MSK"},
				{Key: "DNS traffic", Message: "ShadowCDN | fin-shadowcdn\nDNS — рост счётчиков запросов: Public-1,Public-2\n2026-12-16T13:26:11Z"},
			},
			html: `<b>🟠 ДЕГРАДАЦИЯ</b>
<b>🇫🇮 FIN · ShadowCDN</b>
━━━━━━━━━━━━━━━━━
<b>🌍 DNS · DEGRADED</b>
🔴 AdGuard Home · DNS-проверка — DOWN · tcp aghexample.test (ожидается NXDOMAIN): тайм-аут
🟢 dnsdist · DNS-проверка — HEALTHY · 1ms
🔀 DNS-бэкенды:
🔴 AdGuard Home — DOWN
🟢 Public DNS 1 — UP
🟢 Public DNS 2 — UP
📡 Рост запросов: Public DNS 1
🕒 16.12.2026 · 16:26:10 МСК

<b>🌍 DNS · INFO</b>
📡 Рост счётчиков запросов: Public DNS 1, Public DNS 2
🕒 16.12.2026 · 16:26:11 МСК

<b>Предыдущее оповещение не подтверждено</b>
<b>🌍 DNS · DOWN</b>
Ошибка разрешения
🕒 16.12.2026 · 16:20 МСК`,
		},
		{
			name:  "TLS expiry",
			batch: []notice{{Key: "TLS", Message: "ShadowCDN | nld-shadowcdn\nTLS: DEGRADED\nДо 2026-12-17 13:15:00 +0000 UTC SHA256=0123456789abcdef\nОсталось дней ≤ 2\n16.12.2026 16:00:00 MSK"}},
			html: `<b>⚠️ ИСТЕКАЕТ TLS-СЕРТИФИКАТ</b>
<b>🇳🇱 NLD · ShadowCDN</b>
━━━━━━━━━━━━━━━━━
<b>🔐 TLS-сертификат</b>
📅 Действителен до: 17.12.2026 · 16:15:00 МСК
SHA256=0123456789abcdef
⏳ Осталось: 1 д 0 ч 15 мин
Порог предупреждения: ≤ 2 д
🕒 16.12.2026 · 16:00:00 МСК`,
		},
		{
			name:  "restart",
			batch: []notice{{Key: "Docker:dnsdist/restart", Message: "ShadowCDN | nld-shadowcdn\nDocker:dnsdist: обнаружен перезапуск (1 за 5 мин)\n2026-12-16T13:26:10Z"}},
			html: `<b>🔄 ПЕРЕЗАПУСК КОНТЕЙНЕРА</b>
<b>🇳🇱 NLD · ShadowCDN</b>
━━━━━━━━━━━━━━━━━
<b>📦 dnsdist · контейнер</b>
🔢 Перезапуски: 1 за 5 мин
🕒 16.12.2026 · 16:26:10 МСК`,
		},
		{
			name:  "flapping",
			batch: []notice{{Key: "Docker:caddy", Message: "ShadowCDN | deu-shadowcdn\nDocker:caddy: DEGRADED\nunhealthy (Ошибка Docker HEALTHCHECK)\nЧастые переключения\n16.12.2026 16:27:10 MSK"}},
			html: `<b>📉 НЕСТАБИЛЬНАЯ РАБОТА</b>
<b>🇩🇪 DEU · ShadowCDN</b>
━━━━━━━━━━━━━━━━━
<b>📦 Caddy · контейнер · DEGRADED</b>
unhealthy (Ошибка Docker HEALTHCHECK)
📉 Частые переключения
🕒 16.12.2026 · 16:27:10 МСК`,
		},
		{
			name:  "HTML escaping",
			batch: []notice{{Key: "Probe:test<&>", Message: "ShadowCDN | node<&>\nProbe:test<&>: DOWN\n<code>я & ты</code>\n16.12.2026 16:27:10 MSK"}},
			html: `<b>🔴 КРИТИЧЕСКИЙ СБОЙ</b>
<b>🌐 node&lt;&amp;&gt; · ShadowCDN</b>
━━━━━━━━━━━━━━━━━
<b>📡 test&lt;&amp;&gt; · локальная проверка</b>
&lt;code&gt;я &amp; ты&lt;/code&gt;
🕒 16.12.2026 · 16:27:10 МСК`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			checkNotificationGolden(t, renderBatch(test.batch), test.html)
		})
	}
}

func TestTestNotificationGolden(t *testing.T) {
	checkNotificationGolden(t, renderTest("msk-shadowcdn", time.Date(2026, 12, 16, 13, 30, 0, 0, time.UTC), true, true), `<b>✅ ПРОВЕРКА УВЕДОМЛЕНИЙ</b>
<b>🇷🇺 MSK · ShadowCDN</b>
━━━━━━━━━━━━━━━━━
<b>🐕 RemnaDog</b>
🔐 Токен: файловый секрет
🔀 Транспорт: SOCKS5
📬 Тестовое уведомление
🕒 16.12.2026 · 16:30:00 МСК`)
}

func checkNotificationGolden(t *testing.T, got rendered, wantHTML string) {
	t.Helper()
	if got.HTML != wantHTML {
		t.Errorf("HTML:\n%s\nwant:\n%s", got.HTML, wantHTML)
	}
	wantPlain := html.UnescapeString(strings.NewReplacer("<b>", "", "</b>", "").Replace(wantHTML))
	if got.Plain != wantPlain {
		t.Errorf("plain:\n%s\nwant:\n%s", got.Plain, wantPlain)
	}
}

func TestNotificationLongComponentPreservesIncidentStatus(t *testing.T) {
	key := "Docker:" + strings.Repeat("x", 255)
	raw := "ShadowCDN | msk-shadowcdn\n" + key
	msg := raw + ": DEGRADED\nHealthcheck\n16.12.2026 16:24:30 MSK"
	msg += previousAlert + raw + ": DOWN\nOOMKilled\n16.12.2026 16:21 MSK"
	got := renderBatch([]notice{{Key: key, Message: msg}})
	if !strings.Contains(got.Plain, strings.TrimPrefix(key, "Docker:")+" · контейнер · DOWN\nOOMKilled") {
		t.Fatalf("previous outage hidden:\n%s", got.Plain)
	}
}

func TestMixedLegacyBatchKeepsLaterIncident(t *testing.T) {
	const current = "ShadowCDN | msk-shadowcdn\nDocker:dnsdist: DOWN\nOOMKilled\n16.12.2026 16:21 MSK"
	got := renderBatch([]notice{
		{Key: "DNS", Message: strings.Repeat("📡", 2200)},
		{Key: "Docker:dnsdist", Message: current},
	})
	if got.HTML != "" || !strings.HasSuffix(got.Plain, current) || notificationUnits(got.Plain) > 4096 {
		t.Fatal("mixed legacy group lost a current incident or exceeded Telegram's limit")
	}
}

func TestDNSDisplayPreservesQueryName(t *testing.T) {
	const query = "tcp AGH.Public-1.example (ожидается A): timeout"
	if !strings.HasSuffix(dnsNotificationDetail("AGH DOWN "+query), query) {
		t.Fatal("DNS label translation modified a diagnostic")
	}
}
