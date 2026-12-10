# Other apps: the apps API

Other apps can read some of what Overfin knows, with a key you make for
each in the control panel's **Apps** tab (shown once, revocable), for what
you tick: each title's **value** (the Valuation tab's score, 0 to 100),
its **watch statistics**, whether the libraries have it (**in the
libraries**), **what came and went** (when each film and season arrived
in the libraries and left them), **wishes to fetch** (what people wished
for, in Overfin's turns, for the app that fetches them: `/apps/v1/wishes` in
[api/apps.yaml](../api/apps.yaml)), and **categories and episode orders**
(`/apps/v1/categories` and `/apps/v1/episode-orders`, below). Any key may also ask which Overfin answers (`/apps/v1/server`: its version). Totals per title and for the whole server, never who did what: one
person's viewing counts like anyone's. Apps ask the control
panel's address: the backend's own listener (`http://<the backend>:8081`),
which answers private addresses only; the gateway never passes `/apps/`
on. Each key may make 120 calls a minute, and watch statistics are kept
a minute:

```
GET /apps/v1/titles?inLibrary=true&sort=score&order=asc&limit=100
Authorization: Bearer ofapp_…
```

```json
{"titles": [{"kind": "season", "name": "Game of Thrones", "tmdbId": "1399", "tvdbId": "121361", "imdbId": "tt0944947",
  "season": 2, "score": 41.5, "inLibrary": true,
  "stats": {"plays": 12, "viewers": 3, "favorites": 2, "lastPlayed": "2026-10-20"}}],
 "next": "eyJrIjoibW92aWUvdG1kYi8xIiwibiI6IkFscGhhIiwicCI6MX0", "generatedAt": "…"}
```

One row per film and per season (a season carries its series' IDs), with
the groups the key may read, or those named in `fields` (`score`, `stats`,
`availability`). Filters: `inLibrary`, `kind` (`movie` or `season`),
`list` (`trending` or `popular`: the titles in TMDB's list, in its order
unless `sort` is given, films and series side by side by their place; a
season by its series' place; or `suggestions`: the titles the libraries
lack and that are out (or out within two days), in the order an app
should add them, the most valuable first; never sorted
otherwise; each with the `categories` it fits, by what TMDB says of it, as
`GET /apps/v1/categories` lists them).
Sorting: `sort=score` (keys with the value only) or `name`, `order=asc` or
`desc`; a list (`list=`) without `sort` keeps its own order. Pages of `limit` rows (100 by default, at most 1000); the next one
at `cursor=` what `next` says, unchanged: it names the last title given,
so a list that changes between pages (a title gone, a score moved) skips
or repeats none. An app that frees space (such as Overtide)
asks for the least valuable titles the libraries have, as above; an app
that adds titles (such as Overtide), for `list=suggestions`.

What TMDB says of a series' episodes, for an app that imports them and has
to tell what a file's number means (**categories and episode orders**
ticked; each asks TMDB when Overfin hasn't the answer yet):

```
GET /apps/v1/episode-orders?tmdbId=615
```

Each season's episodes with their air dates, English names and names in the
server's language (`translated`, when it isn't English), and whether another
order on TMDB (DVD, production, digital…) puts other episodes in that
season's places (`rearranged`), with how many episodes those orders put in
the season (`otherSizes`: a release with as many files may follow one of
them). Names in the server's language are its region's, else its
language's (TMDB often names a region's episodes by their number). Each
episode carries its runtime when TMDB knows it. `others` are those other
orders, each with only the seasons it rearranges, numbered as it numbers
them: what a release's number means in each, for whoever chooses by hand.
503 when Overfin has no TMDB token.

When each film and season arrived in the libraries and left them, as
Overfin's index saw it:

```
GET /apps/v1/history?since=2026-05-01T00:00:00Z&event=left
Authorization: Bearer ofapp_…
```

```json
{"events": [{"event": "left", "kind": "season", "tmdbId": "1399", "tvdbId": "121361", "season": 2, "at": "…"}],
 "next": "500"}
```

`event` is `arrived` or `left` (both when left out); pages of `limit`
events (500 by default, at most 1000), the next one at `cursor=` what
`next` says. Overtide uses it not to take a title again soon after it
left.

The older endpoint, for keys made for watch statistics before, still
answers:

```
GET /apps/v1/watch-stats[?since=2026-10-22T00:00:00Z]
Authorization: Bearer ofapp_…
```

```json
{"titles": [{"kind": "series", "tmdbId": "1399", "tvdbId": "121361", "imdbId": "tt0944947",
  "plays": 12, "viewers": 3, "favorites": 2, "lastPlayed": "2026-10-20", "changedAt": "…"}],
 "generatedAt": "…"}
```

`plays` are plays watched, stopped past the copy's final credits or, without them, past 90 % of it (a series adds up its episodes), `viewers`
the accounts that watched some of it, `favorites` the profiles that keep
it as a favorite. Every title someone watched is listed,
and `changedAt` is only the day (midnight UTC). With `since`, only the
titles changed on that day or later.

With **what came and went**, an app that removes titles also reads the
**measures** (`GET /apps/v1/measures`: over the last 90 days, how much of
what arrived was watched, how much of the library, how much of what left
was wished for again), and asks, before removing, which titles should
wait (`POST /apps/v1/departures`): a film, a season or a series someone
keeps for later or is partway through is held a week for a last watch,
and those people see when it leaves. A title is named by its TMDB ID, or
a series or a season by its TVDB ID instead, the season numbered as its
files are (Sonarr's numbering). The answer only says until when.

---

[← Back to the README](../README.md)
