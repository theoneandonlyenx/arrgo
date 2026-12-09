# Downloader

A qBittorrent WebUI API v2 client behind a small capability-based contract
(`contract.go`). Adapters hold no media policy: they report what the client says,
and fulfilment decisions live in `internal/fulfillment`.

## Contract

- `Client.Capabilities()` lists the operations an adapter implements, so callers
  can disable actions instead of guessing. qBittorrent implements all of them.
- Every failure is a `*Error` with a `Kind` (`not_found`, `unauthorized`,
  `unavailable`, `rejected`, `malformed`, `internal`). Read it with
  `downloader.KindOf(err)`. Messages never contain credentials.
- `Torrent.State` normalizes qBittorrent's raw states (`NormalizeTorrentState`).
  Error-like and unmapped states can never imply success, and
  `Torrent.IsComplete()` is never true for an error state. It is the client's
  view only: files are verified on disk by the verifier and importer.
  `Torrent.RawState` keeps the original string for diagnosis.
- Fields qBittorrent reports as unknown keep their sentinels (`-1` for swarm
  counts and availability, `8640000` for ETA) rather than being collapsed to 0.

## qBittorrent adapter

- `NewQBittorrentClient(host, apiKey)` never contacts the server and rejects a
  blank host or key.
- Every request sends `Authorization: Bearer <apiKey>`; the adapter never logs
  in or uses cookies. A 401/403 returns `unauthorized` without a retry.
- `Probe` calls `GET /app/preferences`. `/app/version` is not used because
  qBittorrent's local-auth bypass answers it even with a wrong key.
- `Add` reports a duplicate (HTTP 409) as `rejected`.
- `Pause`/`Resume` try `/torrents/pause|resume` and fall back to qBittorrent 5's
  `/torrents/stop|start` on a 404.
- An HTTP 404 is `unavailable` (wrong base URL, restarting proxy), never proof
  a torrent is gone: `/torrents/info` answers `[]` for an unknown hash. Per-hash
  endpoints (`files`, `trackers`, `filePrio`) report `not_found` only after
  `/torrents/info` confirms the hash is absent.
- `Remove` deletes files only when the caller sets `DeleteFiles`.
  `fulfillment.SafeRemove` is the caller-side guard.
- `SetTrackerList` replaces the client-wide `add_trackers` preference; it
  applies to new downloads only.
- Queue priority endpoints return 200 with no effect when qBittorrent queueing
  is off, and queue position is not exposed, so callers trust the 200.
- After a timed-out or ambiguous command, re-read the torrent with `Inspect`.

## Transmission adapter

- `NewTransmissionClient(host, username, password)` never contacts the server
  and rejects a blank host. Unless the host already ends in `/rpc`, it strips a
  pasted web UI suffix (`/web`, `/transmission`) and appends `/transmission/rpc`.
  Basic auth is sent only when a username or password is set; a 401/403
  returns `unauthorized` without a retry.
- Every call is a JSON-RPC POST. A 409 carries `X-Transmission-Session-Id`
  (CSRF); the adapter stores it and retries the call once.
- A non-`success` `result` is `rejected`. `Add` reports a
  `torrent-duplicate` reply as `rejected`.
- `Add` sets labels with a follow-up `torrent-set` (RPC 16, Transmission
  3.00+): 3.x ignores `labels` on `torrent-add` yet reports success. If that
  `torrent-set` fails, `Add` still succeeds (a retry would only hit
  "duplicate") and the torrent is left without labels, so ArrGo cannot prove
  it owns it. Transmission has no categories, so `Category` is folded into
  the labels.
- A call without `ids` applies to every torrent, so every call that names
  torrents rejects empty hashes before sending anything.
- Unknown ids are skipped with `success`, so `SetQueuePriority` and
  `SetFilePriority` first check the torrent exists (`not_found` otherwise).
- Only error type 3 (local error) maps to the `error` state. Tracker warnings
  and errors (1, 2) keep the activity state and are noted in `RawState`.
- File names are relative to `downloadDir` and include the torrent folder for
  multi-file torrents; `ContentPath` is `downloadDir` joined with the name.
- No `set_trackers` capability. `DefaultSavePath` returns `session-get`'s `download-dir`.

`GET /api/admin/downloader/capabilities`, `GET /api/admin/downloader/health` and
`POST /api/admin/downloader/reconcile` expose capabilities, persisted contact
state and an immediate reconciliation.

## Deluge adapter

- `NewDelugeClient(host, password)` takes the Deluge Web UI URL (for example
  `http://deluge:8112`) and its password, never contacts the server, and
  posts JSON-RPC to `<host>/json`.
- On first use it calls `auth.login` (session cookie), then `web.connected`;
  when Deluge Web is not connected it connects to the first `web.get_hosts`
  entry. No hosts returns `unavailable`. A wrong password returns
  `unauthorized`. A "Not authenticated" error (code 1) triggers one re-login
  and one retry.
- JSON-RPC errors are `rejected`. A duplicate add (null result on Deluge 1.x,
  an "already in session" error on 2.x) is `rejected`.
- Deluge has one label per torrent, via the Label plugin. `Add` sets the first
  tag (or the category), lowercased. When the Label plugin is off the torrent
  is added without a label, so ArrGo cannot prove it owns it; the adapter never
  enables plugins.
- `progress` is 0..100 and is scaled to 0..1. File names are relative to
  `save_path` and include the torrent folder. `ContentPath` is
  `save_path/name`.
- File priorities 1..4 read as normal, 5..6 as high, 7 as maximum.
  `SetFilePriority` rewrites the whole `file_priorities` list (skip 0, normal
  4, high and maximum 7).
- `Remove` of an absent torrent succeeds. Pause, resume, recheck and
  reannounce skip hashes Deluge does not know. When deluged restarted behind a
  live Deluge Web, a failed call checks `web.connected`, reconnects once and
  retries; a daemon that stays down is `unavailable`, as is a failed
  `web.connect`. Label failures after a successful add are ignored.
- Trackers are not supported: Deluge reports only the current tracker's host
  and message.
- `DefaultSavePath` returns the daemon's `download_location`.

## Live connection

The rest of ArrGo holds one `Switchable`. Saving the connection under
Settings (`clientType`: `qbittorrent`, `transmission` or `deluge`, built by
`NewClient`) swaps the client, its URL and its path mappings together, so edits
apply without a restart. While no connection (or no secret where the client
needs one) is saved, every call fails as `unavailable`, exactly like an
unreachable client, so "not connected" can never read as "torrent absent".

Clients running in another container or machine report folders ArrGo may not
have. `remote_path_mappings` (`GET/PUT /api/admin/downloader/path-mappings`)
translate them: `Switchable` maps `SavePath` and `ContentPath` to ArrGo's view
and the save path it passes to `Add` back to the client's view, using the
longest prefix on a path-component boundary for the client's host. Windows
remote paths match case-insensitively. `GET /api/admin/downloader/path-check`
asks the client for its default download folder, checks ArrGo can see it after
mapping and, if not, suggests a mapping. Tracker lists apply to qBittorrent only.
