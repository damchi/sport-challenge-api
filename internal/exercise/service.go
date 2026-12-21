package exercise

import (
	"context"
	"errors"

	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/platform/clock"
)

// repository stores the exercises users create.
type repository interface {
	// Create inserts exercise unless its user has limit exercises already
	// (errTooManyExercises) or one of the same name, regardless of case
	// (errExerciseExists); errAccountDeleted once the account is deleted.
	Create(ctx context.Context, exercise CreatorExercise, limit int) (CreatorExercise, error)
	// List returns the exercises of userID, the most recent first.
	List(ctx context.Context, userID string) ([]CreatorExercise, error)
	// EraseUser deletes the exercises of userID, in the transaction ctx
	// carries.
	EraseUser(ctx context.Context, userID string) error
}

// Service holds the use cases of the exercises users create. Each one acts
// on the actor's own list only: no one reads or writes another's.
type Service struct {
	repo  repository
	clock clock.Clock
}

// NewService returns a Service on repo, timestamping with clk.
func NewService(repo repository, clk clock.Clock) *Service {
	return &Service{repo: repo, clock: clk}
}

// Create adds the exercise of draft to the list of actorID.
func (s *Service) Create(ctx context.Context, actorID string, draft Draft) (CreatorExercise, error) {
	draft, err := validateDraft(draft)
	if err != nil {
		return CreatorExercise{}, err
	}
	created, err := s.repo.Create(ctx, CreatorExercise{
		UserID:      actorID,
		Name:        draft.Name,
		Unit:        draft.Unit,
		TakesLoad:   draft.TakesLoad,
		TakesHeight: draft.TakesHeight,
		CreatedAt:   s.clock.Now(),
	}, maxExercises)
	switch {
	case errors.Is(err, errExerciseExists):
		return CreatorExercise{}, apperr.New(apperr.CodeExerciseAlreadyExists, err)
	case errors.Is(err, errTooManyExercises):
		return CreatorExercise{}, apperr.New(apperr.CodeTooManyExercises, err)
	case errors.Is(err, errAccountDeleted):
		return CreatorExercise{}, apperr.New(apperr.CodeAccountDeleted, err)
	case err != nil:
		return CreatorExercise{}, err
	}
	return created, nil
}

// EraseUser deletes the exercises of userID, in the transaction of the
// account deletion that ctx carries (README §6). It checks no actor: only
// the deletion of an account calls it (user.Eraser).
func (s *Service) EraseUser(ctx context.Context, userID string) error {
	return s.repo.EraseUser(ctx, userID)
}

// List returns the exercises of actorID, the most recent first.
func (s *Service) List(ctx context.Context, actorID string) ([]CreatorExercise, error) {
	return s.repo.List(ctx, actorID)
}
