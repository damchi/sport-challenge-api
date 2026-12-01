-- Division of the user (SC-API-252, README §2.8, §5.4): men or women, null
-- until chosen, then changed but never removed (the service refuses null).
ALTER TABLE users
    ADD COLUMN division text,
    ADD CONSTRAINT users_division_check CHECK (division IN ('men', 'women'));
