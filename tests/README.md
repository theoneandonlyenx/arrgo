# Tests

Integration and end-to-end tests for ArrGo. Everything here runs offline: no
network, no real qBittorrent, indexer, TMDb or Seerr.

```
tests/
├── e2e/                            # API compatibility, as Seerr sees ArrGo
│   ├── helpers_test.go             # Mock Seerr client and test server setup
│   ├── mock_auth_test.go           # Auth services for test servers
│   ├── qbittorrent_mock_test.go    # In-process qBittorrent API mock
│   ├── seerr_test.go               # Seerr flows and Radarr API contract (Radarr API)
│   ├── sonarr_seerr_compat_test.go # Seerr TV flows (Sonarr API)
│   ├── fullflow_test.go            # Request -> search -> qBittorrent download
│   ├── tmdb_flow_test.go           # Movie processing with TMDb metadata
│   ├── public_api_key_test.go      # Public API key enforcement
│   └── downloader_truth_test.go    # No false success when a torrent vanishes or qBittorrent is down
└── scenarios/                      # Deterministic, sleep-free scenarios on internal/testkit
```

`tests/scenarios` covers the attempt timeline, process restart, qBittorrent
outage, filesystem results, stalls, lies, cancellation and hanging requests. It
is built on the harness in `internal/testkit` (see `internal/testkit/README.md`).

## Running

```bash
go test ./...                     # everything
go test ./tests/e2e/... -v        # e2e only
go test ./tests/e2e/... -run TestSeerr_FullIntegrationFlow -v
go test -race ./tests/scenarios/...
```

## E2E helpers

`helpers_test.go` provides:

- `MockSeerrClient`: calls ArrGo the way Seerr calls Radarr (`TestConnection`,
  `GetQualityProfiles`, `GetRootFolders`, `RequestMovie`, `TriggerSearch`).
- `SetupTestServer` and `SetupTestServerWithAPIKey`: a configured server with
  mock downloader and indexer, with or without API key auth.
- `MockDownloader` and `MockIndexer`: record downloads and return fixed results.
