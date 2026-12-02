-- Overfin no longer runs Jellyfin (leaving Jellyfin, part 3): what it
-- kept of its Jellyfin goes. Its view of the files, its address, the key
-- Overfin made there (sealed), the server's ID, and whether access to it
-- was open; the service account's leftovers too.
DROP TABLE IF EXISTS jellyfin_files;
DELETE FROM meta WHERE name IN ('jellyfin-url', 'jellyfin-key', 'jellyfin-id', 'jellyfin-access', 'service-account', 'service-token');
