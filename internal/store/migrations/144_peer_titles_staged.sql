-- A paired server's whole-list reading, page by page, until its last
-- (msfp.ReadingTx): only then do its titles replace those kept in
-- peer_titles, and a reading that fails halfway leaves nothing (MSFP Media
-- listing 3.2). Each title as the engine encodes it (msfp.MarshalTitle).
CREATE TABLE peer_titles_staged (
    peer_id   TEXT NOT NULL REFERENCES peers (id) ON DELETE CASCADE,
    title_key TEXT NOT NULL,   -- the peer's key
    reading   INTEGER NOT NULL,
    title     BLOB NOT NULL,
    PRIMARY KEY (peer_id, title_key)
) STRICT;
