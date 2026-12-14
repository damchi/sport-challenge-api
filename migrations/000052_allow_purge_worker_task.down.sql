-- The runs of purge-deleted-subjects go with the task: an operational record
-- of the dashboard, no data of the users.
DELETE FROM worker_runs WHERE task = 'purge-deleted-subjects';

ALTER TABLE worker_runs
    DROP CONSTRAINT worker_runs_task_check,
    ADD CONSTRAINT worker_runs_task_check
        CHECK (task IN ('close-weeks', 'finalize-challenges', 'retry-auth0-deletions'));
