-- A walk counts at most its distance at 4 km/h in the cumulative time, its
-- weekly podiums and medals included, and in the time criteria of the
-- Points (README §2.4 bis, SC-API-790). The results frozen before, at the
-- real duration, are cleared for the challenges the cap changes: not
-- deleted, ended and frozen, whose reference sport has no pace cap, with a
-- cumulative time category or the longest duration or session count
-- criterion of the Points, and an activity of a sport with a pace cap of one
-- of their participants in their window, slower than that pace. Every
-- category of such a challenge is cleared, its snapshots being written
-- together. finalize-challenges freezes them again at its next run (10 past
-- every hour), with the code of an admin recompute (README §2.12). The
-- eliminations, judged on the distance, and the closed weeks stay. Applied
-- once the code of SC-API-790 runs in production, so that the worker freezes
-- them with the cap (SC-API-794).
DELETE FROM result_snapshot rs
USING challenges c
JOIN sports reference ON reference.code = c.reference_sport
WHERE rs.challenge_id = c.id
    AND c.deleted_at IS NULL
    AND reference.max_pace_seconds_per_km IS NULL
    AND EXISTS (
        SELECT 1 FROM categories cat
        WHERE cat.challenge_id = c.id
            AND (cat.type = 'cumulative_time'
                OR (cat.type = 'points' AND cat.params->'criteria' ?| ARRAY['longest_duration', 'session_count'])))
    AND EXISTS (
        SELECT 1 FROM participants p
        JOIN activities a ON a.user_id = p.user_id
        JOIN sports s ON s.code = a.sport_code
        WHERE p.challenge_id = c.id
            AND s.max_pace_seconds_per_km IS NOT NULL
            AND a.deleted_at IS NULL
            -- The retained time of scoring.CapSeconds; false without distance.
            AND a.duration_seconds > (a.distance_meters::bigint * s.max_pace_seconds_per_km + 500) / 1000
            AND a.started_at >= c.starts_at AND a.started_at < c.ends_at);
