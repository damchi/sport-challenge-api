-- The fingerprints of deleted subjects become keyed (HMAC-SHA256, SC-API-742).
-- The former SHA-256 ones cannot be converted without the subject, and the
-- code no longer finds them: they only let a reader of the base confirm a
-- known subject, so they go. A subject still pending deletion at Auth0 stays
-- refused through pending_auth0_deletions.
DELETE FROM deleted_subjects;
