-- AVI files' keyframes are read now (their index), as MP4's are since
-- 161: the files read with none are read again by the next pass.
DELETE FROM copy_keyframes WHERE times = X'';
