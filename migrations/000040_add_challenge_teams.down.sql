ALTER TABLE challenges
    DROP CONSTRAINT challenges_team_size_when_enabled,
    DROP CONSTRAINT challenges_team_size_check,
    DROP COLUMN team_size,
    DROP COLUMN teams_enabled;
