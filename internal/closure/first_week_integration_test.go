//go:build integration

package closure

import (
	"cmp"
	"context"
	"io"
	"log/slog"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/damchi/sport-challenge-api/internal/leaderboard"
	"github.com/damchi/sport-challenge-api/internal/platform/clock"
	"github.com/damchi/sport-challenge-api/internal/platform/db"
	"github.com/damchi/sport-challenge-api/internal/platform/db/testdb"
)

// TestFirstWeekOfTheEliminationFromTheDatabase: week 1 is judged with the
// minimum frozen on the challenge (README §2.3, SC-API-447), by the worker
// and by a recompute alike. A participant there at the start under 1 km is
// eliminated at the lock of week 1; one who joined after the start is not; a
// challenge under the former rule (minimum 0) eliminates nobody in week 1,
// even judged again; a one-week challenge is judged by the finalization; in
// a challenge created on its first day, who joined by its creation was there
// at the start.
func TestFirstWeekOfTheEliminationFromTheDatabase(t *testing.T) {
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
	start := time.Date(2026, 3, 2, 0, 0, 0, 0, loc)
	lockOfWeek1 := time.Date(2026, 3, 9, 7, 0, 0, 0, loc).UTC()

	idle, short, enough, late := s.user("idle"), s.user("short"), s.user("enough"), s.user("late")
	// The runs count in every challenge of their author.
	s.run(short, start.Add(time.Hour), 999)
	s.run(enough, start.Add(time.Hour), 1000)
	join := func(challengeID string) {
		t.Helper()
		s.exec(`INSERT INTO participants (challenge_id, user_id, joined_at) VALUES ($1, $2, $6), ($1, $3, $6), ($1, $4, $6), ($1, $5, $7)`,
			challengeID, idle, short, enough, late, start, start.Add(time.Second))
	}
	service := func(at time.Time) *Service {
		return NewService(NewRepository(gdb), leaderboard.NewRepository(gdb), clock.NewFake(at), logger)
	}
	recompute := func(challengeID string, at time.Time) {
		t.Helper()
		err := db.InTx(t.Context(), gdb, func(ctx context.Context) error {
			if err := db.LockWeeks(db.Conn(ctx, gdb)); err != nil {
				return err
			}
			return service(at).Recompute(ctx, challengeID)
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	judged, _ := s.challenge(idle, start, false)
	join(judged)
	// Created on its first day, a second after the last arrival: everyone
	// was there at its creation, so at its start.
	sameDay, _ := s.challenge(idle, start, false)
	join(sameDay)
	former, _ := s.challenge(idle, start, false)
	s.exec(`UPDATE challenges SET elimination_first_week_min_meters = 0 WHERE id = $1`, former)
	join(former)
	oneWeek, _ := s.challenge(idle, start, false)
	s.exec(`UPDATE challenges SET ends_at = $2 WHERE id = $1`, oneWeek, start.AddDate(0, 0, 7))
	join(oneWeek)
	// The seed creates the challenges at the instant of the test: all but
	// sameDay were created before their start.
	s.exec(`UPDATE challenges SET created_at = $1 WHERE id <> $2`, start.AddDate(0, 0, -1), sameDay)
	s.exec(`UPDATE challenges SET created_at = $1 WHERE id = $2`, start.Add(time.Second), sameDay)
	wantSameDay := []recordedElimination{{User: idle, Week: 1, Run: 0, Min: 1000}, {User: late, Week: 1, Run: 0, Min: 1000}, {User: short, Week: 1, Run: 999, Min: 1000}}
	slices.SortFunc(wantSameDay, func(first, second recordedElimination) int { return cmp.Compare(first.User, second.User) })

	want := []recordedElimination{{User: idle, Week: 1, Run: 0, Min: 1000}, {User: short, Week: 1, Run: 999, Min: 1000}}
	// As seed.eliminations reads them: by week, then user id.
	slices.SortFunc(want, func(first, second recordedElimination) int { return cmp.Compare(first.User, second.User) })
	check := func(step, challengeID string, want []recordedElimination) {
		t.Helper()
		got := s.eliminations(challengeID)
		if !reflect.DeepEqual(got, want) && (len(got) != 0 || len(want) != 0) {
			t.Fatalf("%s: eliminations = %+v, want %+v", step, got, want)
		}
	}

	// A second before the lock, nothing is judged.
	if _, err := service(lockOfWeek1.Add(-time.Second)).CloseWeeks(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := service(lockOfWeek1.Add(-time.Second)).FinalizeChallenges(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{judged, former, oneWeek, sameDay} {
		check("before the lock of week 1", id, nil)
	}

	if _, err := service(lockOfWeek1).CloseWeeks(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := service(lockOfWeek1).FinalizeChallenges(t.Context()); err != nil {
		t.Fatal(err)
	}
	check("worker", judged, want)
	check("worker, former rule", former, nil)
	check("finalization of a one-week challenge", oneWeek, want)
	check("worker, created on its first day", sameDay, wantSameDay)

	for _, id := range []string{judged, former, oneWeek, sameDay} {
		recompute(id, lockOfWeek1)
	}
	check("recompute", judged, want)
	check("recompute, former rule", former, nil)
	check("recompute of a one-week challenge", oneWeek, want)
	check("recompute, created on its first day", sameDay, wantSameDay)
}
