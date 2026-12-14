//go:build integration

package closure

import (
	"context"
	"io"
	"log/slog"
	"reflect"
	"testing"
	"time"

	"github.com/damchi/sport-challenge-api/internal/leaderboard"
	"github.com/damchi/sport-challenge-api/internal/platform/clock"
	"github.com/damchi/sport-challenge-api/internal/platform/db"
	"github.com/damchi/sport-challenge-api/internal/platform/db/testdb"
)

// TestDoubleOrNothingFromTheDatabase: a missed minimum M is not an
// elimination at the lock of its week, but a double-or-nothing week at 2 × M
// (README §2.3, SC-API-715). The double reached writes no row, the double
// missed writes the week after the miss with 2 × M; a double week that is
// the last one is judged by the finalization, which freezes its survivor; a
// recompute rejudges the rows written under the former rule.
func TestDoubleOrNothingFromTheDatabase(t *testing.T) {
	pool := testdb.New(t)
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	gdb, err := db.NewGorm(pool, logger)
	if err != nil {
		t.Fatal(err)
	}
	s := seed{t: t, pool: pool}
	loc, err := time.LoadLocation("America/Toronto")
	if err != nil {
		t.Fatal(err)
	}
	// Four weeks from Monday 2 March: lock n is 7 am on the Monday after week n.
	start := time.Date(2026, 3, 2, 0, 0, 0, 0, loc)
	lock := func(week int) time.Time { return time.Date(2026, 3, 2+7*week, 7, 0, 0, 0, loc).UTC() }
	inWeek := func(week int) time.Time { return time.Date(2026, 3, 2+7*(week-1), 12, 0, 0, 0, loc) }

	saved, lastDouble, doubleMissed := s.user("saved"), s.user("lastDouble"), s.user("doubleMissed")
	// X = 2 km. saved misses 7000 in week 2, reaches its double (2 × 7000)
	// in week 3, then exactly 7000 + 2000 in week 4. lastDouble misses 9000
	// in week 3 and reaches its double in week 4, the last one. doubleMissed
	// misses 7000 in week 2, then 14000 by a meter.
	runs := map[string][]int{
		saved:        {5000, 6000, 14000, 9000},
		lastDouble:   {5000, 7000, 8000, 18000},
		doubleMissed: {5000, 6000, 13999, 16000},
	}
	for user, meters := range runs {
		for week, distance := range meters {
			s.run(user, inWeek(week+1), distance)
		}
	}
	join := func(challengeID string) {
		t.Helper()
		s.exec(`INSERT INTO participants (challenge_id, user_id, joined_at) VALUES ($1, $2, $5), ($1, $3, $5), ($1, $4, $5)`,
			challengeID, saved, lastDouble, doubleMissed, start)
	}
	service := func(at time.Time) *Service {
		return NewService(NewRepository(gdb), leaderboard.NewRepository(gdb), clock.NewFake(at), logger)
	}
	check := func(step, challengeID string, want []recordedElimination) {
		t.Helper()
		if got := s.eliminations(challengeID); !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: eliminations = %+v, want %+v", step, got, want)
		}
	}
	wantMissed := []recordedElimination{{User: doubleMissed, Week: 3, Run: 13999, Min: 14000}}

	judged, _ := s.challenge(saved, start, false)
	join(judged)
	for _, step := range []struct {
		name string
		week int
		want []recordedElimination
	}{
		{name: "week 2 missed: two double-or-nothing weeks, no row", week: 2},
		{name: "week 3: the double reached writes no row, the double missed writes week 3 at 2 × M", week: 3, want: wantMissed},
	} {
		if _, err := service(lock(step.week)).CloseWeeks(t.Context()); err != nil {
			t.Fatal(err)
		}
		check(step.name, judged, step.want)
	}

	if _, err := service(lock(4)).FinalizeChallenges(t.Context()); err != nil {
		t.Fatal(err)
	}
	check("finalization: the last double reached writes no row", judged, wantMissed)
	frozen := map[string]payloadEntry{}
	for _, snapshot := range s.snapshots(judged) {
		if snapshot.Type == "elimination" {
			for _, entry := range snapshot.Payload.Entries {
				frozen[entry.UserID] = entry
			}
		}
	}
	for _, user := range []string{saved, lastDouble} {
		if entry := frozen[user]; entry.EliminatedWeek != 0 || entry.Rank < 1 || entry.Rank > 2 {
			t.Fatalf("frozen entry of %s = %+v, want a survivor ahead of the eliminated", user, entry)
		}
	}
	if entry := frozen[doubleMissed]; entry.EliminatedWeek != 3 || entry.Rank != 3 {
		t.Fatalf("frozen entry of doubleMissed = %+v, want eliminated in week 3, last", entry)
	}

	// The former rule eliminated at the first miss: saved and doubleMissed in
	// week 2, lastDouble in week 3. A recompute judges them again: only the
	// double missed stays.
	former, category := s.challenge(saved, start, false)
	join(former)
	s.exec(`INSERT INTO elimination (challenge_id, category_id, user_id, week_number, distance_meters, required_meters)
		VALUES ($1, $2, $3, 2, 6000, 7000), ($1, $2, $4, 3, 8000, 9000), ($1, $2, $5, 2, 6000, 7000)`,
		former, category, saved, lastDouble, doubleMissed)
	s.exec(`INSERT INTO week_closure (challenge_id, week_number, closed_at) VALUES ($1, 1, $2), ($1, 2, $3), ($1, 3, $4)`,
		former, lock(1), lock(2), lock(3))
	err = db.InTx(t.Context(), gdb, func(ctx context.Context) error {
		if err := db.LockWeeks(db.Conn(ctx, gdb)); err != nil {
			return err
		}
		return service(lock(4)).Recompute(ctx, former)
	})
	if err != nil {
		t.Fatal(err)
	}
	check("recompute: the rows of the former rule rejudged", former, wantMissed)
}
