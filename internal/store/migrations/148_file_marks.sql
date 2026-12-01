-- Overfin's own marks (intros, recaps, end credits), found by reelmark, by
-- file fingerprint (files.Fingerprint): basis says what they were found
-- from (a hash of the fingerprints of the season's files compared; a
-- film's, its own), so a file whose season gains a file is marked again.
-- segments: the marks as MSFP copy segments (JSON). failed: reelmark
-- couldn't read the file; tried again after a week, the marks kept
-- before (Intro Skipper's, until then) left in place. The marks go to
-- copy_segments for every version that is this file.
CREATE TABLE file_marks (
    fingerprint TEXT PRIMARY KEY,
    basis       TEXT NOT NULL,
    segments    TEXT NOT NULL,
    failed      INTEGER NOT NULL DEFAULT 0,
    marked_at   INTEGER NOT NULL
) STRICT;
