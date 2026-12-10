-- The model before typed WODs goes (SC-API-552, README §5.4): nothing writes
-- the scores by part since SC-API-494, nothing reads them since SC-API-492
-- and SC-API-574, and no WOD is created without a format since SC-API-551.
-- The crossfit branch is not in production: rather than erase a score or
-- invent a format, the migration fails, changing nothing, if one is left.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM wod_scores) THEN
        RAISE EXCEPTION 'a score by part is left: remove it before applying 000042';
    END IF;
    IF EXISTS (SELECT 1 FROM wods WHERE format IS NULL) THEN
        RAISE EXCEPTION 'a WOD has no format: give it one before applying 000042';
    END IF;
END
$$;

DROP TABLE wod_scores;

-- The score type, time cap and load unit of a part, with their constraints;
-- the key (id, score_type) was only the target of the foreign key of
-- wod_scores.
ALTER TABLE wod_parts
    DROP CONSTRAINT wod_parts_id_score_type_key,
    DROP CONSTRAINT wod_parts_time_cap_by_score_type,
    DROP CONSTRAINT wod_parts_load_unit_by_score_type,
    DROP COLUMN load_unit,
    DROP COLUMN time_cap_seconds,
    DROP COLUMN score_type;

-- Every WOD is typed (README §2.5, §5.4). The tables are small.
ALTER TABLE wods ALTER COLUMN format SET NOT NULL;
