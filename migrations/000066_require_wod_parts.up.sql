-- Every WOD has its parts (README §2.5, Q-AB, SC-API-811): the code requires
-- them since SC-API-773, and no WOD of production is without any (checked on
-- 2026-12-28). The migration fails, changing nothing, if one is.
ALTER TABLE wods
    ALTER COLUMN parts SET NOT NULL;
