//go:build integration

package main

import (
	"crypto/sha256"
	"errors"
	"io"
	"log/slog"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"gorm.io/gorm"

	"github.com/damchi/sport-challenge-api/internal/activity"
	"github.com/damchi/sport-challenge-api/internal/challenge"
	"github.com/damchi/sport-challenge-api/internal/closure"
	"github.com/damchi/sport-challenge-api/internal/leaderboard"
	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/platform/auth"
	"github.com/damchi/sport-challenge-api/internal/platform/buildinfo"
	"github.com/damchi/sport-challenge-api/internal/platform/clock"
	"github.com/damchi/sport-challenge-api/internal/platform/db"
	"github.com/damchi/sport-challenge-api/internal/platform/db/testdb"
	"github.com/damchi/sport-challenge-api/internal/scoring"
)

// recordNow is a Thursday: week 2 of a challenge started on Monday
// 2026-06-01 in Toronto, whose week 1 ended on 2026-06-08.
var recordNow = time.Date(2026, 6, 11, 16, 0, 0, 0, time.UTC)

// recording wires the modules as run does, at recordNow, for a user whose
// profile is complete.
type recording struct {
	t          *testing.T
	pool       *pgxpool.Pool
	gdb        *gorm.DB
	clock      *clock.FakeClock
	activities *activity.Service
	user       string
}

func newRecording(t *testing.T) recording {
	t.Helper()
	pool := testdb.New(t)
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	gdb, err := db.NewGorm(pool, logger)
	if err != nil {
		t.Fatal(err)
	}
	clk := clock.NewFake(recordNow)
	activities := wire(gdb, clk, logger, deletedAtAuth0{}, 24*time.Hour, buildinfo.Get(), testSubjectKey).activities

	var id string
	if err := pool.QueryRow(t.Context(), "INSERT INTO users (auth_subject, pseudo, first_name, last_name, division) VALUES ('email|runner', 'runner', 'Rose', 'Runner', 'women') RETURNING id").Scan(&id); err != nil {
		t.Fatal(err)
	}
	return recording{t: t, pool: pool, gdb: gdb, clock: clk, activities: activities, user: id}
}

// toronto is local time in Toronto, in UTC.
func toronto(t *testing.T, y, mo, d, h int) time.Time {
	t.Helper()
	loc, err := time.LoadLocation("America/Toronto")
	if err != nil {
		t.Fatal(err)
	}
	return time.Date(y, time.Month(mo), d, h, 0, 0, 0, loc).UTC()
}

// weeksAfter is the end, in UTC, of a window of weeks weeks from start, a
// local midnight in Toronto: weeks counted in local days, so a time change
// in between moves no end by an hour (never 7 × 24 h).
func weeksAfter(t *testing.T, start time.Time, weeks int) time.Time {
	t.Helper()
	loc, err := time.LoadLocation("America/Toronto")
	if err != nil {
		t.Fatal(err)
	}
	return start.In(loc).AddDate(0, 0, 7*weeks).UTC()
}

// challenge inserts a public challenge of weeks weeks from local midnight
// of day in Toronto, created by the user. status is the user's
// participation ("" when they never joined).
func (r recording) challenge(day [3]int, weeks int, status string, deleted bool) string {
	r.t.Helper()
	start := toronto(r.t, day[0], day[1], day[2], 0)
	end := weeksAfter(r.t, start, weeks)
	var deletedAt *time.Time
	if deleted {
		deletedAt = &recordNow
	}
	var id string
	if err := r.pool.QueryRow(r.t.Context(), `INSERT INTO challenges (title, visibility, timezone, starts_at, ends_at, created_by, deleted_at)
		VALUES ('Spring', 'public', 'America/Toronto', $1, $2, $3, $4) RETURNING id`, start, end, r.user, deletedAt).Scan(&id); err != nil {
		r.t.Fatal(err)
	}
	if status == "" {
		return id
	}
	if _, err := r.pool.Exec(r.t.Context(), "INSERT INTO challenge_creators (challenge_id, user_id) VALUES ($1, $2)", id, r.user); err != nil {
		r.t.Fatal(err)
	}
	var abandonedAt *time.Time
	if status == string(challenge.ParticipantAbandoned) {
		abandonedAt = &start
	}
	if _, err := r.pool.Exec(r.t.Context(), "INSERT INTO participants VALUES ($1, $2, $3, $4, $5)", id, r.user, status, start, abandonedAt); err != nil {
		r.t.Fatal(err)
	}
	return id
}

func (r recording) record(startedAt time.Time) (activity.Recorded, error) {
	d := 5000
	return r.activities.Record(r.t.Context(), r.user, nil, activity.Draft{SportCode: "run", StartedAt: startedAt, DurationSeconds: 1500, DistanceMeters: &d})
}

func (r recording) count() int {
	r.t.Helper()
	var n int
	if err := r.pool.QueryRow(r.t.Context(), "SELECT count(*) FROM activities WHERE user_id = $1", r.user).Scan(&n); err != nil {
		r.t.Fatal(err)
	}
	return n
}

func TestRecordCountsInTheChallengesJoined(t *testing.T) {
	r := newRecording(t)
	monday := r.challenge([3]int{2026, 6, 1}, 3, "active", false) // in week 2 at recordNow
	second := r.challenge([3]int{2026, 6, 8}, 2, "active", false) // in week 1 at recordNow

	got, err := r.record(toronto(t, 2026, 6, 10, 7))
	if err != nil {
		t.Fatal(err)
	}
	// Memberships lists by start: monday first.
	if !got.Created || !slices.Equal(challengeIDs(got.Contributions), []string{monday, second}) {
		t.Fatalf("Record() = %+v, want created, counting in both challenges", got)
	}
}

// distanceCategory gives challenge id a title and its cumulative distance
// category, with factors as frozen by former challenges, or none when
// factors is empty.
func (r recording) distanceCategory(id, title, factors string) {
	r.t.Helper()
	if _, err := r.pool.Exec(r.t.Context(), "UPDATE challenges SET title = $1 WHERE id = $2", title, id); err != nil {
		r.t.Fatal(err)
	}
	if _, err := r.pool.Exec(r.t.Context(), `INSERT INTO categories (challenge_id, type, position, params)
		VALUES ($1, 'cumulative_distance', 2, CASE WHEN $2::text = '' THEN '{}'::jsonb ELSE jsonb_build_object('factors', $2::jsonb) END)`, id, factors); err != nil {
		r.t.Fatal(err)
	}
}

// challengeIDs are the challenges of contributions, nil for none.
func challengeIDs(contributions []activity.Contribution) []string {
	var ids []string
	for _, c := range contributions {
		ids = append(ids, c.ChallengeID)
	}
	return ids
}

// TestActivityContributions: a ride counting in several challenges brings
// each its distance weighed by the factor of the catalogue, 0.3 in a run
// challenge, none in a ride challenge, whatever the factors still frozen in
// the categories (README §2.4), and its duration; a challenge without a
// distance category gets the duration only; a deleted challenge never
// appears. The challenge listing shows that challenge alone. The
// contributions add up to the total of the leaderboard.
func TestActivityContributions(t *testing.T) {
	r := newRecording(t)
	first := r.challenge([3]int{2026, 6, 1}, 3, "active", false)
	// Factors frozen at creation, ignored: the catalogue weighs the ride.
	r.distanceCategory(first, "Défi 100 km", `{"ride": 1}`)
	second := r.challenge([3]int{2026, 6, 8}, 2, "active", false)
	// No factors at all: the distance counts all the same.
	r.distanceCategory(second, "Vélo d'été", "")
	if _, err := r.pool.Exec(t.Context(), "UPDATE challenges SET reference_sport = 'ride' WHERE id = $1", second); err != nil {
		t.Fatal(err)
	}
	deleted := r.challenge([3]int{2026, 6, 1}, 3, "active", true)
	r.distanceCategory(deleted, "Supprimé", `{"ride": 1}`)
	// Without a distance category (the fixtures of the lock tests have
	// none either): the duration only. From Tuesday: listed second.
	bare := r.challenge([3]int{2026, 6, 2}, 2, "active", false)

	ridden := 20005
	rec, err := r.activities.Record(t.Context(), r.user, nil, activity.Draft{SportCode: "ride", StartedAt: toronto(t, 2026, 6, 10, 7), DurationSeconds: 3600, DistanceMeters: &ridden})
	if err != nil {
		t.Fatal(err)
	}
	if *rec.DistanceMeters != 20005 {
		t.Fatalf("activity distance = %d, want its real 20005 m", *rec.DistanceMeters)
	}
	metersOf := func(meters int) *int { return &meters }
	want := []activity.Contribution{
		{ChallengeID: first, ChallengeTitle: "Défi 100 km", DistanceMeters: metersOf(6002), DurationSeconds: 3600},
		{ChallengeID: bare, ChallengeTitle: "Spring", DurationSeconds: 3600},
		{ChallengeID: second, ChallengeTitle: "Vélo d'été", DistanceMeters: metersOf(20005), DurationSeconds: 3600},
	}
	if !reflect.DeepEqual(rec.Contributions, want) {
		t.Fatalf("Record() contributions %+v, want %+v", rec.Contributions, want)
	}

	mine, err := r.activities.Mine(t.Context(), r.user, activity.Filter{}, 20, nil)
	if err != nil || len(mine.Items) != 1 || !reflect.DeepEqual(mine.Items[0].Contributions, want) {
		t.Fatalf("Mine() = %+v, %v, want contributions %+v", mine, err, want)
	}
	page, err := r.activities.OfParticipant(t.Context(), auth.Actor{ID: r.user}, first, r.user, 20, nil)
	if err != nil || len(page.Items) != 1 || !reflect.DeepEqual(page.Items[0].Contributions, want[:1]) {
		t.Fatalf("OfParticipant() = %+v, %v, want contributions %+v", page, err, want[:1])
	}

	// The same ride again: the contributions to the run challenge add up to
	// its leaderboard total, rounded per activity (12004 m, not the 12003 m
	// of the rounded total).
	distance := 20005
	again, err := r.activities.Record(t.Context(), r.user, nil, activity.Draft{SportCode: "ride", StartedAt: toronto(t, 2026, 6, 11, 7), DurationSeconds: 3600, DistanceMeters: &distance})
	if err != nil || *again.Contributions[0].DistanceMeters != 6002 {
		t.Fatalf("Record() = %+v, %v, want 6002 m in the run challenge", again.Contributions, err)
	}
	loc, err := time.LoadLocation("America/Toronto")
	if err != nil {
		t.Fatal(err)
	}
	start := toronto(t, 2026, 6, 1, 0)
	window := scoring.Window{Start: start, End: weeksAfter(t, start, 3), Location: loc, Now: recordNow}
	totals, err := leaderboard.NewRepository(r.gdb).ActivitiesOf(t.Context(), []leaderboard.Scope{{ChallengeID: first, Window: window, ReferenceSport: "run"}})
	if err != nil {
		t.Fatal(err)
	}
	leaderboardMeters := 0
	for _, total := range totals[first] {
		leaderboardMeters += *total.DistanceMeters
	}
	if contributed := *want[0].DistanceMeters + *again.Contributions[0].DistanceMeters; leaderboardMeters != contributed || contributed != 12004 {
		t.Fatalf("leaderboard total = %d m, want the %d m of the contributions", leaderboardMeters, contributed)
	}
}

// TestWalkContributions: a slow walk brings a run challenge at most its
// distance at 4 km/h, rounded per activity, and a walk challenge its real
// duration; the activity keeps its real duration, and the contributions add
// up to the cumulative time of the leaderboard (README §2.4 bis).
func TestWalkContributions(t *testing.T) {
	r := newRecording(t)
	run := r.challenge([3]int{2026, 6, 1}, 3, "active", false)
	walk := r.challenge([3]int{2026, 6, 1}, 3, "active", false)
	if _, err := r.pool.Exec(t.Context(), "UPDATE challenges SET reference_sport = 'walk' WHERE id = $1", walk); err != nil {
		t.Fatal(err)
	}
	contributed := map[string]int{}
	for index, tt := range []struct {
		seconds, meters, inRun int
	}{
		{14400, 10005, 9005}, // 9 004.5 s rounded up
		{3600, 5000, 3600},   // at 5 km/h: its real duration
	} {
		meters := tt.meters
		rec, err := r.activities.Record(t.Context(), r.user, nil, activity.Draft{SportCode: "walk", StartedAt: toronto(t, 2026, 6, 10+index, 7), DurationSeconds: tt.seconds, DistanceMeters: &meters})
		if err != nil {
			t.Fatal(err)
		}
		byChallenge := map[string]int{}
		for _, contribution := range rec.Contributions {
			byChallenge[contribution.ChallengeID] = contribution.DurationSeconds
		}
		if rec.DurationSeconds != tt.seconds || byChallenge[run] != tt.inRun || byChallenge[walk] != tt.seconds {
			t.Fatalf("Record() = %d s, contributions %v, want %d s, %d s to the run challenge and %d s to the walk challenge", rec.DurationSeconds, byChallenge, tt.seconds, tt.inRun, tt.seconds)
		}
		contributed[run] += byChallenge[run]
		contributed[walk] += byChallenge[walk]
	}
	mine, err := r.activities.Mine(t.Context(), r.user, activity.Filter{}, 20, nil)
	if err != nil || len(mine.Items) != 2 || mine.Items[0].DurationSeconds+mine.Items[1].DurationSeconds != 18000 {
		t.Fatalf("Mine() = %+v, %v, want the real 18000 s", mine, err)
	}
	page, err := r.activities.OfParticipant(t.Context(), auth.Actor{ID: r.user}, run, r.user, 20, nil)
	if err != nil || len(page.Items) != 2 || page.Items[0].Contributions[0].DurationSeconds+page.Items[1].Contributions[0].DurationSeconds != 12605 {
		t.Fatalf("OfParticipant() = %+v, %v, want the 12605 s retained", page, err)
	}
	loc, err := time.LoadLocation("America/Toronto")
	if err != nil {
		t.Fatal(err)
	}
	start := toronto(t, 2026, 6, 1, 0)
	window := scoring.Window{Start: start, End: weeksAfter(t, start, 3), Location: loc, Now: recordNow}
	totals, err := leaderboard.NewRepository(r.gdb).ActivitiesOf(t.Context(), []leaderboard.Scope{
		{ChallengeID: run, Window: window, ReferenceSport: "run"},
		{ChallengeID: walk, Window: window, ReferenceSport: "walk"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for challengeID, want := range map[string]int{run: 12605, walk: 18000} {
		leaderboardSeconds := 0
		for _, total := range totals[challengeID] {
			leaderboardSeconds += total.DurationSeconds
		}
		if leaderboardSeconds != contributed[challengeID] || leaderboardSeconds != want {
			t.Fatalf("leaderboard total = %d s, want the %d s of the contributions (%d s)", leaderboardSeconds, contributed[challengeID], want)
		}
	}
}

func TestRecordWeekLocked(t *testing.T) {
	r := newRecording(t)
	r.challenge([3]int{2026, 6, 1}, 3, "active", false)
	r.challenge([3]int{2026, 4, 27}, 2, "active", false) // finished on 2026-05-11

	for name, startedAt := range map[string]time.Time{
		"week ended":                      toronto(t, 2026, 6, 3, 7),
		"window of a finished challenge":  toronto(t, 2026, 5, 2, 7),
		"last second of the ended week 1": toronto(t, 2026, 6, 8, 0).Add(-time.Second),
	} {
		_, err := r.record(startedAt)
		var appErr *apperr.Error
		if !errors.As(err, &appErr) || appErr.Code != apperr.CodeWeekLocked {
			t.Fatalf("%s: error = %v, want week_locked", name, err)
		}
	}
	if r.count() != 0 {
		t.Fatalf("%d rows, want none", r.count())
	}
}

// TestRunAcrossTheEndOfAWeek follows SC-API-121 end to end: a run from
// Sunday 23:30 to Monday 00:30 can be entered once done, until 7 am on
// Monday, when its week locks; it counts for the week it started in, and the
// week is judged, its eliminations recorded, at 7 am, not at its end.
func TestRunAcrossTheEndOfAWeek(t *testing.T) {
	r := newRecording(t)
	id := r.challenge([3]int{2026, 6, 1}, 3, "active", false) // week 2 ends on Monday 2026-06-15
	if _, err := r.pool.Exec(t.Context(), `INSERT INTO categories (challenge_id, type, position, params)
		VALUES ($1, 'elimination', 1, '{"sport": "run", "step_meters": 2000}')`, id); err != nil {
		t.Fatal(err)
	}
	other := r.newUser("other")
	r.join(id, other, "active")
	// Both run 500 m in week 1, under its 1 km, and 1 km in week 2: 1 km
	// short of its double, 2 km.
	for _, u := range []string{r.user, other} {
		for _, at := range []time.Time{toronto(t, 2026, 6, 2, 7), toronto(t, 2026, 6, 9, 7)} {
			meters := 500
			if at.After(toronto(t, 2026, 6, 8, 0)) {
				meters = 1000
			}
			if _, err := r.pool.Exec(t.Context(), `INSERT INTO activities (user_id, sport_code, started_at, duration_seconds, distance_meters)
				VALUES ($1, 'run', $2, 1800, $3)`, u, at, meters); err != nil {
				t.Fatal(err)
			}
		}
	}
	weekEnd, lock := toronto(t, 2026, 6, 15, 0), toronto(t, 2026, 6, 15, 7)
	worker := closure.NewService(closure.NewRepository(r.gdb), leaderboard.NewRepository(r.gdb), r.clock, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	eliminated := func() []string {
		t.Helper()
		var users []string
		rows, err := r.pool.Query(t.Context(), "SELECT user_id FROM elimination WHERE challenge_id = $1 AND week_number = 2 ORDER BY user_id", id)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var u string
			if err := rows.Scan(&u); err != nil {
				t.Fatal(err)
			}
			users = append(users, u)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return users
	}

	// Entered at 6:30 am on Monday, after the end of its week, before 7 am.
	r.clock.Set(weekEnd.Add(6*time.Hour + 30*time.Minute))
	d := 3000
	across := activity.Draft{SportCode: "run", StartedAt: weekEnd.Add(-30 * time.Minute), DurationSeconds: 3600, DistanceMeters: &d}
	rec, err := r.activities.Record(t.Context(), r.user, nil, across)
	if err != nil || len(rec.Contributions) != 1 || rec.Locked {
		t.Fatalf("Record() = %+v, %v, want it counting in the challenge, not locked", rec, err)
	}
	if _, err := worker.CloseWeeks(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := eliminated(); len(got) != 0 {
		t.Fatalf("eliminated in week 2 before 7 am: %v, want nobody", got)
	}

	// From 7 am, the week is locked and judged: the run counts for week 2.
	r.clock.Set(lock)
	late := across
	late.StartedAt = weekEnd.Add(-2 * time.Hour)
	_, err = r.activities.Record(t.Context(), other, nil, late)
	wantLocked(t, err)
	if _, err := worker.CloseWeeks(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := eliminated(); !slices.Equal(got, []string{other}) {
		t.Fatalf("eliminated in week 2: %v, want only %s, who did not reach 2 km", got, other)
	}
}

func TestRecordCountsNowhere(t *testing.T) {
	r := newRecording(t)
	// Week 1 ended in all three, but the user no longer competes in the
	// first (a creator who abandoned), the second is deleted and the third
	// was never joined.
	r.challenge([3]int{2026, 5, 25}, 3, "abandoned", false)
	r.challenge([3]int{2026, 5, 25}, 3, "active", true)
	r.challenge([3]int{2026, 5, 25}, 3, "", false)

	for name, startedAt := range map[string]time.Time{
		"outside every window":                   toronto(t, 2026, 1, 10, 7),
		"abandoned, deleted and not joined only": toronto(t, 2026, 5, 27, 7),
	} {
		got, err := r.record(startedAt)
		if err != nil || !got.Created || len(got.Contributions) != 0 {
			t.Fatalf("%s: %+v, %v, want recorded, counting nowhere", name, got, err)
		}
	}
	if r.count() != 2 {
		t.Fatalf("%d rows, want 2", r.count())
	}
}

// TestChangeActivityLockedInAnyChallenge: an activity counting in two
// challenges is locked as soon as its week has ended in one of them, for a
// move as for a deletion.
func TestChangeActivityLockedInAnyChallenge(t *testing.T) {
	r := newRecording(t)
	first := r.challenge([3]int{2026, 6, 1}, 3, "active", false)  // week 2 at recordNow
	second := r.challenge([3]int{2026, 6, 4}, 2, "active", false) // weeks from Thursday: week 1 ended on 2026-06-11
	d := 5000
	run := activity.Draft{SportCode: "run", DurationSeconds: 1500, DistanceMeters: &d}

	rec, err := r.record(toronto(t, 2026, 6, 11, 7)) // week 2 of both
	if err != nil || !slices.Equal(challengeIDs(rec.Contributions), []string{first, second}) {
		t.Fatalf("Record() = %+v, %v, want it counting in both challenges", rec, err)
	}
	// Into week 1 of the second, ended; week 2 of the first, not ended.
	run.StartedAt = toronto(t, 2026, 6, 9, 7)
	_, err = r.activities.Update(t.Context(), r.user, rec.ID, run)
	wantLocked(t, err)

	// Recorded in that week before it ended: locked for a move and a deletion.
	var locked string
	if err := r.pool.QueryRow(t.Context(), `INSERT INTO activities (user_id, sport_code, started_at, duration_seconds, distance_meters)
		VALUES ($1, 'run', $2, 1500, 5000) RETURNING id`, r.user, toronto(t, 2026, 6, 9, 7)).Scan(&locked); err != nil {
		t.Fatal(err)
	}
	run.StartedAt = toronto(t, 2026, 6, 11, 9)
	_, err = r.activities.Update(t.Context(), r.user, locked, run)
	wantLocked(t, err)
	wantLocked(t, r.activities.Delete(t.Context(), r.user, locked))

	got, err := r.activities.Update(t.Context(), r.user, rec.ID, run)
	if err != nil || !slices.Equal(challengeIDs(got.Contributions), []string{first, second}) {
		t.Fatalf("Update() = %+v, %v, want it counting in both challenges", got, err)
	}
	if err := r.activities.Delete(t.Context(), r.user, rec.ID); err != nil {
		t.Fatal(err)
	}
	var live []string
	rows, err := r.pool.Query(t.Context(), "SELECT id FROM activities WHERE user_id = $1 AND deleted_at IS NULL", r.user)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		live = append(live, id)
	}
	if rows.Err() != nil || !slices.Equal(live, []string{locked}) {
		t.Fatalf("live activities %v, %v, want only the locked one", live, rows.Err())
	}
}

func wantLocked(t *testing.T, err error) {
	t.Helper()
	var appErr *apperr.Error
	if !errors.As(err, &appErr) || appErr.Code != apperr.CodeWeekLocked {
		t.Fatalf("error = %v, want week_locked", err)
	}
}

// userProfile is what insertUser sets beyond the subject and the names
// (Test User): the subject as pseudo, subject@example.com as e-mail, and a
// division. Unset fields are stored as NULL.
type userProfile struct {
	pseudo, email bool
	division      string
}

// insertUser inserts a user of subject, named Test User, with profile, and
// returns its id.
func insertUser(t *testing.T, pool *pgxpool.Pool, subject string, profile userProfile) string {
	t.Helper()
	var pseudo, email, division *string
	if profile.pseudo {
		pseudo = &subject
	}
	if profile.email {
		address := subject + "@example.com"
		email = &address
	}
	if profile.division != "" {
		division = &profile.division
	}
	var id string
	if err := pool.QueryRow(t.Context(), `INSERT INTO users (auth_subject, pseudo, first_name, last_name, email, division)
		VALUES ($1, $2, 'Test', 'User', $3, $4) RETURNING id`, subject, pseudo, email, division).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// exec runs sql with args on pool, t failing on an error.
func exec(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

// newUser inserts a user with a complete profile.
func (r recording) newUser(pseudo string) string {
	r.t.Helper()
	var id string
	if err := r.pool.QueryRow(r.t.Context(), "INSERT INTO users (auth_subject, pseudo, first_name, last_name, division) VALUES ($1, $2, 'Test', 'User', 'women') RETURNING id", "email|"+pseudo, pseudo).Scan(&id); err != nil {
		r.t.Fatal(err)
	}
	return id
}

// join makes userID a participant of challengeID with status.
func (r recording) join(challengeID, userID, status string) {
	r.t.Helper()
	var abandonedAt *time.Time
	if status == string(challenge.ParticipantAbandoned) {
		abandonedAt = &recordNow
	}
	if _, err := r.pool.Exec(r.t.Context(), "INSERT INTO participants VALUES ($1, $2, $3, $4, $5)", challengeID, userID, status, recordNow, abandonedAt); err != nil {
		r.t.Fatal(err)
	}
}

// invite makes userID an invitee of challengeID: a link of its creator,
// opened by userID and valid at recordNow. Its expiry is set past week 1 on
// purpose, so that the role is still "invited" at recordNow.
func (r recording) invite(challengeID, userID string) {
	r.t.Helper()
	hash := sha256.Sum256([]byte(challengeID + userID))
	var id string
	if err := r.pool.QueryRow(r.t.Context(), `INSERT INTO invitations (challenge_id, invited_by, token_hash, expires_at, created_at)
		VALUES ($1, $2, $3, $4, $5) RETURNING id`, challengeID, r.user, hash[:], recordNow.Add(24*time.Hour), recordNow).Scan(&id); err != nil {
		r.t.Fatal(err)
	}
	if _, err := r.pool.Exec(r.t.Context(), "INSERT INTO invitation_recipients (invitation_id, user_id, created_at) VALUES ($1, $2, $3)", id, userID, recordNow); err != nil {
		r.t.Fatal(err)
	}
}

// TestListParticipantActivitiesVisibility follows the rights matrix of
// README §5.7 end to end: the activities of a participant are shown to the
// participants of the challenge, abandoned ones included, and its creators;
// a non-participant of a public challenge sees the leaderboard only, and a
// private challenge stays hidden.
func TestListParticipantActivitiesVisibility(t *testing.T) {
	r := newRecording(t)
	public := r.challenge([3]int{2026, 6, 1}, 3, "active", false)
	private := r.challenge([3]int{2026, 6, 1}, 3, "active", false)
	deleted := r.challenge([3]int{2026, 6, 1}, 3, "active", true)
	if _, err := r.pool.Exec(t.Context(), "UPDATE challenges SET visibility = 'private' WHERE id = $1", private); err != nil {
		t.Fatal(err)
	}
	runner, quitter, outsider, invitee := r.newUser("runner2"), r.newUser("quitter"), r.newUser("outsider"), r.newUser("invitee")
	for _, c := range []string{public, private} {
		r.join(c, runner, "active")
		r.join(c, quitter, "abandoned")
	}
	r.invite(private, invitee)
	// The creator's activities: one in the window, one before it.
	in, err := r.record(toronto(t, 2026, 6, 10, 7))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.record(toronto(t, 2026, 5, 20, 7)); err != nil {
		t.Fatal(err)
	}
	// Joined afterwards: another challenge of the creator, from Thursday
	// 2026-06-04, whose week 1 (holding the activity) ended on 2026-06-11.
	// It locks the activity for its author but never shows through here.
	r.challenge([3]int{2026, 6, 4}, 3, "active", false)
	mine, err := r.activities.Mine(t.Context(), r.user, activity.Filter{}, 1, nil)
	if err != nil || len(mine.Items) != 1 || mine.Items[0].ID != in.ID || !mine.Items[0].Locked {
		t.Fatalf("Mine() = %+v, %v, want the activity locked for its author", mine, err)
	}

	tests := []struct {
		name      string
		actor     string
		challenge string
		target    string
		want      apperr.Code // empty: the activity in the window
	}{
		{name: "participant, private", actor: runner, challenge: private, target: r.user},
		{name: "abandoned participant, private", actor: quitter, challenge: private, target: r.user},
		{name: "creator reads an abandoned participant", actor: r.user, challenge: private, target: quitter},
		{name: "own activities", actor: r.user, challenge: public, target: r.user},
		{name: "non-participant of a public challenge", actor: outsider, challenge: public, target: r.user, want: apperr.CodeNotFound},
		{name: "non-participant of a private challenge", actor: outsider, challenge: private, target: r.user, want: apperr.CodeChallengeNotFound},
		// Invited: the challenge shows, its activities do not.
		{name: "invitee of a private challenge", actor: invitee, challenge: private, target: r.user, want: apperr.CodeNotFound},
		{name: "target who never joined", actor: runner, challenge: public, target: outsider, want: apperr.CodeNotFound},
		{name: "deleted challenge", actor: r.user, challenge: deleted, target: r.user, want: apperr.CodeChallengeNotFound},
		{name: "missing challenge", actor: runner, challenge: "4b3a2c1d-0e9f-4a8b-9c7d-6e5f4a3b2c1d", target: r.user, want: apperr.CodeChallengeNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			page, err := r.activities.OfParticipant(t.Context(), auth.Actor{ID: tt.actor}, tt.challenge, tt.target, 20, nil)
			if tt.want != "" {
				var appErr *apperr.Error
				if !errors.As(err, &appErr) || appErr.Code != tt.want {
					t.Fatalf("error = %v, want %s", err, tt.want)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if tt.target != r.user {
				if len(page.Items) != 0 {
					t.Fatalf("items %+v, want none: the target recorded nothing", page.Items)
				}
				return
			}
			// The window only; this challenge only, for where it counts and
			// whether it is locked.
			if len(page.Items) != 1 || page.Items[0].ID != in.ID || !slices.Equal(challengeIDs(page.Items[0].Contributions), []string{tt.challenge}) || page.Items[0].Locked {
				t.Fatalf("items %+v, want the activity in the window, counting in %s only, unlocked there", page.Items, tt.challenge)
			}
		})
	}
}

// TestListActivitiesOfAnAbandonedParticipant pins the decision of SC-API-080
// (README §5.7): the activities of a participant who abandoned stay visible to
// the participants of the challenge, within its window, both before and after
// the abandonment (those no longer count there); an activity outside the
// window never shows. An exclusion is stored as an abandonment (status and
// abandoned_at, abandonParticipation), so it is covered too.
func TestListActivitiesOfAnAbandonedParticipant(t *testing.T) {
	r := newRecording(t)
	c := r.challenge([3]int{2026, 6, 1}, 3, "abandoned", false)
	// The creator abandoned on 2026-06-08, in the middle of the window.
	if _, err := r.pool.Exec(t.Context(), "UPDATE participants SET abandoned_at = $1 WHERE challenge_id = $2 AND user_id = $3",
		toronto(t, 2026, 6, 8, 12), c, r.user); err != nil {
		t.Fatal(err)
	}
	runner := r.newUser("runner3")
	r.join(c, runner, "active")
	after, err := r.record(toronto(t, 2026, 6, 10, 7))
	if err != nil {
		t.Fatal(err)
	}
	// Week 1 locked before the abandonment, so it stays locked: entered
	// before, never through the service now.
	var before string
	if err := r.pool.QueryRow(t.Context(), `INSERT INTO activities (user_id, sport_code, started_at, duration_seconds, distance_meters)
		VALUES ($1, 'run', $2, 1500, 5000) RETURNING id`, r.user, toronto(t, 2026, 6, 3, 7)).Scan(&before); err != nil {
		t.Fatal(err)
	}
	if _, err := r.record(toronto(t, 2026, 6, 3, 9)); !errors.Is(err, apperr.New(apperr.CodeWeekLocked, nil)) {
		t.Fatalf("record in week 1 after the abandonment: %v, want week_locked", err)
	}
	want := []string{after.ID, before}
	if _, err := r.record(toronto(t, 2026, 5, 20, 7)); err != nil { // before the window
		t.Fatal(err)
	}
	page, err := r.activities.OfParticipant(t.Context(), auth.Actor{ID: runner}, c, r.user, 20, nil)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, item := range page.Items {
		if len(item.Contributions) != 0 {
			t.Fatalf("activity %s counts in %v, want nowhere: its author abandoned", item.ID, challengeIDs(item.Contributions))
		}
		if item.ID == before && !item.Locked {
			t.Fatalf("activity %s of week 1 unlocked, want it locked: the week locked before the abandonment", item.ID)
		}
		got = append(got, item.ID)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("activities %v, want %v: after and before the abandonment, most recent first, not the one outside the window", got, want)
	}
}

func TestListMyActivities(t *testing.T) {
	r := newRecording(t)
	c := r.challenge([3]int{2026, 6, 1}, 3, "active", false)
	week2, err := r.record(toronto(t, 2026, 6, 10, 7))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.pool.Exec(t.Context(), `INSERT INTO activities (user_id, sport_code, started_at, duration_seconds, distance_meters)
		VALUES ($1, 'run', $2, 1500, 5000)`, r.user, toronto(t, 2026, 6, 3, 7)); err != nil {
		t.Fatal(err)
	}

	page, err := r.activities.Mine(t.Context(), r.user, activity.Filter{}, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Items[0].ID != week2.ID || page.Items[0].Locked || !slices.Equal(challengeIDs(page.Items[0].Contributions), []string{c}) || page.Next == nil {
		t.Fatalf("first page %+v, want the run of week 2, unlocked, and a next page", page)
	}
	page, err = r.activities.Mine(t.Context(), r.user, activity.Filter{}, 1, page.Next)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || !page.Items[0].Locked || page.Next != nil {
		t.Fatalf("second page %+v, want the run of week 1, locked, and no next page", page)
	}
}

// TestMySummaryTotals reads the figures of the profile through the modules
// wired as run does: the total duration of the activities, deleted ones left
// out, and the number of challenges joined, whatever their status,
// abandoned ones included (README §2.8).
func TestMySummaryTotals(t *testing.T) {
	r := newRecording(t)
	sum, err := r.activities.MySummary(t.Context(), r.user, "America/Toronto")
	if err != nil {
		t.Fatal(err)
	}
	if sum.Total != 0 || sum.TotalDurationSeconds != 0 || sum.ChallengeCount != 0 {
		t.Fatalf("summary %+v, want zeros without any activity or challenge", sum)
	}

	r.challenge([3]int{2026, 7, 6}, 2, "active", false)    // upcoming
	r.challenge([3]int{2026, 6, 1}, 3, "active", false)    // ongoing
	r.challenge([3]int{2026, 4, 6}, 2, "active", false)    // finished
	r.challenge([3]int{2026, 6, 1}, 3, "abandoned", false) // abandoned
	r.challenge([3]int{2026, 6, 1}, 3, "", false)          // created without taking part
	r.challenge([3]int{2026, 6, 1}, 3, "active", true)     // deleted
	if _, err := r.record(toronto(t, 2026, 6, 10, 7)); err != nil {
		t.Fatal(err)
	}
	deleted, err := r.record(toronto(t, 2026, 6, 9, 7))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.activities.Delete(t.Context(), r.user, deleted.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.pool.Exec(t.Context(), `INSERT INTO activities (user_id, sport_code, started_at, duration_seconds)
		VALUES ($1, 'yoga', $2, 3600)`, r.user, toronto(t, 2026, 1, 5, 7)); err != nil { // in no challenge
		t.Fatal(err)
	}

	sum, err = r.activities.MySummary(t.Context(), r.user, "America/Toronto")
	if err != nil {
		t.Fatal(err)
	}
	if sum.Total != 2 || sum.TotalDurationSeconds != 5100 {
		t.Fatalf("total %d lasting %ds, want 2 activities lasting 5100s, the deleted one left out", sum.Total, sum.TotalDurationSeconds)
	}
	if sum.ChallengeCount != 4 {
		t.Fatalf("challenge count %d, want 4: upcoming, ongoing, finished and abandoned; not the one only created, nor the deleted one", sum.ChallengeCount)
	}
}

// TestElevationGain follows SC-API-149 against the database: the elevation
// gain is stored, read back by every listing, replaced or removed by a
// change, and refused for a sport of the catalogue that takes none.
func TestElevationGain(t *testing.T) {
	r := newRecording(t)
	c := r.challenge([3]int{2026, 6, 1}, 3, "active", false)
	m := func(v int) *int { return &v }
	stored := func(id string) *int {
		t.Helper()
		var gain *int
		if err := r.pool.QueryRow(t.Context(), "SELECT elevation_gain_meters FROM activities WHERE id = $1", id).Scan(&gain); err != nil {
			t.Fatal(err)
		}
		return gain
	}
	same := func(a, b *int) bool { return (a == nil && b == nil) || (a != nil && b != nil && *a == *b) }

	draft := activity.Draft{SportCode: "hike", StartedAt: toronto(t, 2026, 6, 10, 7), DurationSeconds: 7200, DistanceMeters: m(12000), ElevationGainMeters: m(850)}
	rec, err := r.activities.Record(t.Context(), r.user, nil, draft)
	if err != nil || !same(rec.ElevationGainMeters, m(850)) || !same(stored(rec.ID), m(850)) {
		t.Fatalf("Record() = %+v, %v, want 850 m stored", rec, err)
	}

	mine, err := r.activities.Mine(t.Context(), r.user, activity.Filter{}, 20, nil)
	if err != nil || len(mine.Items) != 1 || !same(mine.Items[0].ElevationGainMeters, m(850)) {
		t.Fatalf("Mine() = %+v, %v, want 850 m", mine, err)
	}
	page, err := r.activities.OfParticipant(t.Context(), auth.Actor{ID: r.user}, c, r.user, 20, nil)
	if err != nil || len(page.Items) != 1 || !same(page.Items[0].ElevationGainMeters, m(850)) {
		t.Fatalf("OfParticipant() = %+v, %v, want 850 m", page, err)
	}
	all, err := r.activities.OfChallenge(t.Context(), auth.Actor{ID: r.user}, c, 20, nil)
	if err != nil || len(all.Items) != 1 || !same(all.Items[0].ElevationGainMeters, m(850)) {
		t.Fatalf("OfChallenge() = %+v, %v, want 850 m", all, err)
	}

	draft.ElevationGainMeters = m(0)
	if got, err := r.activities.Update(t.Context(), r.user, rec.ID, draft); err != nil || !same(got.ElevationGainMeters, m(0)) || !same(stored(rec.ID), m(0)) {
		t.Fatalf("Update(0) = %+v, %v, want 0 m stored", got, err)
	}
	draft.ElevationGainMeters = nil
	if got, err := r.activities.Update(t.Context(), r.user, rec.ID, draft); err != nil || got.ElevationGainMeters != nil || stored(rec.ID) != nil {
		t.Fatalf("Update(nil) = %+v, %v, want the elevation gain removed", got, err)
	}

	// Refused from the catalogue as the migrations seed it.
	for name, d := range map[string]activity.Draft{
		"swim":                      {SportCode: "swim", StartedAt: toronto(t, 2026, 6, 9, 7), DurationSeconds: 1800, DistanceMeters: m(1500), ElevationGainMeters: m(5)},
		"rowing":                    {SportCode: "rowing", StartedAt: toronto(t, 2026, 6, 9, 7), DurationSeconds: 1800, DistanceMeters: m(5000), ElevationGainMeters: m(5)},
		"yoga":                      {SportCode: "yoga", StartedAt: toronto(t, 2026, 6, 9, 7), DurationSeconds: 1800, ElevationGainMeters: m(5)},
		"other without distance":    {SportCode: "other", SportLabel: new(string), StartedAt: toronto(t, 2026, 6, 9, 7), DurationSeconds: 1800, ElevationGainMeters: m(5)},
		"change to swim, gain kept": {SportCode: "swim", StartedAt: draft.StartedAt, DurationSeconds: 1800, DistanceMeters: m(1500), ElevationGainMeters: m(5)},
	} {
		if d.SportLabel != nil {
			*d.SportLabel = "Trail"
		}
		var err error
		if d.StartedAt.Equal(draft.StartedAt) {
			_, err = r.activities.Update(t.Context(), r.user, rec.ID, d)
		} else {
			_, err = r.activities.Record(t.Context(), r.user, nil, d)
		}
		var appErr *apperr.Error
		if !errors.As(err, &appErr) || appErr.Code != apperr.CodeElevationNotAllowed {
			t.Fatalf("%s: error = %v, want elevation_not_allowed", name, err)
		}
	}
	if r.count() != 1 {
		t.Fatalf("%d rows, want the hike alone", r.count())
	}
}

// TestHyroxContributions (README §2.5, SC-API-446): a hyrox session with a
// distance counts its real distance; one without counts its duration only, and
// the distance can be removed afterwards.
func TestHyroxContributions(t *testing.T) {
	r := newRecording(t)
	challengeID := r.challenge([3]int{2026, 6, 1}, 3, "active", false)
	r.distanceCategory(challengeID, "Hyrox", `{"hyrox": 1}`)
	distance := 8000
	draft := activity.Draft{SportCode: "hyrox", StartedAt: toronto(t, 2026, 6, 10, 7), DurationSeconds: 3600, DistanceMeters: &distance}
	contribution := activity.Contribution{ChallengeID: challengeID, ChallengeTitle: "Hyrox", DistanceMeters: &distance, DurationSeconds: 3600}

	recorded, err := r.activities.Record(t.Context(), r.user, nil, draft)
	if err != nil || !reflect.DeepEqual(recorded.Contributions, []activity.Contribution{contribution}) {
		t.Fatalf("Record(with distance) = %+v, %v, want 8000 m and 3600 s", recorded, err)
	}
	draft.DistanceMeters, contribution.DistanceMeters = nil, nil
	updated, err := r.activities.Update(t.Context(), r.user, recorded.ID, draft)
	if err != nil || !reflect.DeepEqual(updated.Contributions, []activity.Contribution{contribution}) {
		t.Fatalf("Update(without distance) = %+v, %v, want no distance and 3600 s", updated, err)
	}
}

// TestRecordTheSportsOfSCAPI174 records with the sports added by migration
// 000020, as the catalogue has them: paragliding requires a distance, hyrox
// takes one or none (SC-API-446), crossfit refuses one, and none of them
// takes an elevation gain.
// The challenge froze its factors before they joined the catalogue: they
// bring it their duration and their distance all the same (README §2.4).
func TestRecordTheSportsOfSCAPI174(t *testing.T) {
	r := newRecording(t)
	c := r.challenge([3]int{2026, 6, 1}, 3, "active", false)
	r.distanceCategory(c, "Spring", `{"run": 1, "ride": 0.3}`)
	m := func(v int) *int { return &v }
	at := func(h int) time.Time { return toronto(t, 2026, 6, 9, h) }
	tests := []struct {
		name  string
		draft activity.Draft
		want  apperr.Code // "" when recorded
	}{
		{name: "hyrox", draft: activity.Draft{SportCode: "hyrox", StartedAt: at(6), DurationSeconds: 3600, DistanceMeters: m(8000)}},
		{name: "paragliding", draft: activity.Draft{SportCode: "paragliding", StartedAt: at(8), DurationSeconds: 3600, DistanceMeters: m(25000)}},
		{name: "crossfit", draft: activity.Draft{SportCode: "crossfit", StartedAt: at(10), DurationSeconds: 3600}},
		// SC-API-446: the distance of hyrox is optional. Recorded, so apart
		// from the refused cases below.
		{name: "hyrox without distance", draft: activity.Draft{SportCode: "hyrox", StartedAt: at(14), DurationSeconds: 3600}},
		{name: "paragliding without distance", draft: activity.Draft{SportCode: "paragliding", StartedAt: at(12), DurationSeconds: 3600}, want: apperr.CodeDistanceRequired},
		{name: "crossfit with a distance", draft: activity.Draft{SportCode: "crossfit", StartedAt: at(12), DurationSeconds: 3600, DistanceMeters: m(1000)}, want: apperr.CodeDistanceNotAllowed},
		{name: "hyrox with an elevation gain", draft: activity.Draft{SportCode: "hyrox", StartedAt: at(12), DurationSeconds: 3600, DistanceMeters: m(8000), ElevationGainMeters: m(10)}, want: apperr.CodeElevationNotAllowed},
		{name: "paragliding with an elevation gain", draft: activity.Draft{SportCode: "paragliding", StartedAt: at(12), DurationSeconds: 3600, DistanceMeters: m(25000), ElevationGainMeters: m(900)}, want: apperr.CodeElevationNotAllowed},
		{name: "crossfit with an elevation gain", draft: activity.Draft{SportCode: "crossfit", StartedAt: at(12), DurationSeconds: 3600, ElevationGainMeters: m(10)}, want: apperr.CodeElevationNotAllowed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := r.activities.Record(t.Context(), r.user, nil, tt.draft)
			if tt.want == "" {
				want := []activity.Contribution{{ChallengeID: c, ChallengeTitle: "Spring", DistanceMeters: tt.draft.DistanceMeters, DurationSeconds: 3600}}
				if err != nil || got.SportCode != tt.draft.SportCode || !reflect.DeepEqual(got.Contributions, want) {
					t.Fatalf("Record() = %+v, %v, want it stored, counting its duration and distance", got, err)
				}
				return
			}
			var appErr *apperr.Error
			if !errors.As(err, &appErr) || appErr.Code != tt.want {
				t.Fatalf("Record() error = %v, want %s", err, tt.want)
			}
		})
	}
	if r.count() != 4 {
		t.Fatalf("%d rows, want the four recorded", r.count())
	}
}
