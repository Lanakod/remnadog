FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod *.go ./
ARG TARGETOS
ARG TARGETARCH
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w" -o /out/remnadog .
RUN mkdir -p /runtime/state && touch /runtime/state/.keep

FROM scratch
LABEL org.opencontainers.image.title="Remnadog" \
      org.opencontainers.image.description="Local Docker watchdog for Remnawave Node and Caddy" \
      org.opencontainers.image.source="https://github.com/Lanakod/remnadog"
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /out/remnadog /remnadog
COPY --from=build --chown=65532:65532 /runtime/ /
USER 65532:65532
ENTRYPOINT ["/remnadog"]
