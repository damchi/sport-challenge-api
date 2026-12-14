-- Gives the catalogue its suggested factors back: the values of 000003 and
-- 000020 by code, 1 for any other sport with a distance, none for a sport
-- without. The factors frozen in the categories are not restored (loss
-- accepted, epic SC-API-524).
ALTER TABLE sports ADD COLUMN suggested_factor numeric(4,2);

UPDATE sports SET suggested_factor = CASE
    WHEN distance_mode = 'none' THEN NULL
    WHEN code IN ('ride', 'paragliding') THEN 0.3
    WHEN code IN ('rowing', 'roller', 'xc_ski') THEN 0.5
    ELSE 1
END;

ALTER TABLE sports
    ADD CONSTRAINT sports_suggested_factor_check CHECK (suggested_factor BETWEEN 0.1 AND 2),
    ADD CONSTRAINT sports_suggested_factor_by_mode CHECK ((distance_mode = 'none') = (suggested_factor IS NULL));
