-- Specials told by their titles: TMDB's specials' names in English (what
-- files are named by), and the keys of the files whose title names a
-- special other than their numbers do.
ALTER TABLE catalog_episodes ADD COLUMN name_en TEXT;

CREATE TABLE special_keys (
    item_id   TEXT PRIMARY KEY,
    title_key TEXT NOT NULL
) STRICT;
