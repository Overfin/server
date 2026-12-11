-- Specials are told by their titles (store/specials.go), which were read
-- from the season shown: with an order an admin chose, the order's, which
-- may have no specials season or number them otherwise, so a specials
-- file was keyed to the wrong special. TMDB's own specials' names are kept
-- here, by their numbers in TMDB's own order, as fetched; deleted with
-- the seasons when old (PurgeSeasons) and with TMDB's data.
CREATE TABLE own_specials (
    series     TEXT NOT NULL,
    episode    INTEGER NOT NULL,
    tmdb_id    INTEGER NOT NULL,
    name       TEXT NOT NULL,
    name_en    TEXT,
    fetched_at INTEGER NOT NULL,
    PRIMARY KEY (series, episode)
) STRICT;
