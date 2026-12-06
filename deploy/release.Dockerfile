# Release image, built by .github/workflows/release.yml from the prebuilt
# static binaries (no compiling under emulation). The build context holds
# linux/<arch>/ (binary + web UI) and arrgo-entrypoint.sh. For building from
# source, use deploy/Dockerfile.
FROM docker.io/library/debian:bookworm-slim
ARG TARGETPLATFORM
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates wget gosu ffmpeg \
    && rm -rf /var/lib/apt/lists/*
WORKDIR /srv/arrgo
ENV ARRGO__DATABASE__PATH=/data/arrgo.db \
    ARRGO__MEDIA__MOVIES_PATH=/media/movies \
    ARRGO__MEDIA__SHOWS_PATH=/media/tv
COPY ${TARGETPLATFORM}/arrgo ./arrgo
COPY ${TARGETPLATFORM}/internal/web/static ./internal/web/static
COPY arrgo-entrypoint.sh /entrypoint.sh
RUN chmod +x /entrypoint.sh
EXPOSE 8090
ENTRYPOINT ["/entrypoint.sh"]
CMD ["./arrgo", "-config", "/data/config.yaml"]
HEALTHCHECK --interval=30s --timeout=5s --start-period=20s --retries=3 \
  CMD wget -qO- http://127.0.0.1:8090/health >/dev/null || exit 1
