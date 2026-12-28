//go:build integration

package closure

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/damchi/sport-challenge-api/internal/leaderboard"
	"github.com/damchi/sport-challenge-api/internal/platform/auth"
	"github.com/damchi/sport-challenge-api/internal/platform/clock"
	"github.com/damchi/sport-challenge-api/internal/platform/db"
	"github.com/damchi/sport-challenge-api/internal/platform/db/testdb"
	"github.com/damchi/sport-challenge-api/internal/scoring"
)

type seed struct {
	t    *testing.T
	pool *pgxpool.Pool
}

func (s seed) exec(sql string, args ...any) {
	s.t.Helper()
	if _, err := s.pool.Exec(s.t.Context(), sql, args...); err != nil {
		s.t.Fatal(err)
	}
}

func (s seed) scan(dest any, sql string, args ...any) {
	s.t.Helper()
	if err := s.pool.QueryRow(s.t.Context(), sql, args...).Scan(dest); err != nil {
		s.t.Fatal(err)
	}
}

func (s seed) user(subject string) string {
	s.t.Helper()
	var id string
	s.scan(&id, "INSERT INTO users (auth_subject, pseudo) VALUES ($1, $1) RETURNING id", subject)
	return id
}

// challenge creates a 4-week challenge with its 3 categories (the
// elimination one with a step of 2000 m); it returns its id and that category's.
func (s seed) challenge(creator string, start time.Time, deleted bool) (id, category string) {
	s.t.Helper()
	var deletedAt *time.Time
	if deleted {
		deletedAt = &start
	}
	s.scan(&id, `INSERT INTO challenges (title, visibility, timezone, starts_at, ends_at, created_by, deleted_at)
		VALUES ('Spring', 'public', 'America/Toronto', $1, $2, $3, $4) RETURNING id`, start, start.AddDate(0, 0, 28), creator, deletedAt)
	s.exec(`INSERT INTO categories (challenge_id, type, position) VALUES ($1, 'cumulative_time', 1), ($1, 'cumulative_distance', 2)`, id)
	s.scan(&category, `INSERT INTO categories (challenge_id, type, position, params)
		VALUES ($1, 'elimination', 3, '{"sport": "run", "step_meters": 2000}') RETURNING id`, id)
	return id, category
}

func (s seed) run(user string, started time.Time, meters int) {
	s.t.Helper()
	s.exec(`INSERT INTO activities (user_id, sport_code, started_at, duration_seconds, distance_meters) VALUES ($1, 'run', $2, 1800, $3)`,
		user, started, meters)
}

type recordedElimination struct {
	User     string
	Week     int
	Run, Min int
}

func (s seed) eliminations(challengeID string) []recordedElimination {
	s.t.Helper()
	rows, err := s.pool.Query(s.t.Context(),
		`SELECT user_id, week_number, distance_meters, required_meters FROM elimination WHERE challenge_id = $1 ORDER BY week_number, user_id`, challengeID)
	if err != nil {
		s.t.Fatal(err)
	}
	defer rows.Close()
	var out []recordedElimination
	for rows.Next() {
		var e recordedElimination
		if err := rows.Scan(&e.User, &e.Week, &e.Run, &e.Min); err != nil {
			s.t.Fatal(err)
		}
		out = append(out, e)
	}
	return out
}

func (s seed) closedWeeks(challengeID string) []int {
	s.t.Helper()
	var weeks []int
	rows, err := s.pool.Query(s.t.Context(), `SELECT week_number FROM week_closure WHERE challenge_id = $1 ORDER BY week_number`, challengeID)
	if err != nil {
		s.t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var n int
		if err := rows.Scan(&n); err != nil {
			s.t.Fatal(err)
		}
		weeks = append(weeks, n)
	}
	return weeks
}

func TestCloseWeeksFromTheDatabase(t *testing.T) {
	pool := testdb.New(t)
	gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s := seed{t: t, pool: pool}
	loc, err := time.LoadLocation("America/Toronto")
	if err != nil {
		t.Fatal(err)
	}
	// The time change of March 8 falls in week 2.
	start := time.Date(2026, 3, 2, 0, 0, 0, 0, loc)
	weekEnd := func(n int) time.Time { return start.AddDate(0, 0, 7*n).UTC() }
	// A week locks at 7 am on the day after it ends.
	locked := func(n int) time.Time { return time.Date(2026, 3, 2+7*n, 7, 0, 0, 0, loc).UTC() }
	inWeek := func(n int) time.Time { return start.AddDate(0, 0, 7*(n-1)).Add(time.Hour) }

	a, b, quitter, stranger := s.user("a"), s.user("b"), s.user("quitter"), s.user("stranger")
	challengeID, categoryID := s.challenge(a, start, false)
	deletedID, _ := s.challenge(a, start, true)
	s.exec(`INSERT INTO participants (challenge_id, user_id, joined_at) VALUES ($1, $2, $4), ($1, $3, $4)`, challengeID, a, b, start)
	s.exec(`INSERT INTO participants (challenge_id, user_id, status, joined_at, abandoned_at) VALUES ($1, $2, 'abandoned', $3, $4)`,
		challengeID, quitter, start, inWeek(1))
	s.exec(`INSERT INTO participants (challenge_id, user_id, joined_at) VALUES ($1, $2, $3), ($1, $4, $3)`, deletedID, a, start, b)
	// a runs 500 (under the 1000 of week 1) then 1999 (under its double,
	// 2000); b misses week 2 (6999 under 7000), its double week 3 comes
	// later; the quitter ran nothing that counts; the stranger is in no
	// challenge.
	s.run(a, inWeek(1), 500)
	s.run(a, inWeek(2), 1999)
	s.run(b, inWeek(1), 5000)
	s.run(b, inWeek(2), 6999)
	s.run(quitter, inWeek(1), 100)
	s.run(stranger, inWeek(1), 100)

	service := func(now time.Time) *Service {
		return NewService(NewRepository(gdb), leaderboard.NewRepository(gdb), clock.NewFake(now), slog.New(slog.NewJSONHandler(io.Discard, nil)))
	}
	want := []recordedElimination{{User: a, Week: 2, Run: 1999, Min: 2000}}

	t.Run("nothing happens at the end of week 1, before it locks", func(t *testing.T) {
		for _, now := range []time.Time{weekEnd(1), locked(1).Add(-time.Nanosecond)} {
			got, err := service(now).CloseWeeks(t.Context())
			if err != nil || got != (Result{}) {
				t.Fatalf("at %s: result = %+v, err = %v, want nothing", now, got, err)
			}
		}
	})

	t.Run("no elimination recorded for week 2 before 7 am", func(t *testing.T) {
		got, err := service(locked(2).Add(-time.Nanosecond)).CloseWeeks(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if want := (Result{Challenges: 1, Weeks: 1}); got != want {
			t.Fatalf("result = %+v, want %+v: week 1 only", got, want)
		}
		if weeks, elims := s.closedWeeks(challengeID), s.eliminations(challengeID); !reflect.DeepEqual(weeks, []int{1}) || len(elims) != 0 {
			t.Fatalf("closed weeks %v, eliminations %+v, want [1] and none", weeks, elims)
		}
	})

	t.Run("week 2 is judged an hour late", func(t *testing.T) {
		got, err := service(locked(2).Add(time.Hour)).CloseWeeks(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if want := (Result{Challenges: 1, Weeks: 1, Eliminations: 1}); got != want {
			t.Fatalf("result = %+v, want %+v", got, want)
		}
		if weeks := s.closedWeeks(challengeID); !reflect.DeepEqual(weeks, []int{1, 2}) {
			t.Fatalf("closed weeks = %v, want [1 2]", weeks)
		}
		if got := s.eliminations(challengeID); !reflect.DeepEqual(got, want) {
			t.Fatalf("eliminations = %+v, want %+v", got, want)
		}
		if weeks, elims := s.closedWeeks(deletedID), s.eliminations(deletedID); len(weeks) != 0 || len(elims) != 0 {
			t.Fatalf("deleted challenge: closed %v, eliminations %v, want nothing", weeks, elims)
		}
	})

	t.Run("running again, even later, changes nothing", func(t *testing.T) {
		got, err := service(locked(2).Add(2 * time.Hour)).CloseWeeks(t.Context())
		if err != nil || got != (Result{}) {
			t.Fatalf("result = %+v, err = %v, want nothing", got, err)
		}
		if got := s.eliminations(challengeID); !reflect.DeepEqual(got, want) {
			t.Fatalf("eliminations = %+v, want %+v", got, want)
		}
	})

	t.Run("the next week is judged on its own", func(t *testing.T) {
		s.run(b, inWeek(3), 13999) // under twice 7000
		got, err := service(locked(3)).CloseWeeks(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if want := (Result{Challenges: 1, Weeks: 1, Eliminations: 1}); got != want {
			t.Fatalf("result = %+v, want %+v", got, want)
		}
		wantAll := append(append([]recordedElimination(nil), want...), recordedElimination{User: b, Week: 3, Run: 13999, Min: 14000})
		if got := s.eliminations(challengeID); !reflect.DeepEqual(got, wantAll) {
			t.Fatalf("eliminations = %+v, want %+v", got, wantAll)
		}
	})

	t.Run("the last week is left to the finalization", func(t *testing.T) {
		got, err := service(locked(4)).CloseWeeks(t.Context())
		if err != nil || got != (Result{}) {
			t.Fatalf("result = %+v, err = %v, want nothing", got, err)
		}
		if weeks := s.closedWeeks(challengeID); !reflect.DeepEqual(weeks, []int{1, 2, 3}) {
			t.Fatalf("closed weeks = %v, want [1 2 3]", weeks)
		}
	})

	t.Run("a challenge over before the worker came is caught up", func(t *testing.T) {
		lateID, _ := s.challenge(a, start, false)
		s.exec(`INSERT INTO participants (challenge_id, user_id, joined_at) VALUES ($1, $2, $3)`, lateID, a, start)
		got, err := service(start.AddDate(0, 0, 60)).CloseWeeks(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if want := (Result{Challenges: 1, Weeks: 3, Eliminations: 1}); got != want {
			t.Fatalf("result = %+v, want %+v", got, want)
		}
		if weeks := s.closedWeeks(lateID); !reflect.DeepEqual(weeks, []int{1, 2, 3}) {
			t.Fatalf("closed weeks = %v, want [1 2 3]", weeks)
		}
		if got := s.eliminations(lateID); len(got) != 1 || got[0].Week != 2 {
			t.Fatalf("eliminations = %+v, want a in week 2", got)
		}
	})

	t.Run("the transaction holds the closure and the eliminations together", func(t *testing.T) {
		repo := NewRepository(gdb)
		c := Challenge{ID: challengeID, CategoryID: categoryID}
		// A negative distance breaks a check of the elimination.
		_, _, err := repo.CloseWeek(t.Context(), c, 4, weekEnd(3), []scoring.Eliminated{{UserID: b, Week: 4, DistanceMeters: -1, MinimumMeters: 2}})
		if err == nil {
			t.Fatal("error = nil, want the check of the distance")
		}
		if weeks := s.closedWeeks(challengeID); !reflect.DeepEqual(weeks, []int{1, 2, 3}) {
			t.Fatalf("closed weeks = %v: the closure of week 4 stayed without its eliminations", weeks)
		}
	})
}

// TestCloseWeeksOfAParticipantWhoAbandonedAfterTheLock: in a challenge
// without points, a participant who leaves after week 2 locked, before the
// worker judged it, is eliminated in it, from the runs read of an abandoned
// participant (README §2.3); week 3, locked after leaving, does not judge
// them.
func TestCloseWeeksOfAParticipantWhoAbandonedAfterTheLock(t *testing.T) {
	pool := testdb.New(t)
	gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s := seed{t: t, pool: pool}
	loc, err := time.LoadLocation("America/Toronto")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 3, 2, 0, 0, 0, 0, loc)
	locked := func(n int) time.Time { return time.Date(2026, 3, 2+7*n, 7, 0, 0, 0, loc).UTC() }

	runner := s.user("runner")
	challengeID, _ := s.challenge(runner, start, false)
	s.exec(`INSERT INTO participants (challenge_id, user_id, status, joined_at, abandoned_at) VALUES ($1, $2, 'abandoned', $3, $4)`,
		challengeID, runner, start, locked(2).Add(time.Hour))
	// Under the 1000 of week 1, then under its double, 2000.
	s.run(runner, start.Add(time.Hour), 500)
	s.run(runner, start.AddDate(0, 0, 7).Add(time.Hour), 1999)

	service := NewService(NewRepository(gdb), leaderboard.NewRepository(gdb), clock.NewFake(locked(3)), slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if _, err := service.CloseWeeks(t.Context()); err != nil {
		t.Fatal(err)
	}
	want := []recordedElimination{{User: runner, Week: 2, Run: 1999, Min: 2000}}
	if got := s.eliminations(challengeID); !reflect.DeepEqual(got, want) {
		t.Fatalf("eliminations = %+v, want %+v: judged in the week locked before leaving", got, want)
	}
}

// TestCloseWeeksOfAParticipantWhoAbandonedSinceTheWeekEnded pins the choice
// documented on CloseWeeks: who is abandoned is read when the task runs.
func TestCloseWeeksOfAParticipantWhoAbandonedSinceTheWeekEnded(t *testing.T) {
	pool := testdb.New(t)
	gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s := seed{t: t, pool: pool}
	loc, err := time.LoadLocation("America/Toronto")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 3, 2, 0, 0, 0, 0, loc)
	week2End := start.AddDate(0, 0, 14).UTC()

	runner := s.user("runner")
	challengeID, _ := s.challenge(runner, start, false)
	s.exec(`INSERT INTO participants (challenge_id, user_id, status, joined_at, abandoned_at) VALUES ($1, $2, 'abandoned', $3, $4)`,
		challengeID, runner, start, week2End.Add(time.Minute))
	// Under the minimum of week 2, but abandoned after the week ended.
	s.run(runner, start.Add(time.Hour), 5000)

	// An hour after week 2 locks, at 7 am on the day after its end.
	service := NewService(NewRepository(gdb), leaderboard.NewRepository(gdb), clock.NewFake(week2End.Add(8*time.Hour)), slog.New(slog.NewJSONHandler(io.Discard, nil)))
	got, err := service.CloseWeeks(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if want := (Result{Challenges: 1, Weeks: 2}); got != want {
		t.Fatalf("result = %+v, want %+v", got, want)
	}
	if elims := s.eliminations(challengeID); len(elims) != 0 {
		t.Fatalf("eliminations = %+v, want none: the participant is shown as abandoned", elims)
	}
}

type storedSnapshot struct {
	Category, Type string
	Payload        payload
	CreatedAt      time.Time
}

func (s seed) snapshots(challengeID string) []storedSnapshot {
	s.t.Helper()
	rows, err := s.pool.Query(s.t.Context(),
		`SELECT rs.category_id, rs.category_type, rs.payload, rs.created_at
		FROM result_snapshot rs JOIN categories c ON c.id = rs.category_id
		WHERE rs.challenge_id = $1 ORDER BY c.position`, challengeID)
	if err != nil {
		s.t.Fatal(err)
	}
	defer rows.Close()
	var out []storedSnapshot
	for rows.Next() {
		var r storedSnapshot
		if err := rows.Scan(&r.Category, &r.Type, &r.Payload, &r.CreatedAt); err != nil {
			s.t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

type staticChallenge struct{ c leaderboard.Challenge }

func (s staticChallenge) Challenge(context.Context, auth.Actor, string) (leaderboard.Challenge, error) {
	return s.c, nil
}

type noProfiles struct{}

func (noProfiles) Names(context.Context, []string) (map[string]leaderboard.Name, error) {
	return nil, nil
}

// withoutSnapshots makes the leaderboard compute its ranking.
type withoutSnapshots struct{ *leaderboard.Repository }

func (withoutSnapshots) Snapshots(context.Context, string) (map[string]json.RawMessage, time.Time, error) {
	return nil, time.Time{}, nil
}

func TestFinalizeChallengesFromTheDatabase(t *testing.T) {
	pool := testdb.New(t)
	gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s := seed{t: t, pool: pool}
	loc, err := time.LoadLocation("America/Toronto")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 3, 2, 0, 0, 0, 0, loc)
	end := start.AddDate(0, 0, 28).UTC()
	// The last week locks at 7 am on the day after the end.
	lock := time.Date(2026, 3, 30, 7, 0, 0, 0, loc).UTC()
	inWeek := func(n int) time.Time { return start.AddDate(0, 0, 7*(n-1)).Add(time.Hour) }

	a, b, quitter := s.user("a"), s.user("b"), s.user("quitter")
	challengeID, categoryID := s.challenge(a, start, false)
	deletedID, _ := s.challenge(a, start, true)
	runningID, _ := s.challenge(a, start.AddDate(0, 0, 7), false)
	s.exec(`INSERT INTO participants (challenge_id, user_id, joined_at) VALUES ($1, $2, $4), ($1, $3, $4), ($5, $2, $4), ($6, $2, $4)`,
		challengeID, a, b, start, deletedID, runningID)
	s.exec(`INSERT INTO participants (challenge_id, user_id, status, joined_at, abandoned_at) VALUES ($1, $2, 'abandoned', $3, $4)`,
		challengeID, quitter, start, inWeek(1))
	for week, meters := range []int{5000, 7000, 9000, 10000} { // a misses 9000 + 2000 in week 4
		s.run(a, inWeek(week+1), meters)
	}
	for week, meters := range []int{5000, 7000, 9000, 11000} {
		s.run(b, inWeek(week+1), meters)
	}
	s.run(quitter, inWeek(1), 100)
	// An account deleted between the end and the run: still active here, but
	// no longer ranked.
	gone := s.user("gone")
	s.exec(`INSERT INTO participants (challenge_id, user_id, joined_at) VALUES ($1, $2, $3)`, challengeID, gone, start)
	s.run(gone, inWeek(1), 99000)
	s.exec(`UPDATE users SET anonymized_at = now(), pseudo = NULL WHERE id = $1`, gone)

	service := func(now time.Time) *Service {
		return NewService(NewRepository(gdb), leaderboard.NewRepository(gdb), clock.NewFake(now), slog.New(slog.NewJSONHandler(io.Discard, nil)))
	}

	t.Run("nothing is frozen before the last week locks", func(t *testing.T) {
		for _, now := range []time.Time{end.Add(-time.Nanosecond), end, lock.Add(-time.Nanosecond)} {
			got, err := service(now).FinalizeChallenges(t.Context())
			if err != nil || got != (FinalizeResult{}) {
				t.Fatalf("at %s: result = %+v, err = %v, want nothing", now, got, err)
			}
		}
		if weeks, elims := s.closedWeeks(challengeID), s.eliminations(challengeID); len(weeks) != 0 || len(elims) != 0 {
			t.Fatalf("closed weeks %v, eliminations %+v, want none before 7 am", weeks, elims)
		}
	})

	t.Run("the lock of the last week freezes the three categories, not the deleted challenge", func(t *testing.T) {
		got, err := service(lock.Add(time.Hour)).FinalizeChallenges(t.Context())
		if err != nil || got != (FinalizeResult{Challenges: 1}) {
			t.Fatalf("result = %+v, err = %v, want 1 challenge", got, err)
		}
		snaps := s.snapshots(challengeID)
		if len(snaps) != 3 {
			t.Fatalf("%d snapshots, want 3", len(snaps))
		}
		wantTypes := []string{"cumulative_time", "cumulative_distance", "elimination"}
		for i, snap := range snaps {
			if snap.Type != wantTypes[i] || !snap.CreatedAt.Equal(lock.Add(time.Hour)) {
				t.Fatalf("snapshot %d = %s at %v, want %s at the instant of the clock", i, snap.Type, snap.CreatedAt, wantTypes[i])
			}
		}
		// Week 1 is the base week, each next one counts over the week before;
		// a and b tie in weeks 2 and 3 (ordered by
		// ID), a is eliminated in week 4; quitter left before the first lock.
		tied := func(week, value int) []payloadPodium {
			lines := []payloadPodium{{week, a, 1, value}, {week, b, 1, value}}
			slices.SortFunc(lines, func(first, second payloadPodium) int { return strings.Compare(first.UserID, second.UserID) })
			return lines
		}
		podiums := slices.Concat(tied(2, 2000), tied(3, 2000), []payloadPodium{{4, b, 1, 2000}})
		want := payload{Entries: []payloadEntry{
			{UserID: b, Rank: 1, Value: 32000, ProgressMeters: &[]int{6000}[0]}, // 2 + 2 + 2 km, 11 − 5 km
			{UserID: a, Rank: 2, Value: 31000, EliminatedWeek: 4},
			{UserID: quitter, Abandoned: true},
		}, WeekPodiums: &podiums}
		if !reflect.DeepEqual(snaps[2].Payload, want) {
			t.Fatalf("elimination ranking = %+v, want %+v", snaps[2].Payload, want)
		}
		// The last week is closed with the results (SC-API-089): its closure
		// and its eliminations, a in week 4 (10000 run, 11000 needed), as
		// close-weeks records the others (not run here: nothing else).
		if weeks := s.closedWeeks(challengeID); !reflect.DeepEqual(weeks, []int{4}) {
			t.Fatalf("closed weeks = %v, want [4]", weeks)
		}
		wantLast := []recordedElimination{{User: a, Week: 4, Run: 10000, Min: 11000}}
		if got := s.eliminations(challengeID); !reflect.DeepEqual(got, wantLast) {
			t.Fatalf("eliminations = %+v, want %+v", got, wantLast)
		}
		var category string
		s.scan(&category, "SELECT category_id FROM elimination WHERE challenge_id = $1 AND week_number = 4", challengeID)
		if category != categoryID {
			t.Fatalf("elimination of week 4 in category %s, want the elimination one %s", category, categoryID)
		}
		if got := s.snapshots(deletedID); len(got) != 0 {
			t.Fatalf("deleted challenge has %d snapshots, want none", len(got))
		}
		if weeks := s.closedWeeks(deletedID); len(weeks) != 0 {
			t.Fatalf("deleted challenge has closed weeks %v, want none", weeks)
		}
		if got := s.snapshots(runningID); len(got) != 0 {
			t.Fatalf("challenge not over has %d snapshots, want none", len(got))
		}
	})

	// The contract between the two modules: the ranking served from the
	// snapshots written here is the one computed from the activities.
	t.Run("the leaderboard serves what was frozen", func(t *testing.T) {
		c := leaderboard.Challenge{
			ID: challengeID, Timezone: "America/Toronto", StartsAt: start.UTC(), EndsAt: end,
			Categories: []leaderboard.Category{
				{Type: leaderboard.CategoryCumulativeTime},
				{Type: leaderboard.CategoryCumulativeDistance},
				{Type: leaderboard.CategoryElimination, Sport: "run", StepMeters: 2000, ProgressRanking: true},
			},
		}
		board := func(repo interface {
			ParticipantsOf(context.Context, []string) (map[string][]scoring.Participant, error)
			ActivitiesOf(context.Context, []leaderboard.Scope) (map[string][]scoring.Activity, error)
			WODsOf(context.Context, []leaderboard.Scope) (map[string][]scoring.Workout, error)
			TypedWOD(context.Context, string, string, scoring.Window) (leaderboard.TypedWOD, bool, error)
			Snapshots(context.Context, string) (map[string]json.RawMessage, time.Time, error)
			SnapshotsOf(context.Context, []string) (map[string]map[string]json.RawMessage, error)
			DeletedAccounts(context.Context, []string) (map[string]bool, error)
		},
		) leaderboard.Leaderboard {
			t.Helper()
			svc := leaderboard.NewService(staticChallenge{c}, noProfiles{}, repo, clock.NewFake(end.Add(48*time.Hour)), time.Hour)
			got, err := svc.Get(t.Context(), auth.Actor{ID: a}, challengeID)
			if err != nil {
				t.Fatal(err)
			}
			got.ComputedAt = time.Time{}
			return got
		}
		frozen := board(leaderboard.NewRepository(gdb))
		computed := board(withoutSnapshots{leaderboard.NewRepository(gdb)})
		// Not empty: the weekly medals are compared too.
		if len(frozen.Overall) == 0 || !slices.ContainsFunc(frozen.Overall[0].Medals, func(medal scoring.Medal) bool { return medal.Week > 0 }) {
			t.Fatalf("frozen overall ranking %+v, want weekly medals on its first line", frozen.Overall)
		}
		if !reflect.DeepEqual(frozen, computed) {
			t.Fatalf("served from the snapshots = %+v, want what is computed %+v", frozen, computed)
		}
	})

	t.Run("running again, even later, changes nothing", func(t *testing.T) {
		before := s.snapshots(challengeID)
		got, err := service(end.Add(48 * time.Hour)).FinalizeChallenges(t.Context())
		if err != nil || got != (FinalizeResult{}) {
			t.Fatalf("result = %+v, err = %v, want nothing", got, err)
		}
		if after := s.snapshots(challengeID); !reflect.DeepEqual(after, before) {
			t.Fatalf("snapshots changed: %+v, want %+v", after, before)
		}
		if weeks, elims := s.closedWeeks(challengeID), s.eliminations(challengeID); !reflect.DeepEqual(weeks, []int{4}) || len(elims) != 1 {
			t.Fatalf("closed weeks %v, %d eliminations, want [4] and 1: nothing written twice", weeks, len(elims))
		}
	})

	t.Run("a run that lost the race records nothing", func(t *testing.T) {
		repo := NewRepository(gdb)
		taken := s.snapshots(challengeID)[0]
		last := LastWeek{Number: 4, CategoryID: categoryID, Eliminated: []scoring.Eliminated{{UserID: b, Week: 4, DistanceMeters: 1, MinimumMeters: 2}}}
		done, err := repo.SaveSnapshots(t.Context(), challengeID, end, []Snapshot{{CategoryID: taken.Category, Type: taken.Type, Payload: []byte(`{"entries": []}`)}}, last)
		if err != nil || done {
			t.Fatalf("done = %v, err = %v, want false: the category already has its snapshot", done, err)
		}
		if after := s.snapshots(challengeID)[0]; !reflect.DeepEqual(after, taken) {
			t.Fatalf("snapshot changed: %+v, want %+v", after, taken)
		}
		if elims := s.eliminations(challengeID); len(elims) != 1 || elims[0].User != a {
			t.Fatalf("eliminations = %+v, want only a's: the lost run wrote nothing", elims)
		}
	})
}

// TestCloseWeeksWhereMidnightIsSkipped runs the closure on a challenge of 3
// weeks in Santiago that starts on 2027-09-05, a day whose midnight is skipped
// (SC-API-079): it starts at 01:00 and its weeks end at local midnight. The
// stored window must still count 3 weeks: weeks 1 and 2 are closed, the last
// one is left to the finalization, and a second run changes nothing.
func TestCloseWeeksWhereMidnightIsSkipped(t *testing.T) {
	pool := testdb.New(t)
	gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s := seed{t: t, pool: pool}
	loc, err := time.LoadLocation("America/Santiago")
	if err != nil {
		t.Fatal(err)
	}
	if time.Date(2027, 9, 5, 0, 0, 0, 0, loc).Day() == 5 {
		t.Skip("this zone database does not skip midnight on 2027-09-05 in Santiago")
	}
	start := scoring.StartOfDay(2027, 9, 5, loc)
	end := scoring.StartOfDay(2027, 9, 26, loc)
	creator := s.user("creator")
	var id string
	s.scan(&id, `INSERT INTO challenges (title, visibility, timezone, starts_at, ends_at, created_by)
		VALUES ('Spring', 'public', 'America/Santiago', $1, $2, $3) RETURNING id`, start, end, creator)
	s.exec(`INSERT INTO categories (challenge_id, type, position) VALUES ($1, 'cumulative_time', 1), ($1, 'cumulative_distance', 2)`, id)
	s.exec(`INSERT INTO categories (challenge_id, type, position, params)
		VALUES ($1, 'elimination', 3, '{"sport": "run", "step_meters": 2000}')`, id)
	s.exec(`INSERT INTO participants (challenge_id, user_id, joined_at) VALUES ($1, $2, $3)`, id, creator, start)

	service := NewService(NewRepository(gdb), leaderboard.NewRepository(gdb), clock.NewFake(end), slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if _, err := service.CloseWeeks(t.Context()); err != nil {
		t.Fatal(err)
	}
	if weeks := s.closedWeeks(id); !reflect.DeepEqual(weeks, []int{1, 2}) {
		t.Fatalf("closed weeks = %v, want [1 2]", weeks)
	}
	if got, err := service.CloseWeeks(t.Context()); err != nil || got != (Result{}) {
		t.Fatalf("second run: result = %+v, err = %v, want nothing", got, err)
	}
}

// TestCloseWeeksAfterTheFinalization: the worker fell behind (weeks 1 and 2
// closed, not 3) when the finalization closed the last week (4). close-weeks
// must still close week 3: the closure of the last week does not count among
// the weeks it has to close.
func TestCloseWeeksAfterTheFinalization(t *testing.T) {
	pool := testdb.New(t)
	gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s := seed{t: t, pool: pool}
	loc, err := time.LoadLocation("America/Toronto")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 3, 2, 0, 0, 0, 0, loc)
	end := start.AddDate(0, 0, 28).UTC()
	a := s.user("a")
	challengeID, _ := s.challenge(a, start, false)
	s.exec(`INSERT INTO participants (challenge_id, user_id, joined_at) VALUES ($1, $2, $3)`, challengeID, a, start)
	s.exec(`INSERT INTO week_closure (challenge_id, week_number, closed_at) VALUES ($1, 1, $2), ($1, 2, $2)`, challengeID, end)
	// An hour after the last week locks, at 7 am on the day after the end.
	service := NewService(NewRepository(gdb), leaderboard.NewRepository(gdb), clock.NewFake(end.Add(8*time.Hour)), slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if _, err := service.FinalizeChallenges(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := service.CloseWeeks(t.Context()); err != nil {
		t.Fatal(err)
	}
	if weeks := s.closedWeeks(challengeID); !reflect.DeepEqual(weeks, []int{1, 2, 3, 4}) {
		t.Fatalf("closed weeks = %v, want [1 2 3 4]: week 3 left behind", weeks)
	}
}

// TestSaveSnapshotsOfAnAccountDeletedSinceTheRanking: the rankings are
// computed before the transaction that stores them. An account deleted in
// between (anonymized, its participations erased) must neither stay in the
// snapshots nor get an elimination; the others are stored as ranked.
func TestSaveSnapshotsOfAnAccountDeletedSinceTheRanking(t *testing.T) {
	pool := testdb.New(t)
	gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s := seed{t: t, pool: pool}
	kept, gone := s.user("kept"), s.user("gone")
	start := time.Date(2026, 5, 4, 4, 0, 0, 0, time.UTC)
	challengeID, categoryID := s.challenge(kept, start, false)
	s.exec(`INSERT INTO participants (challenge_id, user_id, joined_at) VALUES ($1, $2, $3)`, challengeID, kept, start)
	// Ranked first, then deleted: its account erased as DELETE /me does.
	s.exec(`UPDATE users SET anonymized_at = now(), pseudo = NULL WHERE id = $1`, gone)

	payload := []byte(`{"entries": [{"user_id": "` + gone + `", "rank": 1, "value": 9000, "abandoned": false},
		{"user_id": "` + kept + `", "rank": 2, "value": 5000, "abandoned": false}]}`)
	last := LastWeek{Number: 4, CategoryID: categoryID, Eliminated: []scoring.Eliminated{{UserID: gone, Week: 4, DistanceMeters: 1, MinimumMeters: 2}}}
	done, err := NewRepository(gdb).SaveSnapshots(t.Context(), challengeID, start.AddDate(0, 0, 28),
		[]Snapshot{{CategoryID: categoryID, Type: "elimination", Payload: payload}}, last)
	// Not frozen yet: the challenge is to be ranked again without it.
	if !errors.Is(err, errRankedAccountDeleted) || done {
		t.Fatalf("done = %v, err = %v, want errRankedAccountDeleted", done, err)
	}
	if got, elims, weeks := s.snapshots(challengeID), s.eliminations(challengeID), s.closedWeeks(challengeID); len(got) != 0 || len(elims) != 0 || len(weeks) != 0 {
		t.Fatalf("snapshots %+v, eliminations %+v, closed weeks %v, want nothing written", got, elims, weeks)
	}
}

// TestChallengeWithoutElimination: a challenge without the elimination
// category has no week to judge, so close-weeks leaves it alone; once its
// last week locks, finalize-challenges still freezes its categories and
// closes that week, with no elimination.
func TestChallengeWithoutElimination(t *testing.T) {
	pool := testdb.New(t)
	gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s := seed{t: t, pool: pool}
	loc, err := time.LoadLocation("America/Toronto")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 3, 2, 0, 0, 0, 0, loc)
	// The last week (4) locks at 7 am on the day after the end.
	lock := time.Date(2026, 3, 30, 7, 0, 0, 0, loc).UTC()
	a, b := s.user("a"), s.user("b")
	var id string
	s.scan(&id, `INSERT INTO challenges (title, visibility, timezone, starts_at, ends_at, created_by)
		VALUES ('Spring', 'public', 'America/Toronto', $1, $2, $3) RETURNING id`, start, start.AddDate(0, 0, 28), a)
	s.exec(`INSERT INTO categories (challenge_id, type, position) VALUES ($1, 'cumulative_time', 1)`, id)
	s.exec(`INSERT INTO participants (challenge_id, user_id, joined_at) VALUES ($1, $2, $4), ($1, $3, $4)`, id, a, b, start)
	// b runs less every week: an elimination would judge it out.
	for week, meters := range []int{9000, 5000, 3000, 1000} {
		s.run(b, start.AddDate(0, 0, 7*week).Add(time.Hour), meters)
	}
	s.run(a, start.Add(time.Hour), 1000)
	s.run(a, start.Add(2*time.Hour), 1000)

	service := func(now time.Time) *Service {
		return NewService(NewRepository(gdb), leaderboard.NewRepository(gdb), clock.NewFake(now), slog.New(slog.NewJSONHandler(io.Discard, nil)))
	}

	t.Run("close-weeks leaves it alone", func(t *testing.T) {
		got, err := service(lock.Add(time.Hour)).CloseWeeks(t.Context())
		if err != nil || got != (Result{}) {
			t.Fatalf("result = %+v, err = %v, want nothing", got, err)
		}
		if weeks := s.closedWeeks(id); len(weeks) != 0 {
			t.Fatalf("closed weeks %v, want none", weeks)
		}
	})

	t.Run("finalize-challenges freezes its only category and closes the last week", func(t *testing.T) {
		got, err := service(lock).FinalizeChallenges(t.Context())
		if err != nil || got != (FinalizeResult{Challenges: 1}) {
			t.Fatalf("result = %+v, err = %v, want 1 challenge", got, err)
		}
		snaps := s.snapshots(id)
		podiums := []payloadPodium{{1, a, 1, 3600}, {1, b, 2, 1800}, {2, b, 1, 1800}, {3, b, 1, 1800}, {4, b, 1, 1800}}
		want := payload{Entries: []payloadEntry{{UserID: b, Rank: 1, Value: 7200}, {UserID: a, Rank: 2, Value: 3600}}, WeekPodiums: &podiums}
		if len(snaps) != 1 || snaps[0].Type != "cumulative_time" || !reflect.DeepEqual(snaps[0].Payload, want) {
			t.Fatalf("snapshots %+v, want the cumulative time alone, %+v", snaps, want)
		}
		if weeks, elims := s.closedWeeks(id), s.eliminations(id); !reflect.DeepEqual(weeks, []int{4}) || len(elims) != 0 {
			t.Fatalf("closed weeks %v, eliminations %+v, want week 4 and none", weeks, elims)
		}
		if got, err := service(lock.Add(time.Hour)).FinalizeChallenges(t.Context()); err != nil || got != (FinalizeResult{}) {
			t.Fatalf("second run: result = %+v, err = %v, want nothing", got, err)
		}
	})
}

// deletedAfterReading is the data of the closure, deleting an account as
// DELETE /me does right after the first read of the activities: between the
// ranking and the writing of the snapshots.
type deletedAfterReading struct {
	*leaderboard.Repository
	s    seed
	user string
	done bool
}

func (d *deletedAfterReading) Activities(ctx context.Context, challengeID string, w scoring.Window, referenceSport, weeklySport string, minSessionSeconds int, elevation, everyWeek bool) ([]scoring.Activity, error) {
	out, err := d.Repository.Activities(ctx, challengeID, w, referenceSport, weeklySport, minSessionSeconds, elevation, everyWeek)
	if !d.done {
		d.done = true
		d.s.exec(`DELETE FROM activities WHERE user_id = $1`, d.user)
		d.s.exec(`DELETE FROM participants WHERE user_id = $1`, d.user)
		d.s.exec(`UPDATE users SET anonymized_at = now(), pseudo = NULL WHERE id = $1`, d.user)
	}
	return out, err
}

// TestFinalizeAnAccountDeletedSinceTheRanking: the results are frozen when
// they are written, so an account deleted between the ranking and the
// writing leaves the points category as before the freeze: the next one
// takes its place and its points.
func TestFinalizeAnAccountDeletedSinceTheRanking(t *testing.T) {
	pool := testdb.New(t)
	gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s := seed{t: t, pool: pool}
	loc, err := time.LoadLocation("America/Toronto")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 3, 2, 0, 0, 0, 0, loc)
	lock := time.Date(2026, 3, 30, 7, 0, 0, 0, loc).UTC()
	a, b, c := s.user("a"), s.user("b"), s.user("c")
	var id string
	s.scan(&id, `INSERT INTO challenges (title, visibility, timezone, starts_at, ends_at, created_by)
		VALUES ('Spring', 'public', 'America/Toronto', $1, $2, $3) RETURNING id`, start, start.AddDate(0, 0, 28), c)
	s.exec(`INSERT INTO categories (challenge_id, type, position, params) VALUES
		($1, 'points', 4, '{"criteria": ["longest_duration"], "podium": 5, "min_session_seconds": 1200}')`, id)
	s.exec(`INSERT INTO participants (challenge_id, user_id, joined_at) VALUES ($1, $2, $5), ($1, $3, $5), ($1, $4, $5)`, id, a, b, c, start)
	for user, seconds := range map[string]int{a: 3600, b: 2400, c: 1800} {
		s.exec(`INSERT INTO activities (user_id, sport_code, started_at, duration_seconds) VALUES ($1, 'yoga', $2, $3)`, user, start.Add(10*time.Hour), seconds)
	}

	data := &deletedAfterReading{Repository: leaderboard.NewRepository(gdb), s: s, user: a}
	service := NewService(NewRepository(gdb), data, clock.NewFake(lock), slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if got, err := service.FinalizeChallenges(t.Context()); err != nil || got != (FinalizeResult{Challenges: 1}) {
		t.Fatalf("result = %+v, err = %v, want 1 challenge", got, err)
	}
	want := payload{Entries: []payloadEntry{{UserID: b, Rank: 1, Value: 10}, {UserID: c, Rank: 2, Value: 8}}}
	if snaps := s.snapshots(id); len(snaps) != 1 || !reflect.DeepEqual(withoutWeeks(t, snaps[0].Payload, 4), want) {
		t.Fatalf("snapshots %+v, want b first with 10 points, c with 8: %+v", snaps, want)
	}
}

// TestChallengeWithPoints: finalize-challenges freezes the points category
// as computed once the last week is locked, which the leaderboard then
// serves as is, without provisional points. An account deleted after the
// freeze leaves it: the others move up, their points do not change.
func TestChallengeWithPoints(t *testing.T) {
	pool := testdb.New(t)
	gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s := seed{t: t, pool: pool}
	loc, err := time.LoadLocation("America/Toronto")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 3, 2, 0, 0, 0, 0, loc)
	end := start.AddDate(0, 0, 28)
	// The last week (4) locks at 7 am on the day after the end.
	lock := time.Date(2026, 3, 30, 7, 0, 0, 0, loc).UTC()
	a, b, c, quitter := s.user("a"), s.user("b"), s.user("c"), s.user("quitter")
	var id string
	s.scan(&id, `INSERT INTO challenges (title, visibility, timezone, starts_at, ends_at, created_by)
		VALUES ('Spring', 'public', 'America/Toronto', $1, $2, $3) RETURNING id`, start, end, a)
	s.exec(`INSERT INTO categories (challenge_id, type, position, params) VALUES ($1, 'cumulative_time', 1, '{}'),
		($1, 'points', 4, '{"criteria": ["longest_duration", "session_count"], "podium": 5, "min_session_seconds": 1200}')`, id)
	s.exec(`INSERT INTO participants (challenge_id, user_id, joined_at) VALUES ($1, $2, $5), ($1, $3, $5), ($1, $4, $5)`, id, a, b, c, start)
	// The quitter leaves once week 2 is locked: it keeps its place in weeks 1 and 2.
	s.exec(`INSERT INTO participants (challenge_id, user_id, status, joined_at, abandoned_at) VALUES ($1, $2, 'abandoned', $3, $4)`,
		id, quitter, start, time.Date(2026, 3, 16, 8, 0, 0, 0, loc))
	session := func(user string, week, seconds int) {
		s.exec(`INSERT INTO activities (user_id, sport_code, started_at, duration_seconds) VALUES ($1, 'yoga', $2, $3)`,
			user, start.AddDate(0, 0, 7*(week-1)).Add(10*time.Hour), seconds)
	}
	// Week 1: the longest session ranks the quitter, a, b, c; each has a
	// session of the minimum (all first). Week 4: b then c, whose session is
	// under the minimum.
	session(quitter, 1, 4000)
	session(a, 1, 3600)
	session(b, 1, 2400)
	session(c, 1, 1800)
	session(b, 4, 3000)
	session(c, 4, 1000)

	service := NewService(NewRepository(gdb), leaderboard.NewRepository(gdb), clock.NewFake(lock), slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if got, err := service.FinalizeChallenges(t.Context()); err != nil || got != (FinalizeResult{Challenges: 1}) {
		t.Fatalf("result = %+v, err = %v, want 1 challenge", got, err)
	}
	snaps := s.snapshots(id)
	// a 8 + 10, b 6 + 10 + 10 + 10, c 4 + 10 + 8.
	want := payload{Entries: []payloadEntry{
		{UserID: b, Rank: 1, Value: 36}, {UserID: c, Rank: 2, Value: 22}, {UserID: a, Rank: 3, Value: 18}, {UserID: quitter, Abandoned: true},
	}}
	if len(snaps) != 2 || snaps[1].Type != "points" || !reflect.DeepEqual(withoutWeeks(t, snaps[1].Payload, 4), want) {
		t.Fatalf("snapshots %+v, want the points %+v", snaps, want)
	}

	ch := leaderboard.Challenge{
		ID: id, Timezone: "America/Toronto", StartsAt: start.UTC(), EndsAt: end.UTC(),
		Categories: []leaderboard.Category{
			{Type: leaderboard.CategoryCumulativeTime},
			{Type: leaderboard.CategoryPoints, Criteria: []string{scoring.CriterionLongestDuration, scoring.CriterionSessionCount}, Podium: 5, MinSessionSeconds: 1200},
		},
		ReadsActivities: true,
	}
	points := func(repo interface {
		ParticipantsOf(context.Context, []string) (map[string][]scoring.Participant, error)
		ActivitiesOf(context.Context, []leaderboard.Scope) (map[string][]scoring.Activity, error)
		WODsOf(context.Context, []leaderboard.Scope) (map[string][]scoring.Workout, error)
		TypedWOD(context.Context, string, string, scoring.Window) (leaderboard.TypedWOD, bool, error)
		Snapshots(context.Context, string) (map[string]json.RawMessage, time.Time, error)
		SnapshotsOf(context.Context, []string) (map[string]map[string]json.RawMessage, error)
		DeletedAccounts(context.Context, []string) (map[string]bool, error)
	},
	) []scoring.Entry {
		t.Helper()
		svc := leaderboard.NewService(staticChallenge{ch}, noProfiles{}, repo, clock.NewFake(lock.Add(time.Hour)), time.Hour)
		board, err := svc.Get(t.Context(), auth.Actor{ID: a}, id)
		if err != nil {
			t.Fatal(err)
		}
		var out []scoring.Entry
		for _, r := range board.Categories[1].Entries {
			out = append(out, r.Entry)
		}
		return out
	}
	frozen, computed := points(leaderboard.NewRepository(gdb)), points(withoutSnapshots{leaderboard.NewRepository(gdb)})
	if !reflect.DeepEqual(frozen, computed) {
		t.Fatalf("served from the snapshot = %+v, want what is computed %+v", frozen, computed)
	}
	for _, e := range frozen {
		if e.Provisional != nil {
			t.Fatalf("frozen entry %+v has provisional points", e)
		}
	}

	// The breakdown frozen is the one computed: same weeks, same points.
	breakdown := func(repo interface {
		ParticipantsOf(context.Context, []string) (map[string][]scoring.Participant, error)
		ActivitiesOf(context.Context, []leaderboard.Scope) (map[string][]scoring.Activity, error)
		WODsOf(context.Context, []leaderboard.Scope) (map[string][]scoring.Workout, error)
		TypedWOD(context.Context, string, string, scoring.Window) (leaderboard.TypedWOD, bool, error)
		Snapshots(context.Context, string) (map[string]json.RawMessage, time.Time, error)
		SnapshotsOf(context.Context, []string) (map[string]map[string]json.RawMessage, error)
		DeletedAccounts(context.Context, []string) (map[string]bool, error)
	}, user string,
	) leaderboard.Breakdown {
		t.Helper()
		svc := leaderboard.NewService(staticChallenge{ch}, noProfiles{}, repo, clock.NewFake(lock.Add(time.Hour)), time.Hour)
		got, err := svc.Breakdown(t.Context(), auth.Actor{ID: a}, id, user)
		if err != nil {
			t.Fatal(err)
		}
		got.Frozen, got.ComputedAt = false, time.Time{}
		return got
	}
	for _, user := range []string{a, b, c, quitter} {
		frozen, computed := breakdown(leaderboard.NewRepository(gdb), user), breakdown(withoutSnapshots{leaderboard.NewRepository(gdb)}, user)
		if !reflect.DeepEqual(frozen, computed) {
			t.Fatalf("%s: frozen breakdown %+v, want what is computed %+v", user, frozen, computed)
		}
	}
	if got := breakdown(leaderboard.NewRepository(gdb), quitter); len(got.Weeks) != 2 || !got.Abandoned {
		t.Fatalf("quitter %+v, want weeks 1 and 2 only", got)
	}

	s.exec("UPDATE users SET anonymized_at = now(), pseudo = NULL WHERE id = $1", b)
	wantAfter := []scoring.Entry{{UserID: c, Rank: 1, Value: 22}, {UserID: a, Rank: 2, Value: 18}, {UserID: quitter, Abandoned: true}}
	if got := points(leaderboard.NewRepository(gdb)); !reflect.DeepEqual(got, wantAfter) {
		t.Fatalf("after the deletion of b: %+v, want %+v, the frozen points unchanged", got, wantAfter)
	}
}

// TestChallengeWithElevation: the cumulative elevation category is frozen
// from the elevation gains of the activities (an account deleted before the
// freeze is not in it), served as computed, and an account deleted after the
// freeze leaves it, the others moving up.
func TestChallengeWithElevation(t *testing.T) {
	pool := testdb.New(t)
	gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s := seed{t: t, pool: pool}
	loc, err := time.LoadLocation("America/Toronto")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 3, 2, 0, 0, 0, 0, loc)
	end := start.AddDate(0, 0, 14)
	lock := time.Date(2026, 3, 16, 7, 0, 0, 0, loc).UTC()
	a, b, c, quitter, gone := s.user("a"), s.user("b"), s.user("c"), s.user("quitter"), s.user("gone")
	var id string
	s.scan(&id, `INSERT INTO challenges (title, visibility, timezone, starts_at, ends_at, created_by)
		VALUES ('Hills', 'public', 'America/Toronto', $1, $2, $3) RETURNING id`, start, end, a)
	s.exec(`INSERT INTO categories (challenge_id, type, position, params) VALUES ($1, 'cumulative_time', 1, '{}'), ($1, 'cumulative_elevation', 5, '{}')`, id)
	s.exec(`INSERT INTO participants (challenge_id, user_id, joined_at) VALUES ($1, $2, $6), ($1, $3, $6), ($1, $4, $6), ($1, $5, $6)`, id, a, b, c, gone, start)
	s.exec(`INSERT INTO participants (challenge_id, user_id, status, joined_at, abandoned_at) VALUES ($1, $2, 'abandoned', $3, $4)`,
		id, quitter, start, time.Date(2026, 3, 10, 8, 0, 0, 0, loc))
	climb := func(user, sport string, day int, elevation *int) {
		s.exec(`INSERT INTO activities (user_id, sport_code, started_at, duration_seconds, distance_meters, elevation_gain_meters) VALUES ($1, $2, $3, 3600, 10000, $4)`,
			user, sport, start.AddDate(0, 0, day).Add(10*time.Hour), elevation)
	}
	m := func(v int) *int { return &v }
	climb(a, "run", 0, m(300))
	climb(a, "ride", 8, m(900)) // week 2, another sport
	climb(b, "hike", 1, m(1100))
	climb(c, "run", 2, nil) // no elevation gain: 0 m
	climb(quitter, "run", 1, m(5000))
	climb(gone, "run", 1, m(9000))
	s.exec("UPDATE users SET anonymized_at = now(), pseudo = NULL WHERE id = $1", gone)

	service := NewService(NewRepository(gdb), leaderboard.NewRepository(gdb), clock.NewFake(lock), slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if got, err := service.FinalizeChallenges(t.Context()); err != nil || got != (FinalizeResult{Challenges: 1}) {
		t.Fatalf("result = %+v, err = %v, want 1 challenge", got, err)
	}
	snaps := s.snapshots(id)
	// quitter left after the lock of week 1: on its podium, not on week 2's.
	podiums := []payloadPodium{{1, quitter, 1, 5000}, {1, b, 2, 1100}, {1, a, 3, 300}, {2, a, 1, 900}}
	want := payload{Entries: []payloadEntry{
		{UserID: a, Rank: 1, Value: 1200}, {UserID: b, Rank: 2, Value: 1100}, {UserID: c, Rank: 3}, {UserID: quitter, Abandoned: true},
	}, WeekPodiums: &podiums}
	if len(snaps) != 2 || snaps[1].Type != "cumulative_elevation" || !reflect.DeepEqual(snaps[1].Payload, want) {
		t.Fatalf("snapshots %+v, want the elevation %+v", snaps, want)
	}

	ch := leaderboard.Challenge{
		ID: id, Timezone: "America/Toronto", StartsAt: start.UTC(), EndsAt: end.UTC(),
		Categories: []leaderboard.Category{{Type: leaderboard.CategoryCumulativeTime}, {Type: leaderboard.CategoryElevation}},
	}
	elevation := func(repo interface {
		ParticipantsOf(context.Context, []string) (map[string][]scoring.Participant, error)
		ActivitiesOf(context.Context, []leaderboard.Scope) (map[string][]scoring.Activity, error)
		WODsOf(context.Context, []leaderboard.Scope) (map[string][]scoring.Workout, error)
		TypedWOD(context.Context, string, string, scoring.Window) (leaderboard.TypedWOD, bool, error)
		Snapshots(context.Context, string) (map[string]json.RawMessage, time.Time, error)
		SnapshotsOf(context.Context, []string) (map[string]map[string]json.RawMessage, error)
		DeletedAccounts(context.Context, []string) (map[string]bool, error)
	},
	) []scoring.Entry {
		t.Helper()
		svc := leaderboard.NewService(staticChallenge{ch}, noProfiles{}, repo, clock.NewFake(lock.Add(time.Hour)), time.Hour)
		board, err := svc.Get(t.Context(), auth.Actor{ID: a}, id)
		if err != nil {
			t.Fatal(err)
		}
		var out []scoring.Entry
		for _, r := range board.Categories[1].Entries {
			out = append(out, r.Entry)
		}
		return out
	}
	frozen, computed := elevation(leaderboard.NewRepository(gdb)), elevation(withoutSnapshots{leaderboard.NewRepository(gdb)})
	if !reflect.DeepEqual(frozen, computed) {
		t.Fatalf("served from the snapshot = %+v, want what is computed %+v", frozen, computed)
	}

	s.exec("UPDATE users SET anonymized_at = now(), pseudo = NULL WHERE id = $1", a)
	wantAfter := []scoring.Entry{{UserID: b, Rank: 1, Value: 1100}, {UserID: c, Rank: 2}, {UserID: quitter, Abandoned: true}}
	if got := elevation(leaderboard.NewRepository(gdb)); !reflect.DeepEqual(got, wantAfter) {
		t.Fatalf("after the deletion of a: %+v, want %+v", got, wantAfter)
	}
}

// TestChallengeWithCrossFit: finalize-challenges freezes the WOD of a
// CrossFit challenge, its only category (Q-U), once, a max with its value;
// a recompute erases and freezes it again, the same (README §2.6, §2.12, Q-O).
func TestChallengeWithCrossFit(t *testing.T) {
	pool := testdb.New(t)
	gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s := seed{t: t, pool: pool}
	loc, err := time.LoadLocation("America/Toronto")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 3, 2, 0, 0, 0, 0, loc)
	lock := time.Date(2026, 3, 16, 7, 0, 0, 0, loc).UTC() // the last of 2 weeks
	m, w, n := s.user("m"), s.user("w"), s.user("n")
	var id, wod, maxWOD, setsWOD string
	s.scan(&id, `INSERT INTO challenges (title, visibility, timezone, reference_sport, starts_at, ends_at, created_by)
		VALUES ('WOD', 'public', 'America/Toronto', 'crossfit', $1, $2, $3) RETURNING id`, start, start.AddDate(0, 0, 14), m)
	s.exec(`INSERT INTO categories (challenge_id, type, position) VALUES ($1, 'wod', 7)`, id)
	s.exec(`INSERT INTO participants (challenge_id, user_id, division, joined_at) VALUES ($1, $2, 'men', $5), ($1, $3, 'women', $5), ($1, $4, NULL, $5)`, id, m, w, n, start)
	s.scan(&wod, `INSERT INTO wods (challenge_id, day, created_by, format, parts) VALUES ($1, '2026-03-02', $2, 'for_time', '[]') RETURNING id`, id, m)
	s.scan(&maxWOD, `INSERT INTO wods (challenge_id, day, created_by, format, max_unit, parts) VALUES ($1, '2026-03-03', $2, 'max', 'kg', '[]') RETURNING id`, id, m)
	maxValues := map[string]float64{m: 100, w: 100, n: 80}
	for user, seconds := range map[string]int{m: 300, w: 400, n: 350} {
		var activity string
		s.scan(&activity, `INSERT INTO activities (user_id, sport_code, started_at, duration_seconds) VALUES ($1, 'crossfit', $2, 3600) RETURNING id`, user, start.Add(18*time.Hour))
		s.exec(`INSERT INTO wod_results (activity_id, user_id, wod_id, time_seconds, rx) VALUES ($1, $2, $3, $4, true)`, activity, user, wod, seconds)
		s.exec(`INSERT INTO wod_results (activity_id, user_id, wod_id, max_value, rx) VALUES ($1, $2, $3, $4, false)`, activity, user, maxWOD, maxValues[user])
	}
	s.exec(`INSERT INTO activities (user_id, sport_code, started_at, duration_seconds) VALUES ($1, 'crossfit', $2, 600)`, m, start.AddDate(0, 0, 8))
	// In week 2, a For Time with a start interval: m alone, two sets of three
	// finished (Q-AG).
	s.scan(&setsWOD, `INSERT INTO wods (challenge_id, day, created_by, format, start_interval_seconds, parts) VALUES ($1, '2026-03-10', $2, 'for_time', 210, '[]') RETURNING id`, id, m)
	var setsActivity string
	s.scan(&setsActivity, `INSERT INTO activities (user_id, sport_code, started_at, duration_seconds) VALUES ($1, 'crossfit', $2, 3600) RETURNING id`, m, start.AddDate(0, 0, 8).Add(18*time.Hour))
	s.exec(`INSERT INTO wod_results (activity_id, user_id, wod_id, set_times, rx) VALUES ($1, $2, $3, '{180,NULL,200}', true)`, setsActivity, m, setsWOD)

	service := func(now time.Time) *Service {
		return NewService(NewRepository(gdb), leaderboard.NewRepository(gdb), clock.NewFake(now), slog.New(slog.NewJSONHandler(io.Discard, nil)))
	}
	frozen := func() (rankings string) {
		t.Helper()
		if got := s.snapshots(id); len(got) != 1 {
			t.Fatalf("%d snapshots, want the WOD alone", len(got))
		}
		var raw []byte
		s.scan(&raw, `SELECT payload FROM result_snapshot WHERE challenge_id = $1 AND category_type = 'wod'`, id)
		var p wodPayload
		if err := json.Unmarshal(raw, &p); err != nil {
			t.Fatal(err)
		}
		for _, r := range p.Rankings {
			for _, e := range r.Entries {
				rankings += fmt.Sprintf("%s:%s#%d ", r.Division, map[string]string{m: "m", w: "w", n: "n"}[e.UserID], e.Rank)
			}
		}
		return rankings
	}

	ch := leaderboard.Challenge{
		ID: id, Timezone: "America/Toronto", StartsAt: start.UTC(), EndsAt: start.AddDate(0, 0, 14).UTC(),
		Categories:      []leaderboard.Category{{Type: leaderboard.CategoryWOD}},
		ReadsActivities: true,
	}
	board := func() *leaderboard.Service {
		return leaderboard.NewService(staticChallenge{ch}, noProfiles{}, leaderboard.NewRepository(gdb), clock.NewFake(lock.Add(time.Hour)), time.Hour)
	}
	weekOne := func() leaderboard.Page {
		t.Helper()
		wk, err := board().Page(t.Context(), auth.Actor{ID: w}, id, leaderboard.PageRequest{Category: leaderboard.CategoryWOD, Week: 1})
		if err != nil {
			t.Fatal(err)
		}
		return wk
	}
	computed := weekOne()
	setsOf := func() leaderboard.Page {
		t.Helper()
		page, err := board().WODPage(t.Context(), auth.Actor{ID: w}, id, setsWOD, leaderboard.PageRequest{Division: scoring.RankingScratch})
		if err != nil {
			t.Fatal(err)
		}
		return page
	}
	setsComputed := setsOf()

	if got, err := service(lock).FinalizeChallenges(t.Context()); err != nil || got != (FinalizeResult{Challenges: 1}) {
		t.Fatalf("result = %+v, err = %v, want 1 challenge", got, err)
	}
	if frozen := weekOne(); !frozen.ComputedAt.Equal(lock) || !reflect.DeepEqual(frozen.Categories, computed.Categories) {
		t.Fatalf("week 1 frozen at %s: %+v; want at %s %+v", frozen.ComputedAt, frozen.Categories, lock, computed.Categories)
	}
	rankings := frozen()
	// n, without a division, is in the scratch only. Fran ranks m, n, w; the max m and w first, ex aequo, then n.
	if want := "men:m#1 women:w#1 scratch:m#1 scratch:w#2 scratch:n#3 "; rankings != want {
		t.Fatalf("WOD rankings %q, want %q", rankings, want)
	}
	// The detail of each line, by week and WOD: m first of the men in Fran
	// and in the max, with its value.
	var detail []byte
	setTimes := []int{180, 200}
	s.scan(&detail, `SELECT payload->'rankings'->0->'entries'->0->'wod_weeks' FROM result_snapshot WHERE challenge_id = $1 AND category_type = 'wod'`, id)
	var weeks []wodWeek
	if err := json.Unmarshal(detail, &weeks); err != nil || !reflect.DeepEqual(weeks, []wodWeek{
		{Week: 1, Points: 50, WODs: []wodOfAWeek{
			{WODID: wod, Rank: 1, Points: 25, Result: &wodResult{Rx: true, TimeSeconds: 300}},
			{WODID: maxWOD, Rank: 1, Points: 25, Result: &wodResult{MaxValue: 100}},
		}},
		{Week: 2, Points: 25, WODs: []wodOfAWeek{
			{WODID: setsWOD, Rank: 1, Points: 25, Result: &wodResult{Rx: true, SetTimes: []*int{&setTimes[0], nil, &setTimes[1]}}},
		}},
	}) {
		t.Fatalf("frozen detail of m = %s, %v", detail, err)
	}
	if got, err := service(lock.Add(time.Hour)).FinalizeChallenges(t.Context()); err != nil || got != (FinalizeResult{}) {
		t.Fatalf("second run: result = %+v, err = %v, want nothing", got, err)
	}

	// The leaderboard reads them frozen, at the instant of the freeze, week
	// rankings as they were computed.
	page, err := board().Page(t.Context(), auth.Actor{ID: w}, id, leaderboard.PageRequest{Category: leaderboard.CategoryWOD, Division: scoring.DivisionWomen})
	if err != nil || !page.ComputedAt.Equal(lock) || len(page.Categories) != 1 || page.Categories[0].Me == nil || page.Categories[0].Me.Rank != 1 {
		t.Fatalf("women's WOD page = %+v, %v; want w first, frozen at %s", page, err, lock)
	}
	// The max read frozen: its value, no Rx, its unit.
	maxPage, err := board().WODPage(t.Context(), auth.Actor{ID: w}, id, maxWOD, leaderboard.PageRequest{Division: scoring.RankingScratch})
	if err != nil || maxPage.WOD == nil || maxPage.WOD.MaxUnit != "kg" || len(maxPage.Categories) != 1 {
		t.Fatalf("max page = %+v, %v; want the scratch of a max in kg", maxPage, err)
	}
	if last := maxPage.Categories[0].Entries[2]; last.UserID != n || last.Rank != 3 || last.Score == nil || last.Score.Rx != nil || *last.Score.MaxValue != 80 {
		t.Fatalf("frozen max, last line %+v, want n third with 80 and no Rx", last)
	}
	// The set times read frozen, in order, a set not finished nil: the same
	// lines as computed before the freeze.
	setsPage := setsOf()
	if !setsPage.ComputedAt.Equal(lock) || len(setsPage.Categories) != 1 || len(setsPage.Categories[0].Entries) != 1 || setsPage.Categories[0].Entries[0].Score == nil ||
		!reflect.DeepEqual(setsPage.Categories[0].Entries[0].Score.SetTimes, []*int{&setTimes[0], nil, &setTimes[1]}) || !reflect.DeepEqual(setsPage.Categories, setsComputed.Categories) {
		t.Fatalf("frozen set times page = %+v; want m alone with 180, not finished, 200, as computed: %+v", setsPage, setsComputed)
	}
	// A reader who is not a member: the rank, no set times (Q15).
	outsider := ch
	outsider.ReadsActivities = false
	hidden, err := leaderboard.NewService(staticChallenge{outsider}, noProfiles{}, leaderboard.NewRepository(gdb), clock.NewFake(lock.Add(time.Hour)), time.Hour).
		WODPage(t.Context(), auth.Actor{ID: w}, id, setsWOD, leaderboard.PageRequest{Division: scoring.RankingScratch})
	if err != nil || len(hidden.Categories[0].Entries) != 1 || hidden.Categories[0].Entries[0].Rank != 1 || hidden.Categories[0].Entries[0].Score != nil {
		t.Fatalf("frozen set times page, not a member = %+v, %v; want m first without a score", hidden, err)
	}
	// Frozen before the set times were kept: read without them, the rank
	// unchanged. m is first of rankings 0 (men) and 2 (scratch), week 2 its
	// second.
	s.exec(`UPDATE result_snapshot SET payload = payload #- '{rankings,0,entries,0,wod_weeks,1,wods,0,result,set_times}' #- '{rankings,2,entries,0,wod_weeks,1,wods,0,result,set_times}'
		WHERE challenge_id = $1 AND category_type = 'wod'`, id)
	if old := setsOf().Categories[0].Entries[0]; old.Rank != 1 || old.Score == nil || old.Score.SetTimes != nil {
		t.Fatalf("set times page frozen before = %+v, want m first without set times", old)
	}

	s.exec(`UPDATE result_snapshot SET payload = '{"rankings": []}' WHERE challenge_id = $1 AND category_type = 'wod'`, id)
	err = db.InTx(t.Context(), gdb, func(ctx context.Context) error {
		if err := db.LockWeeks(db.Conn(ctx, gdb)); err != nil {
			return err
		}
		return service(lock.Add(2*time.Hour)).Recompute(ctx, id)
	})
	if err != nil {
		t.Fatal(err)
	}
	if rerankings := frozen(); rerankings != rankings {
		t.Fatalf("recomputed %q, want the results frozen by the worker", rerankings)
	}
	var redetail []byte
	s.scan(&redetail, `SELECT payload->'rankings'->0->'entries'->0->'wod_weeks' FROM result_snapshot WHERE challenge_id = $1 AND category_type = 'wod'`, id)
	if string(redetail) != string(detail) {
		t.Fatalf("recomputed detail of m = %s, want %s, the value of the max frozen again", redetail, detail)
	}
}

// TestCloseWeekCountsTheEliminationsWritten: CloseWeek counts the rows it
// writes, not the participants judged: none for a participant without a
// participation (erased since the judgement), and none again on a run that
// finds the week closed.
func TestCloseWeekCountsTheEliminationsWritten(t *testing.T) {
	pool := testdb.New(t)
	gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s := seed{t: t, pool: pool}
	creator, kept, other, gone := s.user("creator"), s.user("kept"), s.user("other"), s.user("gone")
	start := time.Date(2026, 5, 4, 4, 0, 0, 0, time.UTC)
	challengeID, categoryID := s.challenge(creator, start, false)
	// gone has no participation any more: their account was erased after
	// the judgement.
	s.exec(`INSERT INTO participants (challenge_id, user_id, joined_at) VALUES ($1, $2, $4), ($1, $3, $4)`, challengeID, kept, other, start)
	c := Challenge{ID: challengeID, CategoryID: categoryID}
	eliminated := []scoring.Eliminated{{UserID: kept, Week: 1, DistanceMeters: 1, MinimumMeters: 2}, {UserID: other, Week: 1, DistanceMeters: 3, MinimumMeters: 4}, {UserID: gone, Week: 1, DistanceMeters: 1, MinimumMeters: 2}}
	repo := NewRepository(gdb)

	recorded, written, err := repo.CloseWeek(t.Context(), c, 1, start.AddDate(0, 0, 8), eliminated)
	if err != nil || !recorded || written != 2 {
		t.Fatalf("CloseWeek() = %v, %d, %v, want recorded with 2 eliminations written", recorded, written, err)
	}
	for _, want := range eliminated[:2] {
		var got scoring.Eliminated
		if err := pool.QueryRow(t.Context(), `SELECT user_id, week_number, distance_meters, required_meters FROM elimination
			WHERE category_id = $1 AND user_id = $2`, categoryID, want.UserID).Scan(&got.UserID, &got.Week, &got.DistanceMeters, &got.MinimumMeters); err != nil || got != want {
			t.Fatalf("elimination %+v, %v, want %+v", got, err, want)
		}
	}
	recorded, written, err = repo.CloseWeek(t.Context(), c, 1, start.AddDate(0, 0, 9), eliminated)
	if err != nil || recorded || written != 0 {
		t.Fatalf("CloseWeek() again = %v, %d, %v, want nothing recorded nor written", recorded, written, err)
	}
	// Another week finds the same participants eliminated already.
	recorded, written, err = repo.CloseWeek(t.Context(), c, 2, start.AddDate(0, 0, 15), eliminated)
	if err != nil || !recorded || written != 0 {
		t.Fatalf("CloseWeek() of week 2 = %v, %d, %v, want it recorded with no elimination written", recorded, written, err)
	}
	recorded, written, err = repo.CloseWeek(t.Context(), c, 3, start.AddDate(0, 0, 22), nil)
	if err != nil || !recorded || written != 0 {
		t.Fatalf("CloseWeek() without elimination = %v, %d, %v, want it recorded with none written", recorded, written, err)
	}
}

// TestClosableChallengesGiveTheirClosedWeeks: each challenge listed comes
// with its window and only its own weeks closed, in order, read for all of
// them at once.
func TestClosableChallengesGiveTheirClosedWeeks(t *testing.T) {
	pool := testdb.New(t)
	gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s := seed{t: t, pool: pool}
	creator := s.user("creator")
	start := time.Date(2026, 5, 4, 4, 0, 0, 0, time.UTC)
	withClosures, _ := s.challenge(creator, start, false)
	withNone, _ := s.challenge(creator, start.AddDate(0, 0, 1), false)
	s.exec(`INSERT INTO week_closure (challenge_id, week_number, closed_at) VALUES ($1, 2, $2), ($1, 1, $2)`, withClosures, start.AddDate(0, 0, 15))

	got, err := NewRepository(gdb).ClosableChallenges(t.Context(), start.AddDate(0, 0, 16))
	if err != nil {
		t.Fatal(err)
	}
	want := []Listed{
		{ID: withClosures, Timezone: "America/Toronto", StartsAt: start, EndsAt: start.AddDate(0, 0, 28), Closed: []int{1, 2}},
		{ID: withNone, Timezone: "America/Toronto", StartsAt: start.AddDate(0, 0, 1), EndsAt: start.AddDate(0, 0, 29)},
	}
	if len(got) != len(want) {
		t.Fatalf("listed %+v, want %+v", got, want)
	}
	for index := range want {
		listed, expected := got[index], want[index]
		if listed.ID != expected.ID || listed.Timezone != expected.Timezone || !listed.StartsAt.Equal(expected.StartsAt) ||
			!listed.EndsAt.Equal(expected.EndsAt) || !slices.Equal(listed.Closed, expected.Closed) {
			t.Fatalf("listed[%d] = %+v, want %+v", index, listed, expected)
		}
	}
}

// TestClosableChallengesCountLocalWeeks: the weeks of a window are counted
// in its local days, a time change included (November: a week of 169 h;
// March: 167 h; UTC: none). Each window has 4 weeks, as scoring.Window
// counts them: with its weeks 1 to 3 closed it is no longer listed, with 2
// it still is, so a count of 3 or 5 would fail. A time zone PostgreSQL
// does not know lists the challenge, so that its transaction reports it,
// without failing the others.
func TestClosableChallengesCountLocalWeeks(t *testing.T) {
	pool := testdb.New(t)
	gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s := seed{t: t, pool: pool}
	creator := s.user("creator")
	toronto, err := time.LoadLocation("America/Toronto")
	if err != nil {
		t.Fatal(err)
	}
	windows := []struct {
		zone       string
		start, end time.Time
	}{
		{"America/Toronto", time.Date(2026, 10, 26, 0, 0, 0, 0, toronto), time.Date(2026, 11, 23, 0, 0, 0, 0, toronto)},
		{"America/Toronto", time.Date(2027, 3, 1, 0, 0, 0, 0, toronto), time.Date(2027, 3, 29, 0, 0, 0, 0, toronto)},
		{"UTC", time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 6, 29, 0, 0, 0, 0, time.UTC)},
	}
	newChallenge := func(zone string, start, end time.Time, closed int) string {
		id, _ := s.challenge(creator, start, false)
		s.exec(`UPDATE challenges SET timezone = $2, ends_at = $3 WHERE id = $1`, id, zone, end)
		for week := 1; week <= closed; week++ {
			s.exec(`INSERT INTO week_closure (challenge_id, week_number, closed_at) VALUES ($1, $2, $3)`, id, week, end)
		}
		return id
	}
	var want []string
	for _, window := range windows {
		if weeks := (scoring.Window{Start: window.start, End: window.end, Location: window.start.Location()}).Weeks(); weeks != 4 {
			t.Fatalf("window from %v: %d weeks for scoring.Window, want 4", window.start, weeks)
		}
		newChallenge(window.zone, window.start, window.end, 3)
		want = append(want, newChallenge(window.zone, window.start, window.end, 2))
	}
	november := windows[0]
	unknownZone := newChallenge("Mars/Olympus_Mons", november.start, november.end, 3)
	want = append(want, unknownZone)

	got, err := NewRepository(gdb).ClosableChallenges(t.Context(), time.Date(2027, 4, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, listed := range got {
		ids = append(ids, listed.ID)
	}
	slices.Sort(ids)
	slices.Sort(want)
	if !slices.Equal(ids, want) {
		t.Fatalf("listed %v, want %v", ids, want)
	}
}

// TestCloseWeeksJudgesTheEliminationOnTheRealDistance: close-weeks judges
// the elimination on the real distance of the reference sport, a ride
// challenge without factor, a run challenge ignoring the rides (README §2.4).
func TestCloseWeeksJudgesTheEliminationOnTheRealDistance(t *testing.T) {
	loc, err := time.LoadLocation("America/Toronto")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 3, 2, 0, 0, 0, 0, loc)
	locked2 := time.Date(2026, 3, 16, 7, 0, 0, 0, loc).UTC()
	inWeek := func(week int) time.Time { return start.AddDate(0, 0, 7*(week-1)).Add(time.Hour) }
	for _, tt := range []struct {
		name      string
		reference string
		sport     string
		ride      int // a ride of week 2, in meters
	}{
		{"elimination: a ride challenge judges its rides at their real distance", "ride", "ride", 1999},
		{"elimination: a run challenge ignores a long ride", "run", "run", 30000},
	} {
		t.Run(tt.name, func(t *testing.T) {
			pool := testdb.New(t)
			gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
			if err != nil {
				t.Fatal(err)
			}
			seeder := seed{t: t, pool: pool}
			athlete := seeder.user("a")
			var id string
			seeder.scan(&id, `INSERT INTO challenges (title, visibility, timezone, starts_at, ends_at, created_by, reference_sport)
				VALUES ('Spring', 'public', 'America/Toronto', $1, $2, $3, $4) RETURNING id`, start, start.AddDate(0, 0, 28), athlete, tt.reference)
			seeder.exec(`INSERT INTO categories (challenge_id, type, position) VALUES ($1, 'cumulative_time', 1)`, id)
			seeder.exec(`INSERT INTO categories (challenge_id, type, position, params) VALUES ($1, 'elimination', 2, jsonb_build_object('sport', $2::text, 'step_meters', 2000))`, id, tt.sport)
			seeder.exec(`INSERT INTO participants (challenge_id, user_id, joined_at) VALUES ($1, $2, $3)`, id, athlete, start)
			activity := func(sport string, at time.Time, meters int) {
				seeder.exec(`INSERT INTO activities (user_id, sport_code, started_at, duration_seconds, distance_meters) VALUES ($1, $2, $3, 1800, $4)`, athlete, sport, at, meters)
			}
			// Week 1 misses 1000 m, week 2 misses its double (2000 m) by 1 m.
			activity(tt.sport, inWeek(1), 500)
			activity(tt.sport, inWeek(2), 1999)
			if tt.sport != "ride" {
				activity("ride", inWeek(2).Add(time.Hour), tt.ride)
			}
			service := NewService(NewRepository(gdb), leaderboard.NewRepository(gdb), clock.NewFake(locked2.Add(time.Hour)), slog.New(slog.NewJSONHandler(io.Discard, nil)))
			if _, err := service.CloseWeeks(t.Context()); err != nil {
				t.Fatal(err)
			}
			want := []recordedElimination{{User: athlete, Week: 2, Run: 1999, Min: 2000}}
			if got := seeder.eliminations(id); !reflect.DeepEqual(got, want) {
				t.Fatalf("eliminations = %+v, want %+v", got, want)
			}
		})
	}
}

// TestFinalizeCapsTheWalkingTime: README §2.4 bis. The frozen cumulative
// time counts a walk at most its distance at 4 km/h in a run challenge, as
// the reading does, and its real duration in a walk challenge.
func TestFinalizeCapsTheWalkingTime(t *testing.T) {
	loc, err := time.LoadLocation("America/Toronto")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 3, 2, 0, 0, 0, 0, loc)
	// The only week locks at 7 am on the day after the end.
	lock := time.Date(2026, 3, 9, 7, 0, 0, 0, loc).UTC()
	for _, tt := range []struct {
		name      string
		reference string
		walk      int // seconds the 4 h walk of 9 km counts
	}{
		{"run challenge: the walk capped", "run", 8100},
		{"walk challenge: the real duration", "walk", 14400},
	} {
		t.Run(tt.name, func(t *testing.T) {
			pool := testdb.New(t)
			gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
			if err != nil {
				t.Fatal(err)
			}
			seeder := seed{t: t, pool: pool}
			walker, runner := seeder.user("walker"), seeder.user("runner")
			var id string
			seeder.scan(&id, `INSERT INTO challenges (title, visibility, timezone, starts_at, ends_at, created_by, reference_sport)
				VALUES ('Spring', 'public', 'America/Toronto', $1, $2, $3, $4) RETURNING id`, start, start.AddDate(0, 0, 7), walker, tt.reference)
			seeder.exec(`INSERT INTO categories (challenge_id, type, position) VALUES ($1, 'cumulative_time', 1)`, id)
			seeder.exec(`INSERT INTO participants (challenge_id, user_id, joined_at) VALUES ($1, $2, $4), ($1, $3, $4)`, id, walker, runner, start)
			seeder.exec(`INSERT INTO activities (user_id, sport_code, started_at, duration_seconds, distance_meters) VALUES ($1, 'walk', $2, 14400, 9000)`, walker, start.Add(time.Hour))
			seeder.run(runner, start.Add(time.Hour), 5000)
			service := NewService(NewRepository(gdb), leaderboard.NewRepository(gdb), clock.NewFake(lock), slog.New(slog.NewJSONHandler(io.Discard, nil)))
			if _, err := service.FinalizeChallenges(t.Context()); err != nil {
				t.Fatal(err)
			}
			snaps := seeder.snapshots(id)
			podiums := []payloadPodium{{1, walker, 1, tt.walk}, {1, runner, 2, 1800}}
			want := payload{Entries: []payloadEntry{{UserID: walker, Rank: 1, Value: tt.walk}, {UserID: runner, Rank: 2, Value: 1800}}, WeekPodiums: &podiums}
			if len(snaps) != 1 || !reflect.DeepEqual(snaps[0].Payload, want) {
				t.Fatalf("snapshots %+v, want %+v", snaps, want)
			}
			// Frozen: another walk and another run leave the snapshot as it is.
			seeder.exec(`INSERT INTO activities (user_id, sport_code, started_at, duration_seconds, distance_meters) VALUES ($1, 'walk', $2, 14400, 9000)`, runner, start.Add(2*time.Hour))
			if _, err := service.FinalizeChallenges(t.Context()); err != nil {
				t.Fatal(err)
			}
			if again := seeder.snapshots(id); !reflect.DeepEqual(again, snaps) {
				t.Fatalf("second run: snapshots %+v, want them unchanged %+v", again, snaps)
			}
		})
	}
}
