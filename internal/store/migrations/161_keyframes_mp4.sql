-- MP4 files' keyframes are read now (their sample tables), not only
-- Matroska's: the files read with none are read again by the next pass.
DELETE FROM copy_keyframes WHERE times = X'';
