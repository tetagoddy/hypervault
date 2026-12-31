# Stage 1: Build original React + TypeScript Web UI on build host platform
FROM --platform=$BUILDPLATFORM node:22-bookworm-slim AS web-builder
WORKDIR /src/web
COPY web/package.json web/package-lock.json* ./
RUN if [ -f package-lock.json ]; then npm ci --no-audit --no-fund; else npm install --no-audit --no-fund; fi
COPY web/ ./
RUN mkdir -p /src/backend/internal/webui/dist && npm run build

# Stage 2: Cross-compile static Go binary (no QEMU needed for amd64/arm64)
FROM --platform=$BUILDPLATFORM golang:1.23-bookworm AS go-builder
ARG TARGETOS=linux
ARG TARGETARCH=amd64
WORKDIR /src/backend
COPY backend/go.mod backend/go.sum* ./
RUN go mod download
COPY backend/ ./
COPY --from=web-builder /src/backend/internal/webui/dist ./internal/webui/dist
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath -ldflags="-s -w" -o /out/hypervault ./cmd/hypervault

# Stage 3: Runtime image with isolated smbd, fuse3, and Python protocol engine
FROM debian:bookworm-slim AS runtime
LABEL org.opencontainers.image.title="HyperVault" \
      org.opencontainers.image.description="Clean-room HyperOS Smart Storage NAS backup receiver (MIT)" \
      org.opencontainers.image.licenses="MIT"

ENV DEBIAN_FRONTEND=noninteractive \
    PUID=1026 \
    PGID=100 \
    WEB_PORT=8868 \
    KCP_PORT_BASE=49521 \
    SMB_PORT_BASE=1446 \
    SMB_INNER_BASE=24460 \
    DATA_DIR=/data \
    BACKUP_DIR=/backups \
    RUN_DIR=/run/hypervault \
    ENGINE_DIR=/opt/hypervault/engine \
    PYTHON_BIN=python3 \
    TZ=Asia/Shanghai

RUN apt-get update && apt-get install -y --no-install-recommends \
      ca-certificates \
      curl \
      fuse3 \
      gosu \
      python3 \
      python3-cryptography \
      python3-requests \
      samba \
      smbclient \
      tini \
      tzdata \
    && rm -rf /var/lib/apt/lists/* \
    && echo "user_allow_other" > /etc/fuse.conf \
    && mkdir -p /opt/hypervault/engine /run/hypervault/samba /data /backups

RUN apt-get update && apt-get -o Acquire::Retries=3 install -y --no-install-recommends \
      samba-vfs-modules \
    && rm -rf /var/lib/apt/lists/*

COPY --from=go-builder /out/hypervault /usr/local/bin/hypervault
COPY engine/hypervault_engine /opt/hypervault/engine/hypervault_engine
COPY docker/entrypoint.sh /usr/local/bin/entrypoint.sh
RUN chmod +x /usr/local/bin/hypervault /usr/local/bin/entrypoint.sh

EXPOSE 8868/tcp
VOLUME ["/data", "/backups"]

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
  CMD curl -fsS "http://127.0.0.1:${WEB_PORT:-8868}/api/v1/health" >/dev/null || exit 1

ENTRYPOINT ["/usr/bin/tini", "--", "/usr/local/bin/entrypoint.sh"]
