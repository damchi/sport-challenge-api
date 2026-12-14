-- A WOD has no parts any more (README §2.5, Q-N): it takes the kind, the
-- coach note and the description of its part. Rather than guess how to merge
-- several parts, the migration fails, changing nothing, if a WOD has more than
-- one: split it first into several WODs of the same day (SC-API-695).
--
-- wod_parts stays: the code of main reads it while crossfit deploys. It goes
-- with SC-API-672 (docs/migrations.md). The description stays optional in the
-- schema: the code writes WODs without one until SC-API-699, and a later
-- migration makes it mandatory (docs/migrations.md: never require what the
-- running code leaves empty).
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM wod_parts GROUP BY wod_id HAVING count(*) > 1) THEN
        RAISE EXCEPTION 'a WOD has several parts: split it into several WODs before applying 000046';
    END IF;
END
$$;

ALTER TABLE wods
    ADD COLUMN kind text,
    ADD COLUMN coach_note text,
    ADD CONSTRAINT wods_kind_check CHECK (kind IN ('strength_skill', 'metcon', 'other')),
    ADD CONSTRAINT wods_coach_note_check CHECK (char_length(coach_note) BETWEEN 1 AND 500);

-- The description of the WOD, a blank line, then that of its part; the part
-- alone when the WOD had none. Over 2000 characters, wods_description_check
-- fails the migration.
UPDATE wods
SET kind = wod_parts.kind,
    coach_note = wod_parts.coach_note,
    description = CASE
        WHEN wods.description IS NULL THEN wod_parts.description
        ELSE wods.description || E'\n\n' || wod_parts.description
    END
FROM wod_parts
WHERE wod_parts.wod_id = wods.id;
