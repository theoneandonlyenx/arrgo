#!/bin/sh
# Keeps GeoLite2-City current without a host cron job: downloads it when it is
# missing, then checks MaxMind every GEOIP_UPDATE_HOURS and reloads Caddy when
# a newer database arrives. MaxMind's license requires using updated data.
set -eu

MMDB=/data/geolite2/GeoLite2-City.mmdb
CONFIG=/etc/caddy/Caddyfile

download() {
    tmp="$(mktemp -d)"
    if curl -fsSL "https://download.maxmind.com/app/geoip_download?edition_id=GeoLite2-City&license_key=${MAXMIND_LICENSE_KEY}&suffix=tar.gz" | tar -xz -C "$tmp"; then
        new="$(find "$tmp" -name GeoLite2-City.mmdb | head -n1)"
        if [ -n "$new" ] && ! cmp -s "$new" "$MMDB"; then
            mv "$new" "$MMDB.new" && mv "$MMDB.new" "$MMDB"
            rm -rf "$tmp"
            return 0
        fi
    else
        echo "[geoip] download failed; keeping the current database" >&2
    fi
    rm -rf "$tmp"
    return 1
}

# An empty allow list makes the geolocation matcher match every visitor, so
# unset rules become "XX", which matches no one.
for var in GEOBLOCK_COUNTRIES GEOBLOCK_SUBDIVISION_COUNTRY GEOBLOCK_SUBDIVISIONS; do
    eval "[ -n \"\${$var:-}\" ] || $var=XX"
    export "$var"
done

mkdir -p "$(dirname "$MMDB")"
if [ -z "${MAXMIND_LICENSE_KEY:-}" ]; then
    echo "[geoip] MAXMIND_LICENSE_KEY is not set; using $MMDB as is, no updates" >&2
else
    if [ ! -f "$MMDB" ]; then
        echo "[geoip] downloading GeoLite2-City"
        download || true
    fi
    (
        while sleep "$(( ${GEOIP_UPDATE_HOURS:-168} * 3600 ))"; do
            if download; then
                echo "[geoip] new GeoLite2-City installed; reloading Caddy"
                caddy reload --config "$CONFIG" --adapter caddyfile || echo "[geoip] reload failed" >&2
            fi
        done
    ) &
fi

# The base image's CMD starts with the caddy subcommand; drop a leading "caddy".
if [ "${1:-}" = "caddy" ]; then
    shift
fi
exec caddy "$@"
