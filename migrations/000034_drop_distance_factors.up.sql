-- 1 km = 1 km (README §2.4, SC-API-524): no ratio per sport any more. The
-- factors frozen in the categories go, their other settings stay, and the
-- catalogue no longer suggests one. The code no longer reads nor writes
-- either since SC-API-529 and SC-API-530; the catalogue is read with
-- SELECT *, so the version still running during the deployment reads it
-- too.
UPDATE categories SET params = params - 'factors' WHERE params ? 'factors';

ALTER TABLE sports
    DROP CONSTRAINT sports_suggested_factor_by_mode,
    DROP CONSTRAINT sports_suggested_factor_check,
    DROP COLUMN suggested_factor;
