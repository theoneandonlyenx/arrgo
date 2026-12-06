# Indexer

Torrent search across the configured indexers (the Prowlarr part of ArrGo).

- `Indexer` is the adapter contract: `Descriptor()`, `Search(ctx, query, options)`
  and `Probe(ctx)`. Adapters live in `scrapers/` (BitSearch, TorrentDownload,
  EZTV, Torznab, Nyaa); see `scrapers/README.md`.
- `Service` runs the managed indexers stored in SQLite, each behind its own rate
  gate and health record. `Manager` is the search entry point the rest of the
  app uses.
- `parser/` extracts title, year, season/episode, resolution, source, codec and
  other metadata from release names.
- `NormalizeCandidates` groups results by canonical BTIH only; records without a
  valid hash stay separate.
- `EvaluatePolicy` is the single release-selection path. It checks identity
  (title or alias, year, season/episode, or a matching IMDb/TMDb/TVDB ID),
  applies hard rejections with stable snake_case reasons such as
  `identity_mismatch` or `resolution_not_allowed:720p`, and ranks accepted
  candidates by named score components. Indexer-reported seeders, sizes and
  titles can lower a rank but never prove a match, and seeders never reject.

Admin endpoints: `GET /api/admin/indexer/search`,
`GET /api/admin/indexer/search/normalized` and `GET /api/admin/indexer/list`.
