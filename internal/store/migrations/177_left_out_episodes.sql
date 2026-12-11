-- An episode a file is that the order an admin chose leaves out is listed
-- at the end of the chosen season holding its own season's number
-- (decided 2026-12-11): showFiles adds it there, marked, and takes it
-- away again with the rest of what it worked out.
ALTER TABLE catalog_episodes ADD COLUMN left_out INTEGER NOT NULL DEFAULT 0;
