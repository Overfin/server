-- Emails are kept in lower case, every letter's (fold(): Go's lower case),
-- as every place that takes one writes it (decided 2026-12-29): the second
-- copy they were compared by (email_key, migration 176) goes.
-- Of two people whose emails differ only by the case of a letter outside A
-- to Z (possible before), one keeps the lower-case email: the one whose
-- email equals it but for A to Z (email is UNIQUE NOCASE: the other can't
-- take it), else the older. The other's stays as typed: nobody signs in
-- with it, and the control panel's People still lists it.
DROP INDEX users_by_email_key;
ALTER TABLE users DROP COLUMN email_key;

UPDATE users SET email = fold(email) WHERE NOT EXISTS (SELECT 1 FROM users o
    WHERE o.subject <> users.subject AND fold(o.email) = fold(users.email)
    AND (o.email = fold(o.email) COLLATE NOCASE
        OR users.email <> fold(users.email) COLLATE NOCASE
            AND (o.created_at < users.created_at OR o.created_at = users.created_at AND o.subject < users.subject)));
