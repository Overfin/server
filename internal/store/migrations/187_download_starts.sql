-- When each of an account's downloads started (MSFP Media playing 6),
-- apart from its playback's record: the account's downloads of the day
-- (its template's downloads_per_day) are counted here, so that a download
-- stays counted in the day it took when its profile is deleted (its
-- record, the profile's, going with it: SECURITY.md rule 58). Nothing of
-- the profile, the title or the copy; deleted with the account, and with
-- the record past its 30 days. The day's downloads so far come along.
CREATE TABLE download_starts (
    id         TEXT PRIMARY KEY,
    account_id TEXT NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    played_at  INTEGER NOT NULL
) STRICT;
CREATE INDEX download_starts_account ON download_starts (account_id, played_at);
INSERT INTO download_starts (id, account_id, played_at) SELECT id, account_id, played_at FROM download_plays;
