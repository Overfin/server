-- Libraries' folders are no longer copied from Jellyfin (migration 149's
-- "pending" note): nothing reads the note any more. A library left with
-- no folders gets them in the control panel.
DELETE FROM meta WHERE name = 'libraries-folders';
