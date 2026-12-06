# fulfillment

The durable state machine for desired media (movies and TV episodes): search,
download, verification and import. All state lives in SQLite (schema in
`internal/database/migrations/000001_baseline.up.sql`), so work survives
restarts.

## Rules

- **No path to fulfilled skips verification.** The only edge into
  `intent.fulfilled` is from `intent.verifying`, with a committed import (or,
  for a sibling episode, a verified file inside another episode's pack).
- **A missing torrent is never success.** Downloader completion, content
  verification and import are separate steps.
- **Partial data is never deleted** automatically. Health switches pause the
  old torrent; replacement removes it but keeps its data. `SafeRemove` with
  `deleteFiles` fails closed unless no verified media lives under the
  torrent's content path.
- **State and reason strings are a stable contract.** `state_test.go` pins
  them; renaming one is a breaking change.

## Pieces

| File | Role |
|---|---|
| `state.go` | States, reason codes and `transitionTable`, the single source of truth for allowed transitions. |
| `model.go` | Entities: `Intent`, `SearchRun`, `ReleaseCandidate`, `DownloadAttempt`, `VerifiedMediaFile`, `ImportPlan`, `ImportedMediaFile`, `Transition` and the ranking/health/retry projections. |
| `repository.go` | Single-statement SQLite access. Timestamps are caller-stamped RFC3339 UTC. |
| `engine.go` | The only production path that changes state. Each command runs in one transaction with a compare-and-swap guard, so one competing command wins. A repeated `IdempotencyKey` replays the recorded outcome (`Applied=false`). Rejections are `CommandError` with a stable `Kind` (`invalid_transition`, `conflict`, `not_found`). Events publish after commit. |
| `scheduler.go`, `work.go` | Durable work items (see below). |
| `search.go`, `search_plan.go` | Discovery into a per-intent candidate reservoir. |
| `retry.go` | Retry controller: bounded search bursts, then a long backoff; only configuration and provenance faults escalate to `needs_attention`. |
| `reconcile.go`, `health.go`, `download_ranking.go`, `replacement.go` | Downloader observation, health scoring and reversible switching between candidates. |
| `verification.go` | Verifies completed content on disk (two stable observations) before import. |
| `import.go` | Import saga from verified source to library destination, resumable after a crash. |
| `supersede.go` | Upgrade replacement: moves the current file aside when a new import of the same intent takes its path (restored on failure), tombstones replaced imports at commit, and durable cleanup that deletes the replaced file and removes the old torrent with its data when no other verified media shares it. |
| `intervention.go`, `control.go` | Manual operator actions and safe torrent removal. |
| `external_reconciliation.go` | Seerr observation and forward-only status push; remote state never fulfills an intent. |

## Durable work

`Scheduler` runs items from `fulfillment_work_items`:

- States: `work.pending`, `work.claimed`, then `work.done`, `work.failed` or
  `work.cancelled`.
- Due items and expired-lease claims are claimed by compare-and-swap, so two
  executors never double-claim. Startup simply reclaims expired leases.
- Execution is at-least-once. Handlers make effects through the `Engine` with
  a key derived from the item (`work:<id>`), so a re-run replays.
- The default lease is 30s with no heartbeat; resolution is lease-guarded.
- Failures back off exponentially (5s base, 1m cap) and end in `work.failed`
  at `max_attempts` (default 3). Panics count as failures.
- At most one active item per `(kind, intent_id)`.
- Global work uses `SystemWorkIntentID` (0) and is limited to the kinds
  allowlisted in `CreateGlobalWorkItem`.
- `Stop` waits for the in-flight handler and releases remaining claims.
- The admin API lists items at `GET /api/admin/work`.
