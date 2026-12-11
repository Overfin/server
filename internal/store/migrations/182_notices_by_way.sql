-- Notices: the admins' email and the webhook recorded apart (night
-- 2026-12-10). With both on and email not set up yet, the webhook's
-- "expiring" and "expired" were recorded as sent, so the admins never got
-- them once email was. The webhook's are now 'expiring-hook' and
-- 'expired-hook'; what was recorded counts for both, so nothing is sent
-- twice.
CREATE TABLE notices_sent_new (
    account_id TEXT NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    kind       TEXT NOT NULL CHECK (kind IN ('expiring', 'expired', 'expiring-hook', 'expired-hook', 'warned')),
    expires_at INTEGER NOT NULL,
    sent_at    INTEGER NOT NULL,
    PRIMARY KEY (account_id, kind, expires_at)
);
INSERT INTO notices_sent_new (account_id, kind, expires_at, sent_at)
    SELECT account_id, kind, expires_at, sent_at FROM notices_sent;
INSERT INTO notices_sent_new (account_id, kind, expires_at, sent_at)
    SELECT account_id, kind || '-hook', expires_at, sent_at FROM notices_sent WHERE kind IN ('expiring', 'expired');
DROP TABLE notices_sent;
ALTER TABLE notices_sent_new RENAME TO notices_sent;
