-- Which titles each person is in the cast of, by their TMDB ID, so a
-- search that shows the library's titles only (titles shown "library")
-- finds the people in its titles at once instead of reading every title's
-- cast. Kept in step with catalog_titles.details by triggers, as
-- cast_photos (migration 027).
CREATE TABLE title_cast (
    person TEXT NOT NULL,
    key    TEXT NOT NULL,
    PRIMARY KEY (person, key)
) STRICT, WITHOUT ROWID;
CREATE INDEX title_cast_key ON title_cast (key);

INSERT OR IGNORE INTO title_cast (person, key)
    SELECT json_extract(c.value, '$.tmdb'), t.kind || '/tmdb/' || t.tmdb
    FROM catalog_titles t, json_each(t.details, '$.cast') c
    WHERE t.details IS NOT NULL AND json_extract(c.value, '$.tmdb') IS NOT NULL
        AND json_extract(c.value, '$.tmdb') != '';

CREATE TRIGGER title_cast_insert AFTER INSERT ON catalog_titles WHEN NEW.details IS NOT NULL BEGIN
    INSERT OR IGNORE INTO title_cast (person, key)
        SELECT json_extract(c.value, '$.tmdb'), NEW.kind || '/tmdb/' || NEW.tmdb
        FROM json_each(NEW.details, '$.cast') c
        WHERE json_extract(c.value, '$.tmdb') IS NOT NULL AND json_extract(c.value, '$.tmdb') != '';
END;
CREATE TRIGGER title_cast_update AFTER UPDATE OF details ON catalog_titles BEGIN
    DELETE FROM title_cast WHERE key = OLD.kind || '/tmdb/' || OLD.tmdb;
    INSERT OR IGNORE INTO title_cast (person, key)
        SELECT json_extract(c.value, '$.tmdb'), NEW.kind || '/tmdb/' || NEW.tmdb
        FROM json_each(NEW.details, '$.cast') c
        WHERE NEW.details IS NOT NULL
            AND json_extract(c.value, '$.tmdb') IS NOT NULL AND json_extract(c.value, '$.tmdb') != '';
END;
CREATE TRIGGER title_cast_delete AFTER DELETE ON catalog_titles BEGIN
    DELETE FROM title_cast WHERE key = OLD.kind || '/tmdb/' || OLD.tmdb;
END;
