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
// and by a recompute alike. A participant there at the start under 1 km gets
// a double-or-nothing week 2 at 2 km (SC-API-715), and is eliminated at its
// lock under 2 km; one at 0 km in week 1, who never ran, is eliminated in
// week 1, without a double (SC-API-736); one who joined after the start is
// not judged in week 1; a challenge under the former rule (minimum 0) judges
// nobody in week 1, even judged again; a one-week challenge, whose week 1 is
// the last one, eliminates at once, by the finalization; in a challenge
// created on its first day, who joined by its creation was there at the
// start.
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
	lockOfWeek2 := time.Date(2026, 3, 16, 7, 0, 0, 0, loc).UTC()

	idle, short, enough, late := s.user("idle"), s.user("short"), s.user("enough"), s.user("late")
	// The runs count in every challenge of their author.
	s.run(short, start.Add(time.Hour), 999)
	s.run(enough, start.Add(time.Hour), 1000)
	// Week 2: everyone reaches their minimum but short, under its double.
	for user, meters := range map[string]int{idle: 2000, short: 1000, enough: 3000, late: 2000} {
		s.run(user, start.AddDate(0, 0, 7).Add(time.Hour), meters)
	}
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
	// As seed.eliminations reads them: by week, then user id.
	byUser := func(first, second recordedElimination) int { return cmp.Compare(first.User, second.User) }
	doubleMissed := recordedElimination{User: short, Week: 2, Run: 1000, Min: 2000}
	wantSameDayWeek1 := []recordedElimination{{User: idle, Week: 1, Run: 0, Min: 1000}, {User: late, Week: 1, Run: 0, Min: 1000}}
	slices.SortFunc(wantSameDayWeek1, byUser)
	wantSameDay := append(slices.Clone(wantSameDayWeek1), doubleMissed)
	wantWeek1 := []recordedElimination{{User: idle, Week: 1, Run: 0, Min: 1000}}
	wantWeek2 := append(slices.Clone(wantWeek1), doubleMissed)

	want := []recordedElimination{{User: idle, Week: 1, Run: 0, Min: 1000}, {User: short, Week: 1, Run: 999, Min: 1000}}
	slices.SortFunc(want, byUser)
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
	check("worker, week 1 missed: a double-or-nothing week, at 0 km an elimination", judged, wantWeek1)
	check("worker, former rule", former, nil)
	check("finalization of a one-week challenge", oneWeek, want)
	check("worker, created on its first day, week 1", sameDay, wantSameDayWeek1)

	if _, err := service(lockOfWeek2).CloseWeeks(t.Context()); err != nil {
		t.Fatal(err)
	}
	check("worker, the double missed", judged, wantWeek2)
	check("worker, former rule, week 2", former, nil)
	check("worker, created on its first day", sameDay, wantSameDay)

	for _, id := range []string{judged, former, oneWeek, sameDay} {
		recompute(id, lockOfWeek2)
	}
	check("recompute", judged, wantWeek2)
	check("recompute, former rule", former, nil)
	check("recompute of a one-week challenge", oneWeek, want)
	check("recompute, created on its first day", sameDay, wantSameDay)
}
