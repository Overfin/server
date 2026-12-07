-- Names a search looks through, in a full-text index of their three-letter
-- runs (trigrams): TMDB's names, folded (search_name), the names admins
-- gave titles (title_edits), and the films' and series' own names. A
-- search finds there the names holding each of its words of three letters
-- or more, then ranks those alone, where it read every title's names for
-- each search (half a second at 50,000 films). Triggers keep it.
--
-- search_keys says where each indexed name comes from: its rid is the
-- name's row in search_names, an INTEGER PRIMARY KEY, which VACUUM (the
-- backups) keeps as it is, where it may renumber other tables' rows.
CREATE TABLE search_keys (
    rid    INTEGER PRIMARY KEY,
    source TEXT NOT NULL UNIQUE,  -- t/<kind>/<tmdb>, e/<kind>/<tmdb>/<language>, i/<item ID>
    kind   TEXT NOT NULL,
    tmdb   TEXT,                  -- a TMDB name's or an edit's
    item   TEXT                   -- an item's own name's
) STRICT;

CREATE VIRTUAL TABLE search_names USING fts5(name, tokenize = 'trigram');

INSERT INTO search_keys (source, kind, tmdb)
    SELECT 't/' || kind || '/' || tmdb, kind, tmdb FROM catalog_titles WHERE search_name IS NOT NULL;
INSERT INTO search_keys (source, kind, tmdb)
    SELECT 'e/' || kind || '/' || tmdb || '/' || language, kind, tmdb FROM title_edits WHERE field = 'name';
INSERT INTO search_keys (source, kind, item)
    SELECT 'i/' || id, kind, id FROM catalog_items WHERE kind IN ('movie', 'series');
INSERT INTO search_names (rowid, name)
    SELECT k.rid, t.search_name FROM search_keys k JOIN catalog_titles t ON k.source = 't/' || t.kind || '/' || t.tmdb;
INSERT INTO search_names (rowid, name)
    SELECT k.rid, e.folded FROM search_keys k JOIN title_edits e ON k.source = 'e/' || e.kind || '/' || e.tmdb || '/' || e.language
    WHERE e.field = 'name';
INSERT INTO search_names (rowid, name)
    SELECT k.rid, lower(i.name) FROM search_keys k JOIN catalog_items i ON k.source = 'i/' || i.id;

-- TMDB's names.
CREATE TRIGGER search_titles_insert AFTER INSERT ON catalog_titles WHEN NEW.search_name IS NOT NULL
BEGIN
    INSERT INTO search_keys (source, kind, tmdb) VALUES ('t/' || NEW.kind || '/' || NEW.tmdb, NEW.kind, NEW.tmdb);
    INSERT INTO search_names (rowid, name) VALUES ((SELECT rid FROM search_keys WHERE source = 't/' || NEW.kind || '/' || NEW.tmdb), NEW.search_name);
END;
CREATE TRIGGER search_titles_update AFTER UPDATE OF search_name ON catalog_titles WHEN NEW.search_name IS NOT OLD.search_name
BEGIN
    DELETE FROM search_names WHERE rowid = (SELECT rid FROM search_keys WHERE source = 't/' || OLD.kind || '/' || OLD.tmdb);
    DELETE FROM search_keys WHERE source = 't/' || OLD.kind || '/' || OLD.tmdb;
    INSERT INTO search_keys (source, kind, tmdb) SELECT 't/' || NEW.kind || '/' || NEW.tmdb, NEW.kind, NEW.tmdb WHERE NEW.search_name IS NOT NULL;
    INSERT INTO search_names (rowid, name) SELECT rid, NEW.search_name FROM search_keys WHERE source = 't/' || NEW.kind || '/' || NEW.tmdb;
END;
CREATE TRIGGER search_titles_delete AFTER DELETE ON catalog_titles
BEGIN
    DELETE FROM search_names WHERE rowid = (SELECT rid FROM search_keys WHERE source = 't/' || OLD.kind || '/' || OLD.tmdb);
    DELETE FROM search_keys WHERE source = 't/' || OLD.kind || '/' || OLD.tmdb;
END;

-- Names admins gave titles.
CREATE TRIGGER search_edits_insert AFTER INSERT ON title_edits WHEN NEW.field = 'name'
BEGIN
    INSERT INTO search_keys (source, kind, tmdb) VALUES ('e/' || NEW.kind || '/' || NEW.tmdb || '/' || NEW.language, NEW.kind, NEW.tmdb);
    INSERT INTO search_names (rowid, name) VALUES ((SELECT rid FROM search_keys WHERE source = 'e/' || NEW.kind || '/' || NEW.tmdb || '/' || NEW.language), NEW.folded);
END;
CREATE TRIGGER search_edits_update AFTER UPDATE ON title_edits WHEN OLD.field = 'name' OR NEW.field = 'name'
BEGIN
    DELETE FROM search_names WHERE rowid = (SELECT rid FROM search_keys WHERE source = 'e/' || OLD.kind || '/' || OLD.tmdb || '/' || OLD.language);
    DELETE FROM search_keys WHERE source = 'e/' || OLD.kind || '/' || OLD.tmdb || '/' || OLD.language;
    INSERT INTO search_keys (source, kind, tmdb)
        SELECT 'e/' || NEW.kind || '/' || NEW.tmdb || '/' || NEW.language, NEW.kind, NEW.tmdb WHERE NEW.field = 'name';
    INSERT INTO search_names (rowid, name)
        SELECT rid, NEW.folded FROM search_keys WHERE source = 'e/' || NEW.kind || '/' || NEW.tmdb || '/' || NEW.language AND NEW.field = 'name';
END;
CREATE TRIGGER search_edits_delete AFTER DELETE ON title_edits WHEN OLD.field = 'name'
BEGIN
    DELETE FROM search_names WHERE rowid = (SELECT rid FROM search_keys WHERE source = 'e/' || OLD.kind || '/' || OLD.tmdb || '/' || OLD.language);
    DELETE FROM search_keys WHERE source = 'e/' || OLD.kind || '/' || OLD.tmdb || '/' || OLD.language;
END;

-- Films' and series' own names (a pass writes every item again: only
-- when the name or the kind changed).
CREATE TRIGGER search_items_insert AFTER INSERT ON catalog_items WHEN NEW.kind IN ('movie', 'series')
BEGIN
    INSERT INTO search_keys (source, kind, item) VALUES ('i/' || NEW.id, NEW.kind, NEW.id);
    INSERT INTO search_names (rowid, name) VALUES ((SELECT rid FROM search_keys WHERE source = 'i/' || NEW.id), lower(NEW.name));
END;
CREATE TRIGGER search_items_update AFTER UPDATE OF name, kind ON catalog_items
WHEN NEW.name IS NOT OLD.name OR NEW.kind IS NOT OLD.kind
BEGIN
    DELETE FROM search_names WHERE rowid = (SELECT rid FROM search_keys WHERE source = 'i/' || OLD.id);
    DELETE FROM search_keys WHERE source = 'i/' || OLD.id;
    INSERT INTO search_keys (source, kind, item) SELECT 'i/' || NEW.id, NEW.kind, NEW.id WHERE NEW.kind IN ('movie', 'series');
    INSERT INTO search_names (rowid, name) SELECT rid, lower(NEW.name) FROM search_keys WHERE source = 'i/' || NEW.id;
END;
CREATE TRIGGER search_items_delete AFTER DELETE ON catalog_items WHEN OLD.kind IN ('movie', 'series')
BEGIN
    DELETE FROM search_names WHERE rowid = (SELECT rid FROM search_keys WHERE source = 'i/' || OLD.id);
    DELETE FROM search_keys WHERE source = 'i/' || OLD.id;
END;

CREATE INDEX search_keys_title ON search_keys (kind, tmdb) WHERE tmdb IS NOT NULL;
