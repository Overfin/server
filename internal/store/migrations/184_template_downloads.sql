-- Downloads for the server's own accounts (MSFP Media playing 6), limited
-- per account template as federation limits them per pairing: how many
-- at once (0: none, the default: the operator turns them on), how many a
-- day (0: no daily cap besides that), and each download's speed cap in
-- kbit/s (0 with downloads allowed: 10,000).
ALTER TABLE account_templates ADD COLUMN max_downloads INTEGER NOT NULL DEFAULT 0
    CHECK (max_downloads BETWEEN 0 AND 100);
ALTER TABLE account_templates ADD COLUMN downloads_per_day INTEGER NOT NULL DEFAULT 0
    CHECK (downloads_per_day BETWEEN 0 AND 10000);
ALTER TABLE account_templates ADD COLUMN download_kbps INTEGER NOT NULL DEFAULT 0
    CHECK (download_kbps BETWEEN 0 AND 1000000);
