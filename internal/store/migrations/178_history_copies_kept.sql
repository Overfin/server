-- One copy per old account outlives the Overfin account it went into
-- (rule 87, decided 2026-12-11): deleting that account kept the old one
-- free to be copied into another. Only a hash of the old account's key
-- (its server's ID and its user ID there) is kept, nothing else.
CREATE TABLE history_copies_kept (
    old_key TEXT PRIMARY KEY
) STRICT;
