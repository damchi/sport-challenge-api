-- Ride counts 0.3 km per km in the cumulative distance and the distance
-- criterion of the points category (README §2.4, decision of 2026-12-22,
-- SC-API-783); every other sport counts its real distance. Fixed in the
-- catalogue: no creator nor admin chooses it.
ALTER TABLE sports
    ADD COLUMN distance_factor numeric(3,2) NOT NULL DEFAULT 1
        CONSTRAINT sports_distance_factor_check CHECK (distance_factor > 0 AND distance_factor <= 1);

UPDATE sports SET distance_factor = 0.3 WHERE code = 'ride';
