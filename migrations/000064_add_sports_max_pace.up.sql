-- A walk counts at most the time of its distance at 4 km/h in the cumulative
-- time and the time criteria of the points category (README §2.4 bis,
-- decision of 2026-12-22, SC-API-788): the pace cap of a sport, in seconds
-- per km, null for none. Fixed in the catalogue: no creator nor admin
-- chooses it. An integer pace, so that Go and SQL compute the same seconds.
ALTER TABLE sports
    ADD COLUMN max_pace_seconds_per_km integer
        CONSTRAINT sports_max_pace_check CHECK (max_pace_seconds_per_km > 0);

UPDATE sports SET max_pace_seconds_per_km = 900 WHERE code = 'walk';
