# Overfin

**Open-Source Self-Hosted Media Server.**

Overfin is a complete streaming service you run yourself: sign-in by email,
profiles, kids limits that hold, wishlists, a fast web app, apps for Android
and LG TVs, and servers that can share their libraries with each other.
It reads your files and converts them for each device itself, with
ffmpeg, on your NVIDIA, Intel or AMD GPU, or the processor.

**Pair your server with your friends' servers**, and their libraries show
on your site beside yours, playable with the sign-in your people already
have: [federation](#federation).

[Why Overfin](docs/why-overfin.md): your media library is more than the files
on your disks.

<p>
  <img src="docs/screenshots/home.jpg" alt="The home page: a slideshow of titles over rows of recommendations" width="72%">
  <img src="docs/screenshots/phone.jpg" alt="The home page on a phone" width="24%">
</p>
<p>
  <img src="docs/screenshots/film.jpg" alt="A film's page: poster, logo, rating, play and list buttons, its cast" width="48%">
  <img src="docs/screenshots/library.jpg" alt="A category: its genres to choose from, recently added, and a row per genre" width="48%">
</p>

## Try it

Try it first on the demo, [demo.overfin.org](https://demo.overfin.org/): sign
in with `demo@overfin.org`, password `Overfin-demo-2026` (an account everyone
shares, put back every night).

Run it on the machine that has your films and series, or can reach them through
a mounted network share. It needs Docker with Compose:

```sh
mkdir overfin && cd overfin
curl -fsSLO https://raw.githubusercontent.com/overfin/server/v0.15.0/deploy/compose.yaml
curl -fsSL -o .env https://raw.githubusercontent.com/overfin/server/v0.15.0/deploy/.env.example
# in compose.yaml, change /srv/media to where your films and series are;
# in .env, set OVERFIN_LAN_ADDRESS to this machine's LAN address, then:
docker compose up -d
```

From your LAN, open `http://<the machine's LAN address>:8081`: a setup
wizard takes it from there, including a free TMDB token, which Overfin
needs for titles' names and pictures (the wizard shows how to get one).
The site is then at `http://<the machine's LAN address>`. The [install guide](docs/install.md) covers HTTPS, reverse
proxies and more media folders.

Overfin runs as two parts: a small **gateway**, the only part the internet
reaches, and a **backend** with your data, the control panel and the converting,
next to your media. Every backend has a gateway beside it, which keeps the
site on your LAN even when the internet is down; another can sit on a VPS,
facing the internet while nothing is opened at home. Nothing worth taking faces the
internet: [how it's built, and why](docs/architecture.md).

## What you get

**For the people watching**

- **Sign in with an email**: no app to install.
- **Profiles**, with PINs, and **kids profiles** that only ever see titles
  for their age.
- **A catalog that looks the part**: artwork from TMDB, cast pages, search,
  trending titles, and wishlists for what you don't have: Overfin takes
  turns between people, and Overtide fetches.
- **Watching in the browser**, phones included: subtitles, audio tracks,
  previews while seeking, skip intro, next episode, and resume on any device.
  The player chooses the copy and how it plays on the device: the file
  itself when it plays as it is, else only what it can't play converted.
- **A page for every episode**, and what each copy holds: its video, audio
  and subtitle languages.
- **Recommendations** per profile, **Not interested** to hide a title, a
  list, favorites, a history of what each profile watched, and their
  language.
- **Your friends' servers' titles** beside yours ([federation](#federation)).

**For you, running it**

- **One compose file** for Overfin, with HTTPS by
  itself when you give it a domain.
- **A control panel**: people and invitations, what's playing, limits per
  account, categories (Films, Anime, Kids…), your GPU, your brand, and
  whether the site shows titles you don't have or the library's alone.
- **Libraries shared with other servers**, paired by hand, with limits per
  pairing ([federation](#federation)).
- **Bring people over** from another Jellyfin, watch history included.
- **Your identity provider** (OpenID Connect) if you have one.
- **An open API**: the official web app uses nothing else, so your own app
  can do everything it does.

[Everything it does, in detail](docs/features.md).

## Federation

Two servers whose operators trust each other can pair, and share
libraries both ways. Federation is [MSFP](https://github.com/msfp-io/msfp-spec),
an open protocol: the other server doesn't have to be Overfin, only to
speak MSFP (today, other Overfin servers do, and Jellyfin with the
[MSFP plugin](https://github.com/C0PT3R/jellyfin-plugin-msfp)).

- **Their titles on your site**, in your menu ("Films (Alex's server)") or
  sorted into your own categories, in search, on title pages. A film you
  both have is one title.
- **Played through your server**: a viewer's browser never reaches the
  other server, which never learns who watches. History, positions, lists
  and kids limits stay on yours.
- **Library by library**: each side offers some and wants some; only what
  one offers and the other wants is shared. Streams, transcodes, bitrate,
  downloads and scans are limited per pairing, by the side that shares.
- **Facts, not files**: each copy goes to the other server as what its
  file holds (picture, codecs, tracks and their languages), never its
  name or path; the viewer's side chooses how it plays, the sharing side
  makes exactly that or says no.
- **Paired by hand**, with a code and fingerprints compared between
  operators, or **in groups**: friends' servers join a group with one
  code each, then pair with every member that accepts. Servers talk over HTTPS only, every request between
  them signed; servers that aren't paired get a 404. Ending a pairing ends it on both sides.

How to pair, and what each side sees: [docs/federation.md](docs/federation.md).

## Where it stands

Overfin started in October 2026. It runs one real server every day, and
that's its only real-world use so far:

- **The browser first**: [Overfin for Android](https://github.com/overfin/android)
  shows a server's site in an app, on phones and on Android TV, and
  [Overfin for webOS](https://github.com/overfin/webos) does on LG TVs (installed in
  Developer Mode, for now); [Overfin for desktop](https://github.com/overfin/desktop), the same
  for computers, is being built (Linux first, then Windows); there's no
  iPhone app, nor one for other TVs, yet.
- **Pre-releases (0.x)**: the API and settings can still change; the
  database migrates itself (back up before updating: [Updating](deploy/README.md#updating)).
- **HTTPS by itself is new**: tested, but not yet run on a real domain.
  Behind a reverse proxy is the well-trodden path.

Try it, read it, build on it; don't rely on it for anything important yet.
What's next is in [ROADMAP.md](ROADMAP.md).

## Security

Every browser is untrusted, and so is every file it reads. Every route
is declared, ffmpeg gets closed values only (never a path or an argument
from a request), images are re-encoded, and nothing is collected for
analytics. The rules are in [SECURITY.md](SECURITY.md), the threats they
answer in [THREAT_MODEL.md](THREAT_MODEL.md). Nobody outside the project
has reviewed them yet.

## Guides

- [Why Overfin](docs/why-overfin.md): what it's built around, and how it
  differs.
- [Installing and running Overfin](docs/install.md): setup, HTTPS, reverse
  proxies, backups.
- [How Overfin is built](docs/architecture.md): the gateway and the
  backend, and why.
- [Sign-in and the control panel](docs/sign-in.md): identity providers,
  where the panel answers, getting back in.
- [Your brand, and your emails](docs/branding-and-emails.md)
- [Notices](docs/notices.md): emails and webhooks about accounts.
- [Moving people over from Jellyfin](docs/moving-from-jellyfin.md)
- [Federation](docs/federation.md): pairing with other servers, sharing
  libraries, limits.
- [Features, in detail](docs/features.md): everything it does, TMDB,
  building your own client.
- [Other apps](docs/apps-api.md): the API Overtide reads.
- [Useful to know](docs/operations.md): checks, reloads, recovery.
- [Development](docs/development.md)

## Build on it

```
browser ──▶ the site (overfin-web, or your own)
   └──▶ /api/v1/*  ──▶  Overfin  ──▶  your files, ffmpeg (private)
```

- **The API**: [api/openapi.yaml](api/openapi.yaml) (endpoints not served
  yet are marked `x-status: planned`).
- **The JavaScript SDK**: [sdk/js](sdk/js), no dependencies, with a player.
- **The official web app**: [overfin-web](https://github.com/overfin/web),
  in Svelte, on the public API only.

## Development

```sh
go test ./...
```

Go, with seven dependencies besides overfin-web; the control panel is a
Svelte app in `frontend/`. How to run it from the sources, and more, is in
[Development](docs/development.md).

## How it's made

Overfin's maintainer defines its product vision, architecture, security model and engineering rules, and retains authority over design decisions. Claude (Anthropic's AI) writes most of the code within those rules. Claude's commits carry a `Co-Authored-By: Claude` trailer. The code is checked by automated tests, linters and the rules in [SECURITY.md](SECURITY.md). It hasn't had an independent security review yet.

## License

Copyright © 2026 The Overfin contributors. Licensed under the [GNU Affero General Public License, version 3](LICENSE) only (AGPL-3.0-only).
overfin-web, which the official build bundles, includes
[hls.js](https://github.com/video-dev/hls.js), unmodified, under the Apache License 2.0.
Each country's languages, and their countries' names, come from
[Unicode CLDR](https://cldr.unicode.org) 49.0.0, under the
[Unicode License v3](https://www.unicode.org/license.txt) (Copyright © 2001–2026
Unicode, Inc.): its notice is in full in `internal/lang/countries.go`.
The backend's image ships [jellyfin-ffmpeg](https://github.com/jellyfin/jellyfin-ffmpeg),
unmodified, under the GPL 3.0: a separate program Overfin runs.

Overfin is an independent project, not affiliated with or endorsed by
TMDB, nor by jellyfin-ffmpeg's makers.
