-- Overfin's own index (leaving Jellyfin, parts 2 and 3): the libraries'
-- files as Overfin's walk finds them, each with the item and version it
-- is in the index. An item's ID is given once and kept: an item stays the
-- same as long as it holds one of its files (by fingerprint) or its
-- folder. Files Jellyfin knew, at the first build, keep the item and the
-- version Jellyfin had given them: nothing that names them changes.
-- Paths stay in Overfin's database, never served nor logged (rule 78).
CREATE TABLE index_files (
    path        TEXT PRIMARY KEY,
    library_id  TEXT NOT NULL,
    title       TEXT NOT NULL,  -- the folder (or loose file) the title is in, in its library folder
    size        INTEGER NOT NULL,
    modified    INTEGER NOT NULL,
    fingerprint TEXT,
    item_id     TEXT NOT NULL,
    source_id   TEXT NOT NULL,
    added_at    INTEGER NOT NULL
) STRICT;
CREATE INDEX index_files_title ON index_files (library_id, title);
CREATE INDEX index_files_item ON index_files (item_id, source_id);
CREATE INDEX index_files_fingerprint ON index_files (fingerprint) WHERE fingerprint IS NOT NULL;

-- Which of Jellyfin's items and versions a file is, and its streams as
-- Jellyfin numbers them: what Jellyfin's transcoder needs until Overfin
-- converts by itself. Kept from Jellyfin's list of files, by path.
CREATE TABLE jellyfin_files (
    path      TEXT PRIMARY KEY,
    item_id   TEXT NOT NULL,
    source_id TEXT NOT NULL,
    file      TEXT NOT NULL   -- JSON: Jellyfin's view of the file (jellyfin.VideoFile, path left out)
) STRICT;
