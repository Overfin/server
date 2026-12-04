-- Columns named for Jellyfin hold Overfin's own data: a film's or a
-- series' TMDB ID as Overfin's match gave it, and a copy's map from MSFP's
-- track IDs to its file's stream indexes. Matches are all Overfin's: their
-- source goes.
ALTER TABLE catalog_items RENAME COLUMN jellyfin_tmdb TO matched_tmdb;
ALTER TABLE catalog_copies RENAME COLUMN jellyfin_streams TO track_streams;
ALTER TABLE title_matches DROP COLUMN source;

-- Jellyfin's image tags and its name of a film's picture: nothing writes
-- them since Overfin left Jellyfin.
ALTER TABLE catalog_items DROP COLUMN primary_tag;
ALTER TABLE catalog_items DROP COLUMN backdrop_tag;
ALTER TABLE catalog_items DROP COLUMN thumb_tag;
ALTER TABLE catalog_items DROP COLUMN video;

-- A paired server's library is typed as Overfin types its own (films,
-- series), no longer as a Jellyfin collection type.
UPDATE peer_wants SET kind = CASE kind WHEN 'movies' THEN 'films' WHEN 'tvshows' THEN 'series' ELSE '' END WHERE kind <> '';
