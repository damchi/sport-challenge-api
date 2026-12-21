package exercise

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/platform/clock"
)

const actorID = "0b9d4a5e-6a43-4c8e-9d1f-7a2b3c4d5e6f"

// now is the instant of the clock of the tests.
var now = time.Date(2026, 12, 17, 15, 0, 0, 0, time.UTC)

// fakeRepository records what the service asks and answers err.
type fakeRepository struct {
	created     []CreatorExercise
	limit       int
	listedFor   string
	exercises   []CreatorExercise
	createError error
	erasedFor   string
	eraseError  error
}

func (f *fakeRepository) Create(_ context.Context, exercise CreatorExercise, limit int) (CreatorExercise, error) {
	f.created = append(f.created, exercise)
	f.limit = limit
	if f.createError != nil {
		return CreatorExercise{}, f.createError
	}
	exercise.ID = "5f1c2a3b-4d5e-6f70-8192-a3b4c5d6e7f8"
	return exercise, nil
}

func (f *fakeRepository) EraseUser(_ context.Context, userID string) error {
	f.erasedFor = userID
	return f.eraseError
}

func (f *fakeRepository) List(_ context.Context, userID string) ([]CreatorExercise, error) {
	f.listedFor = userID
	return f.exercises, nil
}

func TestCreate(t *testing.T) {
	repo := &fakeRepository{}
	service := NewService(repo, clock.NewFake(now))

	created, err := service.Create(t.Context(), actorID, Draft{Name: " Sled  push ", Unit: Meters, TakesLoad: true})
	if err != nil {
		t.Fatal(err)
	}
	want := CreatorExercise{UserID: actorID, Name: "Sled push", Unit: Meters, TakesLoad: true, CreatedAt: now}
	if len(repo.created) != 1 || repo.created[0] != want {
		t.Fatalf("stored %+v, want %+v", repo.created, want)
	}
	if repo.limit != 200 {
		t.Fatalf("limit = %d, want 200 (README §2.5)", repo.limit)
	}
	if created.ID == "" || created.Name != "Sled push" {
		t.Fatalf("created = %+v", created)
	}
}

func TestCreateRefusals(t *testing.T) {
	tests := []struct {
		name      string
		draft     Draft
		repoError error
		wantCode  apperr.Code
		wantStore bool
	}{
		{name: "invalid draft, nothing stored", draft: Draft{Name: "A", Unit: Reps}, wantCode: apperr.CodeValidationFailed},
		{name: "name taken", draft: Draft{Name: "Sled push", Unit: Meters}, repoError: errExerciseExists, wantCode: apperr.CodeExerciseAlreadyExists, wantStore: true},
		{name: "200 exercises already", draft: Draft{Name: "Sled push", Unit: Meters}, repoError: errTooManyExercises, wantCode: apperr.CodeTooManyExercises, wantStore: true},
		{name: "account deleted", draft: Draft{Name: "Sled push", Unit: Meters}, repoError: errAccountDeleted, wantCode: apperr.CodeAccountDeleted, wantStore: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := &fakeRepository{createError: tt.repoError}
			_, err := NewService(repo, clock.NewFake(now)).Create(t.Context(), actorID, tt.draft)
			var appErr *apperr.Error
			if !errors.As(err, &appErr) || appErr.Code != tt.wantCode {
				t.Fatalf("error = %v, want %s", err, tt.wantCode)
			}
			if stored := len(repo.created) > 0; stored != tt.wantStore {
				t.Fatalf("stored = %v, want %v", stored, tt.wantStore)
			}
		})
	}
}

func TestListReadsTheActorsListOnly(t *testing.T) {
	repo := &fakeRepository{exercises: []CreatorExercise{{ID: "1", UserID: actorID, Name: "Sled push"}}}
	exercises, err := NewService(repo, clock.NewFake(now)).List(t.Context(), actorID)
	if err != nil || len(exercises) != 1 || repo.listedFor != actorID {
		t.Fatalf("got %v, %v, listed for %q, want the list of %s", exercises, err, repo.listedFor, actorID)
	}
}

func TestEraseUser(t *testing.T) {
	failure := errors.New("erasure failed")
	tests := []struct {
		name      string
		repoError error
	}{
		{name: "erased"},
		{name: "failure passed on, to roll the deletion back", repoError: failure},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := &fakeRepository{eraseError: tt.repoError}
			err := NewService(repo, clock.NewFake(now)).EraseUser(t.Context(), actorID)
			if !errors.Is(err, tt.repoError) || repo.erasedFor != actorID {
				t.Fatalf("got %v for %q, want %v for %s", err, repo.erasedFor, tt.repoError, actorID)
			}
		})
	}
}
