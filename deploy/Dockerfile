# syntax=docker/dockerfile:1.7

# Stage 1: Build React + Vite PWA
FROM --platform=$BUILDPLATFORM node:24-alpine AS web-builder
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

# Stage 2: Build static Go Server binary
FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS go-builder
WORKDIR /src

ARG TARGETOS=linux
ARG TARGETARCH
ARG APTASK_VERSION=0.1.0
ARG APTASK_COMMIT=none
ARG APTASK_BUILD_DATE=unknown

COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/

RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build \
    -trimpath \
    -ldflags="-s -w -X aptask/internal/protocol.Version=${APTASK_VERSION} -X aptask/internal/protocol.Commit=${APTASK_COMMIT} -X aptask/internal/protocol.BuildDate=${APTASK_BUILD_DATE}" \
    -o /out/aptask-server ./cmd/server

# Stage 3: Minimal Production Runtime
FROM alpine:3.21

ARG APTASK_VERSION=0.1.0
ARG APTASK_COMMIT=none
ARG APTASK_BUILD_DATE=unknown

LABEL org.opencontainers.image.title="aptask-server" \
      org.opencontainers.image.description="Self-hosted autonomous AI coding task queue server (Go + SQLite WAL + PWA)" \
      org.opencontainers.image.source="https://github.com/kayalardanmehmet/aptask" \
      org.opencontainers.image.licenses="AGPL-3.0-only" \
      org.opencontainers.image.version="${APTASK_VERSION}" \
      org.opencontainers.image.revision="${APTASK_COMMIT}" \
      org.opencontainers.image.created="${APTASK_BUILD_DATE}"

RUN apk add --no-cache ca-certificates tzdata && mkdir -p /data/uploads
WORKDIR /app

COPY --from=go-builder /out/aptask-server /app/aptask-server
COPY --from=web-builder /src/web/dist /app/web/dist

ENV APTASK_ADDR=":8080"
ENV APTASK_DB_PATH="/data/aptask.db"
ENV APTASK_STORAGE_DRIVER="local"
ENV APTASK_UPLOADS_DIR="/data/uploads"
ENV APTASK_WEB_DIST="/app/web/dist"

VOLUME ["/data"]
EXPOSE 8080

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
    CMD ["/app/aptask-server", "-healthcheck"]

ENTRYPOINT ["/app/aptask-server"]
