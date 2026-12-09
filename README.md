<div align="center">

<img src="frontend/public/logo.svg" alt="ArrGo logo" width="112" height="112">

# ArrGo

**One small Go binary instead of Radarr, Sonarr, Prowlarr and Bazarr.**

Request a movie or show, and ArrGo finds it, downloads it with qBittorrent,
Transmission or Deluge, checks the files, and files it into your library,
ready for Jellyfin, Emby or Plex.

[![CI](https://github.com/theoneandonlyenx/arrgo/actions/workflows/ci.yml/badge.svg)](https://github.com/theoneandonlyenx/arrgo/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/license-MIT-ec7650.svg)](LICENSE)
[![Go](https://img.shields.io/github/go-mod/go-version/theoneandonlyenx/arrgo?color=2b2823)](go.mod)

[Features](#features) · [Quick start](#quick-start) · [Configuration](#configuration) · [Development](#development) · [Contributing](#contributing)

</div>

---

## Why ArrGo

The classic *arr setup is four apps, four databases and four web UIs to keep
in sync. ArrGo does the same core job in **one process with one SQLite file**,
and it speaks enough of the Radarr and Sonarr APIs that
[Seerr](https://github.com/seerr-team/seerr) (Jellyseerr / Overseerr) talks to
it as if nothing changed.

It is built to be careful with your library:

- A torrent that vanishes from the download client is **never** counted as a success.
- Nothing is "done" until the files on disk are verified against what you
  asked for and safely imported.
- Every search, retry and import is stored, so a restart or a download client
  outage never loses progress or invents it.

## How it works

```mermaid
flowchart LR
    S[Seerr or the ArrGo UI] -->|request| A[ArrGo]
    A -->|search| I[Indexers]
    A -->|grab| Q[qBittorrent / Transmission / Deluge]
    Q -->|completed files| V{Verify}
    V -->|match| L[(Library)]
    V -->|wrong or broken| A
    L --> J[Jellyfin / Emby / Plex]
```

## Features

| | |
|---|---|
| 🎬 **Movies and TV** | Track titles from TMDb, monitor them, and grab releases automatically within quality profiles (resolution, codecs, languages, size). |
| 🔎 **Built-in indexers** | BitSearch, TorrentDownload, EZTV and any Torznab endpoint, managed from the UI. No separate Prowlarr, but Prowlarr can sync indexers in and autobrr can push releases. |
| 📂 **Import an existing library** | **Library > Import** scans your movie and TV folders, matches each title to TMDb (`{tmdb-…}`, `{tvdb-…}` and `{imdb-…}` tags, "Title (Year)", or a search), and lets you fix matches before importing. Files are registered where they are: nothing is moved, copied or renamed. |
| 📦 **Migrate from the *arr apps** | Import configuration, titles, quality profiles, indexers, download clients and subtitle profiles from Radarr v5, Sonarr v4, Prowlarr, Bazarr and qBittorrent, through their read-only API or a backup zip. See [docs/migration.md](docs/migration.md). |
| ⬇️ **Download clients** | qBittorrent, Transmission and Deluge, with remote path mappings when the client runs in another container or machine. |
| ✅ **Verified imports** | Files are checked before import. Imports hardlink when possible, otherwise they copy to a staging file and atomically rename it. |
| 🏷️ **Naming and root folders** | Token-based naming (`{tmdb-{TmdbId}}`, `{Quality Full}`, TRaSH presets) with a live preview, several root folders per media type, durable renaming of existing files (hardlinks and subtitles kept) and moving a title between roots. All under Settings → Media management. |
| 🔁 **Durable retries** | Failed or stalled downloads are retried and replaced on a schedule that survives restarts. |
| 📋 **Import lists** | Add titles from Trakt (watchlist, personal lists, popular, trending), IMDb lists and watchlists, TMDb lists, collections, keywords and companies, and the Plex watchlist, on a schedule, with an exclusion list. See [docs/import-lists.md](docs/import-lists.md). |
| 💬 **Subtitles** | Native OpenSubtitles.com search, matching and download with per-title language profiles. See [docs/subtitles.md](docs/subtitles.md). |
| 🤝 **Seerr compatible** | Radarr- and Sonarr-compatible APIs, plus optional request sync and cancellation. See [docs/radarr-compatibility.md](docs/radarr-compatibility.md). |
| 🔔 **Notifications** | Discord, Telegram, ntfy, Pushover, Gotify, Apprise, generic webhooks, Radarr/Sonarr-shaped webhooks (for tools such as Bazarr), Jellyfin, Emby and Plex library refresh, and web push to your phone. All set up under Settings → Notifications, with a test button and per-event toggles. |
| 📱 **Mobile first** | A web UI that works on a phone, installs to the home screen, and has light and dark themes. |

## Screenshots

<img src="docs/screenshots/library.png" alt="Library">

| | |
|---|---|
| <img src="docs/screenshots/title.png" alt="Title page"> | <img src="docs/screenshots/settings.png" alt="Settings"> |

<p align="center">
  <img src="docs/screenshots/mobile-library.png" alt="Library on a phone" width="260">
  &nbsp;
  <img src="docs/screenshots/mobile-title.png" alt="Title page on a phone" width="260">
</p>

## Quick start

### Docker (recommended)

You need Docker with Compose, a free
[TMDb API key](https://www.themoviedb.org/settings/api), and a few minutes.

```bash
git clone https://github.com/theoneandonlyenx/arrgo.git
cd arrgo/deploy
cp .env.example .env          # set QBT_LEGAL_NOTICE=confirm after reading qBittorrent's notice
docker compose up -d --build
```

Open <http://localhost:8090> and follow the setup screen. It creates your
admin account, checks your TMDb key, confirms the media folders and connects
qBittorrent (running on <http://localhost:8080>).
[deploy/README.md](deploy/README.md) covers pointing your media server at the
library and adding ArrGo to Seerr. Optional add-ons run Jellyfin and Seerr
in the same stack, put qBittorrent behind a VPN, and give you remote access through Tailscale, Cloudflare
Tunnel or Localtonet. Any other tunnel or proxy plugs in the same way.

### Prebuilt image or binary

Each release publishes a multi-arch image, `ghcr.io/theoneandonlyenx/arrgo`
(amd64 and arm64), and static Linux binaries on the
[Releases](https://github.com/theoneandonlyenx/arrgo/releases) page. Unpack an
archive and run `./arrgo` from its folder, which also holds the web UI.

### From source

Requires [Go](https://go.dev/) 1.25.6+, [Bun](https://bun.sh/) 1.3+ and a
running qBittorrent with the WebUI enabled.

```bash
git clone https://github.com/theoneandonlyenx/arrgo.git && cd arrgo
make build
./arrgo
```

Then open <http://localhost:8090> and follow the setup screen. Without a
config file the database is `./arrgo.db`.

### First sign-in

On a fresh install the setup screen asks you to create the admin account and
choose its password. You can change it later under **Settings > Account**. If
you are locked out, set a new random password for the first account:

```bash
./arrgo -reset-admin-password
```

The Docker equivalent is in [deploy/README.md](deploy/README.md#locked-out).

The last setup step offers to import a library you already have on disk. You
can also run it any time from **Library > Import**: scan, review the matches,
then import. Re-running it skips files ArrGo already knows.

## Configuration

ArrGo needs no config file and no environment variables. The setup screen
collects the admin account, TMDb key, media folders and qBittorrent
connection, and everything else (Seerr, indexers, quality profiles, import lists,
subtitles, notifications) lives under **Settings**. Changes there apply straight away,
without a restart.

A config file (`-config path`, default `config.yaml`) or environment
variables are optional. They set what ArrGo needs before the UI is up, and
can pre-fill a fresh install:

| Setting | Environment variable | Default |
|---|---|---|
| Listen port and address | `ARRGO__SERVER__PORT`, `ARRGO__SERVER__HOST` | `8090`, all interfaces |
| Database file | `ARRGO__DATABASE__PATH` | `./arrgo.db`; `/data/arrgo.db` in Docker |
| TMDb API key (first start) | `ARRGO__TMDB__API_KEY` | none; asked for in setup |
| Movies and TV folders (first start) | `ARRGO__MEDIA__MOVIES_PATH`, `ARRGO__MEDIA__SHOWS_PATH` | none; `/media/movies` and `/media/tv` in Docker |
| qBittorrent URL and API key (first start) | `ARRGO__QBITTORRENT__URL`, `ARRGO__QBITTORRENT__API_KEY` | none |
| Admin user and password (first start) | `ARRGO__AUTH__DEFAULT_ADMIN_USER`, `ARRGO__AUTH__DEFAULT_ADMIN_PASSWORD` | none; created in setup |

If your download client runs in another container or machine, add remote path
mappings (client folder to ArrGo folder) in Settings so ArrGo can verify and import
its files.

"First start" values only seed an empty database. After that the values saved
under **Settings** win, so edit them there. Any option in
[config.example.yaml](config.example.yaml) can be set as
`ARRGO__<SECTION>__<KEY>`. Environment variables win over the file.

### Connecting Seerr

In Seerr, add ArrGo twice, with port `8090` and a key with the **Radarr** and
**Sonarr** scopes from **Settings > API keys** in ArrGo:

| In Seerr | Hostname |
|---|---|
| Radarr server (movies) | `radarr` |
| Sonarr server (TV) | `sonarr` |

ArrGo serves both APIs on one port and picks the Sonarr API only when it is
called by the hostname `sonarr`. With the Docker stack and the Seerr add-on,
both names already point at ArrGo. If Seerr runs elsewhere, make `radarr` and
`sonarr` resolve to ArrGo's IP, for example through `/etc/hosts` or Docker's
`extra_hosts`.

## Backups

All ArrGo state lives in one SQLite database. ArrGo snapshots it into a
`backups/` folder next to the database file (`/data/backups` in Docker, so
`CONFIG_DIR/arrgo/backups` on the host) as `arrgo-<kind>-<UTC time>.db`.

- **Scheduled** backups run every 24 hours, and scheduled backups older than
  14 days are deleted, though the newest one is always kept. Both values can
  be changed on the backups page under **Settings**; an interval of 0 turns
  scheduled backups off.
- **Manual** backups are taken from the same page, and each one can be
  downloaded or deleted there. Manual and pre-restore backups are never
  deleted automatically.
- **Restore** uploads a backup file. ArrGo checks that it is an intact ArrGo
  database no newer than the running version, saves the current database as
  a `pre-restore` backup, then shuts down and swaps the file in on the next
  start. In Docker the `restart: unless-stopped` policy brings it back up;
  outside Docker, start ArrGo again yourself.

Copy the `backups/` folder somewhere else as well if you want backups that
survive losing the disk.

## Development

```bash
make dev        # backend with live reload (Air)
make test       # Go and frontend tests
make typecheck  # tsc, go vet and a gofmt check
make verify     # everything CI runs
```

`.tool-versions` pins the exact Go and Bun versions for mise or asdf.

```
cmd/arrgo/        entry point and wiring
internal/
  api/            HTTP APIs: admin, auth, Radarr, Sonarr, subtitles
  fulfillment/    search, download attempts, verification, import, retries
  libraryimport/  adopting an existing library: scan, TMDb matching, in-place import
  indexer/        indexers, release parsing and filtering
  movies/ shows/  movie and TV services
  subtitles/      subtitle providers, matching and import
  downloader/     download clients (qBittorrent, Transmission, Deluge) and path mappings
  database/       SQLite schema and migrations
  web/            frontend build output, served from disk
frontend/         Lit web components (TypeScript, built with Bun)
tests/            end-to-end and scenario tests
deploy/           Dockerfile and the Compose stack
```

## Contributing

Bug reports, ideas and pull requests are welcome.

- [Open an issue](../../issues/new/choose) using the bug or feature template.
- Read [AGENTS.md](AGENTS.md) before sending a pull request. It covers code
  style, tests, the rules ArrGo never breaks, and commit format, for humans
  and AI coding agents alike.
- `make verify` must pass.

Found a security problem? Please report it privately, as described in
[SECURITY.md](SECURITY.md).

## Legal

ArrGo is a download manager. It ships with scrapers for public torrent
indexers, and you are responsible for only downloading content you have the
right to download where you live. The authors do not host, index or
distribute any media.

## License

[MIT](LICENSE). Not affiliated with Radarr, Sonarr, Prowlarr, Bazarr,
Seerr, Jellyfin or qBittorrent.
