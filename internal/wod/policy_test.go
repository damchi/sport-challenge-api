package wod

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/damchi/sport-challenge-api/internal/challenge"
	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
)

// code is the code of err, "" for nil.
func code(err error) apperr.Code {
	var e *apperr.Error
	if errors.As(err, &e) {
		return e.Code
	}
	if err != nil {
		return apperr.Code(err.Error())
	}
	return ""
}

func TestAdminRefusal(t *testing.T) {
	if refused, allowed := AdminRefusal(false), AdminRefusal(true); code(refused) != apperr.CodeNotFound || allowed != nil {
		t.Errorf("AdminRefusal() = %v, an admin %v; want 404 not_found, nil", refused, allowed)
	}
}

func TestWriteRefusal(t *testing.T) {
	creator := challenge.Membership{Creator: true, Participant: challenge.ParticipantActive}
	tests := []struct {
		name       string
		m          challenge.Membership
		visibility string
		crossFit   bool
		want       apperr.Code
	}{
		{"a creator", creator, challenge.VisibilityPrivate, true, ""},
		{"a creator of a public challenge", creator, challenge.VisibilityPublic, true, ""},
		{"a creator who abandoned", challenge.Membership{Creator: true, Participant: challenge.ParticipantAbandoned}, challenge.VisibilityPrivate, true, ""},
		{"a participant", challenge.Membership{Participant: challenge.ParticipantActive}, challenge.VisibilityPrivate, true, apperr.CodeForbidden},
		{"a participant who abandoned", challenge.Membership{Participant: challenge.ParticipantAbandoned}, challenge.VisibilityPrivate, true, apperr.CodeForbidden},
		{"an invited user", challenge.Membership{Invited: true}, challenge.VisibilityPrivate, true, apperr.CodeForbidden},
		{"an outsider of a public challenge", challenge.Membership{}, challenge.VisibilityPublic, true, apperr.CodeForbidden},
		{"an outsider of a private challenge", challenge.Membership{}, challenge.VisibilityPrivate, true, apperr.CodeChallengeNotFound},
		{"an outsider of a private challenge not CrossFit", challenge.Membership{}, challenge.VisibilityPrivate, false, apperr.CodeChallengeNotFound},
		{"a participant of a challenge not CrossFit", challenge.Membership{Participant: challenge.ParticipantActive}, challenge.VisibilityPublic, false, apperr.CodeForbidden},
		{"a creator of a challenge not CrossFit", creator, challenge.VisibilityPublic, false, apperr.CodeNotCrossFitChallenge},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := code(WriteRefusal(tt.m, tt.visibility, tt.crossFit)); got != tt.want {
				t.Errorf("WriteRefusal() = %q, want %q", got, tt.want)
			}
		})
	}
}

// stored is the parts of valid() as stored. The WOD is stored on storedDay,
// of week 1 of window(), which locks at lock1.
func stored() []PartDraft {
	return kept().Parts
}

// kept is valid with the ids of the parts of stored, as a change sends them.
func kept() Draft {
	draft := valid()
	draft.Parts[0].ID, draft.Parts[1].ID = "first", "second"
	return draft
}

// counted is the WOD of valid stored on storedDay, a result of which counts
// when resultCounted.
func counted(resultCounted bool) StoredWOD {
	return StoredWOD{Day: storedDay, Format: FormatForTime, TimeCapSeconds: ptr(600), ResultCounted: resultCounted}
}

const storedDay = "2026-03-04"

// storedSession is the start of a session on storedDay, at noon in Toronto.
var storedSession = time.Date(2026, 3, 4, 17, 0, 0, 0, time.UTC)

// A result counts when its author is active, or left at or after the lock of
// the week of its WOD (README §2.5, Q-H).
func TestCountingResult(t *testing.T) {
	lock1 := window(t, time.Time{}).WeekLocksAt(1)
	for _, tt := range []struct {
		name    string
		day     string
		authors ResultAuthors
		want    bool
	}{
		{"without a result", storedDay, ResultAuthors{}, false},
		{"an active author", storedDay, ResultAuthors{Active: true}, true},
		{"an author who left before the lock", storedDay, ResultAuthors{LastLeftAt: ptr(lock1.Add(-time.Second))}, false},
		{"an author who left at the lock", storedDay, ResultAuthors{LastLeftAt: ptr(lock1)}, true},
		{"an author who left after the lock", storedDay, ResultAuthors{LastLeftAt: ptr(lock1.Add(time.Hour))}, true},
		{"a day out of the challenge, an author who left", "2026-04-01", ResultAuthors{LastLeftAt: ptr(lock1)}, false},
	} {
		if got := countingResult(window(t, lock1), tt.day, tt.authors); got != tt.want {
			t.Errorf("%s: countingResult() = %t, want %t", tt.name, got, tt.want)
		}
	}
}

func TestDeleteRefusal(t *testing.T) {
	lock1 := window(t, time.Time{}).WeekLocksAt(1)
	for _, tt := range []struct {
		name          string
		resultCounted bool
		now           time.Time
		want          apperr.Code
	}{
		{"without a result", false, lock1.Add(-time.Second), ""},
		{"a result counted (Q-H)", true, lock1.Add(-time.Second), apperr.CodeWODScored},
		{"its week locked, without a result", false, lock1, apperr.CodeWeekLocked},
		{"its week locked, a result counted", true, lock1, apperr.CodeWeekLocked},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := code(DeleteRefusal(window(t, tt.now), counted(tt.resultCounted))); got != tt.want {
				t.Errorf("DeleteRefusal() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestChangeRefusal(t *testing.T) {
	tests := []struct {
		name                  string
		resultCounted, locked bool
		change                func(*Draft)
		want                  apperr.Code
	}{
		{"without a result, anything", false, false, func(d *Draft) {
			d.Day, d.Format, d.TimeCapSeconds, d.Parts = "2026-03-11", FormatTabata, nil, []PartDraft{newPart()}
		}, ""},
		{"a result counted: the title and the descriptions (Q-H)", true, false, func(d *Draft) {
			d.Title, d.Description, d.Parts[0].Description, d.Parts[1].Description = ptr("Fran"), ptr("Fran"), "21-15-9 thrusters", "Squat"
		}, ""},
		{"a result counted: the name, kind and coach note of a part", true, false, func(draft *Draft) {
			draft.Parts[1].Name, draft.Parts[1].Kind, draft.Parts[1].CoachNote = ptr("Partie B"), ptr("strength_skill"), ptr("Build to a heavy triple")
		}, ""},
		{"its week locked, a result counted: not the coach note of a part", true, true, func(draft *Draft) { draft.Parts[0].CoachNote = ptr("Unbroken") }, apperr.CodeWeekLocked},
		{"its week locked, without a result: not the name of a part", false, true, func(draft *Draft) { draft.Parts[0].Name = ptr("Partie A") }, apperr.CodeWeekLocked},
		{"a result counted: the description removed (Q-K)", true, false, func(d *Draft) { d.Description = nil }, ""},
		{"its week locked, a result counted: not even a description removed", true, true, func(d *Draft) { d.Description = nil }, apperr.CodeWeekLocked},
		{"a result counted: not moved to another week", true, false, func(d *Draft) { d.Day = "2026-03-10" }, apperr.CodeWODScored},
		{"a result counted: no part added", true, false, func(draft *Draft) { draft.Parts = append(draft.Parts, newPart()) }, apperr.CodeWODScored},
		{"a result counted: no part removed", true, false, func(d *Draft) { d.Parts = d.Parts[:1] }, apperr.CodeWODScored},
		{"a result counted: the first part not removed", true, false, func(draft *Draft) { draft.Parts = draft.Parts[1:] }, apperr.CodeWODScored},
		{"a result counted: no part replaced by a new one", true, false, func(draft *Draft) { draft.Parts[1].ID = "" }, apperr.CodeWODScored},
		{"a result counted: the parts reordered", true, false, func(draft *Draft) { draft.Parts[0], draft.Parts[1] = draft.Parts[1], draft.Parts[0] }, ""},
		{"without a result: a part left out and a new one", false, false, func(draft *Draft) { draft.Parts = append(draft.Parts[1:], newPart()) }, ""},
		{"its week locked, without a result: not even the title", false, true, func(d *Draft) { d.Title = ptr("Fran") }, apperr.CodeWeekLocked},
		{"its week locked, without a result: not moved to an open week", false, true, func(d *Draft) { d.Day = "2026-03-11" }, apperr.CodeWeekLocked},
		{"its week locked, a result counted: not even a description", true, true, func(d *Draft) { d.Description = ptr("Fran") }, apperr.CodeWeekLocked},
		{"its week locked, without a result: not another format", false, true, func(d *Draft) { d.Format, d.TimeCapSeconds = FormatTabata, nil }, apperr.CodeWeekLocked},
	}
	lock1 := window(t, time.Time{}).WeekLocksAt(1)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			now := lock1.Add(-time.Second)
			if tt.locked {
				now = lock1
			}
			draft := kept()
			draft.Day = storedDay
			tt.change(&draft)
			if got := code(ChangeRefusal(window(t, now), counted(tt.resultCounted), stored(), draft)); got != tt.want {
				t.Errorf("ChangeRefusal() = %q, want %q", got, tt.want)
			}
		})
	}
	// Moved from an open week into a locked one, even if not validated.
	draft := kept()
	draft.Day = storedDay
	if got := code(ChangeRefusal(window(t, lock1), StoredWOD{Day: "2026-03-10"}, stored(), draft)); got != apperr.CodeWeekLocked {
		t.Errorf("into a locked week: ChangeRefusal() = %q, want week_locked", got)
	}
}

// Once a result counts, its creator no longer changes the format, variant, duration or time cap
// of a WOD, nor its parts; its texts still change, and a result no longer counting locks nothing (Q-H).
func TestChangeRefusalOnResults(t *testing.T) {
	lock1 := window(t, time.Time{}).WeekLocksAt(1)
	during := time.Date(2026, 3, 5, 17, 0, 0, 0, time.UTC)
	emom := StoredWOD{Day: storedDay, Format: FormatEMOM, Variant: ptr(VariantMaxReps), DurationSeconds: ptr(600)}
	forTime := StoredWOD{Day: storedDay, Format: FormatForTime, TimeCapSeconds: ptr(600)}
	for _, tt := range []struct {
		name   string
		stored StoredWOD
		change func(*Draft)
		want   apperr.Code
	}{
		{"the title and the texts", emom, func(draft *Draft) {
			draft.Title, draft.Description, draft.Parts[0].Description = ptr("Fran"), nil, "15 burpees"
		}, ""},
		{"the parts reordered", emom, func(draft *Draft) { draft.Parts[0], draft.Parts[1] = draft.Parts[1], draft.Parts[0] }, ""},
		{"moved within its week", emom, func(draft *Draft) { draft.Day = "2026-03-08" }, ""},
		{"another format", emom, func(draft *Draft) { draft.Format, draft.Variant = FormatAMRAP, nil }, apperr.CodeWODScored},
		{"another variant", emom, func(draft *Draft) { draft.Variant = ptr(VariantDeathBy) }, apperr.CodeWODScored},
		{"another duration", emom, func(draft *Draft) { draft.DurationSeconds = ptr(720) }, apperr.CodeWODScored},
		{"another time cap", forTime, func(draft *Draft) { draft.TimeCapSeconds = ptr(900) }, apperr.CodeWODScored},
		{"the time cap removed", forTime, func(draft *Draft) { draft.TimeCapSeconds = nil }, apperr.CodeWODScored},
		{"a part added", emom, func(draft *Draft) { draft.Parts = append(draft.Parts, PartDraft{Description: "10 pull-ups"}) }, apperr.CodeWODScored},
		{"a part removed", emom, func(draft *Draft) { draft.Parts = draft.Parts[:1] }, apperr.CodeWODScored},
		{"moved to another week", emom, func(draft *Draft) { draft.Day = "2026-03-10" }, apperr.CodeWODScored},
	} {
		t.Run(tt.name, func(t *testing.T) {
			for _, counted := range []bool{true, false} {
				stored := tt.stored
				stored.ResultCounted = counted
				parts := []PartDraft{{ID: "first", Description: "10 burpees"}, {ID: "second", Description: "10 squats"}}
				draft := Draft{
					Day: storedDay, Format: stored.Format, Variant: stored.Variant, DurationSeconds: stored.DurationSeconds, TimeCapSeconds: stored.TimeCapSeconds,
					Parts: slices.Clone(parts),
				}
				tt.change(&draft)
				want := map[bool]apperr.Code{true: tt.want}[counted] // none counts: everything changes
				if got := code(ChangeRefusal(window(t, during), stored, parts, draft)); got != want {
					t.Errorf("result counted %v: ChangeRefusal() = %q, want %q", counted, got, want)
				}
				if got := code(ChangeRefusal(window(t, lock1), stored, parts, draft)); got != apperr.CodeWeekLocked {
					t.Errorf("result counted %v, its week locked: ChangeRefusal() = %q, want week_locked", counted, got)
				}
			}
		})
	}
}

// newPart is a part without an id: a new one.
func newPart() PartDraft {
	return PartDraft{Description: "Max pull-ups"}
}

// The parts are found by their ids, as for an admin (README §2.5): an
// unknown or repeated one answers validation_failed on it, before any other
// refusal.
func TestChangeRefusalPartIDs(t *testing.T) {
	lock1 := window(t, time.Time{}).WeekLocksAt(1)
	for _, tt := range []struct {
		name                  string
		resultCounted, locked bool
		change                func(*Draft)
		want                  string
	}{
		{"an unknown id", false, false, func(draft *Draft) { draft.Parts[1].ID = "elsewhere" }, "parts.1.id"},
		{"an unknown id, a result counted", true, false, func(draft *Draft) { draft.Parts[1].ID = "elsewhere" }, "parts.1.id"},
		{"an id twice", false, false, func(draft *Draft) { draft.Parts = append(draft.Parts, draft.Parts[0]) }, "parts.2.id"},
		{"an id twice, a result counted", true, false, func(draft *Draft) { draft.Parts[1].ID = "first" }, "parts.1.id"},
		{"an unknown id, its week locked", false, true, func(draft *Draft) { draft.Parts[0].ID = "elsewhere" }, "parts.0.id"},
		{"a blank id is not an empty one", false, false, func(draft *Draft) { draft.Parts[0].ID = " " }, "parts.0.id"},
		{"an empty id twice: two new parts", false, false, func(draft *Draft) { draft.Parts[0].ID, draft.Parts[1].ID = "", "" }, ""},
	} {
		now := lock1.Add(-time.Second)
		if tt.locked {
			now = lock1
		}
		draft := kept()
		draft.Day = storedDay
		tt.change(&draft)
		if got := outcome(ChangeRefusal(window(t, now), counted(tt.resultCounted), stored(), draft)); got != tt.want {
			t.Errorf("%s: ChangeRefusal() = %q, want %q", tt.name, got, tt.want)
		}
	}
}

// A WOD moves to today or a later day only (README §2.5); one of a past day
// that keeps it changes as before, and the other refusals come first. Once a
// result counts, it moves within its week only (Q-H), keeping its results.
func TestChangeRefusalPastDay(t *testing.T) {
	now := time.Date(2026, 3, 5, 17, 0, 0, 0, time.UTC)
	for _, tt := range []struct {
		name, day     string
		resultCounted bool
		want          apperr.Code
	}{
		{"moved to yesterday", "2026-03-03", false, apperr.CodeValidationFailed},
		{"moved to today", "2026-03-05", false, ""},
		{"moved to tomorrow", "2026-03-06", false, ""},
		{"its past day kept", storedDay, false, ""},
		{"its past day kept, a result counted", storedDay, true, ""},
		{"a result counted, moved to a past day of its week", "2026-03-03", true, apperr.CodeValidationFailed},
		{"a result counted, moved to today", "2026-03-05", true, ""},
		{"a result counted, moved to the last day of its week", "2026-03-08", true, ""},
		{"a result counted, moved to the next week", "2026-03-09", true, apperr.CodeWODScored},
		{"without a result, moved to the next week", "2026-03-10", false, ""},
	} {
		draft := kept()
		draft.Day, draft.Title = tt.day, ptr("Fran")
		err := ChangeRefusal(window(t, now), counted(tt.resultCounted), stored(), draft)
		if got := code(err); got != tt.want || got == apperr.CodeValidationFailed && outcome(err) != "day" {
			t.Errorf("%s: ChangeRefusal() = %v, want %q", tt.name, err, tt.want)
		}
	}
	// A result counted on Monday 9 March before week 1 locks: another week comes first.
	draft := kept()
	draft.Day = "2026-03-08"
	monday := window(t, time.Time{}).WeekLocksAt(1).Add(-time.Second)
	if got := code(ChangeRefusal(window(t, monday), StoredWOD{Day: "2026-03-09", ResultCounted: true}, stored(), draft)); got != apperr.CodeWODScored {
		t.Errorf("a result counted, moved to a past day of another week: ChangeRefusal() = %q, want wod_scored", got)
	}
	draft = kept() // the week lock comes before the past day
	draft.Day = "2026-03-03"
	if got := code(ChangeRefusal(window(t, now.AddDate(0, 0, 5)), StoredWOD{Day: storedDay}, stored(), draft)); got != apperr.CodeWeekLocked {
		t.Errorf("moved to a past day of a locked week: ChangeRefusal() = %q, want week_locked", got)
	}
}

// A stored WOD locks at 7 am Toronto (EDT after 8 March), not 7x24 h on.
func TestStoredWeekLockInstants(t *testing.T) {
	utc := func(d, h, m, s int) time.Time { return time.Date(2026, 3, d, h, m, s, 0, time.UTC) }
	for _, tt := range []struct {
		name, day string
		now       time.Time
		want      apperr.Code
	}{
		{"DST week: the second before its lock", storedDay, utc(9, 10, 59, 59), ""},
		{"DST week: at its lock, 7 am EDT", storedDay, utc(9, 11, 0, 0), apperr.CodeWeekLocked},
		{"last week: open after the challenge ends", "2026-03-15", utc(16, 10, 59, 59), ""},
		{"last week: locked at its lock", "2026-03-15", utc(16, 11, 0, 0), apperr.CodeWeekLocked},
		{"challenge not started: open", storedDay, utc(1, 0, 0, 0).AddDate(0, 0, -9), ""},
		{"unreadable day: refused", "2026-02-30", utc(5, 0, 0, 0), apperr.CodeWeekLocked},
		{"day before the challenge: refused", "2026-03-01", utc(5, 0, 0, 0), apperr.CodeWeekLocked},
		{"day after the challenge: refused", "2026-03-16", utc(5, 0, 0, 0), apperr.CodeWeekLocked},
	} {
		challengeWindow, draft := window(t, tt.now), kept()
		draft.Day = tt.day
		if got := code(DeleteRefusal(challengeWindow, StoredWOD{Day: tt.day})); got != tt.want {
			t.Errorf("%s: DeleteRefusal() = %q, want %q", tt.name, got, tt.want)
		}
		if got := code(ChangeRefusal(challengeWindow, StoredWOD{Day: tt.day}, stored(), draft)); got != tt.want {
			t.Errorf("%s: ChangeRefusal() = %q, want %q", tt.name, got, tt.want)
		}
	}
}

func TestReadRefusal(t *testing.T) {
	member := func(p challenge.ParticipantStatus) challenge.Membership { return challenge.Membership{Participant: p} }
	for _, tt := range []struct {
		name       string
		m          challenge.Membership
		admin      bool
		visibility string
		wantAhead  bool
		want       apperr.Code
	}{
		{"a creator", challenge.Membership{Creator: true, Participant: challenge.ParticipantActive}, false, challenge.VisibilityPrivate, true, ""},
		{"a creator who abandoned", challenge.Membership{Creator: true, Participant: challenge.ParticipantAbandoned}, false, challenge.VisibilityPrivate, true, ""},
		{"an admin outsider of a private challenge", challenge.Membership{}, true, challenge.VisibilityPrivate, true, ""},
		{"an admin participant", member(challenge.ParticipantActive), true, challenge.VisibilityPrivate, true, ""},
		{"a participant", member(challenge.ParticipantActive), false, challenge.VisibilityPrivate, false, ""},
		{"a participant who abandoned or was excluded", member(challenge.ParticipantAbandoned), false, challenge.VisibilityPrivate, false, ""},
		{"an invited user", challenge.Membership{Invited: true}, false, challenge.VisibilityPrivate, false, apperr.CodeNotFound},
		{"a reader of a public challenge", challenge.Membership{}, false, challenge.VisibilityPublic, false, apperr.CodeNotFound},
		{"an outsider of a private challenge", challenge.Membership{}, false, challenge.VisibilityPrivate, false, apperr.CodeChallengeNotFound},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ahead, err := ReadRefusal(tt.m, tt.admin, tt.visibility)
			if ahead != tt.wantAhead || code(err) != tt.want {
				t.Errorf("ReadRefusal() = %v, %q, want %v, %q", ahead, code(err), tt.wantAhead, tt.want)
			}
		})
	}
}

// The weeks of window() start at midnight Toronto, EDT from 8 March: week 2
// starts at 04:00 UTC, not 7x24 h after the start (05:00 UTC).
func TestVisibleBefore(t *testing.T) {
	utc := func(d, h, m int) time.Time { return time.Date(2026, 3, d, h, m, 0, 0, time.UTC) }
	for _, tt := range []struct {
		name string
		now  time.Time
		want string
	}{
		{"not started: none", utc(2, 4, 59), "2026-03-02"},
		{"week 1", utc(3, 12, 0), "2026-03-09"},
		{"last minute of week 1", utc(9, 3, 59), "2026-03-09"},
		{"week 2 from midnight EDT", utc(9, 4, 0), "2026-03-16"},
		{"ended: every WOD", utc(16, 4, 0), ""},
	} {
		if got := visibleBefore(window(t, tt.now)); got != tt.want {
			t.Errorf("%s: visibleBefore() = %q, want %q", tt.name, got, tt.want)
		}
	}
}

// An admin changes anything of a WOD at any time, its parts found by their
// ids (README §2.12).
func TestAdminChangeRefusal(t *testing.T) {
	for _, tt := range []struct {
		name   string
		change func(*Draft)
		want   apperr.Code
	}{
		{"the texts, another week, format and time cap", func(d *Draft) {
			d.Title, d.Day, d.Format, d.TimeCapSeconds = ptr("Fran"), "2026-03-09", FormatTabata, nil
		}, ""},
		{"parts swapped", func(d *Draft) { d.Parts[0], d.Parts[1] = d.Parts[1], d.Parts[0] }, ""},
		{"a part removed, a new one", func(d *Draft) { d.Parts[0].ID = "" }, ""},
		{"every part new", func(d *Draft) { d.Parts[0].ID, d.Parts[1].ID = "", "" }, ""},
		{"a part of another WOD and a part left out", func(d *Draft) { d.Parts = d.Parts[:1]; d.Parts[0].ID = "elsewhere" }, apperr.CodeValidationFailed},
		{"a part by another id", func(d *Draft) { d.Parts[1].ID = "new" }, apperr.CodeValidationFailed},
		{"a part twice", func(d *Draft) { d.Parts = append(d.Parts, d.Parts[1]) }, apperr.CodeValidationFailed},
	} {
		t.Run(tt.name, func(t *testing.T) {
			draft := kept()
			draft.Day = storedDay
			tt.change(&draft)
			if got := code(AdminChangeRefusal(window(t, time.Time{}), StoredWOD{}, stored(), draft)); got != tt.want {
				t.Errorf("AdminChangeRefusal() = %q, want %q", got, tt.want)
			}
		})
	}
}

// Once a result counts, an admin keeps its type and variant, even with the
// same way of counting, and its results valid (README §2.12, 2026-12-09).
func TestAdminChangeRefusalOfACountedResult(t *testing.T) {
	forTime := StoredWOD{Format: FormatForTime, TimeCapSeconds: ptr(600)}
	tabata := StoredWOD{Format: FormatTabata, Variant: ptr(VariantTotal)}
	cumulative := StoredWOD{Format: FormatEMOM, Variant: ptr(VariantCumulativeTime), DurationSeconds: ptr(600)}
	deathBy := StoredWOD{Format: FormatEMOM, Variant: ptr(VariantDeathBy), DurationSeconds: ptr(600)}
	for _, tt := range []struct {
		name    string
		stored  StoredWOD
		results []ResultDraft
		change  func(*Draft)
		want    apperr.Code
	}{
		{"another type", forTime, []ResultDraft{{TimeSeconds: ptr(300)}}, func(changed *Draft) { changed.Format, changed.TimeCapSeconds = FormatAMRAP, nil }, apperr.CodeWODScored},
		{"another type, no result counted", forTime, nil, func(changed *Draft) { changed.Format, changed.TimeCapSeconds = FormatAMRAP, nil }, ""},
		{"another variant, the same way of counting", tabata, []ResultDraft{{Reps: ptr(80)}}, func(changed *Draft) { changed.Variant = ptr(VariantLowestInterval) }, apperr.CodeWODScored},
		{"another variant, no result counted", tabata, nil, func(changed *Draft) { changed.Variant = ptr(VariantLowestInterval) }, ""},
		{"a time cap at the time", forTime, []ResultDraft{{TimeSeconds: ptr(300)}}, func(changed *Draft) { changed.TimeCapSeconds = ptr(300) }, ""},
		{"a time cap under a time", forTime, []ResultDraft{{TimeSeconds: ptr(300)}}, func(changed *Draft) { changed.TimeCapSeconds = ptr(299) }, apperr.CodeWODScored},
		{"the time cap removed, reps at the cap", forTime, []ResultDraft{{Reps: ptr(40)}}, func(changed *Draft) { changed.TimeCapSeconds = nil }, apperr.CodeWODScored},
		{"the time cap removed, a time", forTime, []ResultDraft{{TimeSeconds: ptr(300)}}, func(changed *Draft) { changed.TimeCapSeconds = nil }, ""},
		{"a duration under a cumulative time", cumulative, []ResultDraft{{TimeSeconds: ptr(500)}}, func(changed *Draft) { changed.DurationSeconds = ptr(480) }, apperr.CodeWODScored},
		{"a duration under the minutes done", deathBy, []ResultDraft{{Rounds: ptr(10), Reps: ptr(3)}}, func(changed *Draft) { changed.DurationSeconds = ptr(540) }, apperr.CodeWODScored},
		{"a duration at a cumulative time", cumulative, []ResultDraft{{TimeSeconds: ptr(500)}}, func(changed *Draft) { changed.DurationSeconds = ptr(500) }, ""},
		{"the time cap kept, reps at the cap", forTime, []ResultDraft{{Reps: ptr(40)}}, func(*Draft) {}, ""},
		{"a variant set where none was", forTime, []ResultDraft{{TimeSeconds: ptr(300)}}, func(changed *Draft) { changed.Variant = ptr(VariantTotal) }, apperr.CodeWODScored},
		{"several results, only one under the time cap", forTime, []ResultDraft{{TimeSeconds: ptr(200)}, {TimeSeconds: ptr(300)}}, func(changed *Draft) { changed.TimeCapSeconds = ptr(250) }, apperr.CodeWODScored},
		{"a duration at the minutes done", deathBy, []ResultDraft{{Rounds: ptr(10), Reps: ptr(3)}}, func(changed *Draft) { changed.DurationSeconds = ptr(600) }, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			for _, result := range tt.results {
				tt.stored.CountedResults = append(tt.stored.CountedResults, CountedResult{ResultDraft: result, StartedAt: storedSession})
			}
			tt.stored.Day = storedDay
			draft := kept()
			draft.Day = storedDay
			draft.Format, draft.Variant, draft.DurationSeconds, draft.TimeCapSeconds = tt.stored.Format, tt.stored.Variant, tt.stored.DurationSeconds, tt.stored.TimeCapSeconds
			tt.change(&draft)
			if got := code(AdminChangeRefusal(window(t, time.Time{}), tt.stored, stored(), draft)); got != tt.want {
				t.Errorf("AdminChangeRefusal() = %q, want %q", got, tt.want)
			}
		})
	}
}

// Once a result counts, an admin moves the WOD within the week of its session
// only, a session already outside that week not judged (README §2.12).
func TestAdminChangeRefusalSeparatesASession(t *testing.T) {
	week2, _ := window(t, time.Time{}).WeekBounds(2)
	for _, tt := range []struct {
		name     string
		sessions []time.Time
		day      string
		want     apperr.Code
	}{
		{"moved in its week", []time.Time{storedSession}, "2026-03-08", ""},
		{"moved to another week", []time.Time{storedSession}, "2026-03-10", apperr.CodeWODSessionSeparated},
		{"moved to another week, no result counted", nil, "2026-03-10", ""},
		{"moved to another week, a session at the last instant of its week", []time.Time{week2.Add(-time.Nanosecond)}, "2026-03-10", apperr.CodeWODSessionSeparated},
		{"moved to the week of a session already outside its week", []time.Time{week2}, "2026-03-10", ""},
		{"moved to another week, one session of two separated", []time.Time{week2, storedSession}, "2026-03-10", apperr.CodeWODSessionSeparated},
	} {
		t.Run(tt.name, func(t *testing.T) {
			storedWOD := StoredWOD{Day: storedDay, Format: FormatForTime, TimeCapSeconds: ptr(600)}
			for _, session := range tt.sessions {
				storedWOD.CountedResults = append(storedWOD.CountedResults, CountedResult{ResultDraft: ResultDraft{TimeSeconds: ptr(300)}, StartedAt: session})
			}
			draft := kept()
			draft.Day = tt.day
			if got := code(AdminChangeRefusal(window(t, time.Time{}), storedWOD, stored(), draft)); got != tt.want {
				t.Errorf("AdminChangeRefusal() = %q, want %q", got, tt.want)
			}
		})
	}
}

// A move out of the week of a session and a change that breaks a result
// together: the separated session is the refusal given (README §2.12).
func TestAdminChangeRefusalSessionBeforeScored(t *testing.T) {
	storedWOD := counted(true)
	storedWOD.CountedResults = []CountedResult{{ResultDraft: ResultDraft{TimeSeconds: ptr(300)}, StartedAt: storedSession}}
	draft := kept()
	draft.Day = "2026-03-10"
	draft.Format, draft.TimeCapSeconds = FormatAMRAP, nil
	if got := code(AdminChangeRefusal(window(t, time.Time{}), storedWOD, stored(), draft)); got != apperr.CodeWODSessionSeparated {
		t.Errorf("AdminChangeRefusal() = %q, want %q", got, apperr.CodeWODSessionSeparated)
	}
}

// countsFrom is the lock of the week of the WOD, none out of the challenge.
func TestCountsFrom(t *testing.T) {
	challengeWindow := window(t, time.Time{})
	if got := countsFrom(challengeWindow, storedDay); got == nil || !got.Equal(challengeWindow.WeekLocksAt(1)) {
		t.Errorf("countsFrom(%s) = %v, want %v", storedDay, got, challengeWindow.WeekLocksAt(1))
	}
	if got := countsFrom(challengeWindow, "2026-03-01"); got != nil {
		t.Errorf("countsFrom(a day out of the challenge) = %v, want nil", got)
	}
}
