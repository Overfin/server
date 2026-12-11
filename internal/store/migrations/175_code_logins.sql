-- A login made through a screen code (by_code): its tries at confirming
-- the password count against the email's cap from anywhere too, as a
-- stolen login cookie could make many such logins, each with tries of its
-- own (decided 2026-12-10).
ALTER TABLE logins ADD COLUMN by_code INTEGER NOT NULL DEFAULT 0;
