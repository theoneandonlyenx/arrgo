# Subtitles

ArrGo obtains and maintains subtitles for verified media files natively, without Bazarr. This document describes what the module does, how to set it up, how to operate it, what moving off Bazarr involves, and how to diagnose the failures it reports.

The implementation lives in `internal/subtitles`; the HTTP surface is mounted at `/api/admin/subtitles` and requires an authenticated session.

## What the module does

### Language profiles

A subtitle profile (`SubtitleProfile`) declares what is wanted:

| Field | Meaning |
| --- | --- |
| `languages` | Ordered list of language codes. Codes are lower-cased and `_` is rewritten to `-`; they must match `^[a-z]{2,3}(-[a-z0-9]{2,8})*$` and be unique. |
| `kinds` | One or more of `full`, `forced`, `sdh`. |
| `hearingImpaired` | Single boolean preference applied to every wanted variant. |
| `originalAudioAware` | Whether the original audio language influences evaluation. |
| `allowFallback` | When false, only the first language in the list is ever considered. |
| `cutoffLanguage` | Must be one of the requested languages; a match found below the cutoff in the fallback order does not satisfy the requirement. |
| `embeddedPolicy` | `allowed`, `required` (only embedded tracks can satisfy), or `external_required` (only subtitle files on disk can satisfy). |
| `enabled`, `monitored` | Both must be true for anything to be wanted. |
| `revision` | Incremented on every update; assignments and reconcile work carry it. |

Profiles are assigned to owners through `subtitle_profile_assignments`, keyed by `ownerKind` (`movie`, `show` or `episode`) and `ownerId`. One assignment exists per owner; assigning again replaces it.

### Wanted-variant evaluation

`Evaluate` (in `policy.go`) produces one wanted row per requested track kind, not per language. For each kind it walks the language list in order (or only the first entry when `allowFallback` is false) and takes the first language for which a matching track already exists. What counts as an existing track depends on `embeddedPolicy`: embedded tracks discovered in the container, subtitle files ArrGo recorded on disk, or both.

The resulting `Wanted` row carries a state and a machine-readable reason:

- `satisfied` / `satisfied_embedded`: a matching track was found (`source` is `embedded` or `imported`).
- `wanted` / `missing_subtitle`: nothing matches.
- `wanted` / `fallback_language`: a language other than the first preference was selected.
- `wanted` / `unknown_audio_language`: `originalAudioAware` is on but the media's audio language is unknown; ArrGo does not guess.
- `ignored` / `original_audio`: `originalAudioAware` is on, the audio language equals the chosen language, and the kind is `full`.
- `ignored` / `profile_disabled`: the profile is disabled or unmonitored.

Two more reasons are written directly by the import path rather than by `Evaluate`, both with `source` `external`: `satisfied_external` when ArrGo published a downloaded file, and `satisfied_adopted` when it adopted a file that already sat beside the media.

A satisfied match that sits below `cutoffLanguage` in the fallback order is turned back into a wanted requirement for the cutoff language. Evaluations are stored in `subtitle_wanted`, replacing the previous rows for that media file and profile.

### Cutoff upgrades

`UpgradeVariants` looks at the stored wanted rows and lists variants that are already satisfied by a file on disk, not by an embedded track, whose language sits below the profile cutoff. It returns nothing unless the profile is enabled, monitored, allows fallback and names a cutoff language. This is mostly how an adopted sidecar in a fallback language gets improved on.

A search operation treats those upgrade targets as outstanding work, so it keeps searching even though every wanted row reads `satisfied`, and it will download a candidate that matches an upgrade target. The new file is published through the same atomic path as any other import, and `supersede` then queues removal of the imported files the new one outranks, so the upgrade replaces the old file instead of leaving a second one beside it. `supersede` applies exactly the conditions `UpgradeVariants` requires, the profile must be enabled, monitored, allow fallback and name a cutoff language, and it only retires a file of the same kind whose language is listed in the profile and sits below both the cutoff and the newly imported language. A file at or above the cutoff is never removed, and neither is a file in a language the profile did not ask for, so an adopted sidecar outside the profile's language list survives the upgrade. The media file is re-evaluated in the same pass. When no acceptable candidate is found the operation re-pends on the no-candidate interval described below, so the upgrade is retried rather than abandoned.

### Provider search

The only provider kind the repository accepts is `opensubtitles`, and the base URL must be `https://api.opensubtitles.com`. The client (`opensubtitles.go`) logs in with username and password to obtain a bearer token, sends the API key in the `Api-Key` header on every request, and transparently re-logs-in and retries once when a request comes back 401 or 403.

A search issues one `GET /api/v1/subtitles` for all profile languages together. It asks by TMDb id first: `tmdb_id` for a movie, or `parent_tmdb_id` with `season_number` and `episode_number` for an episode, plus `type`, `languages` and, when known, `moviehash`. Only when the id is unknown or finds nothing does it fall back to a lower-cased free-text `query` (with `year` for a movie). Every result page is read, up to five pages. Profile languages are sent in the provider's spelling (`pt` becomes `pt-br,pt-pt`, `zh` becomes `zh-cn,zh-tw`), and a regional result is labelled with the plain language the profile asked for.

Every returned record with exactly one file becomes a `Candidate` (provider file id, language, kind, hearing-impaired flag, release name, download count, rating, TMDb id, title/year/season/episode, media hash). A record split over several files (CD1, CD2) is skipped: one file of it is never a whole subtitle. For an episode the candidate carries the show's title and TMDb id (`parent_title`, `parent_tmdb_id`), not the episode's. `foreign_parts_only` results are classified as `forced`, and a hearing-impaired full subtitle as `sdh`. Candidates and their match evidence are persisted in `subtitle_candidates`, so the comparison view survives a restart.

Language codes are canonicalised everywhere by `NormalizeLanguage`: ISO 639-2 codes such as the `eng` and `jpn` that containers tag streams with become their ISO 639-1 form, so an embedded English track satisfies an `en` profile.

The adapter deliberately does **not** populate a candidate runtime. The only field OpenSubtitles offers for it (`movie_runtime`) is undocumented and its unit could not be verified.

### Explainable matching and ranking

`Match` (in `matching.go`) first applies hard rejections that no override can waive: language mismatch, track kind mismatch, hearing-impaired mismatch, episode mismatch, and episode set mismatch (a file covering several episodes is never matched).

It then decides **identity**: was this subtitle made for this movie or show?

- When both sides carry a TMDb id, the id decides: equal ids confirm it, different ids contradict it.
- Otherwise the titles are compared (letters and digits of any script, case-insensitive). For a movie the years must also agree, within one year to allow for festival and general release straddling a new year. For an episode the series title is enough, since season and episode were already checked and a provider's episode year is the air year, not the show's.
- A missing title or year leaves identity unconfirmed.

A confirmed identity is `high` confidence and downloads automatically. An unconfirmed one is `medium` and needs a manual choice. A contradicted one is `low`. Medium and low are both rejected for automatic download but can be overridden manually.

Finally, **release similarity** ranks the subtitles, out of 100:

| Evidence | Points |
| --- | --- |
| Identity confirmed | 50 |
| Release group (only together with a matching source) | 20 |
| Source (BluRay, WEB-DL, ...) | 15 |
| Same edition (an untagged release is the theatrical cut) | 6 |
| Resolution | 4 |
| Video codec | 3 |
| Audio codec | 2 |
| Provider-verified media hash, with identity confirmed | 100 outright |

The media side is read from the release name the media was grabbed under, falling back to the downloaded file name, then the library file name. The library copy is renamed to `Title (Year)`, so it carries no release information of its own. A different edition earns no edition points and is named in the reasons.

Search results are ranked downloadable first, then by score, download count and rating. A search job installs the best candidate for each wanted variant or upgrade target. If a download fails validation, it moves on to the next candidate, up to three per variant. A provider failure (authentication, quota, rate limit, outage) stops the run so the provider backoff applies.

### Download, verification and atomic import

`Download` re-reads the candidate, confirms it belongs to the current media record, confirms the provider is eligible, confirms the candidate's variant is a currently wanted variant of that media file or one of its upgrade targets, and re-runs the match. Only then does it call the provider.

The provider download resolves `POST /api/v1/download` to an absolute `https` link, fetches it without following redirects, and caps the body at 8 MiB. The payload then passes through:

1. `ExtractSubtitle`, if it is a zip: at most 16 members, at most 8 MiB extracted in total, at most 4 MiB per file, absolute paths and `..` rejected, and exactly one `.srt`/`.vtt`/`.ass` member allowed. An archive containing more than one subtitle file is rejected. A payload that is not a zip is passed through as-is.
2. `NormalizeSubtitle`, non-empty, at most 4 MiB, valid UTF-8, CRLF converted to LF, trailing whitespace trimmed. The format is detected from content: `WEBVTT` prefix is `vtt`, `[Script Info]`/`[V4+ Styles]` is `ass`, a `-->` cue arrow is `srt`. Anything else is rejected.

The file is then staged as a temporary file in the media file's own directory, the intended publication is journalled in the database, the staged file is hard-linked to its final name and the staged copy removed, the provenance row is written, and the journal entry is cleared. A crash anywhere in that sequence is repaired on the next import and at startup: a final file present with the recorded digest is completed and its provenance ensured, a valid staged file is re-published, and anything else is rolled back, so there is never an untracked final subtitle or a tracked missing file. A final file whose digest does not match is left alone, because it may belong to someone else.

The media version is checked twice: before staging (content digest still current) and again inside the provenance transaction (digest and path still current). A mismatch returns `ErrMediaReplaced` and nothing is written.

### File naming and location

Subtitles land beside the media file, in the same directory, named:

```
<media basename>.<language>.<kind>.<format>
```

For example `The Movie (2001).en.full.srt`, or `Show - S01E02.es.forced.ass`. `kind` is `full`, `forced` or `sdh`; `format` is `srt`, `vtt` or `ass` as detected from the content. A destination that would fall outside the media file's directory is refused, a symlink at the destination is refused, and an existing different file at the destination is a collision error. An existing file with identical content is treated as already imported and only the provenance row is written.

### Adopting subtitle files already on disk

Before probing a media file, ArrGo looks for subtitle files that already sit beside it and records the ones it can read confidently. `DiscoverSidecars` accepts any regular `.srt`, `.vtt` or `.ass` file whose name begins with the media basename followed by a dot, is non-empty and at most 4 MiB. The remainder of the name is split on dots: the first token must be a known two- or three-letter language code (or a regional form such as `pt-br` whose base is known), and each remaining token must be one of `full`/`default` (full track), `forced`, or `sdh`/`hi`/`cc` (SDH, hearing-impaired). A name with any token outside that vocabulary is skipped rather than guessed at, so `Movie.en.srt`, `Movie.eng.forced.srt` and `Movie.en.sdh.srt` are adopted while something like `Movie.en.v2.srt` is left alone.

Each discovered file is read and put through `NormalizeSubtitle`; anything that is not a valid UTF-8 subtitle in a recognised format is skipped. What survives is recorded in `subtitle_files` with source `adopted`, no provider and no candidate, and the matching wanted row is flipped to `satisfied` with reason `satisfied_adopted`. A `subtitle.adopted` event is written in the same transaction. Adoption is idempotent: a path already tracked is recognised before the file is read, so repeated scans converge and cost little more than a lookup per sidecar, and it refuses to attach anything if the verified media version has been replaced in the meantime. A file that cannot be read or recorded is skipped and the remaining sidecars are still processed; the first such error is reported once the directory has been walked, so one bad file neither stops its neighbours nor aborts startup.

Adoption runs inside `SyncEmbeddedTracks`, which means at startup and on every recurring cycle, for every verified media file whose path still exists.

### Durable operations, retry and backoff

Work is tracked in `subtitle_operations` with an idempotency key, so duplicate triggers collapse into one row. Two actions exist: `search` (which searches, and downloads the first high-confidence candidate that matches a wanted variant or an upgrade target) and `remove`. A successful manual override also records a `download` row for audit, already in state `succeeded`.

A worker claims one due operation at a time under a 15-minute lease, and a lease that has expired is returned to `pending` before the next claim. Outcomes are classified in `FinishOperation`:

| Outcome | Class | Effect |
| --- | --- | --- |
| Success | — | `succeeded` |
| Rate limit with `Retry-After` | `rate_limited` | Rescheduled at the provider's time, clamped to at most 24 hours ahead and at least one minute out |
| Authentication failure | `auth` | `failed` immediately, no retry |
| No safe candidate | `no_safe_candidate` | Returned to `pending` six hours out, without consulting the attempt budget |
| Media replaced | `media_replaced` | `cancelled`; no retry can safely attach the result |
| Anything else | `transient` | Retried at `2^min(attempts, 6)` minutes, up to 5 attempts by default, then `failed` |

"No safe candidate" deliberately skips the `maxAttempts` check. A subtitle that nobody has uploaded yet is not a failure to be given up on, so the search simply comes back every six hours until the variant is satisfied, the profile stops wanting it, or the operation is cancelled. The attempt count still advances on each of those rounds rather than being reset, so the operation's history stays legible and a later transient failure terminates in the normal way instead of retrying forever.

Provider history is cleared only on a `no_safe_candidate` re-pend, where the point is to let the next attempt reconsider every eligible provider. A transient or rate-limited re-pend keeps the history, so the next attempt fails over to a provider this operation has not tried yet instead of hitting the same failing one again.

`nextActionAt` and `leaseUntil` on an operation, like `retryAfter` on a provider, are optional timestamps: when nothing is scheduled the field is omitted from the JSON altogether rather than serialized as a zero date.

Turning monitoring off for an owner, or reconciling a media file whose profile has become disabled or unmonitored, cancels that media file's pending and running operations.

### Provider health, quota and failover

Provider rows carry `health_state`, `health_message`, `quota_remaining` and `retry_after`. A provider is eligible only when it is enabled, its health is not `auth_failed`, `unavailable` or `quota_exhausted`, its remaining quota is not zero or below, and its `retry_after` has passed.

Health comes from two places:

- The health check (`GET /api/v1/infos`), run by the Test connection button and by the recurring job, stores `healthy`, `auth_failed` (on 401/403) or `unavailable` for anything else. A 429 stores the `Retry-After` moment, and an `X-RateLimit-Remaining` response header is stored as the remaining quota. A 402 reports quota exhaustion in the health message.
- Failures of real work. When a search or download returns a typed provider error, `recordProviderFailure` writes the matching state straight onto the provider: `ErrProviderQuota` sets `quota_exhausted` and pins the remaining quota at zero, `ErrProviderAuth` sets `auth_failed`, and `ErrProviderRate` sets `rate_limited` with the provider's own `Retry-After`, or fifteen minutes out when it did not send one. `rate_limited` is not itself a disqualifying state; it is the stored `retry_after` that keeps the provider out of the rotation until the window passes.

A recurring scheduler job (`ProviderMonitor`, registered on the fulfillment scheduler at a 15-minute interval) adopts sidecars and re-probes media for all verified files, runs crash recovery, health-checks every enabled provider, and processes due operations. It always schedules its own next run, even when the cycle returned an error, so a provider outage or a single bad media file cannot exhaust the work item's attempts and stop subtitle work permanently.

When an operation runs, ArrGo tries the operation's own provider first, then any other eligible provider that this operation has not already tried, the attempted provider ids are recorded on the operation as its provider history. With only one provider configured, failover has nowhere to go and the operation simply fails or retries.

### Embedded tracks and media identity

Embedded subtitle streams are inventory, not something ArrGo writes. When `ffprobe` is on the host, `FFprobeProbe` reads the container and records, per verified media version:

- every subtitle stream's language, codec, title and stream index. The kind is inferred from the stream title or language text: `sdh` or `hearing` means SDH with the hearing-impaired flag set, `forced` or `foreign` means forced, everything else is `full`.
- the default audio stream's language (the first audio stream, preferring one flagged default) and the container duration in seconds, stored in `subtitle_media_metadata`, keyed by the verified media file id so a replaced file starts from unknown instead of inheriting the previous version's identity.

An audio language that is absent or `und` stays unknown, which is what makes `originalAudioAware` profiles emit `unknown_audio_language` instead of guessing. The recorded runtime is evidence for future use; nothing compares it today, because candidates carry no runtime of their own.

If `ffprobe` is absent or fails, nothing is claimed, evaluation then simply sees no embedded tracks and no audio language. Tracks can also be supplied explicitly with `PUT /api/admin/subtitles/media/{id}/embedded`.

ArrGo never muxes subtitles into the container and never edits subtitle text.

### Removal

Removing a subtitle file queues a `remove` operation and moves the file row to state `removing`. The worker renames the file to a `.arrgo-removing` tombstone, deletes it, marks the row `removed` with a timestamp and actor, and records a `subtitle.removed` event in the same transaction. Startup recovery re-drives any row left in `removing`. A path that does not resolve inside the media file's directory is refused.

Removal is also queued on ArrGo's behalf in two places: `supersede` retires a file an upgrade replaced (actor `system`), only under the conditions listed under "Cutoff upgrades", so a file at or above the cutoff, or in a language the profile never asked for, is never removed, and deleting a movie's imported library file queues removal of that media file's active and staged subtitle files (actor `user:removal`) before the media file itself is unlinked, so subtitles are not orphaned beside a deleted video.

### Provenance and events

Every subtitle row records the provider, the candidate, the candidate's match evidence, the content digest, the format, the source (`provider` for a download, `adopted` for a file found on disk), the state, and, once removed, the removal time and actor. Importing also flips the matching wanted row to `satisfied` with reason `satisfied_external`; adoption uses `satisfied_adopted`.

Events are written to `subtitle_events` in the same transaction as the change, then dispatched from that outbox and marked published. Three event types exist: `subtitle.imported`, `subtitle.removed` and `subtitle.adopted`. The application registers broadcast handlers for the first two, which reach the live event channel; `subtitle.adopted` has no consumer today, so it is recorded and returned by the events endpoint but stays pending in the outbox rather than being broadcast.

## Setup

### Bootstrap credentials from configuration

`config.yaml`:

```yaml
opensubtitles:
  api_key: "YOUR_OPENSUBTITLES_API_KEY"
  username: ""
  password: ""
```

Or environment variables, which override the file:

- `ARRGO__OPENSUBTITLES__API_KEY`
- `ARRGO__OPENSUBTITLES__USERNAME`
- `ARRGO__OPENSUBTITLES__PASSWORD`

The API key alone is enough to search and to check health; downloads then use OpenSubtitles' anonymous daily allowance, which is small and ends in a quota error (`ErrProviderAnonymousQuota`) that says so. Add the account username and password to log in, which raises the allowance.

At startup ArrGo seeds the `OpenSubtitles` provider row (kind `opensubtitles`, base URL `https://api.opensubtitles.com`, enabled), whether or not the configuration carries credentials, so the row exists for the settings UI and can be configured entirely from there. Seeding is not the same path the Settings API uses: on a row that already exists it fills only the credential columns that are still empty, and `credential_ref` if that is empty too. It never touches `enabled`, `base_url` or `kind`. An operator who disables the provider, or changes it from Settings, therefore stays disabled and unchanged across restarts. ArrGo then rebuilds the live provider clients from the stored credentials. Configuration is a bootstrap path only: it fills in secrets that are not yet stored and never clears ones that are.

### Credentials at runtime

Credentials are stored with the provider row, in the `api_key`, `username` and `password` columns of `subtitle_providers`, and are write-only over the API. `PUT /api/admin/subtitles/providers` accepts `apiKey`, `username` and `password`; **a blank field keeps the stored secret**, which is also why the configuration values above only bootstrap, once a secret is stored, restarting with an empty config value does not erase it. Saving a provider reloads its live client immediately, so a credential change takes effect without a restart.

These columns are plain text. ArrGo does not encrypt them at rest and has no key management to do so: anyone who can read the database file can read the OpenSubtitles credentials. Protect the database file with filesystem permissions, keep backups of it out of shared storage, and use an account whose credentials you are willing to store that way.

No API response ever contains a credential. `GET /api/admin/subtitles/providers` returns id, name, kind, base URL, enabled, a `hasCredentials` boolean (true when an API key is stored), health state and message, remaining quota and retry-after. The save handler blanks the three secret fields on the object it echoes back.

In the UI, Settings → Subtitles shows each provider's type, base URL, whether credentials are configured, its health message, and its remaining quota and retry-after when known. The provider editor has API key, username and password fields, each masked and each documented as "leave blank to keep the stored" value, plus a Test connection button. Stored secrets are never sent back to the browser, so the fields always open empty.

### Connection test, health and quota

`POST /api/admin/subtitles/providers/{id}/test`, the Test connection button in the provider editor, runs a health check against the provider and persists the result, returning `healthy`, a message, `retryAfter` when a retry window is in force (omitted otherwise), and `quotaRemaining` when the provider reported it. Testing a provider whose credentials have never been saved returns `424` with the `ErrProviderCredentials` message ("the subtitle provider has no sign-in details saved ...") rather than a health verdict. The same check runs automatically for every enabled provider on the recurring 15-minute job, so the stored health is never stale for long.

## Operating it

### Profiles

- `GET /api/admin/subtitles/profiles`, `POST /profiles`, `GET /profiles/{id}`, `PUT /profiles/{id}`, `DELETE /profiles/{id}`.
- Updating a profile bumps its revision, pushes that revision onto every assignment, and enqueues a reconcile operation for every monitored owner's media so the change is applied without manual re-triggering.
- Deleting a profile that is still assigned fails with `409` (`ErrProfileInUse`). Pass `?reassignTo={otherProfileId}` to move the assignments across and delete in one transaction; the reassigned monitored owners are reconciled too.

The settings profile editor covers the full profile: name, languages, track kinds, enabled, monitored, `hearingImpaired`, `originalAudioAware`, `allowFallback`, `cutoffLanguage` and `embeddedPolicy`.

### Assignments and monitoring

- `PUT /api/admin/subtitles/assignments` with `ownerKind`, `ownerId`, `profileId` and `monitored`.
- `GET /assignments?ownerKind=movie` lists assignments; `GET /assignments/{kind}/{id}` returns one, or `null` when the owner has none.
- `PATCH /assignments/{kind}/{id}` with `{"monitored": true|false}` toggles monitoring, and returns `404` when the owner has no assignment. Turning it on enqueues reconcile work for that owner's media; turning it off cancels that owner's pending and running operations.
- A verified import automatically enqueues subtitle evaluation for the intent, so newly imported movies and episodes are evaluated without operator action.

### Status, manual search and candidate comparison

- `GET /api/admin/subtitles/owners/{kind}/{id}/media` returns, per media file, the media record, its wanted rows, its subtitle files and its operations.
- `GET /media/{id}` returns just the wanted rows; `POST /media/{id}/evaluate` with `{"profileId": n}` re-evaluates now and returns the stored `Evaluation` (media id, profile id, profile revision and the wanted rows).
- `POST /media/{id}/search` with `{"providerId": n, "profileId": n}` searches, stores the candidates, and returns them in the same `Candidate[]` shape as `GET /media/{id}/candidates`, each carrying its score, confidence, rejected flag, rejection reasons and evidence.
- `GET /media/{id}/candidates` returns the stored candidates, rejected ones last and best score first, which is what the comparison view renders.
- `GET /events?mediaId=n` returns the most recent 100 subtitle events for that media file.

In the UI, the subtitle panel on a movie or show lists each media file with a per-variant wanted table, the variant, its state and the stored explanation, its subtitle files, and its candidates. It offers a Monitored switch for the owner, Evaluate and Search per media file, a Download button per candidate, an Override button on rejected candidates, and Remove on each subtitle file. The show page renders the same panel per episode as well as for the show itself.

### Manual download and override

- `POST /media/{id}/candidates/{candidateID}/download` performs the safe path: the candidate must match a wanted variant or an upgrade target, and score `high`.
- `POST /media/{id}/candidates/{candidateID}/override` with an optional `{"actor": "name"}` forces a candidate that passed identity checks but did not reach `high` confidence. The override records an operation row carrying the actor, the candidate, the match reasons and the scope (`current-media-version-and-requested-variant`), so the decision stays auditable. Attempting to override a candidate that failed an identity check is refused.

### Error responses

Typed errors map to real statuses, with a plain-text message that says what to do next (`errorResponse` in `internal/api/subtitles/handler.go`; the messages live in `internal/subtitles/provider.go`):

| Error | Status |
| --- | --- |
| `ErrNoSafeCandidate` | 422 |
| `ErrMediaReplaced`, `ErrProfileInUse` | 409 |
| `ErrAssignmentNotFound`, `ErrNoProfile`, a missing row | 404 |
| `ErrProviderCredentials`, `ErrProviderAuth` | 424 |
| `ErrProviderDown`, `ErrProviderQuota`, `ErrProviderRate` | 503 |
| Anything else | 500, with a generic message; the server log has the cause |

### Retry

Retries are automatic, following the classification table above, and are driven by the recurring job. There is no separate retry endpoint: re-running a search for a media file is the manual equivalent, and it is safe because the operation idempotency key collapses duplicates.

### Removal

`DELETE /api/admin/subtitles/files/{id}` queues the removal described above and returns `204`. It is idempotent: a file already removed is a no-op. Adopted files are tracked like any other, so this removes them too.

## Bazarr migration and compatibility

**What ArrGo replaces.** Everything Bazarr does for language profiles, provider search, ranking, download and placement of external subtitle files, plus per-media wanted status, retry and provenance. The one provider implemented today is OpenSubtitles.

**What ArrGo does not do.** It does not synchronize or retime subtitles, does not translate, does not edit subtitle text, does not mux subtitles into containers, and it does not implement Bazarr's other providers.

**Moving off Bazarr.**

1. Configure the OpenSubtitles credentials as described above and run a connection test.
2. Create one or more subtitle profiles that mirror the Bazarr language profiles you were using.
3. Assign those profiles to your movies and shows and enable monitoring. Each assignment enqueues reconciliation, so ArrGo evaluates the existing library and fills what is missing.
4. Stop Bazarr's own downloading, so the two do not write subtitles for the same media independently.

**Subtitles Bazarr already wrote are adopted, not re-downloaded.** ArrGo scans each media file's directory for subtitle files named after the media file and records the ones whose language and flags it can read, which covers Bazarr's usual `Movie.en.srt` and `Movie.en.forced.srt`, Plex-style `Movie.eng.sdh.srt`, and ArrGo's own `Movie.en.full.srt`. An adopted file satisfies the wanted variant with reason `satisfied_adopted`, so no search is issued for that language, and it is never attributed to a provider. The scan runs at startup and on every recurring cycle, and it is idempotent, so nothing is duplicated by running it again. The naming rules are listed under "Adopting subtitle files already on disk" above; a name ArrGo cannot read confidently is deliberately left alone rather than guessed at, and such a file will not satisfy anything.

**There is still no importer for Bazarr's own data.** ArrGo does not read Bazarr's database, its configuration or its language profiles: profiles have to be recreated by hand, and Bazarr's history, scores and provider preferences do not carry over. Only the files on disk migrate.

**Bazarr is not required.** Nothing in the subtitle path calls Bazarr. A separate, optional "Radarr/Sonarr webhook" notification channel exists (it posts Radarr/Sonarr-shaped import events, which Bazarr can consume); it is unrelated to native subtitle fulfillment and can be left unconfigured or removed.

## Troubleshooting

**Credentials are not configured.** This is what a fresh install hits first. The provider row exists, startup seeds it, but no API key has ever been stored, so ArrGo builds no live client for it and every operation that needs one fails with `ErrProviderCredentials`: the API returns `424 Failed Dependency` with the `ErrProviderCredentials` message, and the Test connection button reports the same. It is a different condition from an authentication failure, where credentials exist and the provider rejected them. Enter the API key, username and password in Settings → Subtitles, or bootstrap them from configuration, and save: the client is built immediately and no restart is needed.

**Authentication failure.** The provider's health becomes `auth_failed` (from the health check's message `authentication failed`, or from an `ErrProviderAuth` raised by a real search or download), the provider stops being eligible, and search operations fail immediately with class `auth` rather than retrying. Causes: a wrong or expired API key, a wrong username or password (the login endpoint is called on demand), or a revoked account. Fix the credentials, save the provider, which reloads the client immediately, and run the connection test to clear the health state.

**Quota exhaustion.** A 402 response on health reports `provider quota exhausted`; a 402 during search returns `ErrProviderQuota`, which sets the provider's health to `quota_exhausted` and pins its remaining quota at zero. A provider whose stored `quota_remaining` is zero or below, or whose health is `quota_exhausted`, is not eligible, so operations either fail over to another provider or back off. OpenSubtitles quota is a daily allowance: wait for the reset, or use an account with a larger allowance. The recurring health check refreshes the stored value from `X-RateLimit-Remaining`, and a successful check clears the state.

**Rate limit.** A 429 carries `Retry-After`. The operation is rescheduled at exactly that time, clamped to at most 24 hours ahead and to at least one minute in the future, with class `rate_limited`, and the provider's health becomes `rate_limited` with a `retry_after` that blocks eligibility until then, fifteen minutes out if the provider sent no `Retry-After`. No action is needed; repeated rate limiting usually means too many monitored media items converging at once, which resolves itself over the following cycles.

**Provider down.** Transport failures, non-2xx responses, a download link that is not absolute HTTPS, and a malformed download response all surface as `ErrProviderDown`; health becomes `unavailable`. These are `transient`, so the operation retries with exponential backoff up to five attempts and then fails. Check `GET /providers` for the stored health message, and re-test the connection once the provider recovers. A `failed` operation stays failed, re-run the search for that media file to try again.

**No safe candidate.** The provider returned results but none was both unrejected and `high` confidence, or none matched a currently wanted variant or upgrade target. The operation is put back to `pending` six hours out with class `no_safe_candidate`, without the attempt budget being consulted, so it keeps trying indefinitely while its attempt count goes on climbing; its provider history is cleared, so the next round is free to pick any eligible provider again. The manual endpoints return `422` for the same condition. Inspect `GET /media/{id}/candidates`: each candidate carries its score and its rejection reasons, so you can see whether the problem is a language or kind mismatch, a wrong episode, or an identity the provider could not confirm (no TMDb id, a missing year, or a different title). If a candidate is genuinely correct but scored `medium` or `low`, use the override endpoint; override is refused only for a hard rejection.

**Media replaced during import.** If the verified media file's content digest or path changed between the start of the attempt and the provenance commit, the import is abandoned with `ErrMediaReplaced`, the API returns `409`, and the operation is `cancelled` with class `media_replaced` rather than retried, because the result cannot safely be attached to a version that no longer exists. The new media version is evaluated on its own and gets its own subtitle operations, including a fresh probe, so its audio language and runtime are re-established rather than inherited. Any staged temporary file is cleaned up, and crash recovery never publishes a staged file into a directory that no longer belongs to the recorded media path.

**A wanted variant stays wanted although the file is on disk.** The sidecar was probably not adopted: check that its name starts with the media file's basename, that its language token is a known code, and that every remaining token is one of `full`, `default`, `forced`, `sdh`, `hi` or `cc`. An unreadable name, a zero-byte file, a file over 4 MiB, or content that is not valid UTF-8 in a recognised subtitle format is skipped on purpose. Rename it to ArrGo's own scheme and it will be adopted on the next cycle.

**Nothing happens at all.** Check, in order: the profile is `enabled` and `monitored`; an assignment exists for the owner and is monitored; the media file is a verified media file (subtitles are keyed on `fulfillment_verified_media_files`, not on library rows); and a provider is enabled with stored credentials and eligible health.
