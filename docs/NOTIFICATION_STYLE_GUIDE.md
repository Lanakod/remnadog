# Telegram notification style guide

This guide describes the 2.2.0 candidate rendering layer. Rendering is presentation only: it does not change event generation, monitoring status, queue semantics, retry/backoff, grouping, or acknowledgement. It introduces no operational event types.

## Design principles

- Put the event and severity first, then node/project, then concise component details and event time.
- Use short Russian labels, clear spacing, and restrained emoji for mobile readability in either Telegram theme.
- Preserve the underlying component status and distinguish container status from functional probes.
- Use the event timestamp where available; never infer a missing start time or duration.
- Keep unknown or unsupported legacy messages as plain text.

## Severity palette

| State | Mark | Heading |
|---|---|---|
| DOWN | 🔴 | КРИТИЧЕСКИЙ СБОЙ |
| DEGRADED | 🟠 | ДЕГРАДАЦИЯ |
| UNKNOWN | ⚪ | СОСТОЯНИЕ НЕИЗВЕСТНО |
| RECOVERED | 🟢 | РАБОТА ВОССТАНОВЛЕНА |
| HEALTHY / STARTING | 🟢 / 🔵 | Штатное состояние / запуск, only where already emitted |
| WARNING / INFO / TEST | ⚠️ / ℹ️ / ✅ | Предупреждение / информация / проверка |

UNKNOWN means the state could not be confirmed; it is not proof of an outage.

## Component iconography

🐕 RemnaDog, 🐳 Docker API, 📦 Docker container (including RemnaNode, Caddy and dnsdist), 🌍 DNS, 🔀 DNS traffic and backends, 🔐 TLS, 📡 probes, 🔄 restart, 📉 flapping, ⏱ duration, 🕒 timestamp. Use icons as navigation cues, not decoration on every line.

## Node presentation

Known nodes: 🇷🇺 MSK, 🇳🇱 NLD, 🇩🇪 DEU, 🇫🇮 FIN, 🌐 LOWSK. Unknown names use a neutral fallback and are never assigned guessed geography. Display labels never replace internal node identifiers.

## Templates and examples

The first line names the event. A single node and project line covers the entire group. Each component keeps its own observation time. For mixed incidents the most severe current state determines the heading. Prior unacknowledged trouble appears separately.

DNS checks and backend metrics describe separate observations. Counter growth alone cannot establish successful replies, exact routes or failover order. TLS thresholds and recovery reflect the original event. There is no separate renewal notification. Reminder events reuse the current state template. Maintenance and initial HEALTHY do not trigger alerts.

### 01 · 🔴 КРИТИЧЕСКИЙ СБОЙ

~~~text
🔴 КРИТИЧЕСКИЙ СБОЙ
🇩🇪 DEU · ShadowCDN
━━━━━━━━━━━━━━━━━
📦 RemnaNode · контейнер
Контейнер остановлен (exited)
🕒 16.12.2026 · 16:17:30 МСК
~~~

### 02 · 🟢 РАБОТА ВОССТАНОВЛЕНА

~~~text
🟢 РАБОТА ВОССТАНОВЛЕНА
🌐 LOWSK · ShadowCDN
━━━━━━━━━━━━━━━━━
🐳 Docker API
Docker API снова отвечает.
⏱ Длительность: 3 мин 47 сек
🕒 16.12.2026 · 16:17:30 МСК
~~~

### 04 · 🟠 ДЕГРАДАЦИЯ DNS

~~~text
🟠 ДЕГРАДАЦИЯ DNS
🇳🇱 NLD · ShadowCDN
━━━━━━━━━━━━━━━━━
🌍 DNS
🔴 AdGuard Home · DNS-проверка — DOWN · timeout
🟢 dnsdist · DNS-проверка — HEALTHY · 12ms
🔀 DNS-бэкенды:
🔴 AdGuard Home — DOWN
🟢 Public DNS 1 — UP
🟢 Public DNS 2 — UP
📡 Рост запросов: Public DNS 1
🕒 16.12.2026 · 16:17:30 МСК
~~~

### 08 · ⚠️ ИСТЕКАЕТ TLS-СЕРТИФИКАТ

~~~text
⚠️ ИСТЕКАЕТ TLS-СЕРТИФИКАТ
🇳🇱 NLD · ShadowCDN
━━━━━━━━━━━━━━━━━
🔐 TLS-сертификат
📅 Действителен до: 23.12.2026 · 16:17:30 МСК
SHA256=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
⏳ Осталось: 7 д
Порог предупреждения: ≤ 7 д
🕒 16.12.2026 · 16:17:30 МСК
~~~

### 11 · 🔄 ПЕРЕЗАПУСК КОНТЕЙНЕРА

~~~text
🔄 ПЕРЕЗАПУСК КОНТЕЙНЕРА
🇳🇱 NLD · ShadowCDN
━━━━━━━━━━━━━━━━━
📦 dnsdist · контейнер
🔢 Перезапуски: 1 за 5 мин
🕒 16.12.2026 · 16:17:30 МСК
~~~

### 18 · 🔴 КРИТИЧЕСКИЙ СБОЙ

~~~text
🔴 КРИТИЧЕСКИЙ СБОЙ
🇳🇱 NLD · ShadowCDN
━━━━━━━━━━━━━━━━━
🌍 DNS · DEGRADED
🔴 AdGuard Home · DNS-проверка — DOWN · timeout
🟢 dnsdist · DNS-проверка — HEALTHY · 12ms
🔀 DNS-бэкенды:
🔴 AdGuard Home — DOWN
🟢 Public DNS 1 — UP
🟢 Public DNS 2 — UP
📡 Рост запросов: Public DNS 1
🕒 16.12.2026 · 16:17:30 МСК

🌍 DNS · INFO
📡 Рост счётчиков запросов: Public DNS 1
🕒 16.12.2026 · 16:17:31 МСК

📦 AdGuard Home · контейнер · DOWN
Контейнер отсутствует
🕒 16.12.2026 · 16:17:32 МСК
~~~

### 19 · 🟢 РАБОТА ВОССТАНОВЛЕНА

~~~text
🟢 РАБОТА ВОССТАНОВЛЕНА
🇩🇪 DEU · ShadowCDN
━━━━━━━━━━━━━━━━━
📦 RemnaNode · контейнер
Контейнер запущен, Docker HEALTHCHECK успешен.
⏱ Длительность: 2 мин 15 сек
🕒 16.12.2026 · 16:19:45 МСК

Предыдущее оповещение не подтверждено
📦 RemnaNode · контейнер · DOWN
Контейнер остановлен (exited)
🕒 16.12.2026 · 16:17:30 МСК
~~~

### 20 · ✅ ПРОВЕРКА УВЕДОМЛЕНИЙ

~~~text
✅ ПРОВЕРКА УВЕДОМЛЕНИЙ
🇷🇺 MSK · ShadowCDN
━━━━━━━━━━━━━━━━━
🐕 RemnaDog
🔐 Токен: файловый секрет
🔀 Транспорт: SOCKS5
📬 Тестовое уведомление
🕒 16.12.2026 · 16:17:30 МСК
~~~

## Formatting and safety

Use Moscow time at UTC+3. Keep minute precision for older records. Never substitute delivery time. Use Russian units for duration only when the source provides it.

Only static bold tags are emitted. Escape dynamic text once. Reserve space for headings, event times and history before truncating diagnostics. Budget up to 4096 visible UTF-16 units before HTML escaping. The queue retains its separate 3900-rune limit. Unknown messages use plain text. An explicit Telegram entity parse rejection permits one plain resend. Ambiguous failures and rate limits follow normal retry handling.

[All examples](NOTIFICATION_PREVIEW.md) · [Light and dark preview](NOTIFICATION_PREVIEW.html)
