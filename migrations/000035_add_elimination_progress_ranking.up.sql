-- Survivors of the elimination are ranked by total progress over their base
-- week (README §2.3, decision of 2026-12-10), in the challenges not finished
-- at this migration only: the choice is frozen on the challenge, false
-- (cumulative distance) for one already finished, deleted or not, even after
-- an admin recompute. The default serves new challenges and the version of
-- the code still running during the deployment, which does not write the
-- column.
ALTER TABLE challenges ADD COLUMN elimination_progress_ranking boolean NOT NULL DEFAULT true;

UPDATE challenges SET elimination_progress_ranking = false WHERE ends_at <= now();
