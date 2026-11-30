-- A paired server the operator trusts with profiles that have an age
-- limit (kids profiles): only a trusted one's titles reach them. Off
-- until the operator turns it on (decided 2026-11-29).
ALTER TABLE peers ADD COLUMN trusted INTEGER NOT NULL DEFAULT 0 CHECK (trusted IN (0, 1));
