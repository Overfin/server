-- The history import from another Jellyfin server is gone (the migration
-- module): its switch and settings leave the features, and what it noted
-- of the copies made goes. What was copied stays in the profiles.
UPDATE meta SET value = CAST(json_set(CAST(value AS TEXT), '$.plugins.enable',
    json((SELECT json_group_array(e.value) FROM json_each(CAST(meta.value AS TEXT), '$.plugins.enable') e WHERE e.value <> 'migration')))
    AS BLOB)
WHERE name = 'features' AND json_type(CAST(value AS TEXT), '$.plugins.enable') = 'array';
UPDATE meta SET value = CAST(json_remove(CAST(value AS TEXT), '$.modules.migration') AS BLOB)
WHERE name = 'features' AND json_type(CAST(value AS TEXT), '$.modules.migration') IS NOT NULL;
DROP TABLE IF EXISTS history_copies;
