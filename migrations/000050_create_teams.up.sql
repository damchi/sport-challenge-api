-- The teams of a challenge and their members (SC-API-373, README §2.13,
-- §5.4). Numbered after the migrations of main and crossfit, so that merging
-- the branches leaves no duplicate. No foreign key cascades: a challenge is
-- only soft-deleted and an account is anonymized, never removed; the service
-- removes the members, then the empty team. No default for the instants: the
-- service sets them from platform/clock. The name is validated by the
-- service, as the title of a challenge.
CREATE TABLE teams (
    id           uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    challenge_id uuid        NOT NULL REFERENCES challenges (id),
    name         text        NOT NULL,
    leader_id    uuid        NOT NULL REFERENCES users (id),
    created_at   timestamptz NOT NULL,
    -- The target of team_members_team_fkey: a member is in the challenge of
    -- their team.
    CONSTRAINT teams_id_challenge_id_key UNIQUE (id, challenge_id)
);

-- A name is unique in its challenge, whatever its case.
CREATE UNIQUE INDEX teams_challenge_id_name_key ON teams (challenge_id, lower(name));

-- joined_at orders the members by seniority: the oldest replaces the leader.
CREATE TABLE team_members (
    team_id      uuid        NOT NULL,
    challenge_id uuid        NOT NULL,
    user_id      uuid        NOT NULL REFERENCES users (id),
    joined_at    timestamptz NOT NULL,
    PRIMARY KEY (team_id, user_id),
    -- One team at most per user and challenge.
    CONSTRAINT team_members_challenge_id_user_id_key UNIQUE (challenge_id, user_id),
    CONSTRAINT team_members_team_fkey FOREIGN KEY (team_id, challenge_id) REFERENCES teams (id, challenge_id)
);

-- The deletion of an account reads and removes its memberships by user. Its
-- teams, led ones included (a leader is a member, README §2.13), are reached
-- from them: no index on teams.leader_id.
CREATE INDEX team_members_user_id_idx ON team_members (user_id);
