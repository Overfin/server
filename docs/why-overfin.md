# Why Overfin

**Your media library is more than the files on your disks.**

Most media servers are built around the files you have. Overfin is built around the films and series you care about, the people who watch them, and the places they can be watched from.

What you have today shouldn't define your entire media experience.

## A library that remembers

Files come and go. Your relationship with a film or series shouldn't.

- **Move, rename or reorganize your files.** History, playback positions, lists, favorites and skip marks stay intact.
- **Remove a film to make room.** Its page remains, along with everything associated with it.
- **Get it back later.** Whether it comes from your own disks or a friend's server, it's the same title as before.

Overfin keeps titles, files, metadata, availability and personal activity independent of one another.

Your library is no longer just an inventory of your storage.

## One title, wherever it lives

Every film and series has its own identity, regardless of how many copies exist or where they are stored.

- **One title, every copy.** Different versions and copies from other servers appear together, not as duplicates.
- **Identification you control.** Overfin identifies your media and presents uncertain matches for review. A correction you make stays corrected.
- **Consistent presentation.** Every title is presented in each person's own language, independently of the files' embedded metadata.
- **Episodes in the order you prefer.** Choose among available episode orders without renaming or reorganizing your files.
- **Discover beyond your disks.** Explore trending, popular and upcoming titles. Add them to your lists, mark them as watched or wish for them. Prefer to show your library's titles only? Discovery can be disabled.

The difference between an available and unavailable title is whether you can play it, not whether it exists.

## Organize your media, not your storage

Your disks shouldn't dictate how your media is presented.

Create categories such as Films, Anime, Kids or French Cinema using rules based on media type, genre, original language, tags, age ratings and libraries.

A title can belong to several categories without being duplicated. A folder can contain different kinds of media without dictating where they appear.

Organize your site the way you want. Organize your storage the way you need.

## Built around people

An account represents access to your server. A profile represents a person.

- **Individual profiles.** Separate histories, recommendations, lists and optional PIN protection, with configurable profile and stream limits per account.
- **Age-appropriate experiences.** Kids profiles are restricted according to your country's age ratings, across discovery, browsing and playback.
- **Fair wishlists.** Wishes are taken in turns between accounts, so nobody fills the queue alone. The app that fetches them never learns who wished for what.

Everyone gets their own experience without needing a separate account.

## Make room for what matters

Storage is finite. Your catalog doesn't have to be.

Overfin evaluates how much each title matters to the people using your server, based on their viewing habits, interests, lists, wishes and other factors you control.

Apps such as [Overtide](https://github.com/Overfin/overtide) use these values to decide what to fetch and what to remove when storage runs low. People watching or keeping a title for later receive advance notice before it leaves.

Your hardware matters, too. Overfin tests your GPU using actual videos from your library, showing which formats it converts and how fast.

Decisions based on your media, your hardware and your people.

## Your friends' servers, part of your own

Pair with a friend's server and their media becomes part of your experience.

Their titles appear alongside yours in categories, search results and title pages. A film available on both servers remains one film.

Playback happens through your own server. Your profiles, history, playback positions and kids limits remain yours. The paired server never learns who is watching.

This is made possible by [MSFP](https://github.com/msfp-io/msfp-spec), the Media Server Federation Protocol.

**An open protocol, not a closed ecosystem.**

Federation isn't limited to Overfin. Any compatible media server can participate, including Jellyfin through its MSFP plugin. [More about federation](federation.md).

## Designed for internet access

Your media server doesn't need to face the internet.

Overfin separates its public-facing gateway from its private backend. An optional lightweight gateway can run on a separate machine or VPS, while your media, private data, administration and transcoding remain at home.

The backend establishes the connection to the remote gateway, eliminating the need for inbound port forwarding.

- **No analytics or tracking.**
- **No central Overfin account.**
- **No mandatory third-party relay.**
- **No paid features or subscription tiers.**

Your server, your data, your infrastructure.

Overfin is free and open-source software, licensed under AGPL-3.0.

## Beyond Overfin

Media servers shouldn't have to belong to the same product ecosystem to communicate with one another.

Through MSFP, Overfin aims to help build an interconnected media ecosystem held together by an open protocol rather than a single application or company.

Overfin is one implementation of that vision, not its boundary.

## Where it stands

Development began in October 2026. Overfin already powers a real, everyday media server, but remains a young, pre-release project.

Explore the [live demo](https://demo.overfin.org/), inspect the [source code](https://github.com/Overfin/server) and experiment with it.

Don't rely on it for anything critical just yet.

---

[← Back to the README](../README.md)
