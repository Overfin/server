-- Downloads' playbacks (MSFP Media playing 6), kept so that their late
-- reports (progress and stop with at, for what was watched offline) count
-- for 30 days after the play, across restarts, then deleted. The ticket
-- is never kept: a restart ends a download under way. Each is the
-- profile's that downloaded (SECURITY.md rule 58): deleted with it, in
-- its data download. title is the item's title key as it played; the
-- copy (its versionId and etag), how it was served (direct or transcode),
-- its length and where its final credits start (0: unknown) say when a
-- report finishes it; last_at is the latest report's at kept for it
-- (NULL: none yet), finished_at the at of the last finished viewing
-- counted (NULL: none), so a stop sent again isn't counted twice.
CREATE TABLE download_plays (
    id          TEXT PRIMARY KEY,
    account_id  TEXT NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    profile_id  TEXT NOT NULL REFERENCES profiles(id) ON DELETE CASCADE,
    title       TEXT NOT NULL,
    item_id     TEXT NOT NULL,
    copy_id     TEXT NOT NULL,
    etag        TEXT NOT NULL,
    method      TEXT NOT NULL CHECK (method IN ('direct', 'transcode')),
    duration_ms INTEGER NOT NULL,
    credits_ms  INTEGER NOT NULL,
    played_at   INTEGER NOT NULL,
    last_at     INTEGER,
    finished_at INTEGER
) STRICT;
CREATE INDEX download_plays_account ON download_plays (account_id, played_at);
CREATE INDEX download_plays_profile ON download_plays (profile_id, played_at);
