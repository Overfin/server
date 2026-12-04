-- The account lock (159) is gone: demo mode (site.demo) keeps every
-- account's password and the accounts themselves, server-wide.
ALTER TABLE users DROP COLUMN locked;
