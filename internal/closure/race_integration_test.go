//go:build integration

package closure

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/damchi/sport-challenge-api/internal/challenge"
	"github.com/damchi/sport-challenge-api/internal/leaderboard"
	"github.com/damchi/sport-challenge-api/internal/platform/clock"
	"github.com/damchi/sport-challenge-api/internal/platform/db"
	"github.com/damchi/sport-challenge-api/internal/platform/db/testdb"
	"github.com/damchi/sport-challenge-api/internal/scoring"
)

// inFlight inserts a run of user in a transaction that holds the week lock
// shared, as an activity write that checked the lock of its week just before
// it locks, and commits it only once release is called (at the end of the
// test at the latest).
func inFlight(t *testing.T, gdb *gorm.DB, user string, started time.Time, meters int) (release func() error) {
	t.Helper()
	inserted, proceed, done := make(chan error, 1), make(chan struct{}), make(chan error, 1)
	var once sync.Once
	commit := func() { once.Do(func() { close(proceed) }) }
	t.Cleanup(commit)
	go func() {
		done <- db.WithTx(t.Context(), gdb, func(tx *gorm.DB) error {
			if err := db.ShareWeekLock(tx); err != nil {
				inserted <- err
				return err
			}
			err := tx.Exec(`INSERT INTO activities (user_id, sport_code, started_at, duration_seconds, distance_meters) VALUES (?, 'run', ?, 1800, ?)`,
				user, started, meters).Error
			inserted <- err
			if err != nil {
				return err
			}
			<-proceed
			return nil
		})
	}()
	if err := <-inserted; err != nil {
		t.Fatal(err)
	}
	return func() error {
		commit()
		return <-done
	}
}

// awaitWaiter waits until a run waits for the week lock in the database of
// the test (pg_locks shows every database, and packages run in parallel).
func (s seed) awaitWaiter(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var waiting int
		if err := s.pool.QueryRow(t.Context(), `SELECT count(*) FROM pg_locks
			WHERE locktype = 'advisory' AND mode = 'ExclusiveLock' AND NOT granted
				AND database = (SELECT oid FROM pg_database WHERE datname = current_database())`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting >= 1 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("no run waits for the week lock")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestRunsJudgeTheWritesCheckedBeforeTheLock: an activity accepted just
// before its week locks, committed after the worker started at the lock,
// is in the judgement of the week and in the results frozen.
func TestRunsJudgeTheWritesCheckedBeforeTheLock(t *testing.T) {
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
	locked := func(n int) time.Time { return time.Date(2026, 3, 2+7*n, 7, 0, 0, 0, loc).UTC() }
	inWeek := func(n int) time.Time { return start.AddDate(0, 0, 7*(n-1)).Add(time.Hour) }
	service := func(now time.Time) *Service {
		return NewService(NewRepository(gdb), leaderboard.NewRepository(gdb), clock.NewFake(now), logger)
	}

	a := s.user("a")
	challengeID, categoryID := s.challenge(a, start, false)
	s.exec(`INSERT INTO participants (challenge_id, user_id, joined_at) VALUES ($1, $2, $3)`, challengeID, a, start)
	s.run(a, inWeek(1), 5000)

	run := func(f func() error) <-chan error {
		done := make(chan error, 1)
		go func() { done <- f() }()
		return done
	}

	t.Run("close-weeks", func(t *testing.T) {
		// Without it, week 2 would be judged empty: a eliminated.
		release := inFlight(t, gdb, a, inWeek(2), 7000)
		closed := run(func() error {
			got, err := service(locked(2)).CloseWeeks(t.Context())
			if err == nil && got != (Result{Challenges: 1, Weeks: 2}) {
				t.Errorf("result = %+v, want weeks 1 and 2 closed, nobody eliminated", got)
			}
			return err
		})
		s.awaitWaiter(t)
		if err := release(); err != nil {
			t.Fatal(err)
		}
		if err := <-closed; err != nil {
			t.Fatal(err)
		}
		if got := s.eliminations(challengeID); len(got) != 0 {
			t.Fatalf("eliminations = %+v, want none: the run of week 2 counts", got)
		}
	})

	t.Run("finalize-challenges", func(t *testing.T) {
		s.run(a, inWeek(3), 9000)
		if _, err := service(locked(3)).CloseWeeks(t.Context()); err != nil {
			t.Fatal(err)
		}
		// Without it, the last week would be judged empty: a eliminated in week 4.
		release := inFlight(t, gdb, a, inWeek(4), 11000)
		finalized := run(func() error {
			got, err := service(locked(4)).FinalizeChallenges(t.Context())
			if err == nil && got != (FinalizeResult{Challenges: 1}) {
				t.Errorf("result = %+v, want the challenge finalized", got)
			}
			return err
		})
		s.awaitWaiter(t)
		if err := release(); err != nil {
			t.Fatal(err)
		}
		if err := <-finalized; err != nil {
			t.Fatal(err)
		}
		var raw []byte
		s.scan(&raw, `SELECT payload FROM result_snapshot WHERE category_id = $1`, categoryID)
		var p payload
		if err := json.Unmarshal(raw, &p); err != nil {
			t.Fatal(err)
		}
		if len(p.Entries) != 1 || p.Entries[0].Value != 32000 || p.Entries[0].EliminatedWeek != 0 {
			t.Fatalf("frozen run ranking = %+v, want a with 32000 m, not eliminated", p.Entries)
		}
		if got := s.eliminations(challengeID); len(got) != 0 {
			t.Fatalf("eliminations = %+v, want none", got)
		}
	})
}

// awaitLockWaiter waits until a transaction of the database of the test
// waits for a lock (a row, or a transaction to end).
func (s seed) awaitLockWaiter(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var waiting int
		if err := s.pool.QueryRow(t.Context(), `SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting >= 1 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("no transaction waits for a lock")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// deleteAccount erases the participations and the eliminations of user, as
// the deletion of an account does, its user row locked first; it commits
// once release is closed.
func deleteAccount(t *testing.T, gdb *gorm.DB, user string, locked chan<- struct{}, release <-chan struct{}) error {
	t.Helper()
	return db.WithTx(t.Context(), gdb, func(tx *gorm.DB) error {
		var ids []string
		if err := tx.Raw(`SELECT id FROM users WHERE id = ? FOR UPDATE`, user).Scan(&ids).Error; err != nil {
			return err
		}
		close(locked)
		for _, statement := range []string{
			`DELETE FROM elimination WHERE user_id = ?`,
			`DELETE FROM participants WHERE user_id = ?`,
			`UPDATE users SET anonymized_at = now(), pseudo = NULL WHERE id = ?`,
		} {
			if err := tx.Exec(statement, user).Error; err != nil {
				return err
			}
		}
		<-release
		return nil
	})
}

// TestCloseWeekAndAccountDeletion: close-weeks locks the accounts it
// eliminates, so that an account deletion running at the same time never
// fails either of them, whichever comes first: the deletion first, the
// week is closed without its elimination; close-weeks first, the deletion
// waits, then erases the elimination.
func TestCloseWeekAndAccountDeletion(t *testing.T) {
	for _, deletionFirst := range []bool{true, false} {
		name := "close-weeks first"
		if deletionFirst {
			name = "deletion first"
		}
		t.Run(name, func(t *testing.T) {
			pool := testdb.New(t)
			gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
			if err != nil {
				t.Fatal(err)
			}
			s := seed{t: t, pool: pool}
			creator, gone := s.user("creator"), s.user("gone")
			start := time.Date(2026, 5, 4, 4, 0, 0, 0, time.UTC)
			challengeID, categoryID := s.challenge(creator, start, false)
			s.exec(`INSERT INTO participants (challenge_id, user_id, joined_at) VALUES ($1, $2, $3)`, challengeID, gone, start)
			c := Challenge{ID: challengeID, CategoryID: categoryID}
			eliminated := []scoring.Eliminated{{UserID: gone, Week: 1, DistanceMeters: 1, MinimumMeters: 2}}
			repo := NewRepository(gdb)

			locked, release := make(chan struct{}), make(chan struct{})
			var releaseOnce sync.Once
			unblock := func() { releaseOnce.Do(func() { close(release) }) }
			t.Cleanup(unblock) // a failed wait never leaves a transaction open
			deleted, closed := make(chan error, 1), make(chan error, 1)
			if deletionFirst {
				go func() { deleted <- deleteAccount(t, gdb, gone, locked, release) }()
				select {
				case <-locked:
				case err := <-deleted:
					t.Fatalf("account deletion before its lock: %v", err)
				}
				go func() {
					_, _, err := repo.CloseWeek(t.Context(), c, 1, start.AddDate(0, 0, 8), eliminated)
					closed <- err
				}()
			} else {
				written := make(chan struct{})
				go func() {
					closed <- db.InTx(t.Context(), gdb, func(ctx context.Context) error {
						if _, _, err := repo.CloseWeek(ctx, c, 1, start.AddDate(0, 0, 8), eliminated); err != nil {
							return err
						}
						close(written)
						<-release
						return nil
					})
				}()
				select {
				case <-written:
				case err := <-closed:
					t.Fatalf("close-weeks: %v", err)
				}
				// The deletion commits as soon as it is done.
				immediately := make(chan struct{})
				close(immediately)
				go func() { deleted <- deleteAccount(t, gdb, gone, make(chan struct{}), immediately) }()
			}
			s.awaitLockWaiter(t)
			unblock()
			if err := <-deleted; err != nil {
				t.Fatalf("account deletion: %v", err)
			}
			if err := <-closed; err != nil {
				t.Fatalf("close-weeks: %v", err)
			}
			if elims, weeks := s.eliminations(challengeID), s.closedWeeks(challengeID); len(elims) != 0 || len(weeks) != 1 {
				t.Fatalf("eliminations %+v, closed weeks %v; want the week closed, no elimination of the deleted account", elims, weeks)
			}
		})
	}
}

// TestCloseWeeksAwaitsADepartureCheckedBeforeTheLock: an abandon or an
// exclusion dated just before a week locks, committed after the worker
// started at the lock, leaves no elimination row for that week: the
// participant is shown as gone, not eliminated (README §2.3).
func TestCloseWeeksAwaitsADepartureCheckedBeforeTheLock(t *testing.T) {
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
	lockOfWeek2 := time.Date(2026, 3, 16, 7, 0, 0, 0, loc).UTC()
	leftAt := lockOfWeek2.Add(-time.Second)
	repo := challenge.NewRepository(gdb)

	// Each departure holds its locks, its instant read, until hold is
	// closed: decide signals then waits.
	departures := []struct {
		name  string
		leave func(challengeID, creator, leaver string, decide func() (bool, time.Time, error)) error
	}{
		{name: "abandon", leave: func(challengeID, _, leaver string, decide func() (bool, time.Time, error)) error {
			return repo.Abandon(t.Context(), challengeID, leaver, lockOfWeek2, func(challenge.Challenge, challenge.Membership) (bool, time.Time, error) {
				return decide()
			})
		}},
		{name: "exclusion", leave: func(challengeID, creator, leaver string, decide func() (bool, time.Time, error)) error {
			return repo.Exclude(t.Context(), challengeID, creator, leaver, lockOfWeek2, func(challenge.Challenge, challenge.Membership, challenge.Membership) (bool, time.Time, error) {
				return decide()
			})
		}},
	}
	for _, departure := range departures {
		t.Run(departure.name, func(t *testing.T) {
			creator, leaver := s.user(departure.name+"-creator"), s.user(departure.name+"-leaver")
			challengeID, _ := s.challenge(creator, start, false)
			s.exec(`INSERT INTO participants (challenge_id, user_id, joined_at) VALUES ($1, $2, $3)`, challengeID, leaver, start)
			// Week 1 is met; nothing in week 2: still active, the leaver
			// would be eliminated in it.
			s.run(leaver, start.Add(time.Hour), 5000)

			decided, hold, left := make(chan struct{}), make(chan struct{}), make(chan error, 1)
			var once sync.Once
			release := func() { once.Do(func() { close(hold) }) }
			t.Cleanup(release)
			go func() {
				left <- departure.leave(challengeID, creator, leaver, func() (bool, time.Time, error) {
					close(decided)
					<-hold
					return false, leftAt, nil
				})
			}()
			select {
			case <-decided:
			case err := <-left:
				t.Fatalf("departure returned before deciding: %v", err)
			}

			closed := make(chan error, 1)
			go func() {
				got, err := NewService(NewRepository(gdb), leaderboard.NewRepository(gdb), clock.NewFake(lockOfWeek2), logger).CloseWeeks(t.Context())
				if err == nil && got.Weeks != 2 {
					err = fmt.Errorf("closed %d weeks, want weeks 1 and 2", got.Weeks)
				}
				closed <- err
			}()
			s.awaitWaiter(t)
			release()
			if err := <-left; err != nil {
				t.Fatal(err)
			}
			if err := <-closed; err != nil {
				t.Fatal(err)
			}
			if got := s.eliminations(challengeID); len(got) != 0 {
				t.Fatalf("eliminations = %+v, want none: the leaver left before week 2 locked", got)
			}
			var status string
			var abandonedAt time.Time
			if err := pool.QueryRow(t.Context(), `SELECT status, abandoned_at FROM participants WHERE challenge_id = $1 AND user_id = $2`, challengeID, leaver).Scan(&status, &abandonedAt); err != nil {
				t.Fatal(err)
			}
			if status != "abandoned" || !abandonedAt.Equal(leftAt) {
				t.Fatalf("participation %s since %v, want abandoned since %v", status, abandonedAt, leftAt)
			}
		})
	}
}
