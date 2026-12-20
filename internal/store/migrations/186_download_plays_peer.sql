-- A download of a paired server's copy (MSFP Media playing 6), kept as
-- this server's own are: peer is the pairing it was downloaded from (''
-- for this server's own copies, item_id then set), remote the MSFP
-- engine's ID of its playback there, which the profile's late reports are
-- passed on to, with their at (the engine keeps that playback 30 days
-- from its own play). item_id is '' for a paired server's copy.
ALTER TABLE download_plays ADD COLUMN peer TEXT NOT NULL DEFAULT '';
ALTER TABLE download_plays ADD COLUMN remote TEXT NOT NULL DEFAULT '';
