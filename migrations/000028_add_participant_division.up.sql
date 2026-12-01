-- Division of a participation (SC-API-253, README §2.2, §5.4): copied from
-- the profile when joining a CrossFit challenge, null otherwise and for the
-- participations already there (no CrossFit challenge in production);
-- changed afterwards by an admin only.
ALTER TABLE participants
    ADD COLUMN division text,
    ADD CONSTRAINT participants_division_check CHECK (division IN ('men', 'women'));
