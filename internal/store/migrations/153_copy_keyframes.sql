-- Each file's video keyframes (milliseconds, delta-encoded varints), by
-- fingerprint, read once from its index (Matroska's Cues): where a remux
-- can cut its segments, for Overfin's own transcoder. An empty list is a
-- file whose keyframes can't be read that way (not Matroska, no index).
CREATE TABLE copy_keyframes (
    fingerprint TEXT PRIMARY KEY,
    times       BLOB NOT NULL,
    read_at     INTEGER NOT NULL
) STRICT;
