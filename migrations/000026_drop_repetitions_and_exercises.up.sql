-- The elimination by repetitions and the catalogue of exercises are gone
-- (SC-API-246, README §2.1; code removed by SC-API-248 to SC-API-250). No
-- CrossFit challenge exists in production and SC-API-245 forbids creating
-- one, so there is nothing to migrate: rather than erase data silently, the
-- migration fails, changing nothing, if any is left. Categories of deleted
-- challenges count too.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM activity_repetitions) THEN
        RAISE EXCEPTION 'activity_repetitions is not empty: remove the repetitions before dropping the table (SC-API-251)';
    END IF;
    -- -> rather than ?, which a driver could read as a placeholder.
    IF EXISTS (SELECT 1 FROM categories WHERE params -> 'exercise' IS NOT NULL OR params -> 'step_repetitions' IS NOT NULL) THEN
        RAISE EXCEPTION 'a category still has an exercise or step_repetitions in its params: remove the repetitions eliminations first (SC-API-251)';
    END IF;
END
$$;

DROP TABLE activity_repetitions;
DROP TABLE exercises;
