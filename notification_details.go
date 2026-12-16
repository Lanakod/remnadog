package main

import (
	"strings"
	"time"
)

var dnsNotificationNames = strings.NewReplacer(
	"Primary ", "AdGuard Home ",
	"Public-1", "Public DNS 1",
	"Public-2", "Public DNS 2",
	"AGH", "AdGuard Home",
)

func dnsNotificationDetail(line string) string {
	switch {
	case strings.HasPrefix(line, "AGH "), strings.HasPrefix(line, "dnsdist "):
		name, rest, _ := strings.Cut(line, " ")
		level, detail, _ := strings.Cut(rest, " ")
		if icon := dnsStatusIcon(level); icon != "" {
			return icon + " " + dnsNotificationNames.Replace(name) + " · DNS-проверка — " + level + " · " + detail
		}
	case strings.HasPrefix(line, "Primary "):
		statuses := strings.Split(line, ", ")
		for i, entry := range statuses {
			name, level, _ := strings.Cut(entry, " ")
			if icon := dnsStatusIcon(level); icon != "" {
				statuses[i] = icon + " " + dnsNotificationNames.Replace(name+" ") + "— " + level
			}
		}
		return "🔀 DNS-бэкенды:\n" + strings.Join(statuses, "\n")
	case line == "Возврат запросов только на AGH не подтверждён":
		return dnsNotificationNames.Replace(line)
	case strings.HasPrefix(line, "Рост запросов: "), strings.HasPrefix(line, "Последний наблюдавшийся рост: "):
		label, list, _ := strings.Cut(line, ": ")
		return "📡 " + label + ": " + dnsNotificationBackends(list)
	case line == "Backend UNKNOWN":
		return "Состояние DNS-бэкендов не подтверждено"
	}
	return line
}

func dnsStatusIcon(level string) string {
	switch level {
	case bad:
		return "🔴"
	case warn:
		return "🟠"
	case ok, "UP":
		return "🟢"
	case unknown:
		return "⚪"
	}
	return ""
}

func dnsTrafficDetail(body string) string {
	if list, ok := strings.CutPrefix(body, "DNS — рост счётчиков запросов: "); ok {
		return "📡 Рост счётчиков запросов: " + dnsNotificationBackends(list)
	}
	if list, ok := strings.CutPrefix(body, "DNS — последний наблюдавшийся рост запросов: "); ok {
		last, current, found := strings.Cut(list, "; текущий интервал: ")
		line := "📡 Последний наблюдавшийся рост: " + dnsNotificationBackends(last)
		if found {
			line += "\nТекущий интервал: " + dnsNotificationBackends(current)
		}
		return line
	}
	return body
}

func dnsNotificationBackends(list string) string {
	if list == unknown {
		return "не подтверждён"
	}
	return dnsNotificationNames.Replace(strings.ReplaceAll(list, ",", ", "))
}

func tlsNotificationDetail(event *notification, lines []string) {
	var expires time.Time
	expiring := false
	for i, line := range lines {
		if strings.HasPrefix(line, "Осталось дней ≤ ") {
			if event.level == warn {
				event.title = "⚠️ ИСТЕКАЕТ TLS-СЕРТИФИКАТ"
				expiring = true
			}
			lines[i] = "Порог предупреждения: ≤ " + strings.TrimPrefix(line, "Осталось дней ≤ ") + " д"
			continue
		}
		value, regular := strings.CutPrefix(line, "До ")
		value, expired := strings.CutPrefix(value, "Сертификат истёк ")
		if !regular && !expired {
			continue
		}
		stamp, fingerprint, found := strings.Cut(value, " SHA256=")
		if !found {
			continue
		}
		at, err := time.Parse("2006-01-02 15:04:05 -0700 MST", stamp)
		if err != nil {
			continue
		}
		expires = at
		lines[i] = "📅 Действителен до: " + notificationTime(at) + "\nSHA256=" + fingerprint
		if expired {
			lines[i] += "\nСертификат истёк"
		}
	}
	if expiring && !event.minutePrecision && !event.at.IsZero() && expires.After(event.at) {
		for i, line := range lines {
			if strings.HasPrefix(line, "Порог предупреждения: ") {
				lines[i] = "⏳ Осталось: " + notificationDuration(expires.Sub(event.at)) + "\n" + line
				break
			}
		}
	}
}
