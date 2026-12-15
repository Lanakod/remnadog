> This is the historical MVP guide. For the monitoring-only 2.0 candidate use [the current guide](README.md) and [example.env](example.env). Restart and exec actions have been removed.

[Русский](README.md) · [English](README.en.md)

# Remnadog

A lightweight watchdog for a Docker host running Remnawave Node and, optionally, Caddy. By default it watches containers, logs their state, and sends notifications when Telegram is configured. It runs as a single Go binary with no database, dashboard, or inbound ports.

## Quick start

On a Linux host with Docker Engine and Docker Compose, get `compose.yaml` and `.env.example` from the repository.

```sh
cp .env.example .env
chmod 600 .env
docker ps --format '{{.Names}}'
stat -c '%g' /var/run/docker.sock
```

Set `NODE_NAME` to a recognizable label, `REMNANODE_CONTAINER` to the exact container name, and `DOCKER_SOCKET_GID` to the socket's numeric group ID. Set `CADDY_CONTAINER` if you want to monitor Caddy. Leave both auto-restart switches off for the first check.

Once a stable release is published, Compose pulls `ghcr.io/lanakod/remnadog:latest`. Set `REMNADOG_IMAGE` to a versioned tag to pin a release. Sign in to GHCR first if the package is private.

```sh
docker compose config --quiet
docker compose pull
docker compose up -d
docker compose logs -f remnadog
```

Before the first release, build from source with `docker build -t remnadog:local .`, set `REMNADOG_IMAGE=remnadog:local` in `.env`, and run `docker compose up -d --pull never`.

## Telegram

For a direct message, open the bot and press **Start** first. Set the chat ID, for example `TELEGRAM_CHAT_ID=123456789`, and leave the topic unset. For a group or supergroup, add the bot and let it send messages. For a forum topic, set the supergroup ID, for example `TELEGRAM_CHAT_ID=-1001234567890`, and the positive topic ID, for example `TELEGRAM_MESSAGE_THREAD_ID=42`. If Telegram rejects the topic, Remnadog logs the delivery error without sending the message to the general chat.

Set `TELEGRAM_BOT_TOKEN` or use a Compose secret. For the secret, save the token in `secrets/telegram_bot_token`, leave `TELEGRAM_BOT_TOKEN` empty, and set `TELEGRAM_BOT_TOKEN_FILE=/run/secrets/telegram_bot_token`. Local Compose mounts the file from the host. Grant UID `65532` read access through ownership or an ACL and restrict access for other users. Add `-f compose.yaml -f compose.secret.yaml` after `docker compose` when starting or updating the service.

Run this command inside the running container to deliver a test notification with the normal retry policy. The command inside the container makes no Docker API calls and does not restart anything.

```sh
docker compose exec -T remnadog /remnadog test-telegram
```

Example notification:

```text
[msk-01] Remnawave Node (remnanode) | unhealthy (Docker HEALTHCHECK failed) | failure confirmed
```

Remnadog uses outbound `sendMessage` only. Several nodes can share a token. The 64-message queue and send rate limit apply per process. Delivery honors `retry_after` on 429 and uses bounded retries with backoff and jitter for transient failures. A full queue drops new notifications and logs the drop. Docker checks continue independently of delivery. With Telegram settings empty, monitoring uses logs. [Telegram Bot API](https://core.telegram.org/bots/api#sendmessage)

## Settings

Use Go duration syntax, such as `30s` or `5m`.

| Variable | Default | Purpose |
| --- | --- | --- |
| `NODE_NAME` | `remnadog` | Node label in logs and notifications |
| `REMNANODE_CONTAINER` | empty, required | Exact Remnawave Node container name without a leading `/` |
| `CADDY_CONTAINER` | empty | Exact Caddy name. An empty value disables all Caddy checks and actions |
| `REMNANODE_AUTO_RESTART` | `false` | Enable automatic restart for Remnawave Node |
| `CADDY_AUTO_RESTART` | `false` | Enable automatic restart for Caddy |
| `CADDYFILE_PATH` | `/etc/caddy/Caddyfile` | Absolute path inside the Caddy container |
| `REMNANODE_PROBE` | empty | Local HTTP(S) or TCP URL for Remnawave Node |
| `CADDY_PROBE` | empty | Local HTTP(S) or TCP URL for Caddy |
| `POLL_INTERVAL` | `30s` | Delay between checks for each service |
| `CHECK_TIMEOUT` | `5s` | Individual timeout for inspect, local probe, and Caddy validation |
| `FAILURE_THRESHOLD` | `3` | Consecutive failures needed to confirm an incident. Minimum 2 |
| `STARTUP_GRACE` | `60s` | Grace period after container startup or a restart request. Allows `0s` |
| `RESTART_COOLDOWN` | `5m` | Minimum time between attempts for a given container name |
| `MAX_RESTARTS_PER_HOUR` | `2` | Attempt limit per container name over a rolling hour. Minimum 1 |
| `TELEGRAM_BOT_TOKEN` | empty | Bot token. Use one token source |
| `TELEGRAM_BOT_TOKEN_FILE` | empty | Path to the token file inside Remnadog |
| `TELEGRAM_CHAT_ID` | empty | Chat ID. Required for Telegram delivery |
| `TELEGRAM_MESSAGE_THREAD_ID` | empty | Positive forum topic ID |
| `DOCKER_SOCKET` | `/var/run/docker.sock` | Unix socket inside Remnadog |
| `STATE_DIR` | `/state` | State directory inside Remnadog |
| `DOCKER_SOCKET_GID` | `0` | Numeric group ID of the host socket for Compose |
| `DOCKER_SOCKET_SOURCE` | `/var/run/docker.sock` | Host socket path for Compose |
| `REMNADOG_IMAGE` | `ghcr.io/lanakod/remnadog:latest` | Image for Compose |

## Diagnostics and restarts

- Remnadog distinguishes missing, running, unhealthy, exited, restarting, and paused containers and Docker API errors. A running container without a HEALTHCHECK or separate probe shows `running (service check not configured)`.
- To detect a hang, configure a local URL you control. HTTP(S) makes a GET and expects 2xx. TCP checks whether it can connect to `tcp://HOST:PORT`. Probes allow loopback, RFC 1918, and IPv6 ULA addresses. HTTP redirects and proxies are disabled. To use a container name, join the same Docker network through a Compose override. In the default Compose configuration, `127.0.0.1` points to Remnadog itself. Probes need no published service ports.
- Automatic restart requires a running container with consecutive local failures. Remnadog rechecks its exact name, ID, and state and sends the request by ID. Enable maintenance before a planned manual stop. Docker does not provide an atomic state check and restart operation.
- Before a Caddy restart attempt, Remnadog runs `caddy validate --config <CADDYFILE_PATH> --adapter caddyfile` in the target container. An error or timeout blocks the Caddy restart and triggers a separate notification. Command output is excluded from logs. The Remnawave Node policy runs independently.
- Docker's acknowledgment means that it handled the restart request. Remnadog waits `STARTUP_GRACE` and checks again. Recovery notifications use a fresh diagnosis. If no service check is configured, the notification confirms container state only.
- The budget lives in `restarts.json` in the `state` volume and is saved atomically before a Docker restart call. Read or write errors block automatic restarts. An attempt can count if the action is canceled after the budget was saved or the Docker result is unknown. To recover damaged state, restore a valid file from backup and check write access. Run one Remnadog per Docker daemon. Each node has its own volume and budget.

### Maintenance

```sh
docker compose exec -T remnadog /remnadog maintenance on
docker compose exec -T remnadog /remnadog maintenance off
```

The commands create or remove `/state/maintenance`. The flag survives restarts and suppresses automatic actions while diagnostics stay in the logs. It cannot cancel an action Docker has already accepted.

### Docker socket access

Docker socket access grants broad privileges on the host. A `:ro` mount does not prevent Docker API writes. Disabling automatic restarts does not restrict what stolen socket access can do. The image runs as UID `65532` with the socket group added. Use this direct connection only with a trusted container and keep the Docker API off the network. Compose publishes no ports. [Docker Engine API](https://docs.docker.com/reference/api/engine/)

## Updates

Pin a tag in `REMNADOG_IMAGE` or use `latest`. Run `docker compose pull` followed by `docker compose up -d`. Keep the same Compose project and `state` volume to preserve the restart budget and maintenance flag. Stable `vMAJOR.MINOR.PATCH` tags are published for `linux/amd64` and `linux/arm64`.

## When Remnadog won't help

Remnadog sees local Docker state and the probes you configure. Keep external monitoring for client reachability, routing, DNS, external TLS, and traffic filtering. Remnadog can report a stopped or removed container or a down Docker daemon while Remnadog itself and Telegram remain reachable. It does not start stopped containers. A host that's offline cannot send a notification about itself.

## Support the author

[lanakod.com/en](https://lanakod.com/en)

| Asset | Network | Address |
| --- | --- | --- |
| USDT | TON | `UQBSzWGhVVFtGMRrZg97o34S-tDgscztdqzNQzG1WvT3WBGr` |
| GRAM | TON | `UQBSzWGhVVFtGMRrZg97o34S-tDgscztdqzNQzG1WvT3WBGr` |
| BTC | Bitcoin | `bc1q9cfctdx7ny8yhxq2kal3zlph6z9w5d8kyhnnnz` |
| ETH | Ethereum | `0xc0f5DaC8b25a4a949266f12a968DD86D3fbC4daa` |
