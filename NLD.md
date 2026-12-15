# Пилот NLD · RemnaDog 2.0 RC1

Инструкции для согласованного окна. Подготовьте отдельный каталог. Сохраните прежний .env, набор Compose, точный digest старого образа, конфигурацию dnsdist и резервную копию старого тома. Не запускайте две версии с общим томом. Для приватного GHCR предварительно выполните docker login с доступом только на чтение.

## Подготовка

В Linux с Git, Bash и Docker Compose v2 проверьте, что каталог remnadog-rc1 свободен. Подставьте полный SHA из проверенного запуска CI и digest **индекса**, не отдельной архитектуры.

```bash
set -euo pipefail
git clone --branch v2.0.0-rc.1 --depth 1 https://github.com/Lanakod/remnadog.git remnadog-rc1
cd remnadog-rc1
test "$(git rev-parse HEAD)" = "$RC_SHA"
image="ghcr.io/lanakod/remnadog@${RC_DIGEST:?set RC_DIGEST}"
docker pull "$image"
umask 077
cp nld.env.example .env
sed -i "s|^REMNADOG_IMAGE=.*|REMNADOG_IMAGE=$image|" .env
export COMPOSE_PROJECT_NAME=remnadog-nld-rc1
export COMPOSE_FILE=compose.yaml:compose.host.yaml
```

Сверьте порты и укажите фактический TLS_SNI в .env. Без него проверяется только TCP 443. Включены TCP и UDP DNS. По умолчанию нет доступа к Docker, Telegram или метрикам backend. Host networking даёт процессу сетевой доступ хоста.

## Дополнительные проверки

* Для inspect после согласования укажите CONTAINERS=remnanode,caddy,adguardhome,dnsdist и числовой DOCKER_SOCKET_GID. Задайте DOCKER_SOCKET_SOURCE для ограниченного Unix proxy. Прямой Docker socket даёт полномочия управления хостом даже при :ro. Добавьте `export COMPOSE_FILE="$COMPOSE_FILE:compose.docker.yaml"`.
* Для наблюдения маршрута на dnsdist 2.0.12 согласуйте изменение [dnsdist.conf.example](dnsdist.conf.example). Фрагмент добавляет только локальный веб-сервер с обязательной аутентификацией и выключенной записью API. Вместо REPLACE_WITH_SCRYPT_HASH подставьте результат hashPassword для отдельного пароля. Не создавайте второй webserver, если он уже настроен. Проверьте конфигурацию на стенде перед применением. Убедитесь, что 127.0.0.1:8083 доступен из того же сетевого пространства и не опубликован наружу. Не меняйте backend или firstAvailable. Поместите исходный пароль в ./secrets/dnsdist_password, раскомментируйте DNSDIST_METRICS и DNSDIST_PASSWORD_FILE. Добавьте `export COMPOSE_FILE="$COMPOSE_FILE:compose.metrics.yaml"`. Без метрик агент проверяет разрешение DNS, выбор backend остаётся UNKNOWN.
* Для Telegram создайте ./secrets/telegram_bot_token, раскомментируйте TELEGRAM_BOT_TOKEN_FILE и TELEGRAM_CHAT_ID, укажите согласованный чат. Добавьте `export COMPOSE_FILE="$COMPOSE_FILE:compose.secret.yaml"`. Файлы секретов должны читаться UID 65532, не предоставляйте доступ остальным пользователям. Секреты в Git не добавляйте.

## Запуск и проверка

Сохраните выбранные COMPOSE_FILE и COMPOSE_PROJECT_NAME для следующих сеансов. Проверьте отсутствие одноимённых переменных окружения, переопределяющих .env. Перед запуском остановите только прежний агент в его проекте, если он установлен.

```bash
docker compose config --quiet
test "$(docker compose config --images)" = "$image"
docker compose run --rm --no-deps remnadog check-config
docker compose up -d --no-deps remnadog
docker compose ps
docker compose logs --tail=100 remnadog
```

После grace и двух успешных проверок сверьте журнал с состоянием ноды. Проверьте авторизацию метрик и рост счётчиков. Не вызывайте отказ DNS на рабочем сервере. Наблюдайте за расходом памяти и повторами уведомлений в течение суток. При отказах самого агента, потере сигналов или ложных тревогах откатите пилот.

## Откат

В каталоге RC1 с тем же набором файлов выполните `docker compose -p remnadog-nld-rc1 down` без -v. Сохраните том RC1 для диагностики. Если для пилота добавляли webserver, отдельно верните прежний dnsdist.conf согласованным способом. Если прежний агент был установлен, вернитесь в его каталог и окружение, восстановите прежний проект, .env, Compose, digest и исходный том. Проверьте оба AUTO_RESTART=false. Запустите только прежний агент через `docker compose up -d --no-deps remnadog` и проверьте журнал. При первоначальном отсутствии агента запускать старую версию не нужно.
