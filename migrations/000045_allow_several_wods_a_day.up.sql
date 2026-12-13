-- Several WODs a day (Q-M, SC-API-695, README §2.5, §5.4): the unique key on
-- (challenge, day) goes. Its index served the list of the WODs of a challenge,
-- by day; this one serves it in creation order within a day.
ALTER TABLE wods DROP CONSTRAINT wods_challenge_day_key;

CREATE INDEX wods_challenge_day_created_at_idx ON wods (challenge_id, day, created_at);
