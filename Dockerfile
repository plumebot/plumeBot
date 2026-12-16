# syntax=docker/dockerfile:1

FROM node:22-alpine AS web-builder
ARG NPM_REGISTRY=
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN set -eu; \
    if [ -n "${NPM_REGISTRY}" ]; then npm config set registry "${NPM_REGISTRY}"; fi; \
    npm ci
COPY web/ ./
RUN npm run build && test -s dist/index.html

FROM golang:1.26.4-alpine AS go-builder
ARG GOPROXY=https://proxy.golang.org,direct
ARG APP_VERSION=
ARG GIT_COMMIT=unknown
ARG BUILD_TIME=unknown
ENV GOPROXY=${GOPROXY}
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN set -eu; \
    VER="${APP_VERSION}"; \
    if [ -z "${VER}" ] && [ -f VERSION ]; then VER="$(tr -d '[:space:]' < VERSION)"; fi; \
    if [ -z "${VER}" ]; then VER="dev"; fi; \
    BT="${BUILD_TIME}"; \
    if [ "${BT}" = "unknown" ]; then BT="$(date -u +%Y-%m-%dT%H:%M:%SZ)"; fi; \
    LDFLAGS="-s -w -X plumebot/pkg/version.Version=${VER} -X plumebot/pkg/version.Commit=${GIT_COMMIT} -X plumebot/pkg/version.BuildTime=${BT}"; \
    CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags "${LDFLAGS}" -o /out/plumebot ./cmd/bot/

FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata
WORKDIR /app
COPY --from=go-builder /out/plumebot /app/plumebot
COPY --from=web-builder /src/web/dist /app/web
RUN mkdir -p /app/config /app/data /app/logs /app/plugins && chmod 0755 /app/plumebot

ENV TZ=Asia/Shanghai \
    GIN_MODE=release \
    PLUMEBOT_ADMIN_HOST=0.0.0.0 \
    PLUMEBOT_CONFIG_PATH=/app/config/config.yaml \
    PLUMEBOT_DATA_DIR=/app/data \
    PLUMEBOT_LOG_DIR=/app/logs \
    PLUMEBOT_PLUGINS_DIR=/app/plugins \
    PLUMEBOT_LOG_STDOUT=true \
    PLUMEBOT_UPDATE_ENABLED=false

VOLUME ["/app/config", "/app/data", "/app/logs", "/app/plugins"]
EXPOSE 9321

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
    CMD wget -qO- http://127.0.0.1:9321/ping >/dev/null 2>&1 || exit 1

ENTRYPOINT ["/app/plumebot"]
