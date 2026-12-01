-- Whether the account must choose a division for a complete profile
-- (SC-API-285, README §2.8, §5.4): every new account must, the accounts
-- that exist now are exempt (an admin sets theirs, Q16).
-- The constant default false fills the existing rows without rewriting the
-- table; the default true then applies to every account inserted after.
ALTER TABLE users
    ADD COLUMN division_required boolean NOT NULL DEFAULT false;
ALTER TABLE users
    ALTER COLUMN division_required SET DEFAULT true;
