package wod

import (
	"fmt"
	"slices"
	"time"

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

// AdminRefusal lets an admin change the WODs of any challenge, at any time
// (README §2.12); anyone else gets 404 not_found, as on every admin route.
func AdminRefusal(admin bool) error {
	if !admin {
		return apperr.New(apperr.CodeNotFound, nil)
	}
	return nil
}

// ReadRefusal is the rule to list the WODs of a challenge of that
// visibility (README §2.5, §5.7, Q8) for a user with membership m, admin
// telling whether their token carries the admin permission. A challenge
// the user may not see is not found (404 challenge_not_found); one they see
// without being a member (an invited user, a reader of a public challenge)
// shows no WOD (404 not_found). ahead tells whether the user also sees the
// WODs of the next weeks: its creators, even after abandoning, and the
// admins, who read as a creator does.
func ReadRefusal(m challenge.Membership, admin bool, visibility string) (ahead bool, err error) {
	role := challenge.ReaderRole(m, admin)
	if err := challenge.RequireView(role, visibility); err != nil {
		return false, err
	}
	// An allowlist: a role this switch does not know sees no WOD.
	switch role {
	case challenge.RoleCreator, challenge.RoleAdmin:
		return true, nil
	case challenge.RoleParticipant, challenge.RoleAbandoned:
		return false, nil
	default:
		return false, apperr.New(apperr.CodeNotFound, nil)
	}
}

// visibleBefore is the first day, YYYY-MM-DD, whose WOD a member who does
// not see ahead (ReadRefusal) may not see yet in the challenge of window w at
// w.Now: the first day of the next week, that of the challenge before it
// starts; "" once it ended, every WOD being visible then (Q8).
func visibleBefore(w scoring.Window) string {
	if !w.Now.Before(w.End) {
		return ""
	}
	next := w.Start
	if n, end := w.CurrentWeek(); n > 0 {
		next = end
	}
	return next.In(w.Location).Format(time.DateOnly)
}

// StoredPart is a part of a WOD as stored, in its order, whether it has a
// score now (a part whose scores all disappeared has none, Q10) and whether
// one of them counts. A score counts when its author is ranked in the week of
// the WOD (README §2.5); the rules of its creators judge it before that week
// locks only, when nobody has left since: Counted is then whether an active
// participant scored it. Of a part for time, LongestSeconds is its longest
// time, nil without one, and Stopped tells whether a score is the reps done at
// the cap. LatestDeparture is when the last author of a score who left did,
// nil without one: a departure at or after the lock of the week of the WOD
// keeps their scores counting (countsIn). CountedLongestSeconds and
// CountedStopped are LongestSeconds and Stopped of the scores that count in
// that week only, read by Repository.Update for the admin (countsFrom).
// Repository.Delete reads Counted only.
type StoredPart struct {
	PartDraft
	Scored                bool
	Counted               bool
	LatestDeparture       *time.Time
	LongestSeconds        *int
	Stopped               bool
	CountedLongestSeconds *int
	CountedStopped        bool
}

// DeleteRefusal is the rule to delete WOD stored, with parts, in the
// challenge of window w at w.Now: never once its week is locked, with or
// without a result (422 week_locked); before, not once one of its results or
// a score of a part counts (422 wod_scored, Q-H).
func DeleteRefusal(w scoring.Window, stored StoredWOD, parts []StoredPart) error {
	if weekLocked(w, stored.Day) {
		return apperr.New(apperr.CodeWeekLocked, nil)
	}
	if stored.ResultCounted || counted(parts) {
		return apperr.New(apperr.CodeWODScored, nil)
	}
	return nil
}

// counted reports whether a score of one of parts counts.
func counted(parts []StoredPart) bool {
	return slices.ContainsFunc(parts, func(part StoredPart) bool { return part.Counted })
}

// countsIn reports whether a score of part counts in week n of w at any time
// (README §2.5): its author is active, or left at or after that week locks
// (scoring.RankedAfterLeaving). A day out of the challenge (n 0, Q7) has no
// week to be ranked in.
func countsIn(w scoring.Window, n int, part StoredPart) bool {
	return part.Counted || scoring.RankedAfterLeaving(w, n, part.LatestDeparture)
}

// countsFrom is when the week of day locks in w: the author of a score who
// left at or after it is still ranked in that week, their score counting
// (README §2.5); nil for a day out of the challenge (Q7), in no week.
func countsFrom(w scoring.Window, day string) *time.Time {
	n := weekOf(w, day)
	if n == 0 {
		return nil
	}
	locksAt := w.WeekLocksAt(n)
	return &locksAt
}

// FormatRemovalRefusal is the rule, for its creator and the admin alike, to
// change a WOD stored with format storedFormat, nil for none, into draft: a
// typed WOD stays typed (README §5.4), even when its parts all have a score
// type (400 validation_failed on format); one of the model before typed WODs
// may get a format.
func FormatRemovalRefusal(storedFormat *string, draft Draft) error {
	if storedFormat != nil && draft.Format == nil {
		return apperr.InvalidFields(nil, "format")
	}
	return nil
}

// StoredWOD is a WOD as stored, read for a change or a deletion of it
// (Repository.Update, Repository.Delete, which reads its day and ResultCounted only):
// its day, its format, variant, duration and time cap, nil for none, and
// whether one of its results counts, as a score does (StoredPart.Counted).
type StoredWOD struct {
	Day             string
	Format          *string
	Variant         *string
	DurationSeconds *int
	TimeCapSeconds  *int
	ResultCounted   bool
}

// ChangeRefusal is the rule to change WOD stored, with parts, into
// draft, already validated (Validate), in the challenge of window w at w.Now.
// Its parts are first matched by their ids (matchParts: 400
// validation_failed), reordering them allowed (README §2.5). Once its week is
// locked, nothing changes any more, with or without a score, and no WOD moves
// into a locked week (422 week_locked). Before, once a result or a score of a
// part counts, the WOD stays in its week, keeping them (Q-H), keeps its
// format, variant, duration and time cap, and no part is added or
// removed (422 wod_scored), and such a part changes its description only (422
// wod_part_scored); others change freely, the title and the descriptions
// always (Q9, Q10). It moves to today or a later day only (400
// validation_failed on day), but may keep a past one.
func ChangeRefusal(w scoring.Window, stored StoredWOD, parts []StoredPart, draft Draft) error {
	matched, err := matchParts(parts, draft.Parts)
	if err != nil {
		return err
	}
	if weekLocked(w, stored.Day) || weekLocked(w, draft.Day) {
		return apperr.New(apperr.CodeWeekLocked, nil)
	}
	if stored.ResultCounted || counted(parts) {
		if err := scoredChangeRefusal(w, stored, matched, parts, draft); err != nil {
			return err
		}
	}
	if draft.Day != stored.Day && pastDay(w, draft.Day) {
		return apperr.InvalidFields(nil, "day")
	}
	return nil
}

// scoredChangeRefusal is the part of ChangeRefusal for a WOD a result or a
// score of which counts, its parts matched (matchParts): it stays in its week
// (Q-H), keeps its format, variant, duration, time cap and parts (422
// wod_scored) and those counted their type, time cap and
// unit (422 wod_part_scored).
func scoredChangeRefusal(w scoring.Window, stored StoredWOD, matched, parts []StoredPart, draft Draft) error {
	// The ids are distinct and stored (matchParts): with as many parts, none
	// is added or removed.
	if weekOf(w, draft.Day) != weekOf(w, stored.Day) || len(draft.Parts) != len(parts) || slices.ContainsFunc(draft.Parts, isNew) {
		return apperr.New(apperr.CodeWODScored, nil)
	}
	if !samePtr(draft.Format, stored.Format) || !samePtr(draft.Variant, stored.Variant) ||
		!samePtr(draft.DurationSeconds, stored.DurationSeconds) || !samePtr(draft.TimeCapSeconds, stored.TimeCapSeconds) {
		return apperr.New(apperr.CodeWODScored, nil)
	}
	for index, part := range matched {
		changed := draft.Parts[index]
		if part.Counted && (changed.ScoreType != part.ScoreType || !samePtr(changed.TimeCapSeconds, part.TimeCapSeconds) || !samePtr(changed.LoadUnit, part.LoadUnit)) {
			return apperr.New(apperr.CodeWODPartScored, nil)
		}
	}
	return nil
}

// matchParts gives, for each part of changes, the stored part of parts with
// its id, the zero StoredPart for a new one (no id). An id that is not one of
// parts, or already given, answers 400 validation_failed on it.
func matchParts(parts []StoredPart, changes []PartDraft) ([]StoredPart, error) {
	stored := make(map[string]StoredPart, len(parts))
	for _, part := range parts {
		stored[part.ID] = part
	}
	matched := make([]StoredPart, len(changes))
	for index, changed := range changes {
		part, found := stored[changed.ID]
		if !isNew(changed) && !found {
			return nil, apperr.InvalidFields(nil, fmt.Sprintf("parts.%d.id", index))
		}
		delete(stored, changed.ID)
		matched[index] = part
	}
	return matched, nil
}

// isNew reports whether part is a new one: it has no id.
func isNew(part PartDraft) bool { return part.ID == "" }

// AdminChangeRefusal is the rule for an admin to change a WOD stored on day
// with parts into draft, valid (validateDraft), at any time (README §2.12): a
// part with an id is that stored part, once (400 validation_failed), one
// without is new, those left out go; a scored part that keeps its type keeps
// its scores, and needs a cap they fit in (422 wod_part_scored), any unit:
// loads are in grams. Once such a score counts in the week of the WOD
// (countsIn), the WOD stays in that week (422 wod_session_separated); the
// scores of a part removed or retyped go, and never hold it (README §2.12).
func AdminChangeRefusal(w scoring.Window, day string, parts []StoredPart, draft Draft) error {
	matched, err := matchParts(parts, draft.Parts)
	if err != nil {
		return err
	}
	week := weekOf(w, day)
	var misfit, held bool
	for index, part := range matched {
		changed := draft.Parts[index]
		if !part.Scored || changed.ScoreType != part.ScoreType {
			continue // new, without a score, or its scores go
		}
		misfit = misfit || !fitsCap(part.CountedLongestSeconds, part.CountedStopped, changed.TimeCapSeconds)
		held = held || countsIn(w, week, part)
	}
	if held && weekOf(w, draft.Day) != week {
		return apperr.New(apperr.CodeWODSessionSeparated, nil)
	}
	if misfit {
		return apperr.New(apperr.CodeWODPartScored, nil)
	}
	return nil
}

// fitsCap reports whether scores stay valid (ValidateScore) with timeCap, nil
// for none: longest is their longest time, nil without one, and stopped tells
// whether one is the reps done at the cap.
func fitsCap(longest *int, stopped bool, timeCap *int) bool {
	if timeCap == nil {
		return !stopped
	}
	return longest == nil || *longest <= *timeCap
}

// samePtr reports whether a and b are both nil or point to equal values.
func samePtr[T comparable](a, b *T) bool {
	return a == b || (a != nil && b != nil && *a == *b)
}
