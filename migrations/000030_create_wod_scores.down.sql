DROP TABLE wod_scores;

ALTER TABLE wod_parts DROP CONSTRAINT wod_parts_id_score_type_key;
ALTER TABLE activities DROP CONSTRAINT activities_id_user_id_key;
