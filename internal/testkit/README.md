# testkit

Deterministic fakes and builders for scenario tests. Production code must
never import this package.

## Components

| File | Purpose |
|---|---|
| `clock.go` | `Clock`/`FakeClock` deterministic time source (advanceable). |
| `qbittorrent.go` | Controllable, protocol-faithful qBittorrent WebUI API v2 server: torrent add/list/files/delete round-trips over real HTTP, with failure injection (`SetListErr`, `SetListRaw`, `SetListHold`) and scenario semantics (`Stall`, `Lie`). Deterministic ordering (sorted by hash). |
| `indexer.go` | `FakeIndexer` (implements `indexer.Indexer`, per-query results, error/hold injection) and `HTTPIndexer` (fixture bodies per path for scraper-boundary tests, with outage/hold controls). |
| `mediafs.go` | `MediaFS` temporary media/download filesystem (write, empty-file). |
| `restart.go` | `App` composition root mirroring `cmd/arrgo/main.go`: file-backed DB, real qBittorrent client over the fake server, movie service, event manager, HTTP server. `Restart()` rebuilds everything from the same DB file (process-restart simulation). |
| `events.go` | `RecordingNotifier` (import/grab notification counters) and `EventCollector` (sleep-free event assertions via a subscriber channel with deadlines). |
| `scenario.go` | Scenario builders: `AttemptTimeline` (full attempt lifecycle), `AddAndGrab`, `ExpectNoFalseSuccess`, `assertStatus`. |

## Adding a scenario

1. Add a deterministic builder to `internal/testkit/scenario.go` that drives
   the fakes and asserts outcomes synchronously (no `time.Sleep`).
2. Add a demo test in `tests/scenarios/` that composes the builder against
   `testkit.NewApp`.
3. Keep assertions on the service/API surface (status, `HasFile`, events,
   notifications, DB), never on the fakes' internal fields.
4. Run `go test -race ./tests/scenarios/...`; scenarios must be race-clean.
