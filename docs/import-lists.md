# Import lists

Import lists add movies and shows from outside lists on a schedule. Set them up
under **Settings → Lists**.

## List types

| Type | Source | Needs |
|---|---|---|
| Trakt watchlist | none | A connected Trakt account |
| Trakt list | `user/list-slug` from the list URL | A Trakt client ID; private lists need the connected account |
| Trakt popular, Trakt trending | none | A Trakt client ID |
| IMDb list or watchlist | `ls…` (list) or `ur…` (user's watchlist) | A public list. ArrGo reads IMDb's CSV export, which IMDb has restricted before; if a sync reports no export, use the same list on Trakt |
| TMDb list, collection, keyword, company | The number from the TMDb URL | The TMDb API key from setup; collections hold movies only |
| Plex watchlist | none | A Plex token |

### Trakt

ArrGo ships no Trakt app credentials. Create an app at
<https://trakt.tv/oauth/applications> with the redirect URI
`urn:ietf:wg:oauth:2.0:oob`, then paste its client ID and secret into
**Settings → Lists → Trakt account**. **Connect** shows a code: enter it at the
Trakt address shown on the page. ArrGo stores the device code, so a restart
while you approve does not lose the sign-in. ArrGo refreshes the token on its
own.

### Plex

Paste a Plex token into **Settings → Lists → Plex**. ArrGo reads your watchlist
from Plex's discover service.

## Per-list options

- **Media type:** movies or shows. A list only adds titles of that type.
- **Quality profile** and **root folder:** blank or default uses the
  defaults that the add sheet uses.
- **Monitor:** movies are monitored or not monitored. Shows take all, future or
  missing episodes, or not monitored.
- **Search when added:** passed to the add path the same way as Radarr's
  `searchForMovie`. Today ArrGo searches every monitored title anyway, so
  this option has no effect yet.
- **Sync interval:** 15 minutes to 7 days. The default is 6 hours.

## How syncing works

The next sync time is stored for each list, so a restart keeps the schedule.
Lists that came due while ArrGo was down sync within a minute of starting.
A new or edited list syncs right away. **Sync now** runs a list on demand.

Each sync:

1. Fetches the list. IMDb and Plex entries are matched to TMDb by IMDb or TVDB
   ID.
2. Skips excluded titles and titles already in the library. A sync never
   changes a title that is already in the library.
3. Adds the rest through the normal add path.

A list shows its last result: found, added, already in the library, excluded,
and not matched on TMDb, plus the error if the sync failed. When one title
fails to add, the others are still added and the list shows the error.
Deleting a list keeps the titles it added.

## Exclusions

An excluded title is never added by any list. Manage exclusions under
**Settings → Lists → Exclusions**. An exclusion holds a TMDb ID, a TVDB ID or
both, and the same list backs the Radarr/Sonarr-compatible
`/api/v3/exclusions` endpoint.

Removing a show from the library does not exclude it: a list that still holds
the show adds it back on its next sync. Exclude it first, or take it off the
list.
