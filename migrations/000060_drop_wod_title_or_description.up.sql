-- A WOD is a list of exercises, its title optional and its free description
-- gone (README §2.5, Q-AB, 2026-12-17, which replaces Q-Z): a WOD may have
-- neither. wods.description stays, no longer read nor written by the code of
-- crossfit; the code of main writes it while crossfit deploys, and SC-API-672
-- drops it.
ALTER TABLE wods DROP CONSTRAINT wods_title_or_description;
