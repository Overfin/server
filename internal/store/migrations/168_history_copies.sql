-- The history copy from another Jellyfin server is back (migration 155
-- dropped it): accounts there whose history was copied here (the
-- migration feature, SECURITY.md rule 87), each into one Overfin account
-- only. Nothing else about them is kept.
CREATE TABLE history_copies (
    server_id  TEXT NOT NULL,
    user_id    TEXT NOT NULL,
    account_id TEXT NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    copied_at  INTEGER NOT NULL,
    PRIMARY KEY (server_id, user_id)
) STRICT;
