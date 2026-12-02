package wod

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/damchi/sport-challenge-api/internal/challenge"
	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/platform/auth"
	"github.com/damchi/sport-challenge-api/internal/scoring"
)

// AdminCreate adds the WOD draft to challenge challengeID as actor, an admin
// (AdminRefusal), at any time: in a locked week or a finished challenge too
// (README §2.12, Q11), with the checks of a creator but the week lock
// (validateDraft: 400) and one WOD per day (409 wod_day_taken). It runs in
// the transaction of admin.Corrections, as AdminDelete does, and gives the id
// of the WOD and its fields for the journal.
func (s *Service) AdminCreate(ctx context.Context, actor auth.Actor, challengeID string, draft Draft) (string, map[string]any, error) {
	crossFit, err := s.adminChallenge(ctx, actor, challengeID)
	if err != nil {
		return "", nil, err
	}
	window, err := s.window(crossFit)
	if err != nil {
		return "", nil, err
	}
	checked, err := validateDraft(draft, window)
	if err != nil {
		return "", nil, err
	}
	created, err := s.repo.Create(ctx, func(context.Context) (WOD, error) { return newWOD(crossFit.ID, actor.ID, checked), nil })
	if errors.Is(err, errDayTaken) {
		return "", nil, apperr.New(apperr.CodeWODDayTaken, err)
	}
	if err != nil {
		return "", nil, fmt.Errorf("admin create wod: %w", err)
	}
	return created.ID, journalFields(created), nil
}

// AdminDelete deletes WOD wodID of challenge challengeID as actor, an admin
// (AdminRefusal), at any time: scored or in a locked week too, its scores
// going with it, never their activities (README §2.12, Q11). It runs in the
// transaction of admin.Corrections, which holds the week lock alone (the WOD
// read is the one deleted), and gives its fields, no score, for the journal.
func (s *Service) AdminDelete(ctx context.Context, actor auth.Actor, challengeID, wodID string) (map[string]any, error) {
	c, err := s.adminChallenge(ctx, actor, challengeID)
	if err != nil {
		return nil, err
	}
	wods, err := s.repo.List(ctx, c.ID, "")
	if err != nil {
		return nil, fmt.Errorf("admin delete wod: %w", err)
	}
	i := slices.IndexFunc(wods, func(w WOD) bool { return w.ID == wodID })
	if i < 0 {
		return nil, apperr.New(apperr.CodeWODNotFound, nil)
	}
	// Nothing to decide: no lock of the creators applies.
	if err := s.repo.Delete(ctx, c.ID, wodID, func(context.Context) error { return nil }, func(string, []StoredPart) error { return nil }); err != nil {
		return nil, fmt.Errorf("admin delete wod: %w", err)
	}
	return journalFields(wods[i]), nil
}

// adminChallenge is CrossFit challenge challengeID, read for a change of its
// WODs by actor, an admin (AdminRefusal): 404 challenge_not_found, 422
// not_crossfit_challenge.
func (s *Service) adminChallenge(ctx context.Context, actor auth.Actor, challengeID string) (challenge.Challenge, error) {
	if err := AdminRefusal(actor.Admin); err != nil {
		return challenge.Challenge{}, err
	}
	found, _, err := s.challenges.WithMembership(ctx, actor.ID, challengeID)
	if err != nil {
		return challenge.Challenge{}, fmt.Errorf("admin wod challenge: %w", err)
	}
	if found.ReferenceSport != scoring.CrossFitSport {
		return challenge.Challenge{}, apperr.New(apperr.CodeNotCrossFitChallenge, nil)
	}
	return found, nil
}

// journalFields are the fields of w the journal keeps, nil when not entered.
func journalFields(w WOD) map[string]any {
	parts := make([]map[string]any, len(w.Parts))
	for i, p := range w.Parts {
		parts[i] = map[string]any{"description": p.Description, "score_type": p.ScoreType, "time_cap_seconds": p.TimeCapSeconds, "load_unit": p.LoadUnit}
	}
	return map[string]any{"day": w.Day, "title": w.Title, "description": w.Description, "parts": parts}
}
