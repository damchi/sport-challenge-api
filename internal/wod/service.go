package wod

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/damchi/sport-challenge-api/internal/challenge"
	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/platform/clock"
	"github.com/damchi/sport-challenge-api/internal/scoring"
)

// repository is what the service needs from the storage (Repository).
type repository interface {
	Create(ctx context.Context, w WOD) (WOD, error)
}

// Challenges reads a challenge and the membership of a user in it (module
// challenge, challenge.Service.WithMembership): 404 challenge_not_found for
// a missing or deleted one, no rule checked.
type Challenges interface {
	WithMembership(ctx context.Context, actorID, id string) (challenge.Challenge, challenge.Membership, error)
}

// Service holds the use cases of the WODs.
type Service struct {
	challenges Challenges
	repo       repository
	clock      clock.Clock
}

// NewService returns a Service.
func NewService(challenges Challenges, repo repository, c clock.Clock) *Service {
	return &Service{challenges: challenges, repo: repo, clock: c}
}

// Create adds the WOD draft to challenge challengeID on behalf of actorID.
// Checks, in this order: the rights (WriteRefusal: 404, 403, 422
// not_crossfit_challenge), the WOD (Validate: 400, 422 week_locked) at the
// clock's now, and one WOD per day (409 wod_day_taken).
func (s *Service) Create(ctx context.Context, actorID, challengeID string, draft Draft) (WOD, error) {
	c, m, err := s.challenges.WithMembership(ctx, actorID, challengeID)
	if err != nil {
		return WOD{}, fmt.Errorf("create wod: %w", err)
	}
	if err := WriteRefusal(m, c.Visibility, c.ReferenceSport == scoring.CrossFitSport); err != nil {
		return WOD{}, err
	}
	loc, err := time.LoadLocation(c.Timezone)
	if err != nil {
		return WOD{}, fmt.Errorf("challenge time zone %q: %w", c.Timezone, err)
	}
	draft, err = Validate(draft, scoring.Window{Start: c.StartsAt, End: c.EndsAt, Location: loc, Now: s.clock.Now()})
	if err != nil {
		return WOD{}, err
	}
	w := WOD{ChallengeID: c.ID, Day: draft.Day, Title: draft.Title, Description: draft.Description, CreatedBy: actorID}
	for i, p := range draft.Parts {
		w.Parts = append(w.Parts, Part{Position: i + 1, Description: p.Description, ScoreType: p.ScoreType, TimeCapSeconds: p.TimeCapSeconds, LoadUnit: p.LoadUnit})
	}
	w, err = s.repo.Create(ctx, w)
	if errors.Is(err, errDayTaken) {
		return WOD{}, apperr.New(apperr.CodeWODDayTaken, err)
	}
	if err != nil {
		return WOD{}, fmt.Errorf("create wod: %w", err)
	}
	return w, nil
}
