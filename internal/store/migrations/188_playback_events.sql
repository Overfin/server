-- Each profile's playback events, the History page's lines: one per
-- playback, apart from what the profile did with the title
-- (profile_titles), which marking watched by hand changes and these don't.
-- playback is the playback it is: "stream/" and its first playback's ID
-- (a playback replacing another, another version or track, is the same
-- one), "download/" and a download's playback ID (one event per viewing
-- of it: open until a stop ends that viewing), "" for one brought in (from
-- the last play kept before events were, or a history copied from another
-- server). title is the title key (movie/tmdb/949, an episode's, item/<id>),
-- item_id the library item it played as (NULL: a paired server's copy);
-- start_ms where it began (a download's viewing: how far it moved is how
-- long it played), watched_ms how long it played; it is listed from 15
-- seconds (watched_ms). at is when it was last watched (Unix seconds).
-- Each is the profile's (SECURITY.md rule 58): deleted with it, in its
-- data download, removed by its profile one by one or all at once, and by
-- clearing its history.
CREATE TABLE playback_events (
    id         INTEGER PRIMARY KEY,
    profile_id TEXT NOT NULL REFERENCES profiles(id) ON DELETE CASCADE,
    playback   TEXT NOT NULL,
    open       INTEGER NOT NULL DEFAULT 1 CHECK (open IN (0, 1)),
    title      TEXT NOT NULL,
    item_id    TEXT,
    start_ms   INTEGER NOT NULL DEFAULT 0,
    watched_ms INTEGER NOT NULL DEFAULT 0,
    at         INTEGER NOT NULL
) STRICT;
CREATE INDEX playback_events_profile ON playback_events (profile_id, at, id);
CREATE UNIQUE INDEX playback_events_open ON playback_events (profile_id, playback) WHERE open = 1 AND playback <> '';
CREATE INDEX playback_events_title ON playback_events (title);

-- The plays before events were: each film's and episode's last real play,
-- one event each (decided 2026-12-26: titles marked watched by hand before
-- 2026-12-10, and copied histories, can't be told apart, and come too).
INSERT INTO playback_events (profile_id, playback, open, title, item_id, watched_ms, at)
SELECT profile_id, '', 0, title, item_id, 15000, played_at FROM profile_titles
WHERE played_at > 0
    AND (title LIKE 'movie/%' OR title GLOB 'series/*/*/e*' OR title GLOB 'series/*/*/s*/e*' OR title LIKE 'item/%');
