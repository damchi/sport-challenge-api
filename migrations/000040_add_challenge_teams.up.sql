-- The team settings of a challenge (SC-API-372, README §2.13, §5.4): whether
-- the teams are enabled and the number of places of a team, 2 to 10. Disabled,
-- the teams are hidden but kept, and so is their size: it is only required
-- while they are enabled. Numbered after the migrations of main and crossfit,
-- so that merging both branches leaves no duplicate.
-- A constant default and a nullable column: added without rewriting the table.
ALTER TABLE challenges
    ADD COLUMN teams_enabled boolean NOT NULL DEFAULT false,
    ADD COLUMN team_size smallint,
    ADD CONSTRAINT challenges_team_size_check CHECK (team_size BETWEEN 2 AND 10),
    ADD CONSTRAINT challenges_team_size_when_enabled CHECK (NOT teams_enabled OR team_size IS NOT NULL);
