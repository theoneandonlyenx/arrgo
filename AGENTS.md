# AGENTS.md

Instructions for AI coding agents (Claude Code, Codex, Cursor, Copilot, Gemini
and others) working on ArrGo. Human contributors should follow them too.

ArrGo is a single Go binary that replaces Radarr, Sonarr, Prowlarr and Bazarr:
a Go backend with SQLite, a Lit + TypeScript frontend the server serves from
`internal/web/static`, and Radarr/Sonarr-compatible APIs for Seerr. See
[README.md](README.md) for features and layout.

## Before you finish any change

Run the gate CI runs, and make sure it passes:

```bash
make verify
```

It checks the toolchain, builds the frontend and backend, runs `tsc`,
`go vet` and a `gofmt` check, runs the Go and frontend tests, and checks that
no build output is committed. Narrower loops while working:

```bash
go test ./internal/<package>/...   # one backend package
cd frontend && bun test            # frontend tests
make typecheck                     # tsc + go vet + gofmt check
```

Do not report a change as done if any of these fail. Don't skip, delete or
weaken a failing test to get green. Fix the cause, or say plainly what is
still failing.

## Product rules (never break these)

ArrGo manages people's media libraries, so correctness beats convenience.

- **A torrent missing from qBittorrent is never success.** A download is
  fulfilled only after its files are verified on disk and safely imported.
- **Never delete or move user media or partial downloads** except through an
  explicit user action that already exists for it.
- **State must survive restarts.** Work that spans time (searches, retries,
  verification, imports) goes through the durable fulfilment state in
  `internal/fulfillment`. Don't keep it in memory or in goroutines.
- **Be idempotent.** Repeated syncs, retries and webhook calls must not
  duplicate grabs, imports or notifications.
- **Treat external state as possibly stale or wrong**: qBittorrent, indexers,
  TMDb, Seerr and the filesystem can all lie, time out or disappear.
- **Keep the Radarr/Sonarr API contracts stable**, because Seerr depends on
  them. See [docs/radarr-compatibility.md](docs/radarr-compatibility.md).

## Backend (Go)

- Code must be `gofmt`-clean and `go vet`-clean.
- Prefer the standard library and the dependencies already in `go.mod`. Don't
  add a dependency for something a few lines can do. Explain any new one in
  the PR.
- Return errors wrapped with context (`fmt.Errorf("doing x: %w", err)`). No
  `panic` for expected failures. Log through the existing logger service, and
  never log secrets, API keys or passwords.
- Pass `context.Context` through anything that does I/O, and honour
  cancellation.
- Validate all input at trust boundaries: HTTP handlers, config, and
  responses from external services.
- Admin APIs live under `internal/api/admin` and require an authenticated
  session. Keep new endpoints behind the same middleware.
- Follow the patterns of the package you're in (repository/service split,
  naming, error style). Don't restructure unrelated code.

### Database

- SQLite via `golang-migrate`. Migrations live in
  `internal/database/migrations/`, and `000001_baseline.up.sql` is the full
  initial schema.
- **Never edit an existing migration.** Add the next number, for example
  `000002_add_x.up.sql`, plus a `.down.sql` when the change can be reversed.
- Seed data belongs in migrations, not in startup code.

## Frontend (Lit + TypeScript)

- Lit 3 web components, TypeScript in `strict` mode, built and tested with
  Bun. Source lives in `frontend/src`.
- Use the shared design system in `frontend/src/ds` (`base` styles, theme
  tokens, icons) instead of ad-hoc CSS or new UI libraries.
- Call the backend only through `frontend/src/services/api.ts`.
- **Mobile-first**: every screen must work at a 360px-wide viewport. Handle
  the loading, empty, error and success states, plus a confirmation step for
  destructive actions.
- Add tests as `*.test.ts` next to the component. They run under `bun test`
  with happy-dom.
- Never commit `internal/web/static/` or `frontend/node_modules/`. They are
  build output.

## Tests

- Every feature and bug fix comes with tests. A bug fix gets a test that fails
  without the fix.
- Tests run offline, with no network, real qBittorrent or real indexers. Use
  the fakes in `internal/testkit`: the fake qBittorrent server,
  `FakeIndexer`, `FakeClock` and `MediaFS`.
- No `time.Sleep` in tests. Advance the `FakeClock` instead.
- Cover the failure paths that matter here: restarts, retries, cancellation,
  outages, stale or missing external state, and concurrent calls.
- End-to-end flows go in `tests/scenarios` (deterministic) or `tests/e2e`
  (API compatibility).

## Docs

- Update `README.md`, `config.example.yaml` or the files in `docs/` when you
  change behaviour, config or setup.
- The code and tests are the source of truth. Keep any `internal/*/README.md`
  in a package you change true to the code, or delete it.

## Comments

- Comment only what the code cannot say: why a rule exists, a safety
  invariant, an external-service quirk. No comments that restate the code,
  no history or roadmap notes, no `TODO`s.

## Commits and pull requests

- Use [Conventional Commits](https://www.conventionalcommits.org/) with a
  scope when it helps: `feat(ui): ...`, `fix(subtitles): ...`,
  `refactor: ...`, `test(scenarios): ...`, `docs: ...`.
- Keep one logical change per commit and PR. Don't mix refactors or drive-by
  reformatting into a feature.
- The PR description says what changed, why, and how you verified it.
- If an AI agent wrote a substantial part of the change, say so in the PR.

## Never

- Commit secrets, `config.yaml`, `.env` files, databases (`*.db`), logs or
  binaries.
- Remove comments, code or tests unrelated to your task.
- Leave placeholders, `TODO` stubs or skipped tests to pass as finished work.
- Contact live services (indexers, qBittorrent, Seerr, TMDb) from tests or
  scripts, or act on a real media library, without the user asking.
