-- The last time a profile really played a title (played_at), apart from
-- last_played_at, which marking it watched by hand sets too. Unmarking a
-- title puts last_played_at back to played_at: a title marked watched by
-- mistake, never played, leaves History; one really played stays there,
-- at its last play (decided 2026-12-10). Titles kept so far can't be told
-- apart: they count as played.
ALTER TABLE profile_titles ADD COLUMN played_at INTEGER;

UPDATE profile_titles SET played_at = last_played_at WHERE last_played_at IS NOT NULL;
