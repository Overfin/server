-- Files that left the index, kept a week by fingerprint: a file moved to
-- another folder or library (seen gone, then found elsewhere, maybe in
-- another pass) keeps its item and version.
CREATE TABLE index_departed (
    fingerprint TEXT PRIMARY KEY,
    item_id     TEXT NOT NULL,
    source_id   TEXT NOT NULL,
    added_at    INTEGER NOT NULL,
    left_at     INTEGER NOT NULL
) STRICT;
