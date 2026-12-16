-- A Max has an optional time given (README §2.3, §2.5, §5.4, Q-Y,
-- 2026-12-15), displayed only: 1 min to 4 h, to the second, like the duration
-- of an AMRAP (wods_duration_seconds_check holds for it too). The rest of the
-- check of 000040 is unchanged.
ALTER TABLE wods
    DROP CONSTRAINT wods_duration_by_format,
    ADD CONSTRAINT wods_duration_by_format CHECK (CASE format
        WHEN 'amrap' THEN duration_seconds IS NOT NULL
        WHEN 'emom' THEN duration_seconds IS NOT NULL AND duration_seconds % 60 = 0
        WHEN 'max' THEN true
        ELSE duration_seconds IS NULL END);
