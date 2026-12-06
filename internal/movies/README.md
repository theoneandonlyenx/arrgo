# internal/movies

The movie library: the `movies` table, its fulfilment lifecycle, and the
operator-facing views over them.

- `service.go`: `Service` is the entry point. It lists and gets movies with a
  computed `Status`, and adds movies. A movie linked to a fulfilment intent is
  available only once a committed import exists; the `has_file` column never
  decides that on its own. When the download queue cannot be read, in-flight
  movies show `Status Unknown` instead of failing.
- `lifecycle.go`: registers the durable `movie.lifecycle` work kind that
  searches for wanted movies through the fulfilment engine, and projects intent
  state onto the movie.
- `availability.go`: Radarr-style minimum availability (`announced`,
  `inCinemas`, `released`) plus the global delay setting decide when automatic
  searching starts. A movie still waiting re-reads its TMDb dates at most daily.
  Manual searches are not gated.
- `quality*.go`: profile-aware candidate selection (`QualityController`),
  upgrade rules (`EvaluateUpgrade`) and the quality history written in the
  import transaction (`QualityImportCommitter`).
- `cutoff.go`: the cutoff unmet list, monitored fulfilled movies whose
  current version is below the profile cutoff (`quality.CutoffUnmet`).
- `operations.go`, `downloads.go`: read-only projections for the movie detail
  and Downloads views. Controls appear only when the current state permits them,
  and a degraded downloader disables the affected ones with its reason.
- `removal.go`: removal is a stale-protected preview followed by an explicit
  confirmation that names each effect. Cancelling the Seerr request is an
  opt-in effect that is retried durably in the background. Deleting data is a
  separate effect from deleting the record.
- `verify.go`, `root_folders.go`: on-disk verification of completed content and
  creation of missing media roots.
