# Radarr- and Sonarr-compatible API

ArrGo exposes Radarr and Sonarr `/api/v3` contracts so Seerr, dashboards, phone
apps and automation tools can use it as a Radarr and a Sonarr server. It covers
what those tools call; it is not full Radarr or Sonarr parity.

## Picking Radarr or Sonarr

Both APIs share paths such as `/rootfolder` and `/qualityprofile`, so ArrGo
chooses by where the request arrives:

- `/sonarr/api/v3/...` is always the **Sonarr** API and `/radarr/api/v3/...`
  is always the **Radarr** API. Use these (the "URL base" field every client
  has) when you reach ArrGo by IP or one reverse-proxy domain.
- On `/api/v3/...`, a `Host` of `sonarr` or starting with `sonarr.` (the port is
  ignored) gets Sonarr. Any other host gets Radarr.

In Docker, give the container the network aliases `radarr` and `sonarr` and
point Seerr's Radarr server at `radarr` and its Sonarr server at `sonarr`.

Both APIs need an API key with the `radarr` or `sonarr` scope, sent in the
`X-Api-Key` header, the `apikey` query parameter, or an `Authorization: Bearer`
header. The first credential present is the one checked. A missing or wrong key
returns `401`; a valid key without the scope for that route returns `403`.
Keys are created and revoked under **Settings > API keys**. Autobrr's
`/release/push` endpoint needs the separate `push` scope.

Paths are case-insensitive and tolerate a trailing slash, as on real Radarr and
Sonarr (Ombi posts to `/api/v3/Command/`). Every response carries
`X-Application-Version`. `system/status` reports `appName` "Radarr" (5.x) or
"Sonarr" (4.x) and `instanceName` "ArrGo", which Prowlarr, Ruddarr and
Recyclarr check.

## Common to both

- **Commands** (`POST /command`, names case-insensitive; `GET /command` and
  `GET /command/{id}` for polling). Radarr: `MoviesSearch`/`MovieSearch`
  (`movieIds` required), `MissingMoviesSearch`, `RefreshMovie`, `RescanMovie`,
  `CutoffUnmetMoviesSearch`, `RssSync`, `RefreshMonitoredDownloads`. Sonarr:
  `SeriesSearch`, `SeasonSearch`, `EpisodeSearch`, `MissingEpisodeSearch`,
  `RefreshSeries`, `RescanSeries`, `RssSync`, `RefreshMonitoredDownloads`.
  Movie searches schedule durable fulfilment work. Sonarr search commands
  validate their targets and acknowledge, because monitoring reconciliation
  already creates the episode work. Other names return `400`.
- **Queue.** `queue` lists ArrGo's live download attempts. The record `id` is the
  attempt ID (an int). Records have `trackedDownloadState`,
  `trackedDownloadStatus`, `outputPath`, `sizeleft`, `timeleft` and
  `estimatedCompletionTime`. A torrent missing from the client is dropped, never
  reported as done. `queue/status` and `queue/details` serve dashboards.
  `DELETE /queue/{id}` and `/queue/bulk` run ArrGo's fulfilment interventions:
  `skipRedownload=true` cancels the title, `blocklist=true` blacklists the
  release and moves to the next candidate (only for a failed attempt), otherwise
  the attempt is superseded and searched again. `removeFromClient` has no extra
  effect: ArrGo pauses the torrent but never deletes downloaded data here.
- **Tags** are stored: `tag` CRUD (`PUT /tag/{id}` renames), `tag/detail`. A
  movie or series add and update accept `tags`.
- **Dashboards and apps:** `calendar`, `wanted/missing`, `wanted/cutoff` (empty
  until upgrades land), `history` (plus `history/movie` and `history/series`),
  `diskspace`, `health` (ArrGo's real checks), `config/host` (read-only),
  `release` (manual search and grab), `moviefile`, `episodefile`.

## Radarr

`movie` list (with `?tmdbId=`), get, lookup, add, update (`PUT /movie` and
`PUT /movie/{id}`) and delete; `qualityprofile`; `rootfolder` (the configured
movies path); `exclusions` (stored), `movie/import`, `movie/editor` (bulk edit
and delete) for Kometa.

Movie add requires a TMDb ID, a title, the configured movies path as
`rootFolderPath` and an existing quality profile. A new movie returns `201`; an
existing TMDb ID is refreshed and returns `200`.

`DELETE /movie/{id}?deleteFiles=true` removes the movie's downloads and library
file through ArrGo's explicit removal and leaves the row unmonitored; without
`deleteFiles` it only cancels automation. `addImportExclusion=true` adds the
exclusion after the removal succeeds. Re-requesting a removed movie (Seerr's
`PUT /movie` with `monitored: true`) revives it as wanted. A removal still
waiting on the downloader or Seerr stops at the re-request: its retry deletes
nothing more, and it only ever touches downloads that existed when it began.

Files and sizes appear only after a verified import is committed.

## Sonarr

`series` list (with `?tvdbId=`), get, lookup (`term` as text or `tvdb:<id>`),
add, update (`PUT /series` with the id in the body, or `PUT /series/{id}`) and
delete; `series/{id}/episodes`, `episode` (`?seriesId=`, `?episodeIds=`,
`includeEpisodeFile`), `episode/{id}`, `PUT /episode`, `PUT /episode/monitor`;
`seasonpass`; `qualityprofile`, `languageprofile` (one fixed English profile
Seerr requires), `rootfolder`.

Lookup for a TVDB ID returns the TMDb seasons, unmonitored, so a client that
posts back only some seasons monitors only those. A show ArrGo already holds is
returned with its id, tags and stored season flags. An add maps `monitor` and
the season list to ArrGo's monitoring modes; an empty `monitor` with an explicit
season list selects exactly those seasons.

`DELETE /series/{id}?deleteFiles=true` removes the show's files and downloads, as
Seerr expects.

## Prowlarr and autobrr

Both APIs also serve the endpoints these tools push to.

**Prowlarr app sync.** Add ArrGo as a Radarr or Sonarr app in Prowlarr. `GET`,
`POST`, `PUT` and `DELETE /indexer`, `GET /indexer/{id}`, `GET /indexer/schema`,
`POST /indexer/test` and `POST /indexer/testall` use the Radarr/Sonarr shapes:
`POST` returns `201`, `PUT` `202`, `/test` `204` on success, and failures are
`400` with a ValidationFailure list. Synced Torznab indexers become managed
indexers with `source: "prowlarr"`, read-only in Settings → Indexers and the
admin API (`409`); change them in Prowlarr. A Radarr sync gets the `movies`
category and a Sonarr sync `tv`, and each app sees only its own rows. The stored
URL is `baseUrl` plus `apiPath` (default `/api`). `apiKey` is masked as
`********` on reads and a request carrying the mask keeps the stored key.
Newznab indexers are stored but never searched or probed.

**autobrr release push.** `POST /release/push` takes autobrr's body
(`title`, `downloadUrl` or `magnetUrl`, `size`, `indexer`, `protocol`,
`publishDate`) and answers a one-item array in Radarr's release shape. The
release is matched to a monitored, wanted movie (Radarr API) or episode (Sonarr
API) and recorded as a candidate observation from source `push`, so it goes
through the normal quality policy and selector. Rejections carry reasons:
`not wanted`, `usenet is not supported`, `private torrent files are not
supported yet`, or the policy's own. A repeated push never starts a second
download. The response never echoes `downloadUrl` or `magnetUrl`, which can hold
a tracker passkey.

## Both

Unknown values are omitted. Unsupported endpoints, commands, profiles and root
folders return explicit errors. Seerr request reconciliation is separate from
this API. Operators cancel an external Seerr request only through ArrGo's
explicit movie-removal action, which never deletes local media by implication.

## Custom formats and Recyclarr

Both apps also serve what Recyclarr and similar sync tools call under `/api/v3`:
`customformat` (list, create, get, update, delete, `schema`), `qualityprofile`
(`schema`, create, update; Radarr also get by id), `qualitydefinition` (list,
get, update, and the bulk `qualitydefinition/update`) and `config/naming`
(read-only, the fixed layout ArrGo imports into). Quality profile reads carry
`formatItems`, `minFormatScore` and `cutoffFormatScore`.

Profile writes flatten quality groups into ArrGo's flat list: a group's
`allowed` applies to its members, a group cutoff becomes the group's best
member, and qualities are matched by name (by id only when no name is sent).
Qualities ArrGo does not know are ignored. Sending an unchanged profile or
definitions again stores nothing, so a repeated sync is a no-op. A definition
with no preferred size is stored with the minimum as its preferred size.
