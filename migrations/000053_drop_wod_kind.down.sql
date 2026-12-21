-- Back to the column of 000046, empty: the kinds dropped are lost.
ALTER TABLE wods
    ADD COLUMN kind text,
    ADD CONSTRAINT wods_kind_check CHECK (kind IN ('strength_skill', 'metcon', 'other'));
