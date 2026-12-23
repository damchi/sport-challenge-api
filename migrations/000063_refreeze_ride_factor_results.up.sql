-- The ride counts 0.3 again in the cumulative distance, its weekly podiums
-- and medals included, and in the longest distance criterion of the Points
-- (README §2.4, SC-API-785). The results frozen before, at 1 km = 1 km, are
-- cleared for the challenges the factor changes: not deleted, ended and
-- frozen, whose reference sport has no factor, with a cumulative distance
-- category or the longest distance criterion of the Points, and an activity
-- of a sport with a factor, with a distance, of one of their participants in
-- their window. Every category of such a challenge is cleared, its snapshots
-- being written together. finalize-challenges freezes them again at its next
-- run (10 past every hour), with the code of an admin recompute (README
-- §2.12). The eliminations, judged on the real distance, and the closed
-- weeks stay. Applied once the code of SC-API-785 runs in production, so
-- that the worker freezes them with the factor (SC-API-793).
DELETE FROM result_snapshot rs
USING challenges c
JOIN sports reference ON reference.code = c.reference_sport
WHERE rs.challenge_id = c.id
    AND c.deleted_at IS NULL
    AND reference.distance_factor = 1
    AND EXISTS (
        SELECT 1 FROM categories cat
        WHERE cat.challenge_id = c.id
            AND (cat.type = 'cumulative_distance'
                OR (cat.type = 'points' AND cat.params->'criteria' ? 'longest_distance')))
    AND EXISTS (
        SELECT 1 FROM participants p
        JOIN activities a ON a.user_id = p.user_id
        JOIN sports s ON s.code = a.sport_code
        WHERE p.challenge_id = c.id
            AND s.distance_factor <> 1
            AND a.deleted_at IS NULL
            AND a.distance_meters > 0
            AND a.started_at >= c.starts_at AND a.started_at < c.ends_at);
