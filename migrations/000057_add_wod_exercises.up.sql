-- The exercises of a WOD (README §2.5, §5.4, Q-AB to Q-AH, SC-API-757): its
-- parts, their sets and their exercises copied with their quantity, load,
-- height and scaled version, as one document the service checks
-- (validateDraft), since a WOD is always read and replaced whole and no query
-- looks for an exercise. Optional: the WODs created before have none, nor
-- those the code of main writes during the delivery; SC-API-773 makes the
-- code require them.
--
-- The start interval of a For Time or a Max (Q-AF, Q-AG): a set starts every
-- start_interval_seconds, never with a time cap. IS TRUE: a NULL format, of a
-- WOD the code of main creates during the delivery, takes no interval.
ALTER TABLE wods
    ADD COLUMN parts jsonb,
    ADD CONSTRAINT wods_parts_check CHECK (jsonb_typeof(parts) = 'array'),
    ADD COLUMN start_interval_seconds integer,
    ADD CONSTRAINT wods_start_interval_seconds_check CHECK (start_interval_seconds BETWEEN 10 AND 3600),
    ADD CONSTRAINT wods_start_interval_by_format CHECK (
        start_interval_seconds IS NULL
        OR ((format IN ('for_time', 'max')) IS TRUE AND time_cap_seconds IS NULL)
    );
