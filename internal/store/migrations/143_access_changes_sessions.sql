-- More access changes the gateway's image cache must hear of (migration
-- 107): it keeps its answers per login, so a login switching profiles is
-- one (the kids profile would otherwise get, for a few minutes, what the
-- owner's was allowed); so is a new ratings or server country, which moves
-- every title's age.
CREATE TRIGGER access_changes_session AFTER UPDATE OF active_profile_id ON sessions
WHEN OLD.active_profile_id IS NOT NEW.active_profile_id
BEGIN
    INSERT INTO access_changes (at) VALUES (unixepoch());
    DELETE FROM access_changes WHERE seq < (SELECT max(seq) FROM access_changes);
END;

CREATE TRIGGER access_changes_country AFTER INSERT ON meta
WHEN NEW.name IN ('ratings-country', 'server-country')
BEGIN
    INSERT INTO access_changes (at) VALUES (unixepoch());
    DELETE FROM access_changes WHERE seq < (SELECT max(seq) FROM access_changes);
END;

CREATE TRIGGER access_changes_country_changed AFTER UPDATE ON meta
WHEN NEW.name IN ('ratings-country', 'server-country') AND OLD.value IS NOT NEW.value
BEGIN
    INSERT INTO access_changes (at) VALUES (unixepoch());
    DELETE FROM access_changes WHERE seq < (SELECT max(seq) FROM access_changes);
END;

CREATE TRIGGER access_changes_country_gone AFTER DELETE ON meta
WHEN OLD.name IN ('ratings-country', 'server-country')
BEGIN
    INSERT INTO access_changes (at) VALUES (unixepoch());
    DELETE FROM access_changes WHERE seq < (SELECT max(seq) FROM access_changes);
END;
