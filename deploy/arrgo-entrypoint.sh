#!/bin/sh
# Runs as root so it can prepare the mounts, then drops to PUID:PGID and
# execs the real command.
#
# /media and /downloads are symlinks into the single /hostdata mount. Linux
# refuses a hardlink across mount boundaries (EXDEV), so two separate bind
# mounts would make every import a full copy. One mount lets the importer
# in internal/fulfillment/import.go hardlink instead.
set -eu

owner="${PUID:-1000}:${PGID:-1000}"

for name in media downloads; do
    mkdir -p "/hostdata/$name"
    if [ ! -L "/$name" ]; then
        rm -rf "/$name"
        ln -s "/hostdata/$name" "/$name"
    fi
done

# Only the top-level folders: never walk into an existing media library.
mkdir -p /data
chown "$owner" /data /hostdata /hostdata/media /hostdata/downloads

exec gosu "$owner" "$@"
