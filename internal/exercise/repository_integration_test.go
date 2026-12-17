//go:build integration

package exercise

import (
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/damchi/sport-challenge-api/internal/platform/db"
	"github.com/damchi/sport-challenge-api/internal/platform/db/testdb"
)

const otherUserID = "0b9d4a5e-6a43-4c8e-9d1f-7a2b3c4d5e70"

// newRepository returns a Repository on a fresh database holding the actor
// and another user.
func newRepository(t *testing.T) (*Repository, *pgxpool.Pool) {
	t.Helper()
	pool := testdb.New(t)
	if _, err := pool.Exec(t.Context(), `INSERT INTO users (id, auth_subject) VALUES ($1, 'exercise|1'), ($2, 'exercise|2')`, actorID, otherUserID); err != nil {
		t.Fatal(err)
	}
	gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	return NewRepository(gdb), pool
}

func exerciseOf(userID, name string, at time.Time) CreatorExercise {
	return CreatorExercise{UserID: userID, Name: name, Unit: Meters, TakesLoad: true, CreatedAt: at}
}

func TestCreateThenList(t *testing.T) {
	repo, _ := newRepository(t)
	for index, name := range []string{"Sled push", "Farmer carry"} {
		if _, err := repo.Create(t.Context(), exerciseOf(actorID, name, now.Add(time.Duration(index)*time.Minute)), maxExercises); err != nil {
			t.Fatal(err)
		}
	}
	// Same name for another user: allowed, and never in the actor's list.
	if _, err := repo.Create(t.Context(), exerciseOf(otherUserID, "Sled push", now), maxExercises); err != nil {
		t.Fatal(err)
	}

	exercises, err := repo.List(t.Context(), actorID)
	if err != nil {
		t.Fatal(err)
	}
	if len(exercises) != 2 || exercises[0].Name != "Farmer carry" || exercises[1].Name != "Sled push" {
		t.Fatalf("exercises = %+v, want the actor's two, the most recent first", exercises)
	}
	first := exercises[1]
	if first.ID == "" || first.UserID != actorID || first.Unit != Meters || !first.TakesLoad || first.TakesHeight || !first.CreatedAt.Equal(now) {
		t.Fatalf("exercise = %+v, want it as stored", first)
	}
}

func TestCreateRefusesTheSameNameWhateverTheCase(t *testing.T) {
	repo, _ := newRepository(t)
	if _, err := repo.Create(t.Context(), exerciseOf(actorID, "Sled push", now), maxExercises); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Create(t.Context(), exerciseOf(actorID, "SLED PUSH", now), maxExercises); !errors.Is(err, errExerciseExists) {
		t.Fatalf("error = %v, want errExerciseExists", err)
	}
	// Beyond ASCII too: lower() follows the collation of the database.
	if _, err := repo.Create(t.Context(), exerciseOf(actorID, "Élévations", now), maxExercises); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Create(t.Context(), exerciseOf(actorID, "ÉLÉVATIONS", now), maxExercises); !errors.Is(err, errExerciseExists) {
		t.Fatalf("error = %v, want errExerciseExists", err)
	}
}

func TestCreateRefusesBeyondTheLimit(t *testing.T) {
	repo, _ := newRepository(t)
	if _, err := repo.Create(t.Context(), exerciseOf(actorID, "Sled push", now), 1); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Create(t.Context(), exerciseOf(actorID, "Farmer carry", now), 1); !errors.Is(err, errTooManyExercises) {
		t.Fatalf("error = %v, want errTooManyExercises", err)
	}
	// The bound is per user.
	if _, err := repo.Create(t.Context(), exerciseOf(otherUserID, "Farmer carry", now), 1); err != nil {
		t.Fatal(err)
	}
}

// TestTwoCreationsAtOnce: the lock of the user's row makes the second
// creation wait for the first, then see it.
func TestTwoCreationsAtOnce(t *testing.T) {
	tests := []struct {
		name    string
		names   []string
		limit   int
		refusal error
	}{
		{name: "the limit is kept", names: []string{"Sled push", "Farmer carry"}, limit: 1, refusal: errTooManyExercises},
		{name: "the same name whatever the case", names: []string{"Sled push", "SLED PUSH"}, limit: maxExercises, refusal: errExerciseExists},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo, _ := newRepository(t)
			errs := make([]error, len(tt.names))
			var wait sync.WaitGroup
			for index, name := range tt.names {
				wait.Go(func() {
					_, errs[index] = repo.Create(t.Context(), exerciseOf(actorID, name, now), tt.limit)
				})
			}
			wait.Wait()

			refused := 0
			for _, err := range errs {
				switch {
				case errors.Is(err, tt.refusal):
					refused++
				case err != nil:
					t.Fatal(err)
				}
			}
			if refused != 1 {
				t.Fatalf("errors = %v, want one creation and one %v", errs, tt.refusal)
			}
		})
	}
}

func TestCreateForADeletedAccount(t *testing.T) {
	repo, pool := newRepository(t)
	if _, err := pool.Exec(t.Context(), `UPDATE users SET anonymized_at = now() WHERE id = $1`, actorID); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Create(t.Context(), exerciseOf(actorID, "Sled push", now), maxExercises); !errors.Is(err, errAccountDeleted) {
		t.Fatalf("error = %v, want errAccountDeleted", err)
	}
}
