# syntax=docker/dockerfile:1

FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
ARG VERSION=dev
ARG TARGETOS TARGETARCH
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w -X main.version=$VERSION" -o /any2rss ./cmd/any2rss

FROM alpine:3.25
RUN apk add --no-cache ca-certificates tzdata && \
    addgroup -S -g 10001 any2rss && \
    adduser -S -D -H -u 10001 -G any2rss any2rss
COPY --from=build /any2rss /usr/local/bin/any2rss
USER 10001:10001
EXPOSE 8080
# The port is the one that the server uses. A proxy is only for the sites.
HEALTHCHECK --interval=30s --timeout=5s --start-period=5s \
    CMD listen="${ANY2RSS_LISTEN:-:8080}"; wget -q -Y off -O /dev/null "http://127.0.0.1:${listen##*:}/healthz" || exit 1
ENTRYPOINT ["any2rss"]

ARG VERSION=dev
LABEL org.opencontainers.image.title="any2rss" \
      org.opencontainers.image.description="Atom feeds for websites without a usable one" \
      org.opencontainers.image.source="https://github.com/mtzanidakis/any2rss" \
      org.opencontainers.image.licenses="MIT" \
      org.opencontainers.image.version="$VERSION"
