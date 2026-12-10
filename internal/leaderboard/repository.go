package leaderboard

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"gorm.io/gorm"

	"github.com/damchi/sport-challenge-api/internal/platform/db"
	"github.com/damchi/sport-challenge-api/internal/scoring"
	"github.com/damchi/sport-challenge-api/internal/wod"
)

// Repository reads what the rankings are computed from. Raw SQL, always
// parameterized: it reads, never writes. It reads in the transaction ctx
// carries (db.InTx), if any: a recompute and the preview of an admin change
// rank what the change wrote before it commits.
type Repository struct {
	db *gorm.DB
}

// NewRepository returns a Repository.
func NewRepository(gdb *gorm.DB) *Repository {
	return &Repository{db: gdb}
}

// statusAbandoned is the value of participants.status of a participant who
// left or was excluded.
const statusAbandoned = "abandoned"

// Participants is ParticipantsOf for challenge challengeID alone.
func (r *Repository) Participants(ctx context.Context, challengeID string) ([]scoring.Participant, error) {
	byChallenge, err := r.ParticipantsOf(ctx, []string{challengeID})
	if err != nil {
		return nil, err
	}
	return byChallenge[challengeID], nil
}

// ParticipantsOf returns every participant of each of challengeIDs, active
// or abandoned, in order of arrival, in one query. A deleted (anonymized)
// account is left out: it is no longer ranked anywhere, even in a challenge
// that is over. Division is that of the participation, CrossFit only.
func (r *Repository) ParticipantsOf(ctx context.Context, challengeIDs []string) (map[string][]scoring.Participant, error) {
	out := make(map[string][]scoring.Participant, len(challengeIDs))
	if len(challengeIDs) == 0 {
		return out, nil
	}
	var rows []struct {
		ChallengeID string
		UserID      string
		Status      string
		JoinedAt    time.Time
		AbandonedAt *time.Time
		Division    string
	}
	err := db.Conn(ctx, r.db).Raw(
		`SELECT p.challenge_id, p.user_id, p.status, p.joined_at, p.abandoned_at, COALESCE(p.division, '') AS division FROM participants p
		JOIN users u ON u.id = p.user_id AND u.anonymized_at IS NULL
		WHERE p.challenge_id IN @ids ORDER BY p.challenge_id, p.joined_at, p.user_id`,
		map[string]any{"ids": challengeIDs},
	).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("read participants: %w", err)
	}
	for _, row := range rows {
		p := scoring.Participant{UserID: row.UserID, JoinedAt: row.JoinedAt.UTC(), Abandoned: row.Status == statusAbandoned, Division: row.Division}
		if p.Abandoned && row.AbandonedAt != nil {
			at := row.AbandonedAt.UTC()
			p.AbandonedAt = &at
		}
		out[row.ChallengeID] = append(out[row.ChallengeID], p)
	}
	return out, nil
}

// Scope is what the activities of a challenge are read for: its window, the
// sport of its elimination category, summed per week, its points category,
// nil without one, whether its elevation gains are summed: for the
// cumulative elevation category, or the weekly elevation criterion of the
// points category, and whether its sessions are counted, every one without
// minimum: for the attendance category.
type Scope struct {
	ChallengeID string
	Window      scoring.Window
	WeeklySport string
	Points      *PointsRead
	Elevation   bool
	Attendance  bool
}

// PointsRead is what the points category needs read: every activity grouped
// per week, with the longest sessions and the count of those lasting at
// least MinSessionSeconds.
type PointsRead struct {
	MinSessionSeconds int
}

// Activities is ActivitiesOf for challenge challengeID alone, in window w
// with weeklySport summed per week, the groups of a points category whose
// minimum session is minSessionSeconds (0 without such a category), and the
// elevation gains summed when elevation (the cumulative elevation category,
// or the weekly elevation criterion of the points category), and the
// sessions counted when attendance (the attendance category).
func (r *Repository) Activities(ctx context.Context, challengeID string, w scoring.Window, weeklySport string, minSessionSeconds int, elevation, attendance bool) ([]scoring.Activity, error) {
	sc := Scope{ChallengeID: challengeID, Window: w, WeeklySport: weeklySport, Elevation: elevation, Attendance: attendance}
	if minSessionSeconds > 0 {
		sc.Points = &PointsRead{MinSessionSeconds: minSessionSeconds}
	}
	byChallenge, err := r.ActivitiesOf(ctx, []Scope{sc})
	if err != nil {
		return nil, err
	}
	return byChallenge[challengeID], nil
}

// scopeRow is a Scope as the query of ActivitiesOf reads it (JSON).
type scopeRow struct {
	ChallengeID string      `json:"challenge_id"`
	From        time.Time   `json:"from_at"`
	To          time.Time   `json:"to_at"`
	Starts      []time.Time `json:"starts"`
	Weekly      string      `json:"weekly"`
	Points      bool        `json:"points"`
	MinSeconds  int         `json:"min_seconds"`
	// Elevation and Attendance are not sent to the database: they only
	// say, once read, whether the totals of the challenge carry their
	// elevation gains and their count of sessions.
	Elevation  bool `json:"-"`
	Attendance bool `json:"-"`
}

// pointsColumns are the columns ActivitiesOf adds for the points category:
// the longest session of a group by duration and by distance, and its run of
// the lowest pace with a distance (null without one), compared in numeric,
// never in float, ID breaking ties so that both columns read the same
// session.
const pointsColumns = `,
			MAX(a.duration_seconds) AS longest_seconds, MAX(a.distance_meters) AS longest_meters,
			(ARRAY_AGG(a.duration_seconds ORDER BY a.duration_seconds::numeric / a.distance_meters, a.id)
				FILTER (WHERE a.sport_code = @run AND a.distance_meters > 0))[1] AS fastest_seconds,
			(ARRAY_AGG(a.distance_meters ORDER BY a.duration_seconds::numeric / a.distance_meters, a.id)
				FILTER (WHERE a.sport_code = @run AND a.distance_meters > 0))[1] AS fastest_meters`

// sessionsColumn is the column ActivitiesOf adds for the points and the
// attendance categories: how many sessions of a group last at least the
// minimum of the points category; every one in a challenge without (the
// minimum is then 0).
const sessionsColumn = `,
			COUNT(*) FILTER (WHERE a.duration_seconds >= w.min_seconds) AS sessions`

// elevationColumn is the column ActivitiesOf adds for the cumulative
// elevation category and the weekly elevation criterion of the points
// category: the sum of the elevation gains of a group, every session counted
// whatever its duration, null when none of it has one.
const elevationColumn = `,
			SUM(a.elevation_gain_meters) AS elevation_meters`

// ActivitiesOf returns, in one query, the totals of the activities not
// deleted of the active participants of each challenge, started in its
// window (those of an abandoned participant no longer count but in the
// weeks locked before they left, those of a deleted account never), never
// each activity:
//   - for the weekly sport, the sport of the elimination category, per
//     participant and week, each total as one activity starting at the start
//     of its week;
//   - for the other sports, per participant and sport, as one activity
//     starting at the start of the window.
//
// For a challenge with a points category (Scope.Points), every sport is
// grouped per participant, week and sport, and each group also carries its
// longest session by duration and by distance, how many of its sessions
// last at least the minimum and its fastest run (Activity.LongestSeconds,
// LongestMeters, Sessions, FastestSeconds, FastestMeters; zero for the other
// challenges). For a challenge whose elevation gains are read
// (Scope.Elevation: the cumulative elevation category, or the
// weekly elevation criterion of the points category), each total or group
// also carries the sum of its elevation gains (Activity.ElevationMeters; nil
// for the other challenges). For a challenge with an attendance category
// (Scope.Attendance), each total or group also carries its count of
// sessions (Activity.Sessions), which the attendance category sums for the
// CrossFit sport: every one, the minimum being 0 in a challenge without a
// points category, which a CrossFit challenge never has (README §2.1).
// With a points category, the activities of the
// abandoned participants are read too, the points category keeping them in
// the weeks locked before they left; so are, in every challenge, their totals
// of the weekly sport, the elimination category judging them in the weeks
// locked before they left (scoring.Elimination.Eliminations); the other
// scorers do not count them. Those of the deleted accounts never are.
//
// Contract: the scorers only sum durations, distances and elevation gains,
// per participant and sport, and per week for the elimination sport, the
// attendance category only counts sessions per participant and sport, and the
// points category only reads the longest session, the count of a
// participant's sessions, the sum of their elevation gains and the fastest
// run per week and sport, so these groups rank exactly as raw activities do
// (the longest session of a week is the longest of its sports); the
// rankings are still computed from them, never stored. A scorer that would
// read anything else of one activity needs the raw activities instead. The
// weeks are cut in Go (Window.WeekBounds) and given to the database as their
// starts: one rule for both. Each challenge has its own window and weeks,
// given to the database as rows.
func (r *Repository) ActivitiesOf(ctx context.Context, scopes []Scope) (map[string][]scoring.Activity, error) {
	out := make(map[string][]scoring.Activity, len(scopes))
	if len(scopes) == 0 {
		return out, nil
	}
	rowsIn := make([]scopeRow, len(scopes))
	byID := make(map[string]scopeRow, len(scopes))
	// The columns of the points, attendance and elevation categories are
	// only read when one of the challenges has it: without, the read is the
	// one of the totals alone.
	groupColumns, sessionsColumns, elevationColumns := "", "", ""
	for i, sc := range scopes {
		starts := make([]time.Time, sc.Window.Weeks())
		for n := range starts {
			starts[n], _ = sc.Window.WeekBounds(n + 1)
		}
		rowsIn[i] = scopeRow{ChallengeID: sc.ChallengeID, From: sc.Window.Start, To: sc.Window.End, Starts: starts, Weekly: sc.WeeklySport}
		if sc.Points != nil {
			rowsIn[i].Points, rowsIn[i].MinSeconds = true, sc.Points.MinSessionSeconds
			groupColumns, sessionsColumns = pointsColumns, sessionsColumn
		}
		if sc.Attendance {
			rowsIn[i].Attendance = true
			sessionsColumns = sessionsColumn
		}
		if sc.Elevation {
			rowsIn[i].Elevation = true
			elevationColumns = elevationColumn
		}
		byID[sc.ChallengeID] = rowsIn[i]
	}
	windows, err := json.Marshal(rowsIn)
	if err != nil {
		return nil, fmt.Errorf("encode windows: %w", err)
	}
	var rows []struct {
		ChallengeID     string
		UserID          string
		SportCode       string
		Week            int
		DurationSeconds int
		DistanceMeters  *int
		LongestSeconds  int
		LongestMeters   *int
		Sessions        int
		FastestSeconds  *int
		FastestMeters   *int
		ElevationMeters *int
	}
	// width_bucket gives the week: the number of starts at or before the
	// activity (0 for the other sports, summed over the window, without a
	// points category). SUM and MAX of a distance are null when none of the
	// group has one, as is SUM of an elevation gain. groupColumns,
	// sessionsColumns and elevationColumns are each one of two constants,
	// never a value.
	err = db.Conn(ctx, r.db).Raw(
		`SELECT w.challenge_id, a.user_id, a.sport_code,
			CASE WHEN w.points OR a.sport_code = w.weekly THEN width_bucket(a.started_at, w.starts) ELSE 0 END AS week,
			SUM(a.duration_seconds) AS duration_seconds, SUM(a.distance_meters) AS distance_meters`+groupColumns+sessionsColumns+elevationColumns+`
		FROM jsonb_to_recordset(CAST(@windows AS jsonb))
			AS w(challenge_id uuid, from_at timestamptz, to_at timestamptz, starts timestamptz[], weekly text,
				points boolean, min_seconds integer)
		JOIN participants p ON p.challenge_id = w.challenge_id
		JOIN users u ON u.id = p.user_id AND u.anonymized_at IS NULL
		JOIN activities a ON a.user_id = p.user_id
		WHERE a.deleted_at IS NULL AND a.started_at >= w.from_at AND a.started_at < w.to_at
			AND (p.status = 'active' OR w.points OR a.sport_code = w.weekly)
		GROUP BY 1, 2, 3, 4`,
		map[string]any{"windows": string(windows), "run": scoring.RunSport},
	).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("read activities: %w", err)
	}
	for _, row := range rows {
		sc := byID[row.ChallengeID]
		startedAt := sc.From
		if row.Week > 0 {
			// The WHERE keeps the activities in the window, so in its weeks:
			// anything else means the two cuttings disagree.
			if row.Week > len(sc.Starts) {
				return nil, fmt.Errorf("read activities: week %d outside the %d weeks of the window", row.Week, len(sc.Starts))
			}
			startedAt = sc.Starts[row.Week-1]
		}
		a := scoring.Activity{
			UserID: row.UserID, SportCode: row.SportCode, StartedAt: startedAt,
			DurationSeconds: row.DurationSeconds, DistanceMeters: row.DistanceMeters,
		}
		if sc.Points || sc.Attendance {
			a.Sessions = row.Sessions
		}
		if sc.Points {
			a.LongestSeconds, a.LongestMeters = row.LongestSeconds, row.LongestMeters
			if row.FastestSeconds != nil {
				a.FastestSeconds, a.FastestMeters = *row.FastestSeconds, row.FastestMeters
			}
		}
		if sc.Elevation {
			a.ElevationMeters = row.ElevationMeters
		}
		out[row.ChallengeID] = append(out[row.ChallengeID], a)
	}
	return out, nil
}

// Workouts is WODsOf for challenge challengeID alone, in window w.
func (r *Repository) Workouts(ctx context.Context, challengeID string, w scoring.Window) ([]scoring.Workout, error) {
	byChallenge, err := r.WODsOf(ctx, []Scope{{ChallengeID: challengeID, Window: w}})
	if err != nil {
		return nil, err
	}
	return byChallenge[challengeID], nil
}

// WODsOf returns, in two queries, the WODs of each challenge of scopes, by
// day, each with the way it counts (wod.Scoring), its results that count, at
// most one per user, and its parts in order with the scores of each part
// that count, read but no longer counted until SC-API-568 drops them: those
// carried by an activity not deleted, started in the
// window of the challenge, of one of its participants, abandoned ones
// included (the WOD category keeps them in the weeks locked before they
// left), never of a deleted account. The day of a WOD is its first instant
// in the time zone of the window (scoring.StartOfDay). A WOD without a
// format, of the model before typed WODs, has no way to count: it is an
// error, as in WODPage.
func (r *Repository) WODsOf(ctx context.Context, scopes []Scope) (map[string][]scoring.Workout, error) {
	out := make(map[string][]scoring.Workout, len(scopes))
	if len(scopes) == 0 {
		return out, nil
	}
	rowsIn := make([]scopeRow, len(scopes))
	locations := make(map[string]*time.Location, len(scopes))
	for i, sc := range scopes {
		rowsIn[i] = scopeRow{ChallengeID: sc.ChallengeID, From: sc.Window.Start, To: sc.Window.End}
		locations[sc.ChallengeID] = sc.Window.Location
	}
	windows, err := json.Marshal(rowsIn)
	if err != nil {
		return nil, fmt.Errorf("encode windows: %w", err)
	}
	typed, err := r.wodResults(ctx, string(windows))
	if err != nil {
		return nil, err
	}
	var rows []struct {
		ChallengeID, WodID, PartID, ScoreType string
		Day                                   time.Time
		UserID                                *string
		Rx                                    bool
		TimeSeconds, Rounds, Reps, Value      int
	}
	// One line per part and score that counts, one per part without any. A
	// score has only the values of its score type (wod_scores CHECK), the
	// others read as 0.
	err = db.Conn(ctx, r.db).Raw(
		`SELECT w.challenge_id, d.id AS wod_id, d.day, pt.id AS part_id, pt.score_type,
			s.user_id, COALESCE(s.rx, false) AS rx, COALESCE(s.time_seconds, 0) AS time_seconds,
			COALESCE(s.rounds, 0) AS rounds, COALESCE(s.reps, 0) AS reps,
			COALESCE(s.calories, s.load_grams, s.height_distance_cm, 0) AS value
		FROM jsonb_to_recordset(CAST(@windows AS jsonb)) AS w(challenge_id uuid, from_at timestamptz, to_at timestamptz)
		JOIN wods d ON d.challenge_id = w.challenge_id
		JOIN wod_parts pt ON pt.wod_id = d.id
		LEFT JOIN LATERAL (
			SELECT s.* FROM wod_scores s
			JOIN activities a ON a.id = s.activity_id
			JOIN participants p ON p.challenge_id = w.challenge_id AND p.user_id = s.user_id
			JOIN users u ON u.id = s.user_id
			WHERE s.wod_part_id = pt.id AND a.deleted_at IS NULL AND u.anonymized_at IS NULL
				AND a.started_at >= w.from_at AND a.started_at < w.to_at
		) s ON true
		ORDER BY w.challenge_id, d.day, d.id, pt.position, s.user_id`,
		map[string]any{"windows": string(windows)},
	).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("read wods: %w", err)
	}
	var lastWOD, lastPart string
	for _, row := range rows {
		workouts := out[row.ChallengeID]
		if row.WodID != lastWOD {
			// A date reads as its midnight in UTC: only its date counts.
			day := row.Day.UTC()
			workouts = append(workouts, scoring.Workout{
				ID: row.WodID, Day: scoring.StartOfDay(day.Year(), day.Month(), day.Day(), locations[row.ChallengeID]),
				Counting: typed[row.WodID].Counting, Results: typed[row.WodID].Results,
			})
			lastWOD = row.WodID
		}
		wo := &workouts[len(workouts)-1]
		if row.PartID != lastPart {
			wo.Parts = append(wo.Parts, scoring.WODPart{ID: row.PartID, ScoreType: row.ScoreType})
			lastPart = row.PartID
		}
		if row.UserID != nil {
			part := &wo.Parts[len(wo.Parts)-1]
			part.Scores = append(part.Scores, scoring.PartScore{
				UserID: *row.UserID, Rx: row.Rx, TimeSeconds: row.TimeSeconds, Rounds: row.Rounds, Reps: row.Reps, Value: row.Value,
			})
		}
		out[row.ChallengeID] = workouts
	}
	return out, nil
}

// wodResults returns, by WOD of the challenges of windows, the way it counts
// and its results that count, as WODsOf reads them: Workout.Counting and
// Workout.Results alone.
func (r *Repository) wodResults(ctx context.Context, windows string) (map[string]scoring.Workout, error) {
	var rows []struct {
		WodID, Format, Variant    string
		UserID                    *string
		Rx                        bool
		TimeSeconds, Rounds, Reps int
	}
	// One line per WOD and result that counts, one per WOD without any. A
	// result has only the values of the way its WOD counts, the others read
	// as 0, as the time of a For Time not finished.
	err := db.Conn(ctx, r.db).Raw(
		`SELECT d.id AS wod_id, COALESCE(d.format, '') AS format, COALESCE(d.variant, '') AS variant,
			res.user_id, COALESCE(res.rx, false) AS rx, COALESCE(res.time_seconds, 0) AS time_seconds,
			COALESCE(res.rounds, 0) AS rounds, COALESCE(res.reps, 0) AS reps
		FROM jsonb_to_recordset(CAST(@windows AS jsonb)) AS w(challenge_id uuid, from_at timestamptz, to_at timestamptz)
		JOIN wods d ON d.challenge_id = w.challenge_id
		LEFT JOIN LATERAL (
			SELECT res.* FROM wod_results res
			JOIN activities a ON a.id = res.activity_id
			JOIN participants p ON p.challenge_id = w.challenge_id AND p.user_id = res.user_id
			JOIN users u ON u.id = res.user_id
			WHERE res.wod_id = d.id AND a.deleted_at IS NULL AND u.anonymized_at IS NULL
				AND a.started_at >= w.from_at AND a.started_at < w.to_at
		) res ON true
		ORDER BY d.id, res.user_id`,
		map[string]any{"windows": windows},
	).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("read wod results: %w", err)
	}
	out := make(map[string]scoring.Workout)
	for _, row := range rows {
		workout := out[row.WodID]
		workout.Counting = wod.Scoring(row.Format, row.Variant)
		// Every WOD has a format since SC-API-551: one without is no case of
		// the product, it cannot be ranked (as in WODPage).
		if workout.Counting == "" {
			return nil, fmt.Errorf("wod %s: no way to count format %q, variant %q", row.WodID, row.Format, row.Variant)
		}
		if row.UserID != nil {
			workout.Results = append(workout.Results, scoring.PartScore{
				UserID: *row.UserID, Rx: row.Rx, TimeSeconds: row.TimeSeconds, Rounds: row.Rounds, Reps: row.Reps,
			})
		}
		out[row.WodID] = workout
	}
	return out, nil
}

// TypedWOD returns WOD wodID of challenge challengeID, and false when the
// challenge has no such WOD. Its results are those that count, filtered as
// the results of WODsOf in window w: carried by an activity not deleted,
// started in w, of a participant, abandoned ones included, never of a
// deleted account. A result has only the values of the way its WOD counts,
// the others read as 0, as the time of a For Time not finished.
func (r *Repository) TypedWOD(ctx context.Context, challengeID, wodID string, w scoring.Window) (TypedWOD, bool, error) {
	var rows []struct {
		Day                       time.Time
		Format, Variant           string
		UserID                    *string
		Rx                        bool
		TimeSeconds, Rounds, Reps int
	}
	// One line per result that counts, one for a WOD without any.
	err := db.Conn(ctx, r.db).Raw(
		`SELECT d.day, COALESCE(d.format, '') AS format, COALESCE(d.variant, '') AS variant,
			res.user_id, COALESCE(res.rx, false) AS rx, COALESCE(res.time_seconds, 0) AS time_seconds,
			COALESCE(res.rounds, 0) AS rounds, COALESCE(res.reps, 0) AS reps
		FROM wods d
		LEFT JOIN LATERAL (
			SELECT res.* FROM wod_results res
			JOIN activities a ON a.id = res.activity_id
			JOIN participants p ON p.challenge_id = d.challenge_id AND p.user_id = res.user_id
			JOIN users u ON u.id = res.user_id
			WHERE res.wod_id = d.id AND a.deleted_at IS NULL AND u.anonymized_at IS NULL
				AND a.started_at >= @from AND a.started_at < @to
		) res ON true
		WHERE d.id = @wod AND d.challenge_id = @challenge
		ORDER BY res.user_id`,
		map[string]any{"wod": wodID, "challenge": challengeID, "from": w.Start, "to": w.End},
	).Scan(&rows).Error
	if err != nil {
		return TypedWOD{}, false, fmt.Errorf("read wod results: %w", err)
	}
	if len(rows) == 0 {
		return TypedWOD{}, false, nil
	}
	// A date reads as its midnight in UTC: only its date counts.
	day := rows[0].Day.UTC()
	out := TypedWOD{
		Day:     scoring.StartOfDay(day.Year(), day.Month(), day.Day(), w.Location),
		Format:  rows[0].Format,
		Variant: rows[0].Variant,
	}
	for _, row := range rows {
		if row.UserID != nil {
			out.Results = append(out.Results, scoring.PartScore{
				UserID: *row.UserID, Rx: row.Rx, TimeSeconds: row.TimeSeconds, Rounds: row.Rounds, Reps: row.Reps,
			})
		}
	}
	return out, true, nil
}

// DeletedAccounts returns which of ids are deleted (anonymized) accounts.
func (r *Repository) DeletedAccounts(ctx context.Context, ids []string) (map[string]bool, error) {
	out := make(map[string]bool)
	if len(ids) == 0 {
		return out, nil
	}
	var deleted []string
	err := db.Conn(ctx, r.db).Raw(
		`SELECT id FROM users WHERE id IN @ids AND anonymized_at IS NOT NULL`,
		map[string]any{"ids": ids},
	).Scan(&deleted).Error
	if err != nil {
		return nil, fmt.Errorf("read deleted accounts: %w", err)
	}
	for _, id := range deleted {
		out[id] = true
	}
	return out, nil
}

// Snapshots returns the frozen ranking of each category of challenge
// challengeID by category type, and when they were frozen; none until the
// worker has finalized the challenge. The time is the latest of the rows.
func (r *Repository) Snapshots(ctx context.Context, challengeID string) (map[string]json.RawMessage, time.Time, error) {
	var rows []struct {
		CategoryType string
		Payload      []byte
		CreatedAt    time.Time
	}
	err := db.Conn(ctx, r.db).Raw(
		`SELECT category_type, payload, created_at FROM result_snapshot WHERE challenge_id = @id ORDER BY created_at`,
		map[string]any{"id": challengeID},
	).Scan(&rows).Error
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("read result snapshots: %w", err)
	}
	out := make(map[string]json.RawMessage, len(rows))
	var createdAt time.Time
	for _, row := range rows {
		out[row.CategoryType] = row.Payload
		createdAt = row.CreatedAt.UTC()
	}
	return out, createdAt, nil
}

// SnapshotsOf returns the frozen ranking of each category of challengeIDs,
// by challenge ID then category type; nothing for a challenge the worker has
// not finalized yet.
func (r *Repository) SnapshotsOf(ctx context.Context, challengeIDs []string) (map[string]map[string]json.RawMessage, error) {
	out := make(map[string]map[string]json.RawMessage)
	if len(challengeIDs) == 0 {
		return out, nil
	}
	var rows []struct {
		ChallengeID  string
		CategoryType string
		Payload      []byte
	}
	err := db.Conn(ctx, r.db).Raw(
		`SELECT challenge_id, category_type, payload FROM result_snapshot WHERE challenge_id IN @ids`,
		map[string]any{"ids": challengeIDs},
	).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("read result snapshots: %w", err)
	}
	for _, row := range rows {
		if out[row.ChallengeID] == nil {
			out[row.ChallengeID] = make(map[string]json.RawMessage)
		}
		out[row.ChallengeID][row.CategoryType] = row.Payload
	}
	return out, nil
}
