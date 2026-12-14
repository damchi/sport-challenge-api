-- The Max format (README §2.3, §2.5, Q-O, 2026-12-13, SC-API-701): a
-- participant enters a load or a height, the highest wins. The creator picks
-- its unit, a load in kg or lbs or a height in cm, for a Max only. IS NOT
-- DISTINCT FROM: a NULL format, of a WOD the code of main creates during the
-- delivery, must have no unit.
ALTER TABLE wods
    DROP CONSTRAINT wods_format_check,
    ADD CONSTRAINT wods_format_check CHECK (format IN ('amrap', 'for_time', 'emom', 'tabata', 'max')),
    ADD COLUMN max_unit text,
    ADD CONSTRAINT wods_max_unit_check CHECK (max_unit IN ('kg', 'lbs', 'cm')),
    ADD CONSTRAINT wods_max_unit_by_format CHECK ((format IS NOT DISTINCT FROM 'max') = (max_unit IS NOT NULL));
