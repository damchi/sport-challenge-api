-- The distance of hyrox becomes optional (SC-API-446, README §2.5): a
-- session is entered with or without one, and still counts ×1 when it has
-- one. Activities and frozen factors are left as they are. A sport with an
-- optional distance is never a reference sport (README §2.1): the migration
-- stops if a challenge, deleted or not, has hyrox as its reference, rather
-- than leave a challenge an admin can no longer change. The lock keeps one
-- from being created meanwhile.
LOCK TABLE challenges IN SHARE MODE;

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM challenges WHERE reference_sport = 'hyrox') THEN
        RAISE EXCEPTION 'a challenge has hyrox as its reference sport: change it before making the distance of hyrox optional';
    END IF;
END $$;

UPDATE sports SET distance_mode = 'optional' WHERE code = 'hyrox';
