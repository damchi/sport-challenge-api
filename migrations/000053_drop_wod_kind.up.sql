-- A WOD has no kind any more (README §2.5, §5.4, Q-X, 2026-12-15): nothing
-- reads or writes wods.kind since SC-API-750, and the code of main never read
-- it (it reads the parts).
ALTER TABLE wods
    DROP CONSTRAINT wods_kind_check,
    DROP COLUMN kind;
