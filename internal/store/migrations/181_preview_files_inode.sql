-- A file replaced by another of the same size and modification time kept
-- the old one's fingerprint (night 2026-12-10): each version's fingerprint
-- now also keeps the file's inode and change time (nanoseconds), which a
-- replacement can't keep. Rows from before have zeros: their next look
-- fills them in without fingerprinting again.
ALTER TABLE preview_files ADD COLUMN inode INTEGER NOT NULL DEFAULT 0;
ALTER TABLE preview_files ADD COLUMN changed INTEGER NOT NULL DEFAULT 0;
