package main

import (
	"fmt"
	"html"
	"io"
	"strings"
	"time"
)

// Fixed examples exercise the same queue decoder and Telegram templates as
// real deliveries. They never enter an outbox or consult the environment.
func previewNotifications(w io.Writer, markup bool) error {
	at := time.Date(2026, 12, 16, 13, 17, 30, 0, time.UTC)
	event := func(node, key, status, detail string, offset time.Duration) notice {
		return notice{Key: key, Message: fmt.Sprintf("ShadowCDN | %s-shadowcdn\n%s: %s\n%s\n%s", node, key, status, detail, at.Add(offset).In(time.FixedZone("MSK", 10800)).Format("02.01.2006 15:04:05 MST"))}
	}
	down := event("deu", "Docker:remnanode", bad, "Состояние контейнера: exited", 0)
	recovered := event("lowsk", "Docker API", "RECOVERED", "Docker API отвечает\nПродолжительность: 3m47s", 0)
	dns := event("nld", "DNS", warn, "AGH DOWN timeout\ndnsdist HEALTHY 12ms\nPrimary DOWN, Public-1 UP, Public-2 UP\nРост запросов: Public-1", 0)
	traffic := notice{Key: "DNS traffic", Message: "ShadowCDN | nld-shadowcdn\nDNS — рост счётчиков запросов: Public-1\n2026-12-16T13:17:31Z"}
	tls := "До 2026-12-23 13:17:30 +0000 UTC SHA256=" + strings.Repeat("a", 64)
	history := event("deu", "Docker:remnanode", "RECOVERED", "running (Docker HEALTHCHECK успешен)\nПродолжительность: 2m15s", 135*time.Second)
	history.Message += previousAlert + down.Message
	examples := [][]notice{
		{down}, {recovered}, {event("lowsk", "Docker API", unknown, "Ошибка Docker inspect", 0)},
		{dns}, {traffic},
		{event("fin", "DNS", "RECOVERED", "AGH HEALTHY 8ms\ndnsdist HEALTHY 9ms\nPrimary UP, Public-1 UP, Public-2 UP\nРост запросов: AGH\nПродолжительность: 2m50s", 0)},
		{event("fin", "DNS", bad, "AGH DOWN timeout\ndnsdist DOWN timeout\nBackend UNKNOWN", 0)},
		{event("nld", "TLS", warn, tls+"\nОсталось дней ≤ 7", 0)},
		{event("deu", "TLS", bad, "Имя сертификата не соответствует SNI", 0)},
		{event("deu", "TLS", bad, strings.Replace(tls, "12-23", "12-15", 1)+"\nОсталось дней ≤ 1\nСертификат истёк", 0)},
		{{Key: "Docker:dnsdist/restart", Message: "ShadowCDN | nld-shadowcdn\nDocker:dnsdist: обнаружен перезапуск (1 за 5 мин)\n2026-12-16T13:17:30Z"}},
		{event("deu", "Docker:caddy", bad, "Цикл перезапусков", 0)},
		{event("nld", "Docker:caddy", warn, "Повторные перезапуски за 5 минут\nЧастые переключения", 0)},
		{event("nld", "Docker:caddy", "RECOVERED", "running (без Docker HEALTHCHECK)\nИтог после частых переключений", 0)},
		{event("msk", "Probe:VLESS", bad, "Ошибка локальной проверки", 0)},
		{event("fin", "UDP Hysteria2", bad, "Нет UDP-сокета на порту 8443", 0)},
		{event("edge-01", "Local:gateway", bad, "Ошибка локальной проверки", 0)},
		{dns, traffic, event("nld", "Docker:adguardhome", bad, "Контейнер отсутствует", 2*time.Second)},
		{history},
	}
	printExample := func(i int, m rendered) error {
		text := m.Plain
		if markup {
			text = m.HTML
			if text == "" {
				text = html.EscapeString(m.Plain)
			}
		}
		_, err := fmt.Fprintf(w, "Пример %02d\n%s\n\n", i, text)
		return err
	}
	for i, b := range examples {
		if err := printExample(i+1, renderBatch(b)); err != nil {
			return err
		}
	}
	return printExample(len(examples)+1, renderTest("msk-shadowcdn", at, true, true))
}
