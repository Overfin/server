# Security

Overfin exists to make a home media server safe to put behind a public website.
These rules are the point of the project; a change that breaks one is a bug.
[THREAT_MODEL.md](THREAT_MODEL.md) explains which threat each rule answers.

How to read them: each rule is one promise that can be checked against the
code. When the code does something the promise doesn't cover, on purpose,
it's listed under the rule as an exception. A fact is stated once; other
rules point to it by number. Rules describe what Overfin does today;
what's planned is in [ROADMAP.md](ROADMAP.md).

## Hard rules and settings

Overfin must be easy to run, for anyone from a first-time operator to a
network security expert. So the rules come in two kinds:

- **Hard rules** hold on every server, whatever its settings. No setting
  loosens them. Above all, between servers (rules 94 to 100, 136 to
  140): one badly run server must never be a way into another.
- **Settings** are where the operator's setup decides. Each is listed here
  with what it can be set to. Its default is the safest choice that works
  without extra setup, and changing it only ever affects that operator's
  own server:
  - **HTTPS** (Deployment): Overfin's own certificate, a reverse proxy's,
    or none, for a LAN or a test. Off until configured. Paired servers
    accept one no public authority issued once this server names it
    (rule 99): read at its own address, or set by the operator
    (`site.certificates`).
  - **Cookies** (rule 26) follow HTTPS: `__Host-` and `Secure` with it,
    neither without it, since browsers refuse them there.
  - **Where the gateway runs** (rule 119): beside the backend, always,
    for the LAN or the internet, and optionally one more on another
    machine; its settings are environment variables: its domain, the
    proxies in front of it (rule 126), a remote one's cache size (rule
    128).
  - **What the operator may share or allow**, each off or at its strictest
    by default: copying history from another server (rule 87), apps
    reading totals (rule 85), notices (rule 68), IMDb's datasets
    (rule 115), how many wrong PINs block a profile (rule 34, 3 to 10),
    the password's digit and special
    character (rule 105), and whether a copied setup link signs its person
    in at once (rule 108).
  - **Paired servers on this machine** (rule 136): refused; the operator
    may allow loopback addresses (`federation.allow_loopback`), never
    link-local ones.
  - **Whether this server can be called** by paired servers (rule 140):
    it can, by default; its operator may say it can't (Federation, in the
    control panel), when nothing can connect to it. It then shares
    nothing, and only watches what its peers share with it.

Every rule not named here is a hard rule.

## Rules

### Upstream access

1. Browsers and apps never reach TMDB, ffmpeg or any other service
   through Overfin: Overfin calls them through typed functions, no route
   passes requests through, and the route registrar refuses catch-all
   patterns.
2. An ID, whether a client or an upstream service sent it, must match a
   strict format before it's used, and only such IDs appear in an
   upstream URL's path.
3. Every other client value travels to upstream encoded, in a query or a
   body, checked against a fixed set of values, a range or a pattern;
   free text (a search term) is cut to a fixed length.
4. (Removed, 2026-12-02.) What each profile may see is
   Overfin's decision (rules 41 and 42), and what each profile does is
   Overfin's to keep (rule 58).
5. Each remux or transcode (a delivery, rule 142) is a run of Overfin's
   ffmpeg of its own, in a folder of its own: playbacks never share one.
6. (Removed, 2026-12-02.)
7. (Removed, 2026-12-02.)
8. (Removed with Seerr support, 2026-11-24.) No client ever chooses who
   acts for it upstream.
9. Upstream tokens never reach a browser or an app, stream addresses and
   playlists included. A play's answer and a previews answer carry no
   address at all: the player builds them from the ticket, under this
   server's own stream routes.

### Upstream data

TMDB is a trusted service serving untrusted data: its metadata comes
from the internet. Media files can be written by anyone (rule 141). Paired servers are not trusted at all (rule 94).

10. Overfin fetches no absolute URL found in upstream data. From TMDB it
    takes only image paths in a strict format, fetched from TMDB's own
    image host. A delivery's media playlist, which the Maker writes,
    names its segments by number only (`<n>.mp4`, `-1.mp4` for the
    initialization segment): any other address refuses it.
11. Only files play: a copy is read, and played, only from a file inside a
    library folder that passes rule 78's checks and sniffs to a type
    that is probed (rule 141). `.strm` files never get a copy, so they
    never play.
12. Overfin follows no redirect from any server it calls: TMDB, IMDb, the identity provider, paired servers, the notice webhook.
13. Answers from upstream have size and time limits.
    - Exception: a paired server's media streams must start
      within a minute, then have no limit, so a film is never cut off.
14. HLS playlists are parsed, never searched and replaced. A delivery's
    media playlist keeps only entries matching the segment addresses
    Overfin's Maker writes, and drops tags outside MSFP's media subset; what is left
    passes MSFP's check of a media playlist (media section 3.1), for this
    server's players as for its peers, or the playback is refused. The
    master playlist is Overfin's own (rule 142). A paired server's playlists pass only when every address
    in them is the name of a file of the same stream.
15. Metadata text is served as plain text: markup, control characters and
    bidirectional overrides removed, length capped.
16. Images are decoded and re-encoded, which strips what's embedded in
    them: as JPEG, or PNG for logos and branding. Their size is checked
    before decoding, and oversized ones are refused. SVG, HTML and anything
    that fails to decode are never served. Trickplay sheets are re-encoded
    as JPEG, never resized. A paired server's are re-encoded here too, and
    refused unless each is a JPEG of at most 8 MiB, no larger than a sheet
    of the layout it announced; a layout past 1,000 sheets, or with sheets
    over 4,096 pixels a side, is dropped.
17. Subtitles are served only as WebVTT rebuilt (MSFP video section 6.3),
    in stretches or the whole track (each stretch rebuilt, then the
    whole, within a whole track's bounds), or, for subtitles that
    are pictures (PGS), as each stretch of the track read whole and
    refused unless every part of it is well-formed and within its limits
    (a stretch with no pictures is an empty one, served empty). A paired
    server's are checked again here. Fonts and other attached
    files are never served on their own. Overfin's ffmpeg puts no
    subtitle track inside remuxed and transcoded streams, and Overfin drops
    subtitle entries from playlists. Subtitles are never burned into the
    picture for this server's players; for a paired server's viewer, only
    with the operator's burn-in switch (`federation.burn_in`, off by
    default; no delivery burns any yet, so one asked is refused). DVD and
    DVB subtitle pictures are never served apart, to this server's players
    or to paired servers (whose answers list them as not served apart).
    - Exception: a file played as it is (the file delivery Overfin serves
      from disk) is sent unchanged,
      with the subtitles, attached files and tags inside it; rules 15, 16
      and 77 don't apply to its contents.
18. Of an upstream answer's headers, only these are passed on: a checked
    `Content-Type` (audio or video, otherwise `application/octet-stream`),
    `Content-Length`, `Content-Range` and `Accept-Ranges`. Never
    `Set-Cookie` or `Location`.

### Identity and sessions

19. Identity comes from one of: Overfin's own sign-in (an email and a
    password, rules 101 to 109; the default), or an OpenID Connect provider
    through Overfin's login. A login's answer completes only in the
    browser that started it.
20. Identity headers are never believed, whoever sends them: visitors reach
    the backend through its gateway, their headers with them, so no proxy's
    word for who signs in can be told from a visitor's (forward auth went
    with the one-program Overfin).
21. Routes need an identity unless they're registered as public (rule 55);
    a request without one is refused.
22. The client's address is the one the gateway gives the backend with
    each request (`Overfin-Client-Addr`, over the link or the socket; the
    gateway works it out, behind a trusted proxy too: docs/link-protocol.md
    section 12). The backend reads no forwarded header for it.
    - Exception, stricter only: `X-Forwarded-Proto` is believed from
      anyone, as it can only make that client's cookies stricter.
    - Exception, stricter only: the backend listener's private-address check (rule 129)
      reads forwarded headers from anyone, and refuses if any of them names
      a public address.
23. With an identity provider, only identities in the
    required group get an account, at a limited rate. With Overfin's own
    sign-in, an invitation or an admin decides (rules 90 to 92, 107).
24. With Overfin's own sign-in, every request checks the person behind the
    login: someone disabled or removed is out at once, and a login ends
    after 30 days without use.
25. With Overfin's login (OpenID Connect), each login is checked again with
    the provider every 10 minutes by default, using its refresh token:
    - the required group is checked on every request, against the groups
      last heard of; someone taken out of it is out at the next check;
    - a check whose ID token lists no groups means none; one without an ID
      token can't confirm them, and the login ends within 12 hours;
    - a provider out of reach for an hour fails the login closed;
    - a provider that gives no refresh token gets logins of 12 hours at
      most, never extended.
26. Every cookie is `HttpOnly` and `SameSite=Strict`, and over HTTPS has
    the `__Host-` prefix and is `Secure` (a setting: without HTTPS, browsers
    refuse both). A cookie set without HTTPS is never read over HTTPS, nor
    the reverse, and a site whose address is `https://` always gets HTTPS
    cookies.
    - Exception: the LAN's own plain-http site, beside the backend (rule
      119), has plain-http cookies, its own: they never stand in for the
      HTTPS site's.
    - Exception: with an identity provider, the invitation's cookie is
      `Lax`, so it survives the trip there; it holds only the invitation.
    - Why pages reload once: a Strict cookie doesn't come along with a link
      from elsewhere (an email, a QR code), so `/signin` and `/link`, asked
      that way, answer a page that opens the same address again from the
      site, once.
27. Only same-origin requests are accepted (`Sec-Fetch-Site` `same-origin`,
    or `none` for an address typed in), so other sites and sibling
    subdomains can't act for the user.
    - Exception: top-level GET navigations to the pages people arrive at
      from elsewhere: sign-in, an invitation, a forgotten password, a setup
      link, a screen's code, an identity provider's return. They act on
      nothing but their own code.
    - Exception: GET and HEAD of the site's own pages and files, outside
      `/api/` (rule 93), and the gate a reverse proxy asks.
    - Exception: GET of the server's info (`/api/v1/info`), brand
      (`/api/v1/branding`) and logo (`/api/v1/branding/logo`), which are
      public: a TV's packaged app (webOS's) asks them from a page its
      browser labels cross-site, to check an address is an Overfin server
      and show its logo. Other sites still can't read the answers (rule 28).
    - Exception: stream routes, which check their ticket themselves
      (rules 45, 46).
    - A request without `Sec-Fetch-Site` (older browsers, some TVs' web
      views, apps) passes this check; rule 28 still stops cross-site
      writes.
28. Requests that change something (POST, PUT, PATCH) must be JSON, which
    plain HTML forms can't send; the control panel's image uploads must
    carry an image type instead. Overfin answers no preflight and sends no
    CORS header, so no other site can send JSON or DELETE, nor read an
    answer.
29. After a login or a step-up, people are sent back only to a path on the
    same site, never to an address taken unchecked from the request.
30. Upstream and identity-provider tokens are encrypted at rest, and PINs
    are kept as keyed hashes. Every key derives from one secret key kept
    outside the database, so the database alone opens nothing.
31. These need a fresh login (the password again with Overfin's own
    sign-in; a new login at the provider otherwise): deleting a profile or
    the account, exporting the whole account, changing or removing a PIN,
    changing one's password, switching from a kids profile to a standard
    one (then that profile's PIN too, if it has one; kids to kids needs
    neither).
32. These need a PIN:
    - switching to a PIN-protected profile: that profile's;
    - setting another profile's first PIN, or changing a profile's kind,
      age, categories, libraries or hidden tags: the owner profile's;
    - a standard profile exporting its own data: its own, if it has one.

    A standard profile can set its own first PIN; changing or removing it
    takes the account's fresh login (rule 31).
33. No session ever starts on, or falls back to, a PIN-protected owner
    profile: it has no profile until one is chosen.
34. Each wrong PIN adds a growing delay, a minute at most. After
    `limits.pin_attempts` wrong PINs in a row (3 to 10, default 5), PIN
    entry on that profile is blocked until the owner's fresh login, which
    lifts every block in the account, or until an admin lifts it in the
    control panel. The count starts over 15 minutes after the last wrong
    PIN.

### Authorization

35. Every ID Overfin issues for something of its own (profiles, sessions,
    logins, playbacks, stream tickets, invitations, app keys, pairings…) is
    random, 128 bits at least. Catalog IDs (titles, people) are built from
    TMDB's and name nothing private.
36. Every lookup checks that what's asked for belongs to the caller: to
    their account, or for playbacks and tickets to their profile and
    session; invitations and app keys only to admins.
    - Exception: a download's ticket is its session's, whatever profile
      the session is on (rule 45); a download's reports are its account's,
      from any of its sessions, and are kept for the profile that
      downloaded, never the session's (in kids mode, only that profile's
      own).
    - Exception: a download's play may name another profile of the
      session's account (`profileId`), for an app's downloads to go on
      whoever holds the copy: the download is then that profile's in
      everything (what it may see, rules 41 and 42; its records, rule 58),
      under the account's downloads. It never skips what switching to
      that profile asks (rules 31, 32): from a kids profile or a session
      in kids mode, only its own profile (another of the account answers
      `kids-mode`); a profile with a PIN, only when it is the session's
      own (`pin-required` otherwise). A profile not of the account is not
      found (rule 37). Plays to watch are the session's profile's only.
37. Whatever the caller may not see answers 404, never 403. A 403 only
    means the caller may not do this (an owner-only action, a missing
    step-up or PIN, an account that ended, a cross-site request…).
38. Only the owner profile may: manage profiles and other profiles' PINs;
    set the account's language, tastes and sign-in; delete the account;
    export the whole account; end sessions that aren't using its own
    profile.
39. An image is served only once the active profile may see what it
    belongs to (a library item, a catalog title, a collection), from
    Overfin's caches too, the gateway's included (rule 128). A person's photo goes to any profile: people carry
    no rating, library or tag.
40. A title's age is Overfin's own, from TMDB's ratings, never the media
    server's: its rating in the ratings country when it has one (the
    operator's choice, else the server's country when Overfin reads its
    ratings, else none), else the middle of its ratings elsewhere, each turned into the
    youngest age it allows by a table Overfin ships (ratings that only
    advise parents count as 8). A title with no such age has none.
41. A kids profile sees and wishes for only titles for its age, which the
    owner chooses, everywhere: search, discover, lists, title pages,
    images, playback. A title without an age is hidden from it.
42. The libraries and categories a profile gets (its own and its account
    template's) and the tags hidden from it apply to every profile, and
    Overfin applies them:
    - what can't be placed in a library or a category, like every title no
      library has, is hidden from a profile limited to some, and can't be
      wished for;
    - a title no library has shows to a profile with hidden tags only when
      Overfin already holds its TMDB keywords and none is hidden;
    - a deleted category counts for nothing: a profile limited to it alone
      sees nothing.
43. Counts (`totalCount`) include only what the active profile may see.
44. Play queues are refused.
45. A stream ticket lasts only as long as its playback: it ends when the
    playback stops, when a play that replaces it starts, after 2 minutes
    (twice the progress interval of the play's answer) with neither
    progress nor stream requests, or after 24 hours, and is never renewed. It works only in the
    session, and for the profile, that started it, and is refused when a
    browser says another site asked.
    - A download's ticket (`purpose: download`, MSFP Media's downloads,
      for an app to keep a copy) lasts 24 hours from its play, without
      the idle limit or the pause limit (a conversion's ends once
      nothing has read it for 10 minutes: its run holds a transcode),
      ends at its stop, an
      administrator's or the end of its session or access, and is never
      renewed. It works only in the session that started it, whatever
      profile that session is on since, or none chosen, except in kids
      mode (that profile only), and is refused when a browser says
      another site asked.
    - A previews ticket (`POST /previews`) opens one copy's seek-bar
      previews only, those Overfin made of its file, never a
      stream: given after the profile's access to the copy is checked, it
      lasts 10 minutes, works only in that session and for that profile,
      is refused like a stream ticket when another site asks, and a
      session gets at most 30 a minute.
46. A ticket given to a paired server, for its viewer, belongs to no
    account here. It works only for that server, never for a browser (any
    request saying where it comes from is refused), only while the pairing
    lasts, and lasts like any other. Every ticket is 192 random bits (a
    paired server's, 256: the MSFP engine's), never reused, looked up by
    its hash (so how long a lookup takes says nothing of it), and never
    written to a log.
    - A paired server's download (its ticket 24 hours, without the idle
      rule, its reads paced at the speed cap) or scan (10 minutes, a
      bounded number of bytes) is started only within the download and
      scan limits of its pairing or of its group's pool, which the
      operator sets for each, never for the whole server: none by
      default.

### Limits

47. Streams are limited per account (its account template), and
    playbacks that re-encode video in total (`limits.max_transcodes_total`).
    Downloads are limited per account template apart from streams (at
    once, a day, and each one's speed, its reads paced at it): none by
    default, the operator allows some; a download that converts the video
    counts among the transcodes. A download of a paired server's copy
    counts here as any download, checked before that server is asked,
    and there within the pairing's downloads (rule 46); a refusal of
    that server's says it is that server's.
    A remux, or a delivery converting only the audio, counts as a stream,
    not a transcode. What a delivery makes is checked when it starts
    (rule 142), so one counted as a stream never turns out to re-encode.
48. These are rate-limited: sign-in, registration, forgotten passwords,
    PINs, search, copying history, new accounts, TMDB lookups of titles not
    kept (120 a minute per account), the apps API (120 calls a minute per
    key).
49. When an account reaches its stream limit, its oldest stream stops and
    that device is told why, once the new one has started (refused, the
    new one stops nothing); the operator can choose to refuse the new
    stream instead. With a stream reserved for each profile (a template's
    setting), only the profile's own oldest stream stops. A new playback
    never stops another account's stream: with every transcode taken, one
    that needs a transcode is refused. A download is no stream: it is
    never stopped to make room for one, nor stops one; over the account's
    downloads, a new one is refused.
    - A play that names the playback it replaces (`replaces`: another
      track, copy, delivery or quality) counts as it: the limits are
      checked as if it had ended, and it ends once the new one has
      started; when the new one is refused, it goes on. Only a live
      playback of the same profile (of the same paired server, for
      theirs) is replaced, never a download: any other named is ignored,
      and counts as itself.
50. A transcode stops as soon as its playback stops, its ticket ends or its
    reports go silent; a download's, which reports nothing while its app
    reads at will, when its playback stops or its ticket ends (rule 45).
    Overfin keeps a delivery alive while its playback
    lives (a ping every 30 seconds) and stops it after two minutes with
    neither a segment read nor a ping. Its ffmpeg is paused while far
    ahead of the player. Overfin stops every one left when it starts,
    and deletes what a run that ended without stopping them left in the
    cache.
51. Heavy work runs a few at a time: decoding images, hashing passwords,
    reading subtitles. Caches have byte limits.

### Web hardening

52. The API's and the control panel's answers carry a strict
    Content-Security-Policy, `frame-ancestors 'none'`, `nosniff` and no
    referrer. The site's own policy is the operator's (rule 93), strict by
    default.
53. The API's errors are RFC 9457 problem details with a machine-readable
    `type`; the control panel's and the apps API's are JSON with a `type`
    and a `detail`. Upstream errors become generic answers; their details
    stay in the server's log.
54. Logs never contain tokens, cookies, passwords, PINs or query strings,
    and name users only by a keyed hash of their ID.
55. Only these routes need no identity, and they reveal no software
    version, no upstream server and nothing about anyone. A test fails on
    any other route that needs none.

    | Route | What |
    |---|---|
    | `/api/v1/health`, `/api/v1/info` | whether it's up; what a client needs before signing in |
    | sign-in, invitation, forgotten-password, setup and `/link` pages | with their script, style, logo and check against scripts |
    | sign-in, registration, forgotten-password and setup calls | rules 101 to 109 |
    | the login's start, the provider's return, the login's finish, logout | rule 25 |
    | the gate | rule 93 |
    | `theme.css`, the operator's branding | |
    | a screen's code: its start and its check | rule 116 |
    | `/api/v1/stream/…` | checks its ticket itself (rules 45, 46) |
    | `/api/v1/federation/…` | answers only signed requests of known servers (paired ones; on `group-pair`, members of one of this server's groups holding its request or answer), or a live pairing code (rule 95) |

56. The API's cursors are signed and bound to the query that made them; a
    changed cursor, or one used with another query, is refused.
    - Exception: the apps API's are plain positions in a list the key may
      read whole; federation's pages go by title key.
57. Only admins upload files: branding pictures (4 MB at most, PNG or JPEG,
    kept as PNG) and titles' artwork (10 MB at most). Uploads get rule 16's
    treatment, are made no wider than they're ever shown, and are kept by
    Overfin. An
    artwork upload no edit uses is deleted after an hour. A title's artwork
    goes only to profiles that may see the title.

### Privacy

58. Overfin stores only what it needs:
    - for everyone: sessions and logins (with a device's name), profiles,
      short-lived playback state, encrypted upstream tokens and keys;
    - per profile: what it did with each title (where it stopped, whether
      and how often and when it watched it, its favorites, its track
      choices, series it took out of Continue Watching, films and series
      it said it's not interested in), its playback events (each
      playback's title, the item it played as, when it was last watched,
      how long it played, where a download's viewing began: its History
      page, until it removes them), its watchlist, its
      wishes in its order and which came, PIN failure times, and its
      downloads' playbacks (the title, the copy and its etag, how it was
      served, when it was played, the time of its latest report; for a
      paired server's copy, the pairing and the MSFP engine's ID of the
      playback there, its reports passed on to it), 30 days after each
      play, so what it watched offline still counts;
    - per account: what it said it likes (when the operator asks), and,
      with Overfin's own sign-in, the email, a hash of the password
      (PBKDF2-SHA256, 600,000 rounds), keyed hashes of the links sent or
      copied for it, whether it waits for setup or confirmation, until
      a registration is confirmed, its invitation, sealed, and when each
      of its downloads started (nothing of the profile, title or copy),
      30 days, so a profile deleted gives none of the day's back;
    - for the admin side: invitations, account expiry and limits, labels
      the operator sets, notices sent, screens' codes (hashed), history
      copies (the other server's user ID);
    - for wishes: what the fetcher said of each title and when each
      account last had its turn;
    - for federation: paired servers (address, key, limits, what each
      offers and wants), the titles they hold, the keys of servers no
      longer paired, as hashes, and which title keys of the catalog changed
      when, for 30 days (so paired servers ask only what changed).

    Profile data is deleted with its profile, account data with its
    account.
59. What a profile does is its own: only it sees it (and, for a kids
    profile, the owner, rule 73), it's in its data download (rule 75), and
    it's deleted with it. No control-panel page and no admin route shows
    it.
60. The admin side sees activity only live (Now playing, the downloads
    under way listed apart): kept in memory,
    for a few minutes, within a size limit, never on disk. Names and emails
    from an identity provider are shown live through its connector, never
    stored or passed on.
61. Apps see only what rule 85 allows. The panel's valuation shows scores
    and what makes them up, one person's doings included, never who. The
    site shows only each film's and series' rank (its place by value
    among what the profile may see), never a score or what makes it up.
62. No analytics, no telemetry, no calls home. Overfin contacts only what
    the operator set up: TMDB, IMDb, the identity
    provider, the email server, the notice webhook, paired servers, and
    Let's Encrypt for the gateway's own certificate (`OVERFIN_DOMAIN`).
63. Client addresses are used in memory (limits) and never stored or
    passed on, paired servers included (rule 97).
64. Overfin never sends a browser to a third party, except the identity
    provider, for signing in and out. Images, TMDB's included, and paired
    servers' streams (rule 97) are served by Overfin itself.
65. No answer outside the control panel reveals other people's data or
    activity.
    - Exception: a wish's state may hint that someone else wished for the
      title (rule 72).
66. Deleting an account deletes everything Overfin holds about it.
67. Overfin offers no hooks for extra data collection. Operators who want
    more collect it with their own tools.
68. Notices are off by default. They carry account events only, never what
    anyone watches: an account made, its access ending soon or ended. They
    go by email to the admins, to the webhook the operator sets (http or
    https; signed when the operator makes a key; its address never logged),
    and, before access ends, by email to the person. A notice names the
    account by its label, or by its email with Overfin's own sign-in.
    One notice is on by default: the admins' email when another server asks
    to pair, to join one of this server's groups, or, new in a group, to pair
    with it. It names that server and the group, nothing about people, and
    carries no link; the Notices page turns it off.
69. Overfin has no social features: no relations between people, comments,
    likes or messages. Operators who want them build them in their own
    backend, signing people in with the same identity provider.
70. (Removed, 2026-12-02.)
71. Search words and other personal input travel in request bodies, never
    in the API's addresses.
    - Exception: the site's own search page keeps the words in its address,
      so back and reload work (browser history only; Overfin's log never
      holds query strings, rule 54).
    - Exception: TMDB gets search words in its query (rule 79).
72. No one learns who else wished for a title. A wish's state says what's
    happening to the title (waiting, downloading, not found), never whose
    turn brought it, and a profile sees only one given since its own wish:
    one from before (someone else's wish) shows as waiting. A title's state
    goes with its last wish.
73. Profiles are private from each other; kids profiles are visible to the
    owner. Only the owner gets another profile's limits and preferences;
    the others get what choosing who's watching takes: its name, kind, and
    whether it has a PIN.
74. The owner profile lists and ends all the account's sessions; other
    profiles, only those using them. Ending one ends that device's login
    too.
75. People can download what Overfin holds about them, except secrets
    (tokens, PIN hashes, keys). The owner profile's download covers the
    account, the owner profile and its kids profiles; of the other
    profiles, only their limits and preferences (rule 73), never what
    they did (rule 59). Any other profile's covers only itself. A kids
    profile has no download of its own: it's in the owner's.
76. overfin-web loads nothing from third parties: no fonts, scripts or
    icons from elsewhere.
77. Titles are served without file names, tags (TMDB's keywords), or
    photos' time, place and camera; versions and tracks get no names from
    the server (they'd come from file names): a
    title's copies (MSFP's copy objects) carry facts only, and players
    build their labels from the facts. Chapter
    names come from files: plain text, cut to 64 characters, dropped when
    they look like a file name, an address or a site. No setting changes
    that.
    - Exception: owners see the list of the libraries' tags, to hide some
      from a profile.
78. File paths, server internals and permission flags are never served.
    File paths reach only the backend, for its walk of the libraries, its
    seek-bar previews, its copy index and deliveries (rule 142). A path is
    first resolved to its real path, which must be under one of the folders of
    Overfin's libraries (kept by Overfin, edited in the control panel
    only), and under none of Overfin's own folders, as its settings place
    them (its data, secret key, cache, local socket, pairing, temporary
    files and configuration file; in the image /data, /secrets, /cache,
    /local, /pairing, /tmp, /etc/overfin); the file
    is opened read-only, without following a last link, and checked once
    open to be the regular file that path names. Anything else (a link out
    of the libraries, a folder, a FIFO, a device) is never read. The file
    is read for its fingerprint, previews and headers (rule 141), then
    the path is forgotten: only fingerprints, facts and raw probes without
    paths are kept, and no path is logged. A copy's ID is a keyed hash of
    the file's fingerprint, never of its path. A file
    served from disk is checked first to be the copy's (its fingerprint
    and size), then opened again through these checks at each request, and
    served only while it is the very file the playback started with (its
    real path, size and time); the path stays in that playback's memory
    only. The rest of Overfin never gets one: its index gets a film's file
    and folder names, a series' folder name, and an episode's file name
    (to tell a special by its title), from the walk.
    - Exception, control panel only: Identification shows a film's or a
      series' folder and file names (never the whole path), to tell a title
      matched wrong; Libraries shows each library's folders, and the
      folders the backend can read, to choose them.
79. Overfin asks TMDB, never the browser: what's trending, popular or
    upcoming, titles' details and ratings, search words, titles found by
    IMDb or TheTVDB ID (a search by ID too), and posters from TMDB's image
    server. Nothing about who's
    asking is sent. Without a TMDB token, it asks nothing.
80. No TMDB token is shipped: each server uses its own, kept sealed (or
    given in the environment) and sent only to TMDB, as a bearer header,
    never in an address. TMDB's data is kept five months at most without
    being fetched again, and deleted when the token is removed.

### Administration

81. The control panel is apart from the API: no `/api/v1` route reaches
    it; it has its own routes, guards and sessions. Admins confirm it's
    them every time they sign in to it; a panel session ends after 30
    minutes without use (what the panel asks by itself in the background
    doesn't count) and after 12 hours at most. Admins can't take the admin
    mark from themselves, remove themselves or disable their own account.
82. The panel is the backend's, on its own listener (rule 129), never on
    the site, never through the gateway, whatever sign-in the site uses.
    It signs in with its own login (rule 130), not the site's accounts.
83. (Folded into rules 129 and 130: the panel's own listener and login
    replace its place on the site and its identity provider's group.)
84. Until Overfin is set up, it serves only the setup page, on the
    backend's own listener (rule 129), which answers private addresses
    only: no one-time code is needed. Each step is checked before it's
    saved; the control panel's login is made there (rule 130).
85. Other apps (Overtide…) read under `/apps/`, on the backend's own
    listener with the panel (rule 129), never through the gateway, each with a key an admin made
    for what they ticked (values, watch statistics, in the libraries or
    not, what came and went, wishes to fetch, categories, episode orders),
    shown once, kept as a hash, revocable. What they read:
    - totals per title (plays, viewers, favorites, the day last played),
      one person's included, never who;
    - watch statistics of every title someone watched, times only by the
      day;
    - titles the libraries lack when someone wants them, or when Overfin
      picked them from TMDB's lists;
    - totals for the whole server over the last 90 days (measures): films
      and seasons that arrived, were started, finished, left, wished for
      again afterwards, are in the libraries and were watched; counts only,
      for a key with what came and went (`history`);
    - with the same key, the titles an app plans to remove: Overfin answers
      until when each is held for a last watch (someone keeps it for later
      or is partway through it), never who nor how many; only those people
      see when it leaves.

    - Exception: the fetcher's key (`wishes`, for Overtide) reads the wished
      titles in turn order, never who wished nor how many.

### Code supply

86. No code copied or ported from other projects. Every dependency is
    pinned: Go modules by `go.sum`, GitHub Actions by commit, base images
    by digest.

### Migration

87. Copying history from another Jellyfin server is off until the operator
    names that server. Overfin signs in there with the person's own
    username and password, reads what they watched, where they stopped and
    their favorites, keeps a copy, and signs out; it changes nothing there.
    The password and that server's token are used for that one sign-in,
    never stored or logged. Failed tries are limited per person and per
    username there, and wrong usernames and wrong passwords get the same
    answer. A plain `http://` address is used only on this machine or the
    local network (the password would cross the internet in clear). An
    account there can be copied into one Overfin account only, once (an
    admin can allow another copy), never into a kids profile; deleting
    that Overfin account doesn't free it (a hash of its key is kept).
    Nothing is matched by name or email.

### Features

88. Every feature is built in. No code is loaded into Overfin while it
    runs, and there's no way to plug code of one's own into it.
89. Features built on the internal feature contract (watchlist,
    invitations) get only: routes acting as the calling profile
    (or, on a visitor's route, Overfin setting the visitor's account up);
    control-panel routes under `/admin/api/modules/<name>/`, behind the
    panel's sign-in; a database of their own. Never the admin key, the
    media server, another feature or the core's data. The core tells them
    of deleted profiles and accounts, and they delete what they hold.

### Invitations

90. Invitation links carry 128 random bits; only their SHA-256 is kept,
    and a link is shown to the admin once (or emailed, when they ask).
    Opening one keeps it in a cookie for a day.
91. A single-use invitation lets one person in. With Overfin's own
    sign-in, registering holds a use at once, for 8 days, and for 30 days
    from when the address is confirmed; removing the person gives it back.
    Registering an email that already has an account holds a use the same
    way, for 8 days (rule 101).
    The hold is kept sealed on the person's record, and they get an account
    only with it, whatever their cookies. With an identity provider, the
    use is taken when the account is set up, under the account-creation
    lock. Uses stay counted when the account is deleted.
92. With an identity provider, an invitation decides what an account gets,
    and, when the operator makes accounts invitation-only, whether there's
    one; it never lets in someone the provider or the required group
    refuses. With Overfin's own sign-in, an invitation is the only way in
    for a new email; everyone else is someone an admin added.

### The site

93. The site Overfin serves (overfin-web, or the operator's folder) goes to
    signed-in, allowed visitors only: the gate's check, which a reverse
    proxy can ask too (`/api/v1/gate`). Only GET and HEAD; never a folder
    listing, a name starting with a dot, or anything outside the folder
    (opened with `os.Root`, which links can't escape). Its files get the
    operator's Content-Security-Policy, strict by default.

### Between servers

94. Servers never trust each other by default. Two servers share only once
    paired by hand: one operator gives the other a code (valid 24 hours),
    the other uses it, and the first accepts. Each proves who it is with
    the key exchanged then, never with a web certificate, a name or an
    address alone.
95. Every request and answer between paired servers is signed (Ed25519,
    with a nonce used once, within 5 minutes). Nonces are kept in memory,
    so a request signed before the server started is refused, with no
    allowance for the other's clock. Refusals to servers known
    now or before are signed too, and unsigned ones count as no answer. A
    stranger gets a plain 404. A server's key changes only as rules 137
    and 138 say; its address, as rule 139 says.
96. Each side shares only libraries it offers and the other wants: titles
    by their TMDB keys (episodes with the other IDs TMDB gives them; films
    and series with none), the other episodes a file holds, and each film
    and episode with its copies as MSFP describes them: facts the copy
    index read from the file (its media type, size, length, codecs,
    picture, tracks with their languages and flags, chapters' cleaned
    names), its skip markers, its previews' layout and an etag keyed by
    Overfin's secret; never files, paths, file or track names, or people.
    A copy of several files isn't offered. Every
    ID a server gives a peer (a library's, a version's, a playback's, a
    ticket) is its own, random or a keyed MAC, never one a peer could
    work out from a file or a name. Playing
    stays within the pairing's limits (2 streams and 1 transcode at first,
    the owner's to change). What a paired server sends is cleaned like any
    upstream data (rules 14, 15, 16, 17).
97. A browser never connects to another server: a paired server's title
    plays through the viewer's own server, which asks the other with a
    ticket the browser never sees. The other server sees that server only,
    never the viewer's address, browser or identity; and of that server,
    only its remote gateway when it has one, its own machine's address
    otherwise (rule 132).
    - Every media address is built from a ticket, on both sides: the
      viewer's server builds the paired server's from that server's
      stream root and the ticket its answer gave (the MSFP engine), and
      gives its player a ticket of its own, under its own routes; no
      address an answer holds is ever fetched. A paired server's copies
      reach this server's players as they were sent, under IDs of this
      server's (a keyed MAC of the pairing, the title and the version).
    - A paired server's file is relayed by byte ranges; a read cut there
      goes on under a new playback of the same copy, only while its etag
      is the same. A download of a paired server's copy is relayed the
      same way, under a download ticket of this server's (rule 45), paced
      here at the account template's speed cap and there at the
      pairing's. Its seek-bar previews are fetched only for a copy
      someone opened (during its play, or under a previews ticket of this
      server's, rule 45), never ahead for a library, and re-encoded.
    - What a paired server learns of a viewer is what the play asks: the
      delivery and the codecs chosen tell the kind of device (HEVC with
      the range kept: one that shows HDR), and a player's fallback ladder
      can make several plays for one viewing. Nothing else.
98. A server never acts for another beyond what was shared, and never
    hands one paired server's data to another.
99. Servers pair over `https://` only; a plain `http://` address is
    refused, except with the test setting `federation.test_plain_http`, off by
    default and never for a server in use, which the panel shows. A
    server accepts a peer's certificate when a public
    authority vouches for it, or when the peer named it, by its public
    key's SHA-256, in its latest signed hello. Before any is named, any
    certificate passes for pair and hello only: their answers are checked
    by key and carry nothing secret. Every other call, and the media with
    its ticket, wants a trusted or named one, never just any. A server
    names the certificate its own address serves, read by connecting to
    it, and while it moves its former address's too, until the move ends
    (rule 139); or the ones its operator set. Naming only adds to public trust,
    never removes it; a newer hello replaces what was named.
100. A compromised paired server can't reach the other's data or people.
     It can still make the other store its title list, however long, and
     fetch those titles' details from TMDB.

### Sign-in by email

101. Whether an email has an account is never told: a wrong password and
     an unknown email get the same answer in the same time; asking for a
     forgotten-password email, registering, or asking for a confirmation
     again get the same answer either way (registering an email that has
     an account sends it a note instead). Emails are sent in the
     background, so their sending time tells nothing.
102. Forms anyone can send first solve a check against scripts: a signed
     challenge, used once, within 10 minutes, whose SHA-256 with the answer
     starts with 17 zero bits.
     - Exception: forms that carry an emailed or setup link, a screen's
       secret, or a signed-in person's login.
103. Tries are limited per client address (an IPv6 /64 counting as one)
     and per email, in memory of bounded size. Wrong passwords: 10 per
     email per address, and 100 per email from all addresses together,
     each per 15 minutes. A browser that signed in with that email before
     keeps a device cookie (a random ID signed with the email, a year; it
     names no one and signs no one in): its wrong passwords count by
     themselves, 10 per 15 minutes, outside the 100. So do a signed-in
     person's, confirming it's them, by their login; a login made through
     a screen code counts within the 100 too (a stolen login cookie could
     make many).
     - Exception: guessing from many addresses blocks the email for new
       browsers for 15 minutes.
104. The links Overfin emails carry 256 random bits and work once:
     confirming an address within a day, choosing a new password within an
     hour. A new one replaces the last. Their token travels in the
     address's fragment, so it never reaches a server's log, and is used
     only on a click, so mail scanners opening links use nothing. Only keyed
     hashes of them are kept.
105. Passwords are 10 to 256 characters and, by default, need a digit and a
     special character. The operator can ask for a longer minimum (up to
     64) or drop the digit or the special character, never go below 10.
106. Registering takes an invitation (rule 92), an email server and an
     email only. The confirming link's page shows the address and is where
     the password is chosen; opening the link confirms nothing. An account
     still unconfirmed after a week is deleted.
107. Admins never type anyone's password. Someone an admin adds gets a
     random one nobody knows (256 bits, hashed at once, never shown, logged
     or sent) and a setup link to choose their own, which an admin also
     gives someone who forgot theirs.
     - Exception: `overfin -set-password`, run on the server itself, lets
       the operator set a password.
     - Exception: accounts made earlier with a password an admin typed
       keep it until they choose their own at their first sign-in.
108. A setup link carries 256 random bits, works once within 7 days, voids
     the one before, can be cancelled, keeps its token in the fragment, and
     is kept only as a keyed hash. Its page shows the address it's for,
     without using it up; looking is limited per client address. Choosing
     the password from an emailed one confirms the address. Copied by an
     admin, it doesn't: with an email server, the operator chooses whether
     the person signs in at once and confirms later, or confirms first.
     Someone an admin added is never removed as unconfirmed.
109. A new password ends the person's other logins, and the screen codes
     they confirmed that no screen collected.

### What Overfin runs

110. (Removed, 2026-12-02.)
111. (Removed, 2026-12-02.)
112. (Removed, 2026-12-02.)
113. (Removed, 2026-12-02.)
114. (Removed, 2026-12-02.) Overfin installs nothing:
     everything it runs is in its image.

### Outside data

115. IMDb's free datasets are off until the operator switches them on.
     Then the server downloads three of them, once a day, from IMDb's own
     address only (datasets.imdbws.com): files that are the same for
     everyone, so nothing about the server is sent. It keeps what it uses
     in its own folder, readable by Overfin alone (one file); downloads
     are deleted once that file is made, and a file that can't be read
     whole is never used. Switched off, the folder is deleted at the next
     pass. IMDb's numbers are never shown or served: they only weigh in
     titles' values. The panel says IMDb allows the datasets for personal
     and non-commercial use.

### Signing a screen in with a code

116. A screen that's hard to type on asks for a code, after the check
     against scripts: 8 letters without look-alikes, valid 10 minutes,
     usable once. Only SHA-256 hashes are kept: of the code, and of a
     random secret only that screen holds (in an `HttpOnly` cookie), so
     only that screen collects the sign-in.
117. A signed-in person, on the account's owner profile, enters the code
     at `/link` or scans the screen's QR code (the code in the fragment),
     sees what confirming does, and confirms. The screen gets a login of
     its own on that account, not a fresh one (rule 31), lasting like any
     other, and starting without a profile when the owner's has a PIN.
     Someone told to choose a new password can neither confirm nor
     collect. Codes exist only with Overfin's own sign-in.
118. New codes are limited per address; wrong codes per person and per
     address.

### Gateway and backend

119. Overfin runs as a gateway, the only part the internet reaches, and a
     backend, with Overfin's data and secrets, its control panel and its
     own ffmpeg. Every backend has a gateway beside it, on its machine,
     which reaches it through a unix socket in a volume only the two
     share, open to the backend's user and group only (in the images, the
     one user both run as; installed natively, the gateway has a user of
     its own in the backend's group, and nothing else of the backend's is
     open to that group: its files are its user's only). A backend may also have one remote
     gateway, on another machine: it connects out to it, and that
     connection, the link, is the only way in from another machine. The
     backend opens no port for either.
     - The gateway beside the backend, without a domain or a proxy in
       front, answers only private addresses (as rule 129). With one, its
       plain-http site for the LAN has a port of its own, answering only
       private addresses, without HSTS; its cookies are plain-http ones
       (rule 26), apart from the domain's. Behind a TCP proxy sending the
       PROXY protocol, the requests through it are the internet's: HTTPS
       cookies and HSTS when `site.url` is https (the gateway says so in
       `Overfin-Proxied`, which it drops from visitors).
120. The backend and the gateway pair once, with a one-time code the
     backend makes (160 random bits): each side proves it knows the code,
     bound to both sides' keys, then keeps the other's key and accepts no
     other. A code pairs once (the backend it paired may use it again,
     having lost the answer). A backend has one remote gateway at most:
     pairing another replaces it, and `-unpair` forgets it, the connection
     to it ending within seconds. The gateway
     beside the backend doesn't pair: the socket's volume is its trust.
121. The link is TLS 1.3, each side's Ed25519 key checked against the
     pinned one on every connection, with no certificate authority; over
     it, the gateway asks and the backend answers. It shares the gateway's
     HTTPS port, told apart by its ALPN name: visitors' connections never
     reach the link's code.
122. The gateway refuses a backend of another release before anything
     else, pairing included, and shows visitors the server is being
     updated. Beside its backend, the backend refuses a gateway of another
     release, naming its own, and that gateway does the same.
123. The backend checks every request's session itself, as if the gateway
     weren't there: the gateway never tells the backend who a request
     comes from, the session cookie does. A compromised gateway can only
     pass along what real visitors send, while it lasts.
124. The gateway passes on only the API routes the API specification of
     the same release lists, with their methods, and GET for the site's
     pages; everything else gets a 404 at the gateway: the control panel,
     the setup page, the apps' API, the link's own routes, any route the
     specification doesn't list, and any path not written one way (an
     encoded slash or backslash, a backslash, an empty or dot segment, a
     control character).
125. On the API routes that need a session, the gateway lets through only
     a login cookie with the backend's signature of it (made with the
     backend's link key, which the gateway pinned), and refuses a login the
     backend tells it, over the link, has ended. A visitor without the
     signature gets it from the backend on their next page.
     - Exception: the gateway beside the backend has no key and checks no
       session; the backend does (rule 123), on its own machine.
126. The gateway passes each request's address in a header only it sets:
     from the connection, the PROXY protocol of a TCP proxy named in its
     settings, or the `X-Forwarded-For` of an HTTP proxy named there; it
     drops whatever a visitor sends in its own name. The backend trusts
     that header only on the link and on its socket.
     - Exception: a compromised gateway could lie about addresses; the
       backend's per-account and per-email limits don't depend on them.
127. Nothing personal at the gateway. Its disk holds its key, its
     backend's, its certificates and a cache of images, never anyone's
     account, progress, favorites, wishes, email or pages. Its logs hold
     its own state only: no visitor's address, email or title. What it
     keeps about sessions (its cache's answers, ended logins, per-address
     limits) is in memory only. It holds no secret of Overfin's: no
     secret key, identity provider's secret or federation
     key; its settings are environment variables.
128. The gateway caches only images, which change URL when they change.
     Before serving one from its cache, it asks the backend whether this
     session may have it (the backend runs its usual check, rule 39, and
     answers without the bytes), and keeps the answer five minutes, in
     memory. Every answer kept is forgotten when what a profile may see
     changes, when a login switches profiles, and whenever the backend's
     events stream starts again.
     - Exception: new titles' artwork is fetched ahead into the cache
       without a session; it's served only after the same check.
129. The backend's own listener serves the control panel, the setup page,
     and the apps' API; it answers only private addresses (loopback, link-local, private
     ranges, 100.64.0.0/10, unique-local IPv6) and refuses anything else,
     saying so in its log. Plain http: the LAN or a VPN carries it. Over
     plain http, the panel and the setup page answer only when named by an
     IP address, localhost or the machine's own name: a web page on the
     LAN can't reach them by pointing its own name at the server (DNS
     rebinding).
130. The control panel has its own login: one account, a username and a
     password made on the setup page (or with `-set-panel-password`),
     hashed at the backend, nothing in common with the site's accounts.
     Five wrong tries from an address, or twenty from everyone, within 15
     minutes, and it waits.
131. (Removed, 2026-12-02.)
132. The backend's connections to paired servers (federation's calls,
     their streams) go through its remote gateway when it has one, which
     connects only to an address the backend asked for in the last minute
     and passes the bytes; TLS runs end to end between the backend and the
     other server. The gateway never dials, for its backend, an address
     rule 136 refuses, nor, unless loopback is allowed there, one of its
     own machine's addresses. Paired servers then see that gateway only. Without
     one, they leave from the backend's machine, where the gateway beside
     it is, under the same checks (rule 136).
     The federation key stays at the backend.
133. With an identity provider, its callback reaches the gateway and
     passes over the link; the code exchange, the client secret and the
     provider's tokens stay at the backend.
134. Images from outside (TMDB, uploads, paired servers'
     preview sheets) are decoded on the backend in worker processes, each
     capped at 1 GiB of memory and 30 seconds an image, started with none
     of the backend's environment (no key, no token); a worker that fails,
     or answers other than one image per size asked, is replaced and its
     image refused. A TMDB image refused (none there, or a bad one) is
     not asked for again for a week.
135. When the backend is out of reach or being updated, the gateway says
     so to visitors in its own page, in their language, without naming
     what's behind it.

### Connecting to paired servers

136. Addresses come from paired servers (a code, a pair request, an
     address change, a stream's URL), so every connection made for one
     is checked first, on the gateway's egress (rule 132) as on a single
     Overfin, and when Overfin reads its own certificate (rule 99).
     Overfin never dials, for a peer, loopback, link-local (a cloud's
     metadata service among them), the clouds' metadata services outside
     it (100.100.100.200, 168.63.129.16, fd00:ec2::254), unspecified or
     multicast addresses, IPv4's 0.0.0.0/8 or 240.0.0.0/4, or broadcast.
     An IPv4-mapped IPv6 address counts as its IPv4 one, and so does a
     NAT64 (64:ff9b::/96) or 6to4 (2002::/16) address for the IPv4 one
     it reaches; local-use NAT64 (64:ff9b:1::/48) is refused. Private
     ranges are allowed: paired servers may share a LAN. A name is looked up once per connection,
     every address it gives must pass, and the address dialed is the one
     checked, never looked up again. Redirects are never followed. An
     address of a server that can't be called (rule 140) is never
     dialed at all. One setting loosens this: `federation.allow_loopback`,
     for a peer on the same machine; nothing else refused is ever
     allowed.

### Keys between servers

137. A server's federation key changes only by its operator's action,
     to the next key it made in advance and committed to: only the
     commitment (the next key's SHA-256) travels, in pair, both ways and
     required (a pair request or answer without it is refused, and
     nothing is kept), and in a change of key. A hello never sets nor
     replaces a commitment: there is no trust on first use. The next key's seed is sealed with the secret key like
     the current one, under a context of its own; it leaves the server
     only when the operator exports it from the control panel, and can
     then be deleted from it. Seeds, current, next or old, are never
     logged, nor shown in the panel but on that export. A paired server
     moves to a new key at once only when it matches the commitment it
     holds; without a commitment, only once its operator confirmed the
     new key's fingerprint; any other new key, another server's, a
     forgotten one, or one the peer was known by before, is refused, and
     its operator warned: a retired key never becomes current again. Both
     keys sign the change. The key moved from is still heard 10 minutes,
     unless it was revoked (rule 138). Ending a pairing forgets every key
     the peer had, a change of key waiting for the operator included. The
     server that changed keeps its old key for peers that haven't moved,
     30 days at most, then deletes it: a peer still on it must pair
     again. The IDs peers know a server's things by stay through a
     change of key.
138. A key its server says was stolen (revoked) suspends the peer at
     once: its key is answered nothing but a change of key or another
     revocation, no call is made to it (but the scheduled hello of a
     server that can't be called, of whose answer only a change of key is
     read, rule 140), and its titles are shown to nobody. Only a change to the key it had committed to lifts the
     suspension, and the key revoked is never heard again, not even the
     10 minutes of rule 137; after 30 days without one, the peer is gone,
     and stays suspended. A revocation of a peer's previous key, in those
     10 minutes, stops that key at once and leaves the peer on its
     current one. A revocation is read in a signed request, or in a hello
     answer signed by the key revoked, by any server; it can only stop a
     pairing. An operator whose key was stolen revokes it at every paired
     server, then moves to the next key in the same action when it is
     safe; otherwise the server gets a new key and every pairing ends, to
     be made again with new codes, and for 30 days the key revoked
     answers only the hellos of those servers, with the revocation alone.
     With a peer that speaks no version of MSFP's core this server does,
     only hellos pass, either way.

### Addresses between servers

139. A paired server's stored address changes only once a hello at the
     new address, signed for its host, is answered under the key the
     peer is known by; but for a peer that can't be called (rule 140),
     never connected to, whose address its signed hello names is stored
     at once. The address its signed hello names must have the
     form of a code's (rule 99); one that is only in an unsigned message,
     or in an answer that doesn't verify, is never followed. The
     confirming connection is checked as rule 136 says, and accepts any
     certificate, as hello does (rule 99): the pins named for the old
     address are dropped then, for those the confirming answer names.
     Until then, and when it fails, the old address stays; it is tried
     again at most once an hour, and the operator is warned after a day.
     When this server's own address changes, requests signed for its
     former host are accepted too, 30 days at most, and no longer once
     every peer signs for the new one; never a third host. The new
     address is announced only once this server reaches itself there: a
     hello signed with its own key, checked as rule 136 says, answered
     by the signed 404 it gives its own key alone, over that request's
     nonce; until then its hellos name the former. A move to or
     from an address of a server that can't be called (rule 140) keeps
     no former address, on either side. A stolen key
     can move its server's peers this way, until it is revoked (rule
     138).

### Servers that can't be called

140. A server whose operator says it can't be called (off by default)
     federates under an address that never resolves,
     https://msfp-<26 characters>.invalid, made at random by the server
     once and kept, never a LAN address; it makes no pairing codes (those
     not used yet are withdrawn), names no certificate, and says so in
     every pair and hello it sends or answers. A message saying so under
     any other form of address is refused: a bad body, or an answer as if
     unsigned. Its peers never connect to it, for any call or media; they
     drop what it held for them and show nothing of it. One that says it
     can be called again is connected to by a hello at its address only,
     and called again only once that hello answers under its key (rule
     139). It asks each peer on a schedule (every 20 seconds while that
     operator hasn't accepted, for a day; every 5 minutes paired or
     waiting for its own operator; every hour gone; each give or take a
     fifth), within the peer's limits, and
     holding off as any call does. Its peers' changes of key reach it in
     their signed hello answers, checked as rules 137 and 138 say: a
     revocation only in an answer signed by the key revoked, applied
     before the change of key the same answer carries. The key it names as
     the one it knows its peer by can only pick between that peer's own
     two keys. A peer saying that its calls couldn't connect only puts a
     message on the panel.

### Reading media files

141. The libraries' files are untrusted: anyone with access to the
     folders may have written them. Their headers are read (rule 78) only
     this way: the media type is sniffed from the first bytes, and a type
     the MSFP registry doesn't name, or a playlist or script format (HLS,
     concat, SDP, ffconcat), isn't probed. ffprobe runs in a child process
     given the checked file itself, with the sniffed demuxer forced, the
     file protocol only, bounded probe size and analysis, a time limit
     and an output cap; its JSON is parsed strictly. Only the codec
     records of the video (and AAC) streams are read, never attachments or
     cover art. A copy holds only the facts MSFP lists, each checked
     against its field's form, nothing else from the tags (no title, file
     name or encoder); chapter names are cleaned, and dropped when they
     look like a file name, an address or a site. The raw probe is kept
     for the identifier only, by fingerprint, without the file's name, its
     attachments or any string naming its library folder: never served,
     never logged. ffprobe runs at the lowest priority.
     Stretches of subtitle tracks are read by Overfin too, from the copy's
     file once it's checked to be the copy (its fingerprint and size), or
     from a subtitle file beside it, opened through rule 78's checks like
     the video: a track inside a Matroska file through the file's own
     index, by a reader that checks every size against what holds it and
     against fixed limits (16 MiB for the headers it reads, 64 MiB for the
     index, 4 MiB a block, 16 MiB once inflated, 4 GiB walked, the blocks
     kept within the stretch's output cap) and gives up on anything else;
     anything else by ffmpeg in a child process given the checked file
     itself as a descriptor, the file protocol only, one stream mapped.
     Each stretch covers at most 10 minutes, within a 30-second time limit
     and an output cap, four at once; what comes out is checked again
     before it's served (rule 17). The index is Overfin's own: its walk
     of its libraries' folders reads names, sizes and dates only (file
     events, and a walk now and then), never a file's content; reelid
     identifies the files from their paths and Overfin's own TMDB data.
     A frame of an episode TMDB has no
     picture for is taken the same way: ffmpeg given the checked file
     as a descriptor, the file protocol only, the first video stream,
     one frame at most 1920 pixels wide, within 30 seconds and 10 MiB,
     at the lowest priority, one at a time; the JPEG it makes is decoded
     and encoded again before it's kept (rule 16). Intros, recaps and end
     credits are found the same way (package marks, with reelmark): only
     in files the copy index probed and found a video in, while they're
     still the file probed (its fingerprint), each opened through rule 78's checks
     and handed to reelmark's ffmpeg and ffprobe as the file Overfin holds
     open, read as the type its first bytes say (none known: refused; a
     concat list or playlist posing as a video is never followed), the
     file protocol only, at the lowest priority, one run at a time,
     stopped while anything is being converted;
     what reelmark reads is kept by fingerprint beside the database, never
     a path. What it finds is kept as times and closed kinds only.

### Deliveries

142. A play (MSFP's play request) takes only closed values and registry
     tokens: a delivery, a media type, codecs, a height, a bitrate, a
     number of channels, a range, a track ID; never a path, a URL or an
     argument. This server's players add only a title's ID, a copy's ID
     among the copies the profile may see, a device name (printable ASCII)
     and why the player chose that delivery, a code of a closed list that
     the control panel translates (never the player's text); any other
     member is refused. It never raises the profile's, the server's or the request's
     bitrate cap, nor the stream and transcode limits: a playback is
     counted before anything starts, a transcode only when its video is
     converted. Overfin's Maker builds ffmpeg's arguments itself from
     those closed values only, the copy's stream indexes from Overfin's
     own probe, and the delivery's folder (rule 143). Its input is the
     copy's file, opened through rule 78's checks, checked to be the
     copy's (its fingerprint) and held open for the delivery's life:
     ffmpeg gets it as a descriptor, read as the type its first bytes
     sniff to (rule 141) with the file protocol only, never a path. A
     stacked film's parts (CD1, CD2) are each opened and checked so (each
     sniffing to the first's type, none starting with an ID3 tag) and read
     as one through a list Overfin writes in memory, naming them by their
     descriptors with their lengths; ffmpeg may use only the concat
     demuxer and the parts' own type then. Such a film is converted only,
     never served as a file or copied. It writes the media playlist itself, complete, from the
     copy's length or its keyframes (rule 10). What was
     made is checked against what was asked:
     a stream copied or converted otherwise, another codec, a picture
     smaller or larger than asked, a bitrate above the one asked, tone
     mapping otherwise, another audio stream, more channels, other
     segments. Any difference stops the delivery and refuses the play
     (409); it is never served otherwise. A refusal says why in a closed
     code, never in upstream text. Overfin writes the master playlist
     itself. The file delivery gives a player the copy's bytes as they are,
     with its media type, `Content-Length`, `Content-Range`,
     `Accept-Ranges` and its etag only, one range per request; this
     server's players get it only while the operator's switch "players may
     get the original file" (`limits.original_file`) is on, the default.
     Whoever is given it can save the original through the ticket, more
     often than with the direct play of older versions; a paired server's viewer goes
     by MSFP's file delivery and the pairing's limits. A paired server's
     play goes through the same executor and the same checks, the copy the
     one its catalog gave, its handle the copy index's ID.
143. A delivery's segments are written only under Overfin's cache folder
     (`OVERFIN_CACHE_DIR`, `/cache` in the image), each delivery in a
     folder of its own named by 128 random bits, readable by Overfin
     alone. A segment is served only by its number, within that
     delivery's playlist; the path is Overfin's own. The folder is deleted
     when the delivery stops, and the cache emptied of earlier runs'
     folders at each start.

## Deployment

Advice for operators. These aren't promises of Overfin's: they're what
keeps the promises above meaningful.

- Publish the backend's listener (the panel, the setup page, the apps'
  API) on the LAN or a VPN only, never through the
  reverse proxy that serves the site: it refuses public addresses anyway
  (rule 129).
- HTTPS is recommended for any server reachable from the internet: the
  gateway gets its own certificate with `OVERFIN_DOMAIN` (Let's Encrypt's
  check runs over port 443, so a proxy routing TLS by name in front of it
  works), or a reverse proxy provides it. Behind a proxy, set `site.url`
  (the backend's) to the site's `https://` address, and tell the gateway
  the proxy's address (`OVERFIN_TRUSTED_PROXIES`, or
  `OVERFIN_PROXY_PROTOCOL_FROM` for the PROXY protocol), so the visitor's
  address is the proxy's to give.
  Without HTTPS, everything, passwords and emailed links included, travels
  in clear: keep that to a LAN or a test.
- With Overfin's own sign-in or login, the simplest is for the proxy to
  forward everything to Overfin. A proxy serving the site's pages itself
  can protect them by asking `/api/v1/gate` first.
- On every route, the proxy must remove client-sent forwarded headers
  before adding its own, and must add the client's address to
  `X-Forwarded-For` (rule 22).

## Reporting a vulnerability

Please report it privately, through this repository's **Security** tab
(*Report a vulnerability*), not in a public issue. You'll get an answer, and
credit if you'd like it, once it's fixed.
