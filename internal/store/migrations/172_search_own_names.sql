-- A film's or series' own name (one TMDB doesn't know is found by it) is
-- searched folded as queries are (store.Fold: accents dropped, every
-- letter lower case), where SQLite's lower() left accents and lowered
-- A to Z only: "Les Pêcheurs du Québec" or "ÉCOLE" couldn't be found,
-- typed as they are. Go writes the folded name (search_own); its Go
-- migration fills it for the items here, which the update trigger
-- indexes again.
ALTER TABLE catalog_items ADD COLUMN search_own TEXT;

DROP TRIGGER search_items_insert;
DROP TRIGGER search_items_update;
CREATE TRIGGER search_items_insert AFTER INSERT ON catalog_items WHEN NEW.kind IN ('movie', 'series')
BEGIN
    INSERT INTO search_keys (source, kind, item) VALUES ('i/' || NEW.id, NEW.kind, NEW.id);
    INSERT INTO search_names (rowid, name) VALUES ((SELECT rid FROM search_keys WHERE source = 'i/' || NEW.id),
        coalesce(NEW.search_own, lower(NEW.name)));
END;
CREATE TRIGGER search_items_update AFTER UPDATE OF name, kind, search_own ON catalog_items
WHEN NEW.name IS NOT OLD.name OR NEW.kind IS NOT OLD.kind OR NEW.search_own IS NOT OLD.search_own
BEGIN
    DELETE FROM search_names WHERE rowid = (SELECT rid FROM search_keys WHERE source = 'i/' || OLD.id);
    DELETE FROM search_keys WHERE source = 'i/' || OLD.id;
    INSERT INTO search_keys (source, kind, item) SELECT 'i/' || NEW.id, NEW.kind, NEW.id WHERE NEW.kind IN ('movie', 'series');
    INSERT INTO search_names (rowid, name) SELECT rid, coalesce(NEW.search_own, lower(NEW.name)) FROM search_keys WHERE source = 'i/' || NEW.id;
END;
