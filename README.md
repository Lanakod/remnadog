[Русский](README.md) · [English](README.en.md)

# Remnadog

Лёгкий watchdog для Docker-хоста с Remnawave Node и опциональным Caddy. По умолчанию наблюдает за контейнерами, пишет диагноз в лог и при наличии настроек отправляет уведомления в Telegram. Один бинарник Go, без базы данных, панели и входящих портов.

## Быстрый старт

На Linux-хосте с Docker Engine и Docker Compose возьмите `compose.yaml` и `.env.example` из репозитория.

```sh
cp .env.example .env
chmod 600 .env
docker ps --format '{{.Names}}'
stat -c '%g' /var/run/docker.sock
```

Запишите в `.env` понятное имя `NODE_NAME`, точное имя `REMNANODE_CONTAINER` и числовой GID сокета в `DOCKER_SOCKET_GID`. Заполните `CADDY_CONTAINER`, если хотите наблюдать за Caddy. Оба переключателя авторестарта оставьте выключенными на время первой проверки.

После публикации стабильного релиза Compose скачает `ghcr.io/lanakod/remnadog:latest`. Для установки конкретной версии укажите её тег в `REMNADOG_IMAGE`. Если пакет приватный, сначала авторизуйтесь в GHCR.

```sh
docker compose config --quiet
docker compose pull
docker compose up -d
docker compose logs -f remnadog
```

До первого релиза соберите образ из исходников командой `docker build -t remnadog:local .`, укажите `REMNADOG_IMAGE=remnadog:local` в `.env` и запустите `docker compose up -d --pull never`.

## Telegram

В личном чате сначала откройте бота и нажмите **Start**. Укажите ID чата, например `TELEGRAM_CHAT_ID=123456789`, а ID темы оставьте пустым. Для группы или супергруппы добавьте бота и дайте ему право писать. Для темы форума укажите ID супергруппы, например `TELEGRAM_CHAT_ID=-1001234567890`, и положительный ID темы, например `TELEGRAM_MESSAGE_THREAD_ID=42`. Если Telegram отклонит тему, Remnadog запишет ошибку доставки в лог и не перенаправит сообщение в общий чат.

Запишите токен в `TELEGRAM_BOT_TOKEN` или используйте Compose secret. Для секрета сохраните токен в `secrets/telegram_bot_token`, оставьте `TELEGRAM_BOT_TOKEN` пустым и задайте `TELEGRAM_BOT_TOKEN_FILE=/run/secrets/telegram_bot_token`. Локальный Compose монтирует файл с хоста. Дайте UID `65532` право читать файл через владельца или ACL и ограничьте доступ остальных пользователей. При запуске и обновлении добавляйте `-f compose.yaml -f compose.secret.yaml` после `docker compose`.

Тест из запущенного контейнера отправляет одно тестовое уведомление с обычной политикой повторов. Команда внутри контейнера не обращается к Docker API и не выполняет рестарт.

```sh
docker compose exec -T remnadog /remnadog test-telegram
```

Пример уведомления:

```text
[msk-01] Remnawave Node (remnanode) | unhealthy (Docker HEALTHCHECK failed) | failure confirmed
```

Используется только исходящий `sendMessage`. Один токен можно использовать на разных нодах. Очередь на 64 сообщения и лимит отправки действуют на каждый процесс отдельно. При 429 учитывается `retry_after`, временные ошибки повторяются с задержкой и джиттером. Переполненная очередь пропускает новые сообщения и пишет об этом в лог. Проверки Docker продолжаются независимо от доставки. При пустых настройках Telegram наблюдение работает с логами. [Telegram Bot API](https://core.telegram.org/bots/api#sendmessage)

## Настройки

Длительности задаются в формате Go, например `30s` или `5m`.

| Переменная | По умолчанию | Назначение |
| --- | --- | --- |
| `NODE_NAME` | `remnadog` | Имя ноды в логах и уведомлениях |
| `REMNANODE_CONTAINER` | пусто, обязательна | Точное имя контейнера Remnawave Node без начального `/` |
| `CADDY_CONTAINER` | пусто | Точное имя Caddy. Пустое значение отключает все его проверки и действия |
| `REMNANODE_AUTO_RESTART` | `false` | Разрешить автоматический рестарт Remnawave Node |
| `CADDY_AUTO_RESTART` | `false` | Разрешить автоматический рестарт Caddy |
| `CADDYFILE_PATH` | `/etc/caddy/Caddyfile` | Абсолютный путь внутри Caddy |
| `REMNANODE_PROBE` | пусто | Локальный HTTP(S) или TCP URL для Remnawave Node |
| `CADDY_PROBE` | пусто | Локальный HTTP(S) или TCP URL для Caddy |
| `POLL_INTERVAL` | `30s` | Пауза между проверками каждого сервиса |
| `CHECK_TIMEOUT` | `5s` | Отдельный таймаут inspect, локальной пробы и валидации Caddy |
| `FAILURE_THRESHOLD` | `3` | Число сбоев подряд для подтверждения. Минимум 2 |
| `STARTUP_GRACE` | `60s` | Пауза после старта контейнера или запроса рестарта. Допускает `0s` |
| `RESTART_COOLDOWN` | `5m` | Минимальная пауза между попытками для одного имени контейнера |
| `MAX_RESTARTS_PER_HOUR` | `2` | Лимит попыток на имя контейнера за скользящий час. Минимум 1 |
| `TELEGRAM_BOT_TOKEN` | пусто | Токен бота. Используйте один источник токена |
| `TELEGRAM_BOT_TOKEN_FILE` | пусто | Путь к файлу токена внутри Remnadog |
| `TELEGRAM_CHAT_ID` | пусто | ID чата. Обязателен при доставке в Telegram |
| `TELEGRAM_MESSAGE_THREAD_ID` | пусто | Положительный ID темы форума |
| `DOCKER_SOCKET` | `/var/run/docker.sock` | Unix-сокет внутри Remnadog |
| `STATE_DIR` | `/state` | Каталог состояния внутри Remnadog |
| `DOCKER_SOCKET_GID` | `0` | Числовой GID сокета на хосте для Compose |
| `DOCKER_SOCKET_SOURCE` | `/var/run/docker.sock` | Путь к сокету на хосте для Compose |
| `REMNADOG_IMAGE` | `ghcr.io/lanakod/remnadog:latest` | Образ для Compose |

## Диагностика и рестарты

- Remnadog различает отсутствующий, запущенный, нездоровый, завершившийся, перезапускающийся и приостановленный контейнер, а также ошибку Docker API. Запущенный контейнер без HEALTHCHECK и отдельной пробы отображается как `running (service check not configured)`.
- Для проверки зависания задайте известный вам локальный URL. HTTP(S) делает GET и ожидает 2xx, TCP проверяет соединение с `tcp://HOST:PORT`. Допускаются loopback, RFC 1918 и IPv6 ULA. HTTP-редиректы и прокси не используются. Чтобы обращаться по имени контейнера, подключите Remnadog к той же Docker-сети через Compose override. `127.0.0.1` в стандартном Compose указывает на сам Remnadog. Публиковать служебный порт не требуется.
- Авторестарт разрешён только работающему контейнеру с несколькими локальными сбоями подряд. Перед запросом Docker повторно проверяются состояние, точное имя и ID. Действие выполняется по ID. При плановой ручной остановке сначала включите обслуживание. Между последней проверкой и запросом рестарта у Docker API нет атомарной проверки состояния.
- Caddy перед каждой попыткой запускает в целевом контейнере `caddy validate --config <CADDYFILE_PATH> --adapter caddyfile`. Ошибка или таймаут блокирует рестарт Caddy и вызывает отдельное уведомление. Вывод команды не попадает в лог. Политика Remnawave Node действует независимо.
- Подтверждение Docker означает, что запрос рестарта выполнен. Remnadog ждёт `STARTUP_GRACE` и проверяет состояние снова. Уведомление о восстановлении опирается на свежую диагностику. Если проверка сервиса не настроена, сообщение подтверждает только состояние контейнера.
- Бюджет хранится в `restarts.json` в volume `state` и записывается атомарно до вызова Docker. Ошибки чтения или записи блокируют авторестарт. Консервативный учёт может списать попытку, если после записи бюджета действие отменено или результат Docker неизвестен. При повреждении восстановите корректный файл из резервной копии и проверьте доступ на запись. Установка рассчитана на один Remnadog на Docker daemon. Ноды используют отдельные volumes и бюджеты.

### Обслуживание

```sh
docker compose exec -T remnadog /remnadog maintenance on
docker compose exec -T remnadog /remnadog maintenance off
```

Команды создают или удаляют файл `/state/maintenance`. Флаг переживает перезапуск, подавляет автоматические действия и сохраняет диагностику в логах. Действие, которое уже принято Docker, флаг не отменяет.

### Доступ к Docker socket

Доступ к сокету Docker даёт широкие привилегии на хосте. Монтирование `:ro` не запрещает вызовы Docker API на запись. Выключенный авторестарт не ограничивает возможности украденного доступа к сокету. Образ работает от UID `65532` с дополнительной группой сокета. Используйте это подключение только для доверенного контейнера и не открывайте Docker API в сеть. Compose не публикует порты. [Docker Engine API](https://docs.docker.com/reference/api/engine/)

## Обновление

Задайте нужный тег в `REMNADOG_IMAGE` или используйте `latest`. Получите образ командой `docker compose pull` и примените обновление через `docker compose up -d`. Сохраните тот же Compose-проект и volume `state`, чтобы сохранить бюджет и флаг обслуживания. Стабильные теги `vMAJOR.MINOR.PATCH` публикуются для `linux/amd64` и `linux/arm64`.

## Когда Remnadog не поможет

Remnadog видит локальное состояние Docker и настроенных проб. Доступность для клиентов, проблемы маршрутизации, DNS, внешнего TLS и фильтрацию трафика проверяет отдельный внешний мониторинг. Если контейнер остановлен, удалён или Docker daemon недоступен, Remnadog сообщит об этом при работающем процессе и доступном Telegram. Он не запускает остановленные контейнеры. Если выключен весь хост, с него уже некому отправить уведомление.

## Поддержать автора

[lanakod.com/en](https://lanakod.com/en)

| Актив | Сеть | Адрес |
| --- | --- | --- |
| USDT | TON | `UQBSzWGhVVFtGMRrZg97o34S-tDgscztdqzNQzG1WvT3WBGr` |
| GRAM | TON | `UQBSzWGhVVFtGMRrZg97o34S-tDgscztdqzNQzG1WvT3WBGr` |
| BTC | Bitcoin | `bc1q9cfctdx7ny8yhxq2kal3zlph6z9w5d8kyhnnnz` |
| ETH | Ethereum | `0xc0f5DaC8b25a4a949266f12a968DD86D3fbC4daa` |
