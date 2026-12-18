package wod

import (
	"reflect"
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

// DeleteRefusal is the rule to delete WOD stored in the challenge of window
// w at w.Now: never once its week is locked, with or without a result (422
// week_locked); before, not once one of its results counts (422 wod_scored,
// Q-H).
func DeleteRefusal(w scoring.Window, stored StoredWOD) error {
	if weekLocked(w, stored.Day) {
		return apperr.New(apperr.CodeWeekLocked, nil)
	}
	if stored.ResultCounted {
		return apperr.New(apperr.CodeWODScored, nil)
	}
	return nil
}

// countsFrom is when the week of day locks in w: the author of a result who
// left at or after it is still ranked in that week, their result counting
// (README §2.5); nil for a day out of the challenge (Q7), in no week.
func countsFrom(w scoring.Window, day string) *time.Time {
	n := weekOf(w, day)
	if n == 0 {
		return nil
	}
	locksAt := w.WeekLocksAt(n)
	return &locksAt
}

// countingResult tells whether a result of the WOD of day, by authors,
// counts in the challenge of window w: its author is active, or left at or
// after the lock of the week of day (countsFrom), as countsSince judges it.
// Before that lock, nobody who left counts: it is StoredWOD.ResultCounted.
func countingResult(w scoring.Window, day string, authors ResultAuthors) bool {
	if authors.Active {
		return true
	}
	from := countsFrom(w, day)
	return from != nil && authors.LastLeftAt != nil && !authors.LastLeftAt.Before(*from)
}

// StoredWOD is a WOD as stored, read for a change or a deletion of it
// (Repository.Update, Repository.Delete, which reads its day and ResultCounted only):
// its day, its format, its variant, duration, time cap and unit, nil for none,
// its parts and start interval (Q-AI), nil for none, and
// whether one of its results counts: its author is ranked in the week of the
// WOD (README §2.5); the rules of its creators judge it before that week
// locks only, when nobody has left since, so only an active author counts.
// CountedResults are those results, read for a change only.
type StoredWOD struct {
	Day             string
	Format          string
	Variant         *string
	DurationSeconds *int
	TimeCapSeconds  *int
	MaxUnit         *string
	// The type keeps GORM from taking the parts for a relation.
	Parts                Parts `gorm:"type:jsonb"`
	StartIntervalSeconds *int
	ResultCounted        bool
	CountedResults       []CountedResult `gorm:"-"`
}

// CountedResult is a result of a WOD that counts (StoredWOD.CountedResults)
// and the start of the session that carries it.
type CountedResult struct {
	ResultDraft `gorm:"embedded"`
	StartedAt   time.Time
}

// ChangeRefusal is the rule to change WOD stored into draft, already
// validated (Validate), in the challenge of window w at w.Now (README §2.5).
// Once its week is locked, nothing changes any more, with or without a result, and no WOD
// moves into a locked week (422 week_locked). Before, once a result counts,
// the WOD stays in its week, keeping them (Q-H), keeps its format, variant,
// duration, time cap, unit, parts with their exercises and sets, and start
// interval (422 wod_scored, Q-AI); its title, description and coach note
// still change (Q-H).
// It moves to today or a later day only (400 validation_failed on day), but
// may keep a past one.
func ChangeRefusal(w scoring.Window, stored StoredWOD, draft Draft) error {
	if weekLocked(w, stored.Day) || weekLocked(w, draft.Day) {
		return apperr.New(apperr.CodeWeekLocked, nil)
	}
	if stored.ResultCounted {
		if err := scoredChangeRefusal(w, stored, draft); err != nil {
			return err
		}
	}
	if draft.Day != stored.Day && pastDay(w, draft.Day) {
		return apperr.InvalidFields(nil, "day")
	}
	return nil
}

// scoredChangeRefusal is the part of ChangeRefusal for a WOD a result of
// which counts: it stays in its week (Q-H), keeps its format, variant,
// duration, time cap, unit, parts and start interval (422 wod_scored, Q-AI).
// The same parts sent again are no change: compared once cleaned by
// validateDraft, whose empty slices are nil, as the stored ones read back.
func scoredChangeRefusal(w scoring.Window, stored StoredWOD, draft Draft) error {
	if weekOf(w, draft.Day) != weekOf(w, stored.Day) || draft.Format != stored.Format || !samePtr(draft.Variant, stored.Variant) ||
		!samePtr(draft.DurationSeconds, stored.DurationSeconds) || !samePtr(draft.TimeCapSeconds, stored.TimeCapSeconds) ||
		!samePtr(draft.MaxUnit, stored.MaxUnit) || !reflect.DeepEqual(draft.Parts, []Part(stored.Parts)) ||
		!samePtr(draft.StartIntervalSeconds, stored.StartIntervalSeconds) {
		return apperr.New(apperr.CodeWODScored, nil)
	}
	return nil
}

// AdminChangeRefusal is the rule for an admin to change WOD stored into
// draft, valid (validateDraft), in the challenge of window w, at any time
// (README §2.12). Once a result
// counts, the WOD does not leave the week of its session, when that session
// is in the week of the WOD (422 wod_session_separated); it keeps its type,
// variant and unit, even with the same way of counting (2026-12-09), and every result
// that counts stays valid (ValidateResult) for its duration, time cap, sets
// and start interval (422 wod_scored, Q-AG).
func AdminChangeRefusal(w scoring.Window, stored StoredWOD, draft Draft) error {
	if len(stored.CountedResults) == 0 {
		return nil
	}
	from, to := weekOf(w, stored.Day), weekOf(w, draft.Day)
	if slices.ContainsFunc(stored.CountedResults, func(result CountedResult) bool {
		week := w.WeekOf(result.StartedAt)
		return week == from && week != to
	}) {
		return apperr.New(apperr.CodeWODSessionSeparated, nil)
	}
	if draft.Format != stored.Format || !samePtr(draft.Variant, stored.Variant) || !samePtr(draft.MaxUnit, stored.MaxUnit) {
		return apperr.New(apperr.CodeWODScored, nil)
	}
	changed := WOD{
		Format: draft.Format, Variant: draft.Variant, DurationSeconds: draft.DurationSeconds, TimeCapSeconds: draft.TimeCapSeconds, MaxUnit: draft.MaxUnit,
		Parts: draft.Parts, StartIntervalSeconds: draft.StartIntervalSeconds,
	}
	for _, result := range stored.CountedResults {
		invalid, err := invalidResult(changed, result.ResultDraft)
		if err != nil {
			return err
		}
		if invalid {
			return apperr.New(apperr.CodeWODScored, nil)
		}
	}
	return nil
}

// samePtr reports whether a and b are both nil or point to equal values.
func samePtr[T comparable](a, b *T) bool {
	return a == b || (a != nil && b != nil && *a == *b)
}
