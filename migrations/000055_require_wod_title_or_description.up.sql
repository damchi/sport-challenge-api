-- A WOD has a title or a description, at least one (README §2.5, §5.4, Q-Z,
-- 2026-12-15, which replaces the mandatory description of 000048). Every WOD
-- has a description since 000048: the check holds on the rows there are. The
-- code of main always writes a description: nothing hinders it while crossfit
-- deploys.
ALTER TABLE wods
    ALTER COLUMN description DROP NOT NULL,
    ADD CONSTRAINT wods_title_or_description CHECK (title IS NOT NULL OR description IS NOT NULL);
