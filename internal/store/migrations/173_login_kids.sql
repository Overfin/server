-- Logins in kids mode (SECURITY.md rule 31): a browser that switched to a
-- kids profile leaves it for a standard one only through a fresh login.
-- The session alone held that, so a new session of the same login (its
-- cookie deleted) started on the owner profile, and one whose kids profile
-- was deleted fell back to it. The login keeps it now: its new sessions
-- start on profile_id, and with none (deleted) they have no profile.
-- Logins with a session on a kids profile today start in kids mode.
CREATE TABLE login_kids (
    login_id   TEXT PRIMARY KEY REFERENCES logins(id) ON DELETE CASCADE,
    profile_id TEXT REFERENCES profiles(id) ON DELETE SET NULL
) STRICT;

INSERT INTO login_kids (login_id, profile_id)
SELECT l.id, (
    SELECT s.active_profile_id FROM sessions s JOIN profiles p ON p.id = s.active_profile_id
    WHERE s.login_id = l.id AND p.kind = 'kids'
    ORDER BY s.last_active_at DESC LIMIT 1)
FROM logins l
WHERE EXISTS (
    SELECT 1 FROM sessions s JOIN profiles p ON p.id = s.active_profile_id
    WHERE s.login_id = l.id AND p.kind = 'kids');
