# internal/subtitles

Subtitle lifecycle: desired state, provider search, matching, verified import and durable retry. Operator docs are in [`docs/subtitles.md`](../../docs/subtitles.md).

| File | Responsibility |
| --- | --- |
| `model.go` | Domain types and state/kind enums. |
| `policy.go` | Profile validation, language normalisation, `Evaluate` (profile + media to wanted variants) and `UpgradeVariants`. No I/O. |
| `matching.go` | `Match`: identity first (TMDb id, else title and year), then release similarity. `HardFiltered` marks verdicts a manual override cannot waive. No I/O. |
| `provider.go` | The `Provider` interface, `SearchRequest`, `Candidate` and the sentinel errors `FinishOperation` classifies. |
| `opensubtitles.go` | The only `Provider` implementation. |
| `import.go` | Archive extraction, subtitle normalisation, staging and sidecar discovery. |
| `moviehash.go` | `MovieHash`: the OSDb file checksum OpenSubtitles identifies a file by. |
| `probe.go` | `FFprobeProbe`: embedded subtitle streams, original audio language and runtime. |
| `monitor.go`, `provider_monitor.go` | Provider search fan-out and the recurring provider health job. |
| `diagnostics.go` | `Diagnostics`: counts, recent failures and the blockers shown on the status endpoint. |
| `repository.go` | All SQL. |
| `service.go` | Orchestration: operations, downloads, sidecar adoption, cutoff upgrades and crash recovery. |

## Operations

Work lives in `subtitle_operations`, keyed by an idempotency key so duplicate triggers collapse. `Repository.ClaimDueOperation` leases one due row; `Repository.FinishOperation` classifies the error (auth fails, media replaced cancels, no safe candidate retries later, rate limits honour the provider's retry time, anything else backs off up to `max_attempts`). A transient failure keeps the provider history, so the next attempt fails over to a provider not yet tried.

Imports are journalled: stage beside the media, record a `PendingPublication`, publish under the final name, write provenance, clear the journal. `Service.RecoverPublications` finishes or rolls back an interrupted import at startup, so there is never an untracked final subtitle or a tracked missing file. The media digest is rechecked before staging and on commit; a mismatch is `ErrMediaReplaced`.

Manual downloads go through `Service.DownloadWithOverride`. With `override` set, only hard filters block the candidate, and the override is recorded as a terminal `download` operation with its evidence.

## Providers

Live clients are built from the stored `ProviderConfig` and `ProviderCredentials` and rebuilt by `Service.ReloadProviders` and `SaveProvider`. Credentials are read only through `Repository.ProviderCredentials`; responses carry just a `hasCredentials` flag.

## HTTP

`internal/api/subtitles` (package `subtitlesapi`) is mounted at `/api/admin/subtitles` behind `RequireAuth`. `errorResponse` maps the sentinel errors to HTTP statuses with plain-language messages.
