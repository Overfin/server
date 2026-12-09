-- 170 again, for the library's titles: the titles keeper's pass goes by
-- artwork_fetched, not details_at. Each one is dated 121 days back: older
-- than catalog.TitlesFresh (120 days), so fetched again at the next pass,
-- younger than catalog.Kept (150 days), so its artwork stays meanwhile
-- (PurgeArtwork). The rows stay: a title's logo and text-free poster are
-- kept only for a title they name.
UPDATE artwork_fetched SET fetched_at = min(fetched_at, CAST(strftime('%s', 'now') AS INTEGER) - 121 * 86400);
