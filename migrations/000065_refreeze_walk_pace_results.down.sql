-- Nothing to undo: the results cleared by the up migration are frozen again
-- by finalize-challenges from the activities, and the code of the version
-- rolled back to would freeze them the same way.
SELECT 1;
