# Caddy with the MaxMind geolocation matcher compiled in.
ARG CADDY_VERSION=2.11.9

FROM docker.io/library/caddy:${CADDY_VERSION}-builder-alpine AS builder
RUN xcaddy build --with github.com/porech/caddy-maxmind-geolocation@v1.0.3

FROM docker.io/library/caddy:${CADDY_VERSION}
RUN apk add --no-cache curl tar
COPY --from=builder /usr/bin/caddy /usr/bin/caddy
COPY entrypoint.sh /entrypoint.sh
RUN chmod +x /entrypoint.sh
ENTRYPOINT ["/entrypoint.sh"]
CMD ["run", "--config", "/etc/caddy/Caddyfile", "--adapter", "caddyfile"]
