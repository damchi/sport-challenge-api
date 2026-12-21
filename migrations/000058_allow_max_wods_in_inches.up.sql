-- A Max may measure a height in inches too (README §2.5, Q-AD, SC-API-757),
-- still for a Max only (wods_max_unit_by_format).
ALTER TABLE wods
    DROP CONSTRAINT wods_max_unit_check,
    ADD CONSTRAINT wods_max_unit_check CHECK (max_unit IN ('kg', 'lbs', 'cm', 'in'));
