-- A wished title's state goes with its last wish: removed, arrived, or
-- gone with its profile or account. Kept, it was inherited by the next
-- person to wish for the title (a "downloading" that never ended, one
-- that showed someone else had wished for it).
CREATE TRIGGER wish_states_go_with_wishes AFTER DELETE ON wishes
WHEN NOT EXISTS (SELECT 1 FROM wishes WHERE title = OLD.title)
BEGIN
    DELETE FROM wish_states WHERE title = OLD.title;
END;

-- The states left behind until now.
DELETE FROM wish_states WHERE title NOT IN (SELECT title FROM wishes);
