-- The description of a WOD becomes optional (README §2.5, Q-K): the text of
-- a WOD may be in its parts only. An absent description is NULL, never
-- empty, like its title. wods_description_check is kept as is: a CHECK lets
-- NULL through, so its bounds apply to a description present only.
ALTER TABLE wods ALTER COLUMN description DROP NOT NULL;
