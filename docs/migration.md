# Migrating from Radarr, Sonarr, Prowlarr, Bazarr and qBittorrent

ArrGo can import the configuration and library state of an existing *arr
setup. The source applications are only ever read: ArrGo never writes to them,
stops them, or changes their databases.

Migration runs in two phases:

1. **Capture** a read-only snapshot of every source you want to merge.
2. **Preview** the merged plan, choose what to import, map old root folders to
   local paths, then **apply**.

The configuration import is one transaction. The title import is durable work:
if ArrGo restarts halfway through, it resumes where it stopped.

## Supported sources

| Source | Live API | Backup zip |
|---|---|---|
| Radarr v5 | yes | `radarr.db` |
| Sonarr v4 | yes | `sonarr.db` |
| Prowlarr | yes | `prowlarr.db` |
| Bazarr | yes | `bazarr.db` |
| qBittorrent | yes | `qBittorrent.conf` |

Live capture uses read-only `GET` requests. qBittorrent also needs one login
request, whose cookie is discarded immediately. Live credentials are used for
that request only and are never written to the database, the logs, or a
snapshot.

Backup uploads are limited to 512 MiB. ArrGo rejects traversal paths, symlinks,
oversized or zip-bomb archives, unsupported entries and corrupt SQLite files
before reading any data.

## Workflow

1. Open **Settings → Migration** (or use `/api/admin/migration`).
2. Capture one snapshot per source. Uploads require the `sourceApp` field
   before the backup file. You can capture several snapshots and merge them in
   one preview.
3. Preview the merged plan. Check:
   - deduplicated indexers and their `mergedFrom` provenance;
   - the single download client that will be configured;
   - root folders and any `oldRoot → newRoot` remap you entered;
   - omitted items and warnings;
   - the secrets checklist.
4. Select the categories and items to import, then apply.
5. Wait for the batch to reach `completed` or `completed_with_errors`. A batch
   with failed title items lists the reason for each one.
6. Re-enter the secrets shown in the checklist. Credentials are deliberately
   not migrated.

### Root folder remapping

If the old applications mounted media at different paths than ArrGo, add a
mapping from the old root to the local root, for example
`/media/movies → /mnt/media/movies`. The preview marks roots that do not exist
locally as skipped and warns about them; nothing is imported into an unmapped
or missing root.

### Re-entering secrets

Indexer API keys, download client passwords, Trakt/Plex tokens, notification
webhooks and subtitle provider credentials are stripped from every snapshot.
The preview and the finished batch list what needs to be entered again, with a
deep link to the matching settings page.

## What is imported

- **Titles and files.** Movies and shows, their monitored state, season and
  episode monitored flags, minimum availability, series type and existing
  media files.
- **Files stay where they are.** A file is registered in place only after it is
  verified on disk. Nothing is moved, copied or renamed by migration.
- **Quality.** Quality profiles, custom formats and per-profile scores, plus
  the Radarr/Sonarr quality and release group for each imported file.
- **Library settings.** Root folders, normalized naming config, import
  exclusions, import lists and remote path mappings.
- **History-adjacent data.** Torrent blocklist entries (stored without a local
  download attempt), import lists and Bazarr subtitle profiles with their
  per-title assignments.
- **Indexers and download clients.** Indexers are deduplicated across sources,
  added paused, and stored with empty credential fields. Exactly one download
  client is configured, also paused.
- **Notifications.** Added disabled, keeping the original per-event toggles.

## Safety guarantees

- Source applications are read-only and never modified.
- Credentials and tokens are never stored in snapshots, batch records, HTTP
  responses or logs.
- Indexers, the download client and notifications are added paused/disabled so
  nothing starts searching or downloading unexpectedly.
- Migration never moves, copies, renames or deletes media files.
- Applying a batch is atomic for configuration. A failure rolls back every
  partially written row.
- Title import is restart-safe and idempotent. Re-applying the same snapshot,
  or a fresh capture of the same source, does not create duplicate titles,
  profiles, indexers, grabs or verified files.
- Undo removes only rows the batch created and that were not edited afterwards.
  Rows you modified are kept and reported as `keptModified`.
- Undo never deletes media files or verified media records. Titles that own
  verified media are kept as `keptProtectedMedia`, and profiles, root folders
  and custom formats still referenced by them are kept as `keptInUse`.
- Undoing an overwritten download client restores its type, host and username.
  If it had a stored `api_key`, it stays paused until you re-enter that
  credential, because undo metadata never stores secrets.

## Known omissions

The following are not migrated:

- Tags.
- Delay profiles.
- Release word rules (`ReleaseProfiles` / required and ignored words), beyond
  what becomes a custom format.
- Download and import history.
- Usenet clients and Newznab/Usenet indexers. These items are listed as skipped
  with the reason.
- Notification providers ArrGo does not support. Supported providers are
  migrated disabled; unsupported ones are listed as skipped.
- Indexer or client credentials, which must be re-entered.
