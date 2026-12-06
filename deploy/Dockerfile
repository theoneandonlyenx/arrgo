# syntax=docker/dockerfile:1
# Build context is the repository root.

# Same Bun as .tool-versions: newer Bun lowers decorators in a way Lit's field decorators reject.
FROM oven/bun:1.3.14 AS frontend
WORKDIR /src
# tsconfig.json enables experimentalDecorators; without it the bundle builds but fails on load.
COPY frontend/package.json frontend/bun.lock frontend/tsconfig.json ./
RUN bun install --frozen-lockfile
COPY frontend/build.ts frontend/index.html ./
COPY frontend/src ./src
COPY frontend/public ./public
COPY THIRD_PARTY_NOTICES.md /THIRD_PARTY_NOTICES.md
RUN bun run build

FROM golang:1.26 AS backend
WORKDIR /build
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY --from=frontend /internal/web/static ./internal/web/static
# go-sqlite3 needs cgo, so the binary links glibc and the runtime image must be Debian, not Alpine.
RUN go build -o arrgo ./cmd/arrgo

FROM debian:bookworm-slim
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates wget gosu ffmpeg \
    && rm -rf /var/lib/apt/lists/*
WORKDIR /srv/arrgo
# The server serves the UI from internal/web/static relative to its working directory.
COPY --from=backend /build/arrgo ./arrgo
COPY --from=backend /build/internal/web/static ./internal/web/static
COPY LICENSE THIRD_PARTY_NOTICES.md ./
COPY deploy/arrgo-entrypoint.sh /entrypoint.sh
RUN chmod +x /entrypoint.sh
EXPOSE 8090
# Defaults for the container layout. They seed a fresh install only; Settings wins afterwards.
ENV ARRGO__DATABASE__PATH=/data/arrgo.db \
    ARRGO__MEDIA__MOVIES_PATH=/media/movies \
    ARRGO__MEDIA__SHOWS_PATH=/media/tv
# Runs as root only to prepare /media and /downloads; the entrypoint drops to PUID:PGID before starting arrgo.
ENTRYPOINT ["/entrypoint.sh"]
CMD ["./arrgo", "-config", "/data/config.yaml"]
HEALTHCHECK --interval=30s --timeout=5s --start-period=20s --retries=3 \
  CMD wget -qO- http://127.0.0.1:8090/health >/dev/null || exit 1
