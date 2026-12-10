package wod

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"

	"github.com/damchi/sport-challenge-api/internal/challenge"
	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/platform/auth"
	"github.com/damchi/sport-challenge-api/internal/scoring"
)

// AdminCreate adds the WOD draft to challenge challengeID as actor, an admin
// (AdminRefusal), at any time: in a locked week or a finished challenge too
// (README §2.12, Q11), with the checks of a creator but the week lock
// and the past days (validateDraft: 400) and one WOD per day (409 wod_day_taken). It runs in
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
// A WOD gone since its read answers 404 wod_not_found.
func (s *Service) AdminDelete(ctx context.Context, actor auth.Actor, challengeID, wodID string) (map[string]any, error) {
	c, err := s.adminChallenge(ctx, actor, challengeID)
	if err != nil {
		return nil, err
	}
	deleted, err := s.stored(ctx, c.ID, wodID)
	if err != nil {
		return nil, fmt.Errorf("admin delete wod: %w", err)
	}
	// Nothing to decide: no lock of the creators applies.
	err = s.repo.Delete(ctx, c.ID, wodID, func(context.Context) error { return nil }, func(StoredWOD, []StoredPart) error { return nil })
	if errors.Is(err, errWODNotFound) {
		return nil, apperr.New(apperr.CodeWODNotFound, err)
	}
	if err != nil {
		return nil, fmt.Errorf("admin delete wod: %w", err)
	}
	return journalFields(deleted), nil
}

// AdminUpdate replaces WOD wodID of challenge challengeID with draft as actor,
// an admin, at any time (README §2.12, Q11), with the checks of AdminCreate,
// FormatRemovalRefusal and AdminChangeRefusal; moved to another week, the WOD
// loses the scores and results that do not count in its former one, and
// changed, the results that do not count and that it makes invalid (README
// §2.12). It
// runs in the transaction of admin.Corrections, as AdminDelete does, and gives
// the fields changed, former and new, for the journal: none for a change
// without effect.
func (s *Service) AdminUpdate(ctx context.Context, actor auth.Actor, challengeID, wodID string, draft Draft) (former, updated map[string]any, err error) {
	crossFit, err := s.adminChallenge(ctx, actor, challengeID)
	if err != nil {
		return nil, nil, err
	}
	window, err := s.window(crossFit)
	if err != nil {
		return nil, nil, err
	}
	checked, err := validateDraft(draft, window)
	if err != nil {
		return nil, nil, err
	}
	stored, err := s.stored(ctx, crossFit.ID, wodID)
	if err != nil {
		return nil, nil, fmt.Errorf("admin update wod: %w", err)
	}
	// The day read is the one Update reads: admin.Corrections holds the week
	// lock exclusively, so no other change of the WOD runs; read out of it,
	// countsFrom would judge another week: an internal error, never expected.
	changed, err := s.repo.Update(ctx, crossFit.ID, wodID, countsFrom(window, stored.Day), func(context.Context) error { return nil }, func(locked StoredWOD, parts []StoredPart) (WOD, bool, error) {
		day := locked.Day
		if day != stored.Day {
			return WOD{}, false, fmt.Errorf("wod moved from %s to %s since its read", stored.Day, day)
		}
		if err := FormatRemovalRefusal(locked.Format, checked); err != nil {
			return WOD{}, false, err
		}
		if err := AdminChangeRefusal(window, day, parts, checked); err != nil {
			return WOD{}, false, err
		}
		// its creator is not written
		return newWOD(crossFit.ID, "", checked), weekOf(window, checked.Day) != weekOf(window, day), nil
	})
	switch {
	case errors.Is(err, errWODNotFound):
		return nil, nil, apperr.New(apperr.CodeWODNotFound, err)
	case errors.Is(err, errDayTaken):
		return nil, nil, apperr.New(apperr.CodeWODDayTaken, err)
	case err != nil:
		return nil, nil, fmt.Errorf("admin update wod: %w", err)
	}
	former, updated = journalFields(stored), journalFields(changed)
	// A part replaced by the same one, or swapped with it, shows by its id.
	former["part_ids"], updated["part_ids"] = partIDs(stored), partIDs(changed)
	for name, value := range former {
		if reflect.DeepEqual(value, updated[name]) {
			delete(former, name)
			delete(updated, name)
		}
	}
	return former, updated, nil
}

// partIDs are the ids of the parts of wod, in order.
func partIDs(wod WOD) []string {
	ids := make([]string, len(wod.Parts))
	for index, part := range wod.Parts {
		ids[index] = part.ID
	}
	return ids
}

// stored is WOD wodID of challenge challengeID: 404 wod_not_found.
func (s *Service) stored(ctx context.Context, challengeID, wodID string) (WOD, error) {
	wods, err := s.repo.List(ctx, challengeID, "")
	if err != nil {
		return WOD{}, fmt.Errorf("read wods: %w", err)
	}
	index := slices.IndexFunc(wods, func(wod WOD) bool { return wod.ID == wodID })
	if index < 0 {
		return WOD{}, apperr.New(apperr.CodeWODNotFound, nil)
	}
	return wods[index], nil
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
		var typed any // nil without a score type
		if p.ScoreType != "" {
			typed = string(p.ScoreType)
		}
		parts[i] = map[string]any{
			"description": p.Description, "score_type": typed, "time_cap_seconds": p.TimeCapSeconds, "load_unit": p.LoadUnit,
		}
	}
	return map[string]any{
		"day": w.Day, "title": w.Title, "description": w.Description, "parts": parts,
		"format": w.Format, "variant": w.Variant, "duration_seconds": w.DurationSeconds, "time_cap_seconds": w.TimeCapSeconds,
	}
}
