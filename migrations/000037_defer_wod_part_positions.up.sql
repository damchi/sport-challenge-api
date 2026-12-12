-- An admin reorders the parts of a WOD, each keeping its row and its scores
-- (SC-API-351, README §2.12): their positions are then checked together, not
-- one by one. Still checked at once elsewhere.
ALTER TABLE wod_parts
    DROP CONSTRAINT wod_parts_wod_position_key,
    ADD CONSTRAINT wod_parts_wod_position_key UNIQUE (wod_id, position) DEFERRABLE INITIALLY IMMEDIATE;
