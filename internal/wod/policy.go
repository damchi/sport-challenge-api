package wod

import (
	"slices"

	"github.com/damchi/sport-challenge-api/internal/challenge"
	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/scoring"
)

// WriteRefusal is the rule to add, change or delete a WOD of a challenge
// of that visibility (README §5.7): a challenge the user may not see is not
// found (404 challenge_not_found); only its creators write, even after
// abandoning (403 forbidden); a challenge that is not a CrossFit challenge
// has no WOD (422 not_crossfit_challenge). The admin writes by its own use
// cases (README §2.12), never through this rule.
func WriteRefusal(m challenge.Membership, visibility string, crossFit bool) error {
	role := challenge.RoleOf(m)
	if err := challenge.RequireView(role, visibility); err != nil {
		return err
	}
	if role != challenge.RoleCreator {
		return apperr.New(apperr.CodeForbidden, nil)
	}
	if !crossFit {
		return apperr.New(apperr.CodeNotCrossFitChallenge, nil)
	}
	return nil
}

// StoredPart is a part of a WOD as stored, in its order, and whether it
// has a score now: a part whose scores all disappeared has none (Q10).
type StoredPart struct {
	PartDraft
	Scored bool
}

// DeleteRefusal is the rule to delete a WOD stored on day with parts, in
// the challenge of window w at w.Now: never once its week is locked, with or
// without a score (422 week_locked); before, not once a part is scored (422
// wod_scored, Q9).
func DeleteRefusal(w scoring.Window, day string, parts []StoredPart) error {
	if weekLocked(w, day) {
		return apperr.New(apperr.CodeWeekLocked, nil)
	}
	if scored(parts) {
		return apperr.New(apperr.CodeWODScored, nil)
	}
	return nil
}

func scored(parts []StoredPart) bool {
	return slices.ContainsFunc(parts, func(p StoredPart) bool { return p.Scored })
}

// ChangeRefusal is the rule to change a WOD stored on day with parts into
// draft, already validated (Validate), its parts matched by position, in
// the challenge of window w at w.Now. Once its week is locked, nothing
// changes any more, with or without a score, and no WOD moves into a locked
// week (422 week_locked). Before,
// once a part is scored, the day and the number of parts stay (422
// wod_scored), and a scored part changes its description only (422
// wod_part_scored); a part without a score changes freely, the title and
// the descriptions always (Q9, Q10).
func ChangeRefusal(w scoring.Window, day string, parts []StoredPart, draft Draft) error {
	if weekLocked(w, day) || weekLocked(w, draft.Day) {
		return apperr.New(apperr.CodeWeekLocked, nil)
	}
	if !scored(parts) {
		return nil
	}
	if draft.Day != day || len(draft.Parts) != len(parts) {
		return apperr.New(apperr.CodeWODScored, nil)
	}
	for i, p := range parts {
		d := draft.Parts[i]
		if p.Scored && (d.ScoreType != p.ScoreType || !samePtr(d.TimeCapSeconds, p.TimeCapSeconds) || !samePtr(d.LoadUnit, p.LoadUnit)) {
			return apperr.New(apperr.CodeWODPartScored, nil)
		}
	}
	return nil
}

// samePtr reports whether a and b are both nil or point to equal values.
func samePtr[T comparable](a, b *T) bool {
	return a == b || (a != nil && b != nil && *a == *b)
}
