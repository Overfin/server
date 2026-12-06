-- An AVI's H.264 whose pictures may be shown out of decode order
-- (B-frames) is no longer remuxed: the times ffmpeg makes up for them put
-- them out of order. The AVI files' keyframes are read again by the next
-- pass, which finds those files have none.
DELETE FROM copy_keyframes WHERE fingerprint IN (
    SELECT fingerprint FROM catalog_copies WHERE json_extract(facts, '$.mediaType') = 'video/avi'
);
