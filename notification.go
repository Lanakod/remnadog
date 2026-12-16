package main

import (
	"html"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const notificationLimit = 4096
const notificationDivider = "━━━━━━━━━━━━━━━━━"
const notificationHeadingLimit = 320

type rendered struct{ HTML, Plain string }

type notification struct {
	node, key, level, title, detail, duration, timestamp string
	at                                                   time.Time
	minutePrecision                                      bool
	showLevel                                            bool
}

type notificationLine struct {
	text   string
	bold   bool
	detail bool
}

func renderBatch(batch []notice) rendered {
	if len(batch) == 0 {
		return rendered{}
	}
	current := make([]notification, 0, len(batch))
	var history []notification
	node := ""
	lead := notification{}
	for _, item := range batch {
		raw, previous, hasHistory := strings.Cut(item.Message, previousAlert)
		event, recognized := parseNotification(item.Key, raw)
		if !recognized || len(current) > 0 && node != event.node {
			return renderLegacyBatch(batch)
		}
		node = event.node
		current = append(current, event)
		if lead.level == "" || notificationPriority(event.level) > notificationPriority(lead.level) {
			lead = event
		}
		if hasHistory {
			prior, ok := parseNotification(item.Key, previous)
			if !ok || prior.node != node {
				// The old outbox may have truncated the previous message.
				prior = notification{key: item.Key, detail: previous}
			}
			history = append(history, prior)
		}
	}

	title := lead.title
	grouped := len(current) > 1
	if grouped {
		title = notificationSeverity(lead.level)
	}
	lines := notificationHeader(title, node)
	for i, event := range current {
		if i > 0 {
			lines = append(lines, notificationLine{})
		}
		lines = appendNotification(lines, event, grouped || event.showLevel)
	}
	if len(history) > 0 {
		lines = append(lines, notificationLine{}, notificationLine{text: "Предыдущее оповещение не подтверждено", bold: true})
		for _, prior := range history {
			lines = appendNotification(lines, prior, true)
		}
	}
	return renderNotification(lines)
}

func renderLegacyBatch(batch []notice) rendered {
	var lines []notificationLine
	for i, item := range batch {
		if i > 0 {
			lines = append(lines, notificationLine{})
		}
		current, earlier, found := strings.Cut(item.Message, previousAlert)
		lines = append(lines, notificationLine{text: current, detail: true})
		if found {
			lines = append(lines, notificationLine{text: strings.TrimSpace(previousAlert)},
				notificationLine{text: earlier, detail: true})
		}
	}
	return rendered{Plain: renderNotification(lines).Plain}
}

func renderTest(node string, at time.Time, file, socks bool) rendered {
	source, transport := "переменная окружения", "прямое подключение"
	if file {
		source = "файловый секрет"
	}
	if socks {
		transport = "SOCKS5"
	}
	return renderNotification(append(notificationHeader(notificationSeverity("TEST"), node),
		notificationLine{text: notificationComponent("RemnaDog"), bold: true},
		notificationLine{text: "🔐 Токен: " + source},
		notificationLine{text: "🔀 Транспорт: " + transport},
		notificationLine{text: "📬 Тестовое уведомление"},
		notificationLine{text: "🕒 " + notificationTime(at)},
	))
}

func notificationHeader(title, node string) []notificationLine {
	return []notificationLine{
		{text: title, bold: true},
		{text: notificationNode(node), bold: true},
		{text: notificationDivider},
	}
}

// These are the wire strings already persisted by the watchdog and outbox.
func parseNotification(key, raw string) (notification, bool) {
	header, body, found := strings.Cut(raw, "\n")
	node, prefix := strings.CutPrefix(header, "ShadowCDN | ")
	if !found || !prefix {
		return notification{}, false
	}

	event := notification{node: node, key: key}
	// Only the final line can supply an event timestamp.
	if end := strings.LastIndexByte(body, '\n'); end >= 0 {
		event.at, event.timestamp, event.minutePrecision = parseNotificationTime(body[end+1:])
		if event.timestamp != "" {
			body = body[:end]
		}
	}
	switch {
	case key == "DNS traffic":
		if !strings.HasPrefix(body, "DNS — рост счётчиков запросов: ") &&
			!strings.HasPrefix(body, "DNS — последний наблюдавшийся рост запросов: ") {
			return notification{}, false
		}
		event.level, event.title = "INFO", "🔀 ИЗМЕНЕНИЕ DNS-ТРАФИКА"
		event.detail = dnsTrafficDetail(body)
	case strings.HasPrefix(key, "Docker:") && strings.HasSuffix(key, "/restart"):
		event.key = strings.TrimSuffix(key, "/restart")
		count, prefix := strings.CutPrefix(body, event.key+": обнаружен перезапуск (")
		count, suffix := strings.CutSuffix(count, " за 5 мин)")
		if _, err := strconv.ParseUint(count, 10, 64); !prefix || !suffix || err != nil {
			return notification{}, false
		}
		event.level, event.title = "WARNING", "🔄 ПЕРЕЗАПУСК КОНТЕЙНЕРА"
		event.detail = "🔢 Перезапуски: " + count + " за 5 мин"
	case key == "Docker API", key == "DNS", key == "TLS", key == "UDP Hysteria2",
		strings.HasPrefix(key, "Docker:"), strings.HasPrefix(key, "Probe:"), strings.HasPrefix(key, "Local:"):
		status, detail, _ := strings.Cut(body, "\n")
		level, found := strings.CutPrefix(status, key+": ")
		if !found || notificationPriority(level) == 0 {
			return notification{}, false
		}
		event.level, event.title, event.detail = level, notificationSeverity(level), detail
		formatNotificationEvent(&event)
	default:
		return notification{}, false
	}
	return event, true
}

func parseNotificationTime(stamp string) (time.Time, string, bool) {
	if at, err := time.Parse(time.RFC3339, stamp); err == nil {
		return at, notificationTime(at), false
	}
	if value, ok := strings.CutSuffix(stamp, " MSK"); ok {
		for _, layout := range []string{"02.01.2006 15:04:05", "02.01.2006 15:04"} {
			at, err := time.Parse(layout+" -0700", value+" +0300")
			if err == nil {
				if layout == "02.01.2006 15:04" {
					return at, at.Format("02.01.2006 · 15:04 МСК"), true
				}
				return at, notificationTime(at), false
			}
		}
	}
	return time.Time{}, "", false
}

func notificationPriority(level string) int {
	switch level {
	case bad:
		return 8
	case warn:
		return 7
	case "WARNING":
		return 6
	case unknown:
		return 5
	case "RECOVERED":
		return 4
	case ok:
		return 3
	case start:
		return 2
	case "INFO":
		return 1
	}
	return 0
}

func appendNotification(lines []notificationLine, event notification, showLevel bool) []notificationLine {
	component := notificationComponent(event.key)
	if showLevel && event.level != "" {
		suffix := " · " + event.level
		component = shortenNotification(component, notificationHeadingLimit-notificationUnits(suffix)) + suffix
	}
	lines = append(lines, notificationLine{text: component, bold: true})
	if event.detail != "" {
		lines = append(lines, notificationLine{text: event.detail, detail: true})
	}
	if event.duration != "" {
		lines = append(lines, notificationLine{text: event.duration})
	}
	if event.timestamp != "" {
		lines = append(lines, notificationLine{text: "🕒 " + event.timestamp})
	}
	return lines
}

func renderNotification(lines []notificationLine) rendered {
	budget := notificationLimit - len(lines) + 1
	// Hold room for every section's heading and timestamp, then share the
	// rest among details. A long diagnosis cannot erase another incident.
	details := 0
	for i, line := range lines {
		lines[i].text = strings.ToValidUTF8(line.text, "�")
		if line.detail {
			details++
		} else {
			lines[i].text = shortenNotification(lines[i].text, min(notificationHeadingLimit, max(0, budget)))
			budget -= notificationUnits(lines[i].text)
		}
	}
	for i, line := range lines {
		if line.detail && notificationUnits(line.text) <= budget/details {
			lines[i].detail = false
			budget -= notificationUnits(line.text)
			details--
		}
	}

	var plain, markup strings.Builder
	for i, line := range lines {
		value := line.text
		if line.detail {
			value = shortenNotification(value, budget/details)
			budget -= notificationUnits(value)
			details--
		}
		if i > 0 {
			plain.WriteByte('\n')
			markup.WriteByte('\n')
		}
		plain.WriteString(value)
		if line.bold && value != "" {
			markup.WriteString("<b>")
		}
		markup.WriteString(html.EscapeString(value))
		if line.bold && value != "" {
			markup.WriteString("</b>")
		}
	}
	return rendered{HTML: markup.String(), Plain: plain.String()}
}

// Counting UTF-16 code units conservatively bounds Telegram's visible
// characters as well, including supplementary-plane emoji.
func notificationUnits(value string) int {
	units := 0
	for _, r := range value {
		units++
		if r > 0xFFFF {
			units++
		}
	}
	return units
}

func shortenNotification(value string, limit int) string {
	return shortenNotificationText(value, limit, true)
}

func shortenNotificationRunes(value string, limit int) string {
	return shortenNotificationText(value, limit, false)
}

func shortenNotificationText(value string, limit int, utf16Units bool) string {
	value = strings.ToValidUTF8(value, "�")
	if limit <= 0 {
		return ""
	}
	size := utf8.RuneCountInString(value)
	if utf16Units {
		size = notificationUnits(value)
	}
	if size <= limit {
		return value
	}
	boundary, used, regional := 0, 0, 0
	var prev rune
	for i, r := range value {
		// Keep combining marks, emoji modifiers, flags and joined sequences
		// together when selecting a cutoff.
		isFlagLetter := r >= 0x1F1E6 && r <= 0x1F1FF
		extends := unicode.Is(unicode.M, r) || r == '\u200D' || r == '\u200C' ||
			(r >= 0x1F3FB && r <= 0x1F3FF) || (r >= 0xE0020 && r <= 0xE007F)
		if !extends && prev != '\u200D' && prev != '\u200C' &&
			!(isFlagLetter && regional%2 == 1) && !(prev == '\r' && r == '\n') {
			boundary = i
		}
		used += 1
		if utf16Units && r > 0xFFFF {
			used++
		}
		if used >= limit {
			break
		}
		if isFlagLetter {
			regional++
		} else {
			regional = 0
		}
		prev = r
	}
	return strings.TrimRightFunc(value[:boundary], unicode.IsSpace) + "…"
}

func formatNotificationEvent(event *notification) {
	lines := strings.Split(event.detail, "\n")
	details := lines[:0]
	for _, line := range lines {
		switch {
		case strings.HasPrefix(line, "Продолжительность: "):
			d, err := time.ParseDuration(strings.TrimPrefix(line, "Продолжительность: "))
			if err == nil && d >= 0 && event.duration == "" {
				event.duration = "⏱ Длительность: " + notificationDuration(d)
				continue
			}
		case line == "Частые переключения" || line == "Частые переключения backend":
			line = "📉 " + line
			if event.level != bad && event.level != "RECOVERED" {
				event.title = "📉 НЕСТАБИЛЬНАЯ РАБОТА"
				event.showLevel = true
			}
		case line == "Итог после частых переключений":
			line = "📉 " + line
		case event.key == "Docker API" && line == "Ошибка Docker inspect":
			line = "Не удалось выполнить Docker inspect. Состояние контейнеров не подтверждено."
		case event.key == "Docker API" && event.level == "RECOVERED" && line == "Docker API отвечает":
			line = "Docker API снова отвечает."
		case line == "Состояние контейнера: exited":
			line = "Контейнер остановлен (exited)"
		case line == "running (Docker HEALTHCHECK успешен)":
			line = "Контейнер запущен, Docker HEALTHCHECK успешен."
		case line == "running (без Docker HEALTHCHECK)":
			line = "Контейнер запущен, Docker HEALTHCHECK не настроен."
		case strings.HasPrefix(event.key, "Docker:") && line == "Цикл перезапусков":
			event.title = "🔄 ЦИКЛ ПЕРЕЗАПУСКОВ"
			event.showLevel = true
		case strings.HasPrefix(event.key, "Docker:") && line == "Повторные перезапуски за 5 минут":
			event.title = "🔄 ПОВТОРНЫЕ ПЕРЕЗАПУСКИ"
			event.showLevel = true
		}
		details = append(details, line)
	}
	switch event.key {
	case "DNS":
		if event.level == warn && !event.showLevel {
			event.title = "🟠 ДЕГРАДАЦИЯ DNS"
		}
		for i, line := range details {
			details[i] = dnsNotificationDetail(line)
		}
	case "TLS":
		tlsNotificationDetail(event, details)
	}
	event.detail = strings.Join(details, "\n")
}
