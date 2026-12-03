ALTER TABLE wod_parts
    DROP CONSTRAINT wod_parts_wod_position_key,
    ADD CONSTRAINT wod_parts_wod_position_key UNIQUE (wod_id, position);
