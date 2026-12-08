-- The genre list's counts, kept: how many of a library's films and series
-- each genre has, and how many across the libraries (library_id ''). The
-- list counted them on every request, reading each item's genres and
-- counting the titles apart (0.44 s at 50,000 films on claude-vm); no
-- index helps, since the work is the join itself (0.31 s at best). Kept
-- here, the list is one read of a few rows.
--
-- catalog_genre_titles holds how many items each title has, per library
-- and across them, so a title counts once however many copies or folders
-- it has: a genre's count moves only when a title's first item arrives or
-- its last one goes. Only films and series TMDB knows are in it, as only
-- those the list counts.
--
-- The counts cover the whole library, so the list reads them only for a
-- request that keeps nothing out: no category, no profile limits, and no
-- paired server holding titles for us (CatalogGenres falls back to
-- counting otherwise).
-- By the title first, the library second: every trigger looks a title's
-- rows up by its kind and TMDB ID, and nothing reads them by library
-- alone. Keyed the other way round, each of a pass's items scanned the
-- whole table.
CREATE TABLE catalog_genre_titles (
    kind       TEXT NOT NULL,
    tmdb       TEXT NOT NULL,
    library_id TEXT NOT NULL,       -- '' : across the libraries
    items      INTEGER NOT NULL,
    PRIMARY KEY (kind, tmdb, library_id)
) STRICT, WITHOUT ROWID;

-- The name is kept as catalog_details_genres has it, with no type, so it
-- compares and groups the same (migration 060).
CREATE TABLE catalog_genre_counts (
    library_id TEXT NOT NULL,
    name       NOT NULL,
    titles     INTEGER NOT NULL,
    PRIMARY KEY (library_id, name)
) WITHOUT ROWID;

INSERT INTO catalog_genre_titles (library_id, kind, tmdb, items)
    SELECT '', kind, tmdb, count(*) FROM catalog_items
    WHERE kind IN ('movie', 'series') AND tmdb IS NOT NULL GROUP BY kind, tmdb;
INSERT INTO catalog_genre_titles (library_id, kind, tmdb, items)
    SELECT library_id, kind, tmdb, count(*) FROM catalog_items
    WHERE kind IN ('movie', 'series') AND tmdb IS NOT NULL AND library_id IS NOT NULL
    GROUP BY library_id, kind, tmdb;

INSERT INTO catalog_genre_counts (library_id, name, titles)
    SELECT t.library_id, g.name, count(*) FROM catalog_genre_titles t
    JOIN catalog_details_genres g ON g.kind = t.kind AND g.tmdb = t.tmdb
    GROUP BY t.library_id, g.name;

-- An item arriving: its title's first in a library brings its genres.
CREATE TRIGGER catalog_genre_counts_item_insert AFTER INSERT ON catalog_items
WHEN NEW.kind IN ('movie', 'series') AND NEW.tmdb IS NOT NULL
BEGIN
    INSERT INTO catalog_genre_titles (library_id, kind, tmdb, items) VALUES ('', NEW.kind, NEW.tmdb, 1)
        ON CONFLICT (kind, tmdb, library_id) DO UPDATE SET items = items + 1;
    INSERT INTO catalog_genre_counts (library_id, name, titles)
        SELECT '', g.name, 1 FROM catalog_details_genres g
        WHERE g.kind = NEW.kind AND g.tmdb = NEW.tmdb
            AND (SELECT items FROM catalog_genre_titles
                WHERE library_id = '' AND kind = NEW.kind AND tmdb = NEW.tmdb) = 1
        ON CONFLICT (library_id, name) DO UPDATE SET titles = titles + 1;
    INSERT INTO catalog_genre_titles (library_id, kind, tmdb, items)
        SELECT NEW.library_id, NEW.kind, NEW.tmdb, 1 WHERE NEW.library_id IS NOT NULL
        ON CONFLICT (kind, tmdb, library_id) DO UPDATE SET items = items + 1;
    INSERT INTO catalog_genre_counts (library_id, name, titles)
        SELECT NEW.library_id, g.name, 1 FROM catalog_details_genres g
        WHERE NEW.library_id IS NOT NULL AND g.kind = NEW.kind AND g.tmdb = NEW.tmdb
            AND (SELECT items FROM catalog_genre_titles
                WHERE library_id = NEW.library_id AND kind = NEW.kind AND tmdb = NEW.tmdb) = 1
        ON CONFLICT (library_id, name) DO UPDATE SET titles = titles + 1;
END;

-- An item going: its title's last in a library takes its genres with it.
CREATE TRIGGER catalog_genre_counts_item_delete AFTER DELETE ON catalog_items
WHEN OLD.kind IN ('movie', 'series') AND OLD.tmdb IS NOT NULL
BEGIN
    UPDATE catalog_genre_titles SET items = items - 1
        WHERE kind = OLD.kind AND tmdb = OLD.tmdb
            AND (library_id = '' OR library_id IS OLD.library_id);
    UPDATE catalog_genre_counts SET titles = titles - 1
        WHERE (library_id, name) IN (
            SELECT t.library_id, g.name FROM catalog_genre_titles t
            JOIN catalog_details_genres g ON g.kind = t.kind AND g.tmdb = t.tmdb
            WHERE t.kind = OLD.kind AND t.tmdb = OLD.tmdb AND t.items <= 0);
    DELETE FROM catalog_genre_counts WHERE titles <= 0;
    DELETE FROM catalog_genre_titles WHERE kind = OLD.kind AND tmdb = OLD.tmdb AND items <= 0;
END;

-- An item matched to another title, or moved to another library: as if the
-- old one went and the new one came.
CREATE TRIGGER catalog_genre_counts_item_update AFTER UPDATE OF kind, tmdb, library_id ON catalog_items
WHEN (NEW.kind IS NOT OLD.kind OR NEW.tmdb IS NOT OLD.tmdb OR NEW.library_id IS NOT OLD.library_id)
    AND (OLD.kind IN ('movie', 'series') OR NEW.kind IN ('movie', 'series'))
BEGIN
    UPDATE catalog_genre_titles SET items = items - 1
        WHERE OLD.kind IN ('movie', 'series') AND OLD.tmdb IS NOT NULL
            AND kind = OLD.kind AND tmdb = OLD.tmdb
            AND (library_id = '' OR library_id IS OLD.library_id);
    UPDATE catalog_genre_counts SET titles = titles - 1
        WHERE (library_id, name) IN (
            SELECT t.library_id, g.name FROM catalog_genre_titles t
            JOIN catalog_details_genres g ON g.kind = t.kind AND g.tmdb = t.tmdb
            WHERE t.kind = OLD.kind AND t.tmdb = OLD.tmdb AND t.items <= 0);
    DELETE FROM catalog_genre_counts WHERE titles <= 0;
    DELETE FROM catalog_genre_titles WHERE kind = OLD.kind AND tmdb = OLD.tmdb AND items <= 0;

    INSERT INTO catalog_genre_titles (library_id, kind, tmdb, items)
        SELECT '', NEW.kind, NEW.tmdb, 1
        WHERE NEW.kind IN ('movie', 'series') AND NEW.tmdb IS NOT NULL
        ON CONFLICT (kind, tmdb, library_id) DO UPDATE SET items = items + 1;
    INSERT INTO catalog_genre_counts (library_id, name, titles)
        SELECT '', g.name, 1 FROM catalog_details_genres g
        WHERE NEW.kind IN ('movie', 'series') AND NEW.tmdb IS NOT NULL
            AND g.kind = NEW.kind AND g.tmdb = NEW.tmdb
            AND (SELECT items FROM catalog_genre_titles
                WHERE library_id = '' AND kind = NEW.kind AND tmdb = NEW.tmdb) = 1
        ON CONFLICT (library_id, name) DO UPDATE SET titles = titles + 1;
    INSERT INTO catalog_genre_titles (library_id, kind, tmdb, items)
        SELECT NEW.library_id, NEW.kind, NEW.tmdb, 1
        WHERE NEW.kind IN ('movie', 'series') AND NEW.tmdb IS NOT NULL AND NEW.library_id IS NOT NULL
        ON CONFLICT (kind, tmdb, library_id) DO UPDATE SET items = items + 1;
    INSERT INTO catalog_genre_counts (library_id, name, titles)
        SELECT NEW.library_id, g.name, 1 FROM catalog_details_genres g
        WHERE NEW.kind IN ('movie', 'series') AND NEW.tmdb IS NOT NULL AND NEW.library_id IS NOT NULL
            AND g.kind = NEW.kind AND g.tmdb = NEW.tmdb
            AND (SELECT items FROM catalog_genre_titles
                WHERE library_id = NEW.library_id AND kind = NEW.kind AND tmdb = NEW.tmdb) = 1
        ON CONFLICT (library_id, name) DO UPDATE SET titles = titles + 1;
END;

-- A title's page: its genres as its details have them, read from the JSON
-- as catalog_details_genres is (migration 060), so the two never disagree
-- whichever trigger runs first.
CREATE TRIGGER catalog_genre_counts_details_insert AFTER INSERT ON catalog_titles
WHEN NEW.details IS NOT NULL
BEGIN
    INSERT INTO catalog_genre_counts (library_id, name, titles)
        SELECT t.library_id, g.value, 1 FROM catalog_genre_titles t, json_each(NEW.details, '$.genres') g
        WHERE t.kind = NEW.kind AND t.tmdb = NEW.tmdb AND g.value IS NOT NULL
        GROUP BY t.library_id, g.value
        ON CONFLICT (library_id, name) DO UPDATE SET titles = titles + 1;
END;

CREATE TRIGGER catalog_genre_counts_details_update AFTER UPDATE OF details ON catalog_titles
BEGIN
    UPDATE catalog_genre_counts SET titles = titles - 1
        WHERE (library_id, name) IN (
            SELECT t.library_id, g.value FROM catalog_genre_titles t, json_each(OLD.details, '$.genres') g
            WHERE OLD.details IS NOT NULL AND t.kind = OLD.kind AND t.tmdb = OLD.tmdb AND g.value IS NOT NULL);
    DELETE FROM catalog_genre_counts WHERE titles <= 0;
    INSERT INTO catalog_genre_counts (library_id, name, titles)
        SELECT t.library_id, g.value, 1 FROM catalog_genre_titles t, json_each(NEW.details, '$.genres') g
        WHERE NEW.details IS NOT NULL AND t.kind = NEW.kind AND t.tmdb = NEW.tmdb AND g.value IS NOT NULL
        GROUP BY t.library_id, g.value
        ON CONFLICT (library_id, name) DO UPDATE SET titles = titles + 1;
END;

CREATE TRIGGER catalog_genre_counts_details_delete AFTER DELETE ON catalog_titles
BEGIN
    UPDATE catalog_genre_counts SET titles = titles - 1
        WHERE (library_id, name) IN (
            SELECT t.library_id, g.value FROM catalog_genre_titles t, json_each(OLD.details, '$.genres') g
            WHERE OLD.details IS NOT NULL AND t.kind = OLD.kind AND t.tmdb = OLD.tmdb AND g.value IS NOT NULL);
    DELETE FROM catalog_genre_counts WHERE titles <= 0;
END;
