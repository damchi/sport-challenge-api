package wod

import (
	"context"
	"fmt"
	"slices"

	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/platform/auth"
	"github.com/damchi/sport-challenge-api/internal/scoring"
)

// AdminDelete deletes WOD wodID of challenge challengeID as actor, an admin
// (AdminRefusal), at any time: scored or in a locked week too, its scores
// going with it, never their activities (README §2.12, Q11). It runs in the
// transaction of admin.Corrections, which holds the week lock alone (the WOD
// read is the one deleted), and gives its fields, no score, for the journal.
func (s *Service) AdminDelete(ctx context.Context, actor auth.Actor, challengeID, wodID string) (map[string]any, error) {
	if err := AdminRefusal(actor.Admin); err != nil {
		return nil, err
	}
	c, _, err := s.challenges.WithMembership(ctx, actor.ID, challengeID)
	if err != nil {
		return nil, fmt.Errorf("admin delete wod: %w", err)
	}
	if c.ReferenceSport != scoring.CrossFitSport {
		return nil, apperr.New(apperr.CodeNotCrossFitChallenge, nil)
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
	if err := s.repo.Delete(ctx, c.ID, wodID, func(string, []StoredPart) error { return nil }); err != nil {
		return nil, fmt.Errorf("admin delete wod: %w", err)
	}
	return journalFields(wods[i]), nil
}

// journalFields are the fields of w the journal keeps, nil when not entered.
func journalFields(w WOD) map[string]any {
	parts := make([]map[string]any, len(w.Parts))
	for i, p := range w.Parts {
		parts[i] = map[string]any{"description": p.Description, "score_type": p.ScoreType, "time_cap_seconds": p.TimeCapSeconds, "load_unit": p.LoadUnit}
	}
	return map[string]any{"day": w.Day, "title": w.Title, "description": w.Description, "parts": parts}
}
