# syntax=docker/dockerfile:1.7
#
# Container image for Calabi Manager — the self-hosted web administration UI
# for a Calabi server (paired with calabinet/calabi-coord).

FROM golang:1.25-alpine AS build
ARG VERSION=dev
WORKDIR /src
COPY apps/calabi-manager/go.mod apps/calabi-manager/go.sum ./apps/calabi-manager/
RUN cd apps/calabi-manager && GOWORK=off go mod download
COPY apps/calabi-manager ./apps/calabi-manager
RUN cd apps/calabi-manager && \
    CGO_ENABLED=0 GOWORK=off go build -trimpath -buildvcs=false \
      -ldflags="-s -w -X main.version=${VERSION}" \
      -o /out/calabi-manager ./cmd/calabi-manager

FROM alpine:3.20
LABEL org.opencontainers.image.title="calabi-manager" \
      org.opencontainers.image.description="Calabi self-hosted administration web UI" \
      org.opencontainers.image.source="https://github.com/calabinet/calabi" \
      org.opencontainers.image.vendor="Calabi"

RUN addgroup -S calabi && adduser -S -G calabi calabi && \
    mkdir -p /data && chown calabi:calabi /data

ENV CALABI_MANAGER_ADDR=127.0.0.1:9510 \
    CALABI_MANAGER_DATA_DIR=/data

WORKDIR /data
VOLUME /data

COPY --from=build --chmod=0755 /out/calabi-manager /usr/local/bin/calabi-manager

USER calabi:calabi
ENTRYPOINT ["/usr/local/bin/calabi-manager"]
