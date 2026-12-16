package main

import (
	"fmt"
	"strings"
	"time"
)

func notificationNode(name string) string {
	switch strings.ToLower(name) {
	case "msk-shadowcdn":
		return "🇷🇺 MSK · ShadowCDN"
	case "nld-shadowcdn":
		return "🇳🇱 NLD · ShadowCDN"
	case "deu-shadowcdn":
		return "🇩🇪 DEU · ShadowCDN"
	case "fin-shadowcdn":
		return "🇫🇮 FIN · ShadowCDN"
	case "lowsk-shadowcdn":
		return "🌐 LOWSK · ShadowCDN"
	}
	if name == "" {
		return "🌐 Неизвестная нода · ShadowCDN"
	}
	return "🌐 " + name + " · ShadowCDN"
}

func notificationComponent(key string) string {
	names := map[string]string{
		"Docker:remnanode":   "📦 RemnaNode · контейнер",
		"Docker:caddy":       "📦 Caddy · контейнер",
		"Docker:adguardhome": "📦 AdGuard Home · контейнер",
		"Docker:dnsdist":     "📦 dnsdist · контейнер",
		"Probe:AGH_WEB":      "📡 AdGuard Web UI · TCP",
		"Probe:CADDY_TCP":    "📡 Caddy HTTPS Listener · TCP",
		"Probe:NODE_API":     "📡 RemnaNode API · TCP",
		"Probe:VLESS":        "📡 VLESS Listener · TCP",
		"Docker API":         "🐳 Docker API",
		"UDP Hysteria2":      "📡 Hysteria2 · UDP",
		"Probe:GRACE":        "📡 GRACE · TCP",
		"TLS":                "🔐 TLS-сертификат",
		"DNS":                "🌍 DNS",
		"DNS traffic":        "🌍 DNS",
		"RemnaDog":           "🐕 RemnaDog",
	}
	if v, ok := names[key]; ok {
		return v
	}
	if strings.HasPrefix(key, "Docker:") {
		return "📦 " + strings.TrimPrefix(key, "Docker:") + " · контейнер"
	}
	if strings.HasPrefix(key, "Local:") {
		return "📡 " + strings.TrimPrefix(key, "Local:") + " · локальная проверка"
	}
	if strings.HasPrefix(key, "Probe:") {
		return "📡 " + strings.TrimPrefix(key, "Probe:") + " · локальная проверка"
	}
	return key
}

func notificationTime(t time.Time) string {
	return t.In(time.FixedZone("МСК", 3*60*60)).Format("02.01.2006 · 15:04:05 MST")
}

func notificationDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	seconds := int64(d / time.Second)
	days, hours, minutes, seconds := seconds/86400, seconds/3600%24, seconds/60%60, seconds%60
	if days > 0 && hours == 0 && minutes == 0 {
		return fmt.Sprintf("%d д", days)
	}
	if days > 0 {
		return fmt.Sprintf("%d д %d ч %d мин", days, hours, minutes)
	}
	if hours > 0 {
		return fmt.Sprintf("%d ч %d мин", hours, minutes)
	}
	if minutes > 0 {
		return fmt.Sprintf("%d мин %d сек", minutes, seconds)
	}
	return fmt.Sprintf("%d сек", seconds)
}

func notificationSeverity(level string) string {
	switch strings.ToUpper(level) {
	case "DOWN":
		return "🔴 КРИТИЧЕСКИЙ СБОЙ"
	case "DEGRADED":
		return "🟠 ДЕГРАДАЦИЯ"
	case "UNKNOWN":
		return "⚪ СОСТОЯНИЕ НЕИЗВЕСТНО"
	case "RECOVERED":
		return "🟢 РАБОТА ВОССТАНОВЛЕНА"
	case "HEALTHY":
		return "🟢 РАБОТАЕТ ШТАТНО"
	case "STARTING":
		return "🔵 ЗАПУСК"
	case "WARNING":
		return "⚠️ ПРЕДУПРЕЖДЕНИЕ"
	case "INFO":
		return "ℹ️ ИНФОРМАЦИЯ"
	case "TEST":
		return "✅ ПРОВЕРКА УВЕДОМЛЕНИЙ"
	default:
		return "⚪ " + level
	}
}
