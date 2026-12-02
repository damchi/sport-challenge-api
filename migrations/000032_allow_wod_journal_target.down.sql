-- Back to four targets, as in 000019. Fails on the constraint once a line
-- targets a WOD: the journal is never rewritten.
ALTER TABLE admin_actions DROP CONSTRAINT admin_actions_target_type_check;
ALTER TABLE admin_actions
    ADD CONSTRAINT admin_actions_target_type_check
        CHECK (target_type IN ('challenge', 'participant', 'activity', 'user'));
