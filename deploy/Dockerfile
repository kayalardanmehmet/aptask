# Stage 1: Build React + Vite PWA
FROM node:24-alpine AS web-builder
WORKDIR /src/web
COPY web/package.json web/package-lock.json* ./
RUN npm install
COPY web/ ./
RUN npm run build

# Stage 2: Build Go Server Binary
FROM golang:1.25-alpine AS go-builder
WORKDIR /src
COPY go.mod go.sum* ./
RUN go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/aptask-server ./cmd/server

# Stage 3: Minimal Production Runtime
FROM alpine:3.21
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
ENTRYPOINT ["/app/aptask-server"]
