-- An admin change may target a WOD (SC-API-315, README §2.12).
ALTER TABLE admin_actions DROP CONSTRAINT admin_actions_target_type_check;
ALTER TABLE admin_actions
    ADD CONSTRAINT admin_actions_target_type_check
        CHECK (target_type IN ('challenge', 'participant', 'activity', 'user', 'wod'));
