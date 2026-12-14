# Features

## Everything Overfin does

**For the people watching**

- **Signing in with their email** and a password. No app to install.
- **Profiles**, each with its own history and an optional PIN. **Kids
  profiles** see only titles for their age, which the account's owner
  sets: a title's age comes from TMDB's ratings, those of the ratings
  country first, else the middle of other countries'. The ratings country
  is the one you choose in the panel (Server, TMDB), else the server's
  country (Server, Languages) when Overfin reads ratings there; otherwise
  there is none, and every title gets the middle of its countries'
  ratings. Everything else is
  hidden everywhere, not just greyed out, and can't be played. The owner
  can also keep any profile to some categories or libraries, or hide tags
  from it.
- **A catalog that looks the part**: posters, logos and backdrops from
  TMDB, cast pages, users' scores, search (by name, or by a title's IMDb,
  TMDB or TheTVDB ID or a link to its page there), trending and upcoming
  titles. A title your libraries don't have can be wished for (Wishlists,
  below).
- **Watching in the browser**: played as is whenever the browser can,
  subtitles, audio tracks, quality choice, seek previews, skipping intros
  and credits (found by Overfin in each video file, recaps too), the
  next episode lined up, and picking up where they left off on any device.
- **Their language**: each account picks its language among those you
  offer (the site, titles' names and synopses, emails). The site itself is
  always dark.
- **A page for every episode**: its picture, rating, guests and crew, the
  episodes before and after, its season's row; and, for films and
  episodes, what each copy holds (its video, audio and subtitle
  languages).
- **Each title's rank on the server**, among films or among series, from
  Overfin's valuation (Valuation, in the control panel), on its page.
- **Not interested**: a profile hides a title from its recommendations,
  and takes it back on the title's page.
- **Recommendations** for each profile on the home page, from what it
  watches and what its account said it likes, and **similar titles** on
  each title's page. Children's content shows in a profile's
  recommendations only when it's a kids profile or chose it ("Content for
  children").
- **Continue watching, a list and favorites (each with a page of its
  own), and watched marks** per profile, and **a history**: each film and
  episode the profile played or marked watched, the latest first, with its
  date (unmarking one marked by mistake takes it out again); and the
  right to download what's kept about them, or delete it.
- **Their account's limits**, spelled out with their profiles: how many
  profiles, how many streams at once, and how profiles share them.
- **Moving with the keyboard or a remote**: once something has the focus,
  the arrows go from item to item. On a TV, the player takes a remote's
  keys and the site drops its costly effects, and a screen that's hard to
  type on signs in with a code confirmed from a phone
  ([Sign-in](sign-in.md#signing-a-tv-in-with-a-code)). On Android TV,
  [Overfin for Android](https://github.com/overfin/android) shows the site
  in an app, and on LG TVs [Overfin for webOS](https://github.com/overfin/webos)
  does; on other TVs, there's no app yet: this is for a TV's browser,
  when it passes its remote's keys to the page (not all do).

**Across servers**

- **Federation**: pair your server with friends' servers (Overfin, or
  Jellyfin with the MSFP plugin), by hand with a one-time code or through
  a group of friends' servers, and share libraries both ways, each side choosing
  what it offers and what it wants. Their titles show on your site in
  your menu or your categories, with search and title pages; they play
  through your server, which keeps everything personal and never lets the
  other server learn who watches. Streams, transcodes and bitrate are
  limited per pairing. How it works: [Federation](federation.md).

**For you, running it**

- **Overfin in one compose file**, converting video itself with ffmpeg,
  on an NVIDIA, Intel or AMD GPU, or the processor. HTTPS
  by itself (Let's Encrypt) when you give it a domain, behind your own
  reverse proxy, or plain http on a LAN. The LAN keeps a site of its own
  when the internet is down, and a second gateway can face the internet
  from a VPS while nothing is opened at home.
- **A setup wizard**, one step at a time: the default language, TMDB,
  the control panel's own login, and you, the site's first admin.
- **Categories** of your own (Films, Series, Anime, Kids…), made from
  rules (films or series, genres, original language, library, tags, for
  ages up to, except other categories), each in the site's menu with its
  page, and on the home page if you like; the libraries can leave the
  menu. A template, or an account's owner, can keep profiles to some
  categories. A category others leave out can't be deleted while they
  do: they'd show its titles.
- **A control panel**: what's playing now and what's downloading (and
  stopping it), people and their accounts, notices (an account made,
  access ending, by email or webhook), invitations, templates (how many streams and profiles an
  account gets, whether each profile keeps a stream of its own, the
  categories its profiles see, and downloads for watching offline in an
  app: how many at once and a day, and their speed, none until you allow
  some; a paired server's titles are downloaded too, when that server
  allows downloads to yours), limits, the server's country and its
  languages (each country's official languages, from Unicode CLDR, in
  a language TMDB has: Canada offers English and French, Switzerland
  German, French and Italian;
  those offered before stay until you turn them off), libraries, the GPU that converts videos (tested on your own files),
  seek-bar previews (off by default: they take time and disk space; Overfin makes them itself, kept by file, so a file moved keeps them), email, which titles the site shows (Server, TMDB, Titles shown: all, released, watchable at home, or None, the library's titles only), each title's metadata (how it's matched, its texts and artwork), what each title is
  worth to your server (Valuation).
- **Bringing people over** from another Jellyfin, their watch history
  included, with their old username and password, once. Nothing changes on
  that server ([how](moving-from-jellyfin.md)).
- **Your own identity provider** instead of Overfin's sign-in, if you have
  one: OpenID Connect (Authentik, Pocket ID…).
- **An API** for your own apps, and a key-protected one for tools such as
  Overtide: each title's value, from the weights you set (Valuation), its
  watch totals, and what to add next.

```
browser ──▶ the site (overfin-web, or your own)
   └──▶ /api/v1/*  ──▶  Overfin  ──▶  your files, ffmpeg (private)
                          │
                          └──▶  its own sign-in, or your identity provider
```

Every app, official or not, talks to Overfin through the same public,
documented API, so a site or an app of your own can do everything the
official ones do, with total freedom on looks and feel. This repository is
the server; [overfin-web](https://github.com/overfin/web) is its web app,
and [Overfin for Android](https://github.com/overfin/android) and
[Overfin for webOS](https://github.com/overfin/webos) show it in an app;
[Overfin for desktop](https://github.com/overfin/desktop), being built, will on computers.

## What's missing

The main gaps (details in [ROADMAP.md](../ROADMAP.md)):

- An iPhone app, apps for TVs other than Android TV and LG's, a desktop
  app ([Overfin for desktop](https://github.com/overfin/desktop) is being built: Linux
  first, then Windows), and a sign-in for native apps. On Android phones and Android TV,
  [Overfin for Android](https://github.com/overfin/android) shows a
  server's site in an app, and on LG TVs [Overfin for webOS](https://github.com/overfin/webos)
  does.
- Emails beyond accounts and federation (confirming an address, a new
  password, invitations, notices about accounts, pairing codes and
  pairing requests are there).
- SDKs other than JavaScript.

The API specification also describes endpoints that aren't served yet; they
are marked `x-status: planned`.

## Building your own client

- **The API**, specified in [api/openapi.yaml](../api/openapi.yaml), with its
  conventions at the top. Errors are typed problem details.
- **The JavaScript SDK**, [sdk/js](../sdk/js): one ES module, no dependencies,
  TypeScript types, and a player that handles progress, recovery and
  takeovers.
- **overfin-web**, in
  [its own repository](https://github.com/overfin/web): Overfin's own
  web app, in Svelte and TypeScript on the SDK, bundled by the official
  build and served by default. It's what the real server runs, and it uses
  nothing but the public API, like any client.

## Security, in short

Overfin treats every browser as untrusted, and every file it reads as
untrusted input. Among its rules: every route is declared (no
passthrough), ffmpeg gets closed values only (never a path or an argument
from a request), Overfin decides itself what each profile may see, images are
re-encoded, nothing is collected for analytics, and between Overfin servers
([federation](federation.md)) nothing is ever trusted by default. The
control panel answers private addresses only (your LAN, a VPN), never the
internet.

The rules are in [SECURITY.md](../SECURITY.md), the threats they answer in
[THREAT_MODEL.md](../THREAT_MODEL.md). Remember they haven't been reviewed by
anyone outside the project yet.

## The features one by one, and TMDB
Everything is built in and always on; some features need something
first, as the table says.

| Feature | Offers | |
| --- | --- | --- |
| Library | Browsing, images | Always on |
| Playback | Watching, subtitles, limits | Always on |
| Watchlist | Each profile's watchlist | Always on |
| Invitations | Invitations and invite templates | Always on |
| Catalog | The library's index, matched to TMDB by Overfin | Always on |
| Discovery | Trending, popular and upcoming titles, from TMDB | With a TMDB token, unless the panel shows the library's titles only; kids profiles see what their age allows |
| Wishlists | Each profile's films and seasons to get, taken in turns account by account | When the operator sends wishes to Overtide, unless the panel shows the library's titles only |
| History import | People bring their history from another Jellyfin server, once | When the operator names that server (People, Registration) |
| Leaving soon | A title someone keeps for later or is partway through waits a week before an app (Overtide) removes it; those people see when it leaves, and a Last chance row on Home | With an app that removes titles and asks first |

Everything people see about a title, its text and its images, comes from
TMDB, in each account's language. For that, Overfin needs **your own TMDB
token** (TMDB's "API Read Access Token": free, and the setup wizard says
how to get one), given in the wizard, the control panel (Server, TMDB) or
`OVERFIN_TMDB_TOKEN`. No token is shipped with Overfin: each server uses
its own. For now, Overfin can't do without one: titles show with no name
or picture, Home stays empty, there's no discovery, and kids profiles see
nothing, since titles' ages come from TMDB's ratings.

Overfin matches each film and series to TMDB itself: an ID written in its
folder or file name (`[tmdbid-…]`, `[imdbid-…]`, `[tvdbid-…]`) or in an
`.nfo` file first, else TMDB searched by its name and year and the closest
taken, by its length or its seasons and its audio's language too. What it
isn't sure of waits in the control panel's Metadata, with why and the
other candidates.

Overfin asks TMDB by itself, by title, never saying who's asking; browsers
never contact TMDB. It keeps TMDB's data as its terms allow (five months at
most), and overfin-web shows TMDB's attribution. The pictures of the
titles your libraries have, and of those in Discover's lists while
they're in them, are kept on disk ahead of time, in `artwork/`
next to the database, at every size the apps are served, so browsing the
library never waits for TMDB or for a picture to be resized. They're made
in the background, one at a time: with a large library, the first start
takes hours to make them all, and the sizes take room on disk besides the
originals (they can always be made again, so backups can skip them). The
others (a person's, a title found by search) are fetched when first
shown. TMDB's free API is for non-commercial
use: a site that charges for access needs TMDB's commercial terms.

IMDb's ratings can count in titles' values instead of TMDB's (Valuation,
"Ratings from IMDb", off by default): they come from far more votes, and
each season gets its own, from its episodes', matched by the IMDb IDs
TMDB gives (never by numbers: sites number episodes in different orders).
Overfin then downloads IMDb's free datasets once a day (about 300 MB),
keeps what it uses in one file of about 135 MB in `imdb/` next to the
database, and deletes the downloads. TMDB gives films' and series' IMDb IDs with their pages;
an episode's takes one request of its own, asked once, a tenth of a
second apart (a first pass over a large library takes a while). Titles
IMDb doesn't have keep TMDB's rating, and a season most of whose
episodes aren't matched yet takes its series'. IMDb allows its datasets
for personal and non-commercial use only. Switched off, the folder is
deleted.

Trending, popular and the suggestions Overfin makes for wishes and for
Overtide leave out titles in a language the server doesn't offer (fr-CA
counts as French) that have fewer than 500 votes on TMDB: those are
mostly popular where their language is spoken, a streaming service's
regional series or a local hit, while titles that crossed borders have
far more. A title whose language TMDB doesn't give stays. Upcoming isn't
filtered, nor is anything the library already has.

Wishes go where you choose (Features, Wishes): nowhere (no wishlist is
offered), or to Overtide, which fetches them in Overfin's turns and never
learns who wished for what. Overfin itself never contacts Radarr or Sonarr.


---

[← Back to the README](../README.md)
