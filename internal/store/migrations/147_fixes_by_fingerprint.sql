-- A title an admin identified by hand stays with its files, by their
-- fingerprints, never with Jellyfin's item (decided 2026-11-29): the same
-- file added again, under a new item, keeps its fix; a file replaced by
-- another is identified afresh.
--
-- title_fixes: the TMDB title chosen for a film or a series. Its files'
-- fingerprints are in title_fix_files (a series', its episodes'; episodes
-- added later join it). item_id is set only while none of the item's
-- files is read yet: the fix waits there, and goes to their fingerprints
-- once the copy index reads one (store.PutCopy).
CREATE TABLE title_fixes (
    id      INTEGER PRIMARY KEY,
    kind    TEXT NOT NULL CHECK (kind IN ('movie', 'series')),
    tmdb    TEXT NOT NULL,
    set_at  INTEGER NOT NULL,
    item_id TEXT REFERENCES catalog_items (id) ON DELETE CASCADE
) STRICT;
CREATE INDEX title_fixes_item ON title_fixes (item_id) WHERE item_id IS NOT NULL;

-- A file's fingerprint (files.Fingerprint) and the fix it carries; kept
-- when the file leaves, for when it comes back.
CREATE TABLE title_fix_files (
    fingerprint TEXT PRIMARY KEY,
    fix_id      INTEGER NOT NULL REFERENCES title_fixes (id) ON DELETE CASCADE
) STRICT;
CREATE INDEX title_fix_files_fix ON title_fix_files (fix_id);

-- The fixes kept by item until now go to their files' fingerprints; one
-- whose files aren't read yet waits by its item. A file in two fixed
-- items (hardlinked twins) keeps the later fix.
INSERT INTO title_fixes (id, kind, tmdb, set_at, item_id)
    SELECT o.rowid, i.kind, o.tmdb, o.set_at, o.item_id
    FROM title_overrides o JOIN catalog_items i ON i.id = o.item_id AND i.kind IN ('movie', 'series');
INSERT OR IGNORE INTO title_fix_files (fingerprint, fix_id)
    SELECT c.fingerprint, f.id FROM title_fixes f JOIN catalog_copies c
        ON c.item_id = f.item_id OR c.item_id IN (SELECT e.id FROM catalog_items e WHERE e.kind = 'episode' AND e.series_id = f.item_id)
    ORDER BY f.set_at DESC, f.id DESC;
UPDATE title_fixes SET item_id = NULL WHERE EXISTS (SELECT 1 FROM title_fix_files ff WHERE ff.fix_id = title_fixes.id);
DROP TABLE title_overrides;
