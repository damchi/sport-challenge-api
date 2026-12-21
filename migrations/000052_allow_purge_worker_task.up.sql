-- The runs of the worker task purge-deleted-subjects (SC-API-743) are
-- recorded like the others, for the admin dashboard.
ALTER TABLE worker_runs
    DROP CONSTRAINT worker_runs_task_check,
    ADD CONSTRAINT worker_runs_task_check
        CHECK (task IN ('close-weeks', 'finalize-challenges', 'retry-auth0-deletions', 'purge-deleted-subjects'));
