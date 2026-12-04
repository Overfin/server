-- Locked: an admin keeps the account as it is. Its person can't change its
-- password nor delete it (a demo account everyone shares, for one).
ALTER TABLE users ADD COLUMN locked INTEGER NOT NULL DEFAULT 0 CHECK (locked IN (0, 1));
