-- Back to the schema of 000045. The parts did not move: the copy goes, and the
-- description of the part comes off the description of its WOD, so that up
-- again does not add it twice.
UPDATE wods
SET description = CASE
        WHEN wods.description = wod_parts.description THEN NULL
        WHEN right(wods.description, char_length(wod_parts.description) + 2) = E'\n\n' || wod_parts.description
            THEN left(wods.description, char_length(wods.description) - char_length(wod_parts.description) - 2)
        ELSE wods.description
    END
FROM wod_parts
WHERE wod_parts.wod_id = wods.id;

ALTER TABLE wods
    DROP COLUMN coach_note,
    DROP COLUMN kind;
