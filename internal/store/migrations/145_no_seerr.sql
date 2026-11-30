-- Seerr support is removed (2026-11-24): TMDB, with the operator's own
-- token, is the only source of titles, lists and ratings, and wishes go to
-- Overtide or nowhere. What Overfin kept for Seerr goes.

-- The accounts' Seerr users and the requests made there before wishlists.
DROP TABLE requests;
DROP TABLE seerr_users;

-- The states Seerr gave wished titles (requested, or followed through its
-- request there), and every state when wishes went to Seerr: those wishes
-- are waiting again. Then each title's Seerr request, and the wishes sent
-- there a day.
DELETE FROM wish_states WHERE state = 'requested' OR seerr_request IS NOT NULL
    OR (SELECT CAST(value AS TEXT) FROM meta WHERE name = 'wishes-to') = 'seerr';
ALTER TABLE wish_states DROP COLUMN seerr_request;
DROP TABLE wish_sends;

-- Seerr's media status of each title (TMDB has none).
ALTER TABLE catalog_titles DROP COLUMN status;

-- Seerr's address and API key, the Seerr user wishes went as, where wishes
-- went last (to tell a change of fetcher), and the mark of the requests'
-- copy onto wishlists.
DELETE FROM meta WHERE name IN ('seerr-url', 'seerr-key', 'seerr-wish-user', 'wishes-to', 'requests-copied');

-- Wishes that went to Seerr go nowhere, and the wishes a day for Seerr go.
UPDATE meta SET value = CAST(json_set(CAST(value AS TEXT), '$.wishes.to', '') AS BLOB)
    WHERE name = 'features' AND json_extract(CAST(value AS TEXT), '$.wishes.to') = 'seerr';
UPDATE meta SET value = CAST(json_remove(CAST(value AS TEXT), '$.wishes.perDay') AS BLOB)
    WHERE name = 'features' AND json_type(CAST(value AS TEXT), '$.wishes.perDay') IS NOT NULL;
