-- Seasons' English episode names were kept by episode number, fetched at
-- another time than the season: when TMDB had renumbered its episodes
-- since, a name sat on the wrong episode. They're kept by TMDB's ID of
-- each episode now; those kept before go, fetched again when needed.
UPDATE catalog_episodes SET name_en = NULL WHERE season > 0;
