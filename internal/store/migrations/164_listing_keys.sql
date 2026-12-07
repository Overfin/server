-- What listings sort by, kept on the items: the name, the release date and
-- the rating, TMDB's when it has the title, the item's own otherwise. A
-- page sorted so reads it from an index, in order, and stops once full,
-- where it sorted the whole library for each page, reading TMDB's values
-- title by title (half a second for a page at 50,000 films). Triggers
-- keep them: an item written, or its TMDB page.
ALTER TABLE catalog_items ADD COLUMN list_name TEXT;
ALTER TABLE catalog_items ADD COLUMN list_date TEXT;
ALTER TABLE catalog_items ADD COLUMN list_rating REAL;

UPDATE catalog_items SET
    list_name = coalesce((SELECT t.sort_name FROM catalog_titles t WHERE t.kind = catalog_items.kind AND t.tmdb = catalog_items.tmdb), lower(sort_name)),
    list_date = coalesce((SELECT t.release_date FROM catalog_titles t WHERE t.kind = catalog_items.kind AND t.tmdb = catalog_items.tmdb), premiere_date),
    list_rating = coalesce((SELECT t.rating FROM catalog_titles t WHERE t.kind = catalog_items.kind AND t.tmdb = catalog_items.tmdb), community_rating);

CREATE TRIGGER catalog_items_list_insert AFTER INSERT ON catalog_items
BEGIN
    UPDATE catalog_items SET
        list_name = coalesce((SELECT t.sort_name FROM catalog_titles t WHERE t.kind = NEW.kind AND t.tmdb = NEW.tmdb), lower(NEW.sort_name)),
        list_date = coalesce((SELECT t.release_date FROM catalog_titles t WHERE t.kind = NEW.kind AND t.tmdb = NEW.tmdb), NEW.premiere_date),
        list_rating = coalesce((SELECT t.rating FROM catalog_titles t WHERE t.kind = NEW.kind AND t.tmdb = NEW.tmdb), NEW.community_rating)
    WHERE id = NEW.id;
END;

-- Only when what they come from changed: a pass writes every item again.
CREATE TRIGGER catalog_items_list_update AFTER UPDATE OF kind, tmdb, sort_name, premiere_date, community_rating ON catalog_items
WHEN NEW.kind IS NOT OLD.kind OR NEW.tmdb IS NOT OLD.tmdb OR NEW.sort_name IS NOT OLD.sort_name
    OR NEW.premiere_date IS NOT OLD.premiere_date OR NEW.community_rating IS NOT OLD.community_rating
BEGIN
    UPDATE catalog_items SET
        list_name = coalesce((SELECT t.sort_name FROM catalog_titles t WHERE t.kind = NEW.kind AND t.tmdb = NEW.tmdb), lower(NEW.sort_name)),
        list_date = coalesce((SELECT t.release_date FROM catalog_titles t WHERE t.kind = NEW.kind AND t.tmdb = NEW.tmdb), NEW.premiere_date),
        list_rating = coalesce((SELECT t.rating FROM catalog_titles t WHERE t.kind = NEW.kind AND t.tmdb = NEW.tmdb), NEW.community_rating)
    WHERE id = NEW.id;
END;

CREATE TRIGGER catalog_titles_list_insert AFTER INSERT ON catalog_titles
BEGIN
    UPDATE catalog_items SET
        list_name = coalesce(NEW.sort_name, lower(sort_name)),
        list_date = coalesce(NEW.release_date, premiere_date),
        list_rating = coalesce(NEW.rating, community_rating)
    WHERE kind = NEW.kind AND tmdb = NEW.tmdb;
END;

CREATE TRIGGER catalog_titles_list_update AFTER UPDATE OF sort_name, release_date, rating ON catalog_titles
WHEN NEW.sort_name IS NOT OLD.sort_name OR NEW.release_date IS NOT OLD.release_date OR NEW.rating IS NOT OLD.rating
BEGIN
    UPDATE catalog_items SET
        list_name = coalesce(NEW.sort_name, lower(sort_name)),
        list_date = coalesce(NEW.release_date, premiere_date),
        list_rating = coalesce(NEW.rating, community_rating)
    WHERE kind = NEW.kind AND tmdb = NEW.tmdb;
END;

CREATE TRIGGER catalog_titles_list_delete AFTER DELETE ON catalog_titles
BEGIN
    UPDATE catalog_items SET
        list_name = lower(sort_name),
        list_date = premiere_date,
        list_rating = community_rating
    WHERE kind = OLD.kind AND tmdb = OLD.tmdb;
END;

-- Films and series in the orders the site lists them by (a name from A,
-- the newest, the best rated first), what has no value last, then by
-- name and ID, as ListCatalog sorts.
CREATE INDEX catalog_items_by_name ON catalog_items (list_name IS NULL, list_name, sort_name COLLATE NOCASE, id)
    WHERE kind IN ('movie', 'series');
CREATE INDEX catalog_items_by_added ON catalog_items (added_at IS NULL, added_at DESC, sort_name COLLATE NOCASE, id)
    WHERE kind IN ('movie', 'series');
CREATE INDEX catalog_items_by_date ON catalog_items (list_date IS NULL, list_date DESC, sort_name COLLATE NOCASE, id)
    WHERE kind IN ('movie', 'series');
CREATE INDEX catalog_items_by_rating ON catalog_items (list_rating IS NULL, list_rating DESC, sort_name COLLATE NOCASE, id)
    WHERE kind IN ('movie', 'series');
