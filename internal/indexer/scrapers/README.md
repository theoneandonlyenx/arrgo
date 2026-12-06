# Torrent Indexer Adapters

ArrGo searches configured torrent indexers. Operators are responsible for
credentials, tracker terms, and applicable law. ArrGo does not bypass
anti-bot protections.

All adapters accept ArrGo `movies` and/or `tv` categories, one-based `page`,
and `limit` (default 20, maximum 100). Results without a BTIH magnet are
discarded. Source-provided title, raw size and bytes, publication time,
verification, tracker, uploader/group, and swarm claims are retained when
available. Negative swarm claims are reported as zero. Duplicate hashes stay
in an adapter result; cross-source equivalence is handled separately.

| Adapter | Categories | Protocol | Credentials | Limits |
| --- | --- | --- | --- | --- |
| BitSearch | `movies`, `tv` | JSON API | Optional API key in `x-api-key` | API category IDs 2/3; source availability varies. |
| TorrentDownload | `movies`, `tv` | RSS | Optional site cookie | Feed evidence can be incomplete; category/page values are advisory feed parameters. |
| EZTV | `tv` | HTML search | None | TV-only. HTML structure and availability can change; no anti-bot bypass is attempted. |
| Torznab | `movies`, `tv` | Torznab XML/RSS | Required API key query parameter | Managed-only. Operator supplies endpoint; ArrGo maps categories to 2000/5000 and page/limit to offset. |
| Nyaa | `tv`, `movies` | RSS | None | Anime only (category `1_0`). The feed has no magnet, so ArrGo builds one from the info hash plus a public tracker list. |

BitSearch, TorrentDownload and Nyaa ship a default endpoint. EZTV and Torznab
have none: set the endpoint in `config.yaml` (EZTV) or the managed-indexer
settings.
