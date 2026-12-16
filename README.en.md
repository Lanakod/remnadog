# RemnaDog 2.2.0 · Candidate

## Notification preview (2.2.0 candidate)

Build with `go build -o remnadog .`. From the repository root, run `./remnadog preview-notifications` for plain text examples or `./remnadog preview-notifications --html` for Telegram HTML fragments. This local command does not contact Telegram, Docker API, or production services and needs no credentials. See the [preview catalog](docs/NOTIFICATION_PREVIEW.md), [HTML preview](docs/NOTIFICATION_PREVIEW.html), and [style guide](docs/NOTIFICATION_STYLE_GUIDE.md). Keep the existing state volume during upgrades. To roll back, stop the agent, restore the previous Compose files and pinned image digest, then start it again without deleting the state volume. Select a verified local image, run `check-config` and recreate only the remnadog service. The real `test-telegram` command sends a message.

[Russian operations guide](README.md) · [Environment template](example.env)

RemnaDog monitors containers, local listeners, DNS and TLS. It never requests Docker exec or restart. The old automatic restart settings are ignored. Review your previous environment before upgrading. Keep the existing Compose files, image digest and state volume for rollback.

## Local validation

Build reviewed sources on the target architecture. Compose requires an explicit image and never downloads it automatically. For a published build, pull a verified digest first and set REMNADOG_IMAGE to that same digest. Avoid mutable tags such as latest.

```sh
docker build -t remnadog:verified-local .
cp -n example.env .env
chmod 600 .env
```

Choose the appropriate access level before starting.

* **Without Docker access**, set CONTAINERS=- and enable functional checks. The base Compose file mounts only the state volume. Add compose.host.yaml on Linux for access to host loopback. This grants access to the host network namespace.
* **For Docker inspection**, include compose.docker.yaml and specify the desired CONTAINERS. Set DOCKER_SOCKET_SOURCE and DOCKER_SOCKET_GID to the socket path and its numeric group ID. Prefer a Unix proxy that only permits GET inspect for the selected names. A read-only Docker socket mount still grants control over the Docker host. Never expose the socket over an unauthenticated network endpoint.

Example validation for a Docker-enabled installation with host networking follows. Omit the Docker overlay for a socket-free installation. Use the same overlays for each command.

```sh
docker compose -f compose.yaml -f compose.host.yaml -f compose.docker.yaml config --quiet
docker compose -f compose.yaml -f compose.host.yaml -f compose.docker.yaml run --rm --no-deps remnadog check-config
```

The service uses unless-stopped to come back after Docker restarts. On configuration errors, the daemon logs the problem and waits for shutdown. Correct the settings, validate again and recreate the service.

## Operational limits

TCP connection and UDP binding checks cannot verify application protocols. DNS backend availability and observed query counter changes are different signals. A cache hit can leave upstream routing unknown. The optional [dnsdist fragment](dnsdist.conf.example) requires a dedicated password hash, host loopback and the compose.metrics.yaml secret. For Telegram use compose.secret.yaml and a token file readable by UID 65532.

For TLS comparison mount only a directory of public certificates, read-only. Never mount the private key directory. A single-file bind mount can retain the old inode after atomic replacement.

## Support the author

[lanakod.com/en](https://lanakod.com/en)

| Asset | Network | Address |
| --- | --- | --- |
| USDT | TON | `UQBSzWGhVVFtGMRrZg97o34S-tDgscztdqzNQzG1WvT3WBGr` |
| GRAM | TON | `UQBSzWGhVVFtGMRrZg97o34S-tDgscztdqzNQzG1WvT3WBGr` |
| BTC | Bitcoin | `bc1q9cfctdx7ny8yhxq2kal3zlph6z9w5d8kyhnnnz` |
| ETH | Ethereum | `0xc0f5DaC8b25a4a949266f12a968DD86D3fbC4daa` |
