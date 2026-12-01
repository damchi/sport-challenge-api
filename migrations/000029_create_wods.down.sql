DROP TABLE wod_parts;
DROP TABLE wods;

-- Back to five category types in positions 1 to 5, as in 000017. Fails on
-- the constraints once an attendance or wod category is stored.
ALTER TABLE categories DROP CONSTRAINT categories_position_check;
ALTER TABLE categories
    ADD CONSTRAINT categories_position_check CHECK (position BETWEEN 1 AND 5);
ALTER TABLE categories DROP CONSTRAINT categories_type_check;
ALTER TABLE categories
    ADD CONSTRAINT categories_type_check CHECK (type IN ('cumulative_time', 'cumulative_distance', 'elimination', 'points', 'cumulative_elevation'));
