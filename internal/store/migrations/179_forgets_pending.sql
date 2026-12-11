-- A module that couldn't forget deleted profiles or a deleted account (its
-- database busy, say) is told again by the hourly housekeeping until it
-- does: before, it was only logged, and what it held stayed. IDs only.
CREATE TABLE forgets_pending (
    module      TEXT NOT NULL,
    account_id  TEXT NOT NULL DEFAULT '',
    profile_ids TEXT NOT NULL DEFAULT '[]', -- JSON array
    failed_at   INTEGER NOT NULL
) STRICT;
