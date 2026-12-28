# syntax=docker/dockerfile:1.7
#
# Unified container image for calabi-coord — works for both self-hosted
# deployments (default SQLite in /data, /export for grant pubkey, CLI at
# /usr/local/bin/calabi-coord) and hosted platform deployments (which
# override CALABI_COORD_DB_DSN, CALABI_COORD_IDENTITY_ADDR, and CALABI_TZ
# via environment variables).

FROM --platform=$BUILDPLATFORM golang:1.25-bookworm AS builder
ARG VERSION=dev
ARG GOPROXY=https://goproxy.cn,direct
ARG TARGETOS
ARG TARGETARCH
ENV CGO_ENABLED=0 \
    GOOS=${TARGETOS:-linux} \
    GOARCH=${TARGETARCH:-amd64} \
    GOFLAGS=-trimpath \
    GOPROXY=${GOPROXY}

WORKDIR /src
COPY apps/       apps/
COPY pkg/        pkg/
COPY go.work     go.work
COPY go.work.sum go.work.sum

RUN --mount=type=cache,target=/root/.cache/go-build \
    --mount=type=cache,target=/go/pkg/mod \
    set -e && \
    sed -i -E '/^\s*\.\/(tests|tools|scripts)\//d' go.work && \
    go build -buildvcs=false \
      -ldflags="-s -w -X main.version=${VERSION}" \
      -o /out/calabi-coord \
      ./apps/calabi-coord/cmd/calabi-coord

FROM alpine:3.20
LABEL org.opencontainers.image.title="calabi-coord" \
      org.opencontainers.image.description="Calabi mesh coordinator (device registry, addresses, ACLs, relay directory, invites)" \
      org.opencontainers.image.source="https://github.com/calabinet/calabi" \
      org.opencontainers.image.vendor="Calabi"

RUN apk add --no-cache ca-certificates tzdata && \
    addgroup -S calabi && adduser -S -G calabi calabi && \
    mkdir -p /data /export /registry && chown calabi:calabi /data /export && \
    addgroup -S -g 49162 registry && addgroup calabi registry && \
    chown calabi:registry /registry && chmod 2750 /registry

ENV CALABI_COORD_DB_DSN=sqlite:/data/coord.db \
    CALABI_TZ=UTC

WORKDIR /data
VOLUME /data
EXPOSE 7012

COPY --from=builder --chmod=0755 /out/calabi-coord /usr/local/bin/calabi-coord
RUN ln -s /usr/local/bin/calabi-coord /usr/local/bin/app

USER calabi:calabi
ENTRYPOINT ["/usr/local/bin/calabi-coord"]
