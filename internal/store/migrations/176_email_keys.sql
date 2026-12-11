-- Addresses compared with every letter's case folded (email_key, fold():
-- Go's lower case), not NOCASE's A to Z only: "Élise@" and "élise@" were
-- two people. Where two such people exist already, the older keeps the
-- folded address; the newer keeps signing in with its own as typed, and
-- Overfin's log says at each start how many there are (decided
-- 2026-12-10: none merged).
ALTER TABLE users ADD COLUMN email_key TEXT;

UPDATE users SET email_key = fold(email) WHERE NOT EXISTS (SELECT 1 FROM users o
    WHERE fold(o.email) = fold(users.email)
    AND (o.created_at < users.created_at OR o.created_at = users.created_at AND o.subject < users.subject));

CREATE UNIQUE INDEX users_by_email_key ON users (email_key);
