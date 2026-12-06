# Movie Library Reconciliation

`library.Service` scans only the movies folder set under Settings (`SetRoot`
switches it live, and a scan only judges files inside the current folder). It does not follow symlinks,
move/delete files, or create verified/imported media. A missing imported file
is handed to the movie lifecycle, which may reopen that movie for search.

Each run stores a scan plus immutable observations. Existing imported provenance
is reported as present, missing, or cautiously moved (same basename and size).
New files match only when canonical filename title tokens exactly match configured
movie metadata before its release-year token; zero, multiple, and duplicate
matches stay review evidence. Enabling a probe without a runtime probe marks
files `media_probe_unavailable` and blocks adoption. Missing roots and
permissions create a failed scan without modifying prior facts.

Adoption needs an observation ID and idempotency key. Within its database
transaction it resolves and rechecks the file, extension, containment, current
movie metadata, and configured probe before recording an association in
`library_adoptions`; it never claims availability. Failed scans retry at the
configured cadence. Recovery is also available through an authenticated
`POST /api/admin/library/scan`.
