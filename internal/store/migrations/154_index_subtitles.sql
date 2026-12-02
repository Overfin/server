-- The subtitle files beside each video, as reelid reads their names
-- (language, forced, for the hearing impaired, default), kept with the
-- video in the index: Overfin's own list of them, no longer Jellyfin's.
ALTER TABLE index_files ADD COLUMN subtitles TEXT;
