-- Federation: whether the operator blocked a forgotten server (the MSFP
-- engine's ForgottenKey.Blocked), which keeps it out of every group
-- (MSFP core section 7.4). Not kept before: a block was lost as it was
-- written. Blocks made until now can't be recovered: they read as not
-- blocked, as they did.
ALTER TABLE forgotten_peers ADD COLUMN blocked INTEGER NOT NULL DEFAULT 0;
