-- Overfin's own libraries (leaving Jellyfin, part 1): a name, a kind
-- (films or series) and folders, edited in the control panel only. They
-- were Jellyfin's; Overfin now keeps them, and writes them to its
-- Jellyfin, whose transcoder still has to know the files. Until Overfin
-- reads its libraries itself, a library's ID is its Jellyfin library's
-- (which comes from its name: renamed, it changes, and what names it
-- follows, store.ReplaceLibraryID).
--
-- The libraries the index knew (catalog_libraries, Jellyfin's view of
-- each) are kept: films, series and home videos (as films). Their
-- folders, which that view didn't have, are copied once from Jellyfin
-- at the backend's next start (meta libraries-folders = pending).
CREATE TABLE libraries (
    id       TEXT PRIMARY KEY,
    name     TEXT NOT NULL UNIQUE,
    kind     TEXT NOT NULL CHECK (kind IN ('films', 'series')),
    folders  TEXT NOT NULL, -- a JSON list of folders, as the backend sees them
    position INTEGER NOT NULL
) STRICT;

INSERT INTO libraries (id, name, kind, folders, position)
    SELECT id, json_extract(item, '$.Name'),
        CASE json_extract(item, '$.CollectionType') WHEN 'tvshows' THEN 'series' ELSE 'films' END, '[]', position
    FROM catalog_libraries
    WHERE json_extract(item, '$.CollectionType') IN ('movies', 'tvshows', 'homevideos')
        AND coalesce(json_extract(item, '$.Name'), '') != '';

INSERT INTO meta (name, value) VALUES ('libraries-folders', CAST('pending' AS BLOB))
    ON CONFLICT (name) DO UPDATE SET value = excluded.value;

DROP TABLE catalog_libraries;
