-- A profile's theme (light or dark) goes (rule 29): the site is dark only
-- since 2026-12-08, and no client read it.
ALTER TABLE profiles DROP COLUMN theme;
