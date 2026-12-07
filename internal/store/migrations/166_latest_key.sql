-- When each film or series last arrived, as Latest (the site's Recently
-- added) sorts them, kept on the items as migration 164 keeps the other
-- orders: a film's own date or, earlier, when it first arrived (an
-- upgrade, a new copy, doesn't make it new); a series' own or its newest
-- season's or episode's. A page of Latest reads it from an index and
-- stops once full, where it worked it out title by title, then sorted the
-- whole library (0.6 to 0.8 s at 50,000 films). Triggers keep it: an item
-- written or gone (its series' too), a film's arrival recorded.
ALTER TABLE catalog_items ADD COLUMN list_latest INTEGER;

UPDATE catalog_items SET list_latest = coalesce(max(coalesce(min(added_at, (SELECT max(h.at) FROM title_history h WHERE h.kind = 'movie' AND h.event = 'arrived' AND h.tmdb = catalog_items.tmdb AND catalog_items.kind = 'movie')), added_at), (SELECT max(e.added_at) FROM catalog_items e WHERE e.series_id = catalog_items.id)), coalesce(min(added_at, (SELECT max(h.at) FROM title_history h WHERE h.kind = 'movie' AND h.event = 'arrived' AND h.tmdb = catalog_items.tmdb AND catalog_items.kind = 'movie')), added_at), (SELECT max(e.added_at) FROM catalog_items e WHERE e.series_id = catalog_items.id));

CREATE TRIGGER catalog_items_latest_insert AFTER INSERT ON catalog_items
BEGIN
    UPDATE catalog_items SET list_latest = coalesce(max(coalesce(min(added_at, (SELECT max(h.at) FROM title_history h WHERE h.kind = 'movie' AND h.event = 'arrived' AND h.tmdb = catalog_items.tmdb AND catalog_items.kind = 'movie')), added_at), (SELECT max(e.added_at) FROM catalog_items e WHERE e.series_id = catalog_items.id)), coalesce(min(added_at, (SELECT max(h.at) FROM title_history h WHERE h.kind = 'movie' AND h.event = 'arrived' AND h.tmdb = catalog_items.tmdb AND catalog_items.kind = 'movie')), added_at), (SELECT max(e.added_at) FROM catalog_items e WHERE e.series_id = catalog_items.id))
    WHERE id IN (NEW.id, NEW.series_id);
END;

CREATE TRIGGER catalog_items_latest_update AFTER UPDATE OF added_at, tmdb, kind, series_id ON catalog_items
WHEN NEW.added_at IS NOT OLD.added_at OR NEW.tmdb IS NOT OLD.tmdb OR NEW.kind IS NOT OLD.kind OR NEW.series_id IS NOT OLD.series_id
BEGIN
    UPDATE catalog_items SET list_latest = coalesce(max(coalesce(min(added_at, (SELECT max(h.at) FROM title_history h WHERE h.kind = 'movie' AND h.event = 'arrived' AND h.tmdb = catalog_items.tmdb AND catalog_items.kind = 'movie')), added_at), (SELECT max(e.added_at) FROM catalog_items e WHERE e.series_id = catalog_items.id)), coalesce(min(added_at, (SELECT max(h.at) FROM title_history h WHERE h.kind = 'movie' AND h.event = 'arrived' AND h.tmdb = catalog_items.tmdb AND catalog_items.kind = 'movie')), added_at), (SELECT max(e.added_at) FROM catalog_items e WHERE e.series_id = catalog_items.id))
    WHERE id IN (NEW.id, NEW.series_id, OLD.series_id);
END;

CREATE TRIGGER catalog_items_latest_delete AFTER DELETE ON catalog_items WHEN OLD.series_id IS NOT NULL
BEGIN
    UPDATE catalog_items SET list_latest = coalesce(max(coalesce(min(added_at, (SELECT max(h.at) FROM title_history h WHERE h.kind = 'movie' AND h.event = 'arrived' AND h.tmdb = catalog_items.tmdb AND catalog_items.kind = 'movie')), added_at), (SELECT max(e.added_at) FROM catalog_items e WHERE e.series_id = catalog_items.id)), coalesce(min(added_at, (SELECT max(h.at) FROM title_history h WHERE h.kind = 'movie' AND h.event = 'arrived' AND h.tmdb = catalog_items.tmdb AND catalog_items.kind = 'movie')), added_at), (SELECT max(e.added_at) FROM catalog_items e WHERE e.series_id = catalog_items.id))
    WHERE id = OLD.series_id;
END;

CREATE TRIGGER title_history_latest_insert AFTER INSERT ON title_history
WHEN NEW.kind = 'movie' AND NEW.event = 'arrived'
BEGIN
    UPDATE catalog_items SET list_latest = coalesce(max(coalesce(min(added_at, (SELECT max(h.at) FROM title_history h WHERE h.kind = 'movie' AND h.event = 'arrived' AND h.tmdb = catalog_items.tmdb AND catalog_items.kind = 'movie')), added_at), (SELECT max(e.added_at) FROM catalog_items e WHERE e.series_id = catalog_items.id)), coalesce(min(added_at, (SELECT max(h.at) FROM title_history h WHERE h.kind = 'movie' AND h.event = 'arrived' AND h.tmdb = catalog_items.tmdb AND catalog_items.kind = 'movie')), added_at), (SELECT max(e.added_at) FROM catalog_items e WHERE e.series_id = catalog_items.id))
    WHERE kind = 'movie' AND tmdb = NEW.tmdb;
END;

CREATE TRIGGER title_history_latest_update AFTER UPDATE ON title_history
WHEN 'movie' IN (OLD.kind, NEW.kind)
BEGIN
    UPDATE catalog_items SET list_latest = coalesce(max(coalesce(min(added_at, (SELECT max(h.at) FROM title_history h WHERE h.kind = 'movie' AND h.event = 'arrived' AND h.tmdb = catalog_items.tmdb AND catalog_items.kind = 'movie')), added_at), (SELECT max(e.added_at) FROM catalog_items e WHERE e.series_id = catalog_items.id)), coalesce(min(added_at, (SELECT max(h.at) FROM title_history h WHERE h.kind = 'movie' AND h.event = 'arrived' AND h.tmdb = catalog_items.tmdb AND catalog_items.kind = 'movie')), added_at), (SELECT max(e.added_at) FROM catalog_items e WHERE e.series_id = catalog_items.id))
    WHERE kind = 'movie' AND tmdb IN (OLD.tmdb, NEW.tmdb);
END;

CREATE TRIGGER title_history_latest_delete AFTER DELETE ON title_history
WHEN OLD.kind = 'movie' AND OLD.event = 'arrived'
BEGIN
    UPDATE catalog_items SET list_latest = coalesce(max(coalesce(min(added_at, (SELECT max(h.at) FROM title_history h WHERE h.kind = 'movie' AND h.event = 'arrived' AND h.tmdb = catalog_items.tmdb AND catalog_items.kind = 'movie')), added_at), (SELECT max(e.added_at) FROM catalog_items e WHERE e.series_id = catalog_items.id)), coalesce(min(added_at, (SELECT max(h.at) FROM title_history h WHERE h.kind = 'movie' AND h.event = 'arrived' AND h.tmdb = catalog_items.tmdb AND catalog_items.kind = 'movie')), added_at), (SELECT max(e.added_at) FROM catalog_items e WHERE e.series_id = catalog_items.id))
    WHERE kind = 'movie' AND tmdb = OLD.tmdb;
END;

-- Films and series, the latest first, then by name and ID, as ListCatalog
-- sorts.
CREATE INDEX catalog_items_by_latest ON catalog_items (list_latest IS NULL, list_latest DESC, sort_name COLLATE NOCASE, id)
    WHERE kind IN ('movie', 'series');
