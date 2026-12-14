-- The distance of hyrox is required again. Refused while a hyrox activity
-- has no distance: its author could no longer change it.
LOCK TABLE activities IN SHARE MODE;

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM activities WHERE sport_code = 'hyrox' AND distance_meters IS NULL AND deleted_at IS NULL) THEN
        RAISE EXCEPTION 'a hyrox activity has no distance: give it one or delete it before making the distance of hyrox required';
    END IF;
END $$;

UPDATE sports SET distance_mode = 'required' WHERE code = 'hyrox';
