package admin

import (
	"context"

	"github.com/damchi/sport-challenge-api/internal/platform/auth"
	"github.com/damchi/sport-challenge-api/internal/wod"
)

// Journal codes of the changes of a WOD.
const (
	ActionWODCreate = "wod.create"
	ActionWODDelete = "wod.delete"
	ActionWODUpdate = "wod.update"
)

// WODWriter is module wod, in the transaction ctx carries; it gives the journal the fields changed.
type WODWriter interface {
	AdminCreate(ctx context.Context, actor auth.Actor, challengeID string, draft wod.Draft) (id string, created map[string]any, err error)
	AdminDelete(ctx context.Context, actor auth.Actor, challengeID, wodID string) (map[string]any, error)
	AdminUpdate(ctx context.Context, actor auth.Actor, challengeID, wodID string, draft wod.Draft) (former, updated map[string]any, err error)
}

// WODCorrections are the admin changes of the WODs of a challenge, at any
// time (README §2.12), each with its journal line (the WOD as the target)
// and the recompute, in one transaction (Corrections.Run).
type WODCorrections struct {
	corrections *Corrections
	wods        WODWriter
}

// NewWODCorrections returns WODCorrections.
func NewWODCorrections(corrections *Corrections, wods WODWriter) *WODCorrections {
	return &WODCorrections{corrections: corrections, wods: wods}
}

// Create adds the WOD draft to challenge id.
func (s *WODCorrections) Create(ctx context.Context, actor auth.Actor, id string, draft wod.Draft, reason string, dryRun bool) ([]ChallengePreview, error) {
	return s.corrections.Run(ctx, actor, Correction{
		Touched: func(context.Context) ([]string, error) { return []string{id}, nil },
		Apply: func(ctx context.Context) (Entry, error) {
			wodID, created, err := s.wods.AdminCreate(ctx, actor, id, draft)
			if err != nil {
				return Entry{}, err
			}
			return Entry{Action: ActionWODCreate, TargetType: TargetWOD, TargetID: wodID, NewValue: created}, nil
		},
		Reason: reason,
		DryRun: dryRun,
	})
}

// Update replaces WOD wodID of challenge id with draft.
func (s *WODCorrections) Update(ctx context.Context, actor auth.Actor, id, wodID string, draft wod.Draft, reason string, dryRun bool) ([]ChallengePreview, error) {
	return s.corrections.Run(ctx, actor, Correction{
		Touched: func(context.Context) ([]string, error) { return []string{id}, nil },
		Apply: func(ctx context.Context) (Entry, error) {
			former, updated, err := s.wods.AdminUpdate(ctx, actor, id, wodID, draft)
			if err != nil {
				return Entry{}, err
			}
			return Entry{Action: ActionWODUpdate, TargetType: TargetWOD, TargetID: wodID, OldValue: former, NewValue: updated}, nil
		},
		Reason: reason,
		DryRun: dryRun,
	})
}

// Delete deletes WOD wodID of challenge id, and its scores.
func (s *WODCorrections) Delete(ctx context.Context, actor auth.Actor, id, wodID, reason string, dryRun bool) ([]ChallengePreview, error) {
	return s.corrections.Run(ctx, actor, Correction{
		Touched: func(context.Context) ([]string, error) { return []string{id}, nil },
		Apply: func(ctx context.Context) (Entry, error) {
			old, err := s.wods.AdminDelete(ctx, actor, id, wodID)
			if err != nil {
				return Entry{}, err
			}
			return Entry{Action: ActionWODDelete, TargetType: TargetWOD, TargetID: wodID, OldValue: old}, nil
		},
		Reason: reason,
		DryRun: dryRun,
	})
}
