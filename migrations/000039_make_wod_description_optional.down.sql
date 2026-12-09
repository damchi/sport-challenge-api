-- Back to a required description. A WOD is never rewritten: rather than
-- invent a description, the migration fails, changing nothing, once a WOD
-- has none.
ALTER TABLE wods ALTER COLUMN description SET NOT NULL;
