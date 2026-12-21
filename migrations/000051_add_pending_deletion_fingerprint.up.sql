-- The fingerprint of deleted_subjects, kept with the deletion pending at
-- Auth0 (SC-API-743): once that deletion is done, the fingerprint is dated
-- again, so that its purge (25 hours later) counts from the end of the
-- identity at Auth0, without the worker needing the key. Null for a row of
-- before this migration.
ALTER TABLE pending_auth0_deletions
    ADD COLUMN fingerprint bytea
        CONSTRAINT pending_auth0_deletions_fingerprint_check CHECK (length(fingerprint) = 32);
