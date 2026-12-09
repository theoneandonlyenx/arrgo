# Running ArrGo with Docker

`compose.yaml` runs ArrGo and qBittorrent. Jellyfin, Seerr and remote access
are optional add-ons you switch on in `.env`. Bring your own media server or
request app instead if you already run one.

## Start

```bash
cd deploy
cp .env.example .env   # read qBittorrent's legal notice, then set QBT_LEGAL_NOTICE=confirm
docker compose up -d --build
```

Then open ArrGo at `http://<host>:8090` and follow the setup screen:

1. Create your admin account and choose its password.
2. Paste your TMDb API key (free at themoviedb.org > Settings > API). ArrGo
   checks it with TMDb before saving.
3. Keep the media folders at `/media/movies` and `/media/tv`. On the host they
   are `LIBRARY_DIR/media/movies` and `LIBRARY_DIR/media/tv`.
4. Connect qBittorrent. The address is filled in. Open qBittorrent at
   `http://<host>:8080` (its first password is in
   `docker compose logs qbittorrent`), generate an API key under
   **Tools > Options > Web UI**, paste it, test and save. You can skip this
   and do it later under **Settings > Connections**.
5. The last screen shows the API key for Seerr.

Then point your media server's movie and TV libraries at
`LIBRARY_DIR/media/movies` and `LIBRARY_DIR/media/tv`.

To connect Seerr, add ArrGo as a Radarr server with hostname `radarr` and as a
Sonarr server with hostname `sonarr`, both on port 8090, with a key that has
the **Radarr** and **Sonarr** scopes from **Settings > API keys**. The hostname is how ArrGo tells the two APIs apart,
and both names point at ArrGo inside this stack.

Everything you enter in setup can be changed later under **Settings**, and
applies without a restart.

## Locked out

Change your password under **Settings > Account**. If you can't sign in, set
a new random password for the first account (use your `PUID:PGID` from
`.env`):

```bash
docker compose exec -u 1000:1000 arrgo ./arrgo -config /data/config.yaml -reset-admin-password
```

It prints the new password and signs out existing sessions.

## Files and folders

| Path | Purpose |
|---|---|
| `compose.yaml` | ArrGo and qBittorrent |
| `apps/` | optional Jellyfin and Seerr add-ons |
| `remote-access/` | optional Tailscale, Cloudflare Tunnel and Localtonet add-ons |
| `.env.example` | all settings; copy to `.env` (gitignored) |
| `Dockerfile` | ArrGo image: Bun frontend build, Go backend, Debian runtime |
| `arrgo-entrypoint.sh` | sets up the shared library mount, then drops privileges |
| `CONFIG_DIR/arrgo` | ArrGo database and state |
| `CONFIG_DIR/qbittorrent` | qBittorrent configuration |
| `LIBRARY_DIR/downloads` | qBittorrent downloads |
| `LIBRARY_DIR/media` | your imported library |

Keep `downloads/` and `media/` on the same filesystem. ArrGo then imports
with hardlinks: no extra disk space and no copying. Across filesystems it
falls back to a full copy.

## Updating

```bash
git pull
docker compose up -d --build
```

The qBittorrent image is pinned with `QBT_VERSION` in `.env`. ArrGo talks to
qBittorrent's WebUI API, so bump it deliberately and check the logs after.

## Jellyfin and Seerr (optional)

To run them in the same stack, add their files from `apps/` to `COMPOSE_FILE`
in `.env`:

```bash
# .env
COMPOSE_FILE=compose.yaml:apps/jellyfin.yaml:apps/seerr.yaml
```

- **Jellyfin** is at `http://<host>:8096` and reads the library read-only. Add
  libraries at `/media/movies` and `/media/tv`.
- **Seerr** is at `http://<host>:5055`. Connect it to ArrGo as described under
  [Start](#start).

## VPN for the download client (optional)

`apps/vpn.yaml` runs qBittorrent behind [gluetun](https://github.com/qdm12/gluetun),
so torrent traffic only goes through your VPN. ArrGo still reaches it at
`http://qbittorrent:8080`. It needs Docker Compose 2.24.4 or newer.

1. Add it to `COMPOSE_FILE` in `.env`, e.g.
   `COMPOSE_FILE=compose.yaml:apps/vpn.yaml`.
2. Fill in the VPN block of `.env.example` in your `.env`: the provider, and
   either a WireGuard key and address or an OpenVPN user and password. The
   [gluetun wiki](https://github.com/qdm12/gluetun-wiki) lists each
   provider's settings.
3. Run `docker compose up -d`.

Check it works. This should print the VPN's IP, not yours:

```bash
docker compose exec qbittorrent wget -qO- https://ipinfo.io/ip
```

**Kill switch.** gluetun's firewall stays on. If the VPN drops, qBittorrent
loses its connection instead of falling back to your own. The WebUI port
stays reachable from your network.

**Port forwarding.** For providers that support it (Private Internet Access,
ProtonVPN, Perfect Privacy, PrivateVPN), set `VPN_PORT_FORWARDING=on`.
gluetun then sets qBittorrent's listen port to the forwarded port through
its WebUI API. This needs "Bypass authentication for clients on localhost"
ticked in qBittorrent's WebUI options. Other providers don't forward ports,
which can slow torrents with few peers.

**Indexer searches (optional).** ArrGo's own searches do not use the VPN by
default. To route them through it, set `GLUETUN_HTTPPROXY=on` and
`ARRGO_HTTP_PROXY=http://gluetun:8888` in `.env`. ArrGo's HTTP clients read
the standard proxy variables. Traffic to qBittorrent, Jellyfin and Seerr
skips the proxy. The proxy is not published on the host. This is not a kill
switch: if the proxy is down, searches fail.

## Remote access (optional)

The compose file publishes ArrGo and the qBittorrent WebUI on your local
network only through the host's ports. Don't forward those ports to the
internet. To reach ArrGo from outside, turn on one or more add-ons from
`remote-access/` by listing them in `COMPOSE_FILE` in `.env`:

```bash
# .env
COMPOSE_FILE=compose.yaml:remote-access/tailscale.yaml
```

Then run `docker compose up -d`.

| Add-on | Access | You provide |
|---|---|---|
| `tailscale.yaml` | **Private**: only your own devices, at `https://<TS_HOSTNAME>.<tailnet>.ts.net`. Recommended. | `TS_AUTHKEY` |
| `cloudflared.yaml` | Public HTTPS hostname through Cloudflare Tunnel. Put Cloudflare Access in front of it. | `CLOUDFLARE_TUNNEL_TOKEN`; point the tunnel's hostname at `http://arrgo:8090` |
| `localtonet.yaml` | Public tunnel through Localtonet. | `LOCALTONET_TOKEN`; point the tunnel at `arrgo:8090` |
| `geoblock.yaml` | Caddy in front of the public tunnels that only lets in the countries (and regions) you list. Keeps its MaxMind database up to date by itself. | `MAXMIND_LICENSE_KEY`, `GEOBLOCK_COUNTRIES`; point the tunnels at `caddy:9080` / `9081` / `9082` |

Combine them with `:`, for example
`compose.yaml:remote-access/tailscale.yaml:remote-access/cloudflared.yaml`.

**Using something else** (ngrok, frp, WireGuard, Caddy, Traefik, nginx): each
add-on is one small service that forwards to `arrgo:8090` on the Compose
network. Copy one of the files, swap the image and its settings, and add your
file to `COMPOSE_FILE`.

A public tunnel exposes ArrGo's admin UI to the whole internet, protected only
by its login. Prefer Tailscale, or add an access layer such as Cloudflare
Access in front of it.

### Exposing ArrGo, Seerr and Jellyfin

A common setup that needs no open ports:

| Service | Route |
|---|---|
| ArrGo and Seerr | **One** Cloudflare Tunnel with two public hostnames, for example `arrgo.example.com` → `http://arrgo:8090` and `requests.example.com` → `http://seerr:5055`. Both are routes of the same tunnel and token. |
| Jellyfin | A non-Cloudflare tunnel such as Localtonet, pointed at `jellyfin:8096`. Cloudflare's terms restrict streaming video through its free proxy and tunnels. |
| Admin access | Tailscale, if you'd rather not have ArrGo public at all. |

```bash
# .env
COMPOSE_FILE=compose.yaml:apps/jellyfin.yaml:apps/seerr.yaml:remote-access/cloudflared.yaml:remote-access/localtonet.yaml
```

To allow only certain countries, add `remote-access/geoblock.yaml` and point
the tunnels at Caddy instead of the apps:

| Tunnel route | Target with the geoblock |
|---|---|
| Jellyfin (Localtonet) | `caddy:9080` |
| Seerr (Cloudflare hostname) | `http://caddy:9081` |
| ArrGo (Cloudflare hostname) | `http://caddy:9082` |

Visitors from anywhere else get a 502. Caddy only trusts the client IP that
the tunnel itself reports (`CF-Connecting-IP` from Cloudflare, the last
`X-Forwarded-For` hop from others), so a forged header can't get around it.
