-- Back to one WOD per challenge and day. Rather than pick which WOD of a day
-- to drop, the migration fails, changing nothing, if a day has several.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM wods GROUP BY challenge_id, day HAVING count(*) > 1) THEN
        RAISE EXCEPTION 'a challenge has several WODs a day: keep one per day before rolling back 000045';
    END IF;
END
$$;

DROP INDEX wods_challenge_day_created_at_idx;

ALTER TABLE wods ADD CONSTRAINT wods_challenge_day_key UNIQUE (challenge_id, day);
