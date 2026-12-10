package wod

import (
	"errors"
	"testing"
	"time"

	"github.com/damchi/sport-challenge-api/internal/challenge"
	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/scoring"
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

// stored is the WOD of valid(), its first part scored when scored. It is
// stored on storedDay, of week 1 of window(), which locks at lock1.
func stored(scored bool) []StoredPart {
	parts := kept().Parts
	return []StoredPart{{PartDraft: parts[0], Scored: scored, Counted: scored}, {PartDraft: parts[1]}}
}

// kept is valid with the ids of the parts of stored, as a change sends them.
func kept() Draft {
	draft := valid()
	draft.Parts[0].ID, draft.Parts[1].ID = "first", "second"
	return draft
}

// notCounted is stored with a score that no longer counts (README §2.5).
func notCounted() []StoredPart {
	parts := stored(false)
	parts[0].Scored = true
	return parts
}

const storedDay = "2026-03-04"

func TestDeleteRefusal(t *testing.T) {
	lock1 := window(t, time.Time{}).WeekLocksAt(1)
	for _, tt := range []struct {
		name          string
		scored        bool
		resultCounted bool
		now           time.Time
		want          apperr.Code
	}{
		{"without a score", false, false, lock1.Add(-time.Second), ""},
		{"a part scored", true, false, lock1.Add(-time.Second), apperr.CodeWODScored},
		{"a result counted (Q-H)", false, true, lock1.Add(-time.Second), apperr.CodeWODScored},
		{"its week locked, without a score", false, false, lock1, apperr.CodeWeekLocked},
		{"its week locked, a part scored", true, false, lock1, apperr.CodeWeekLocked},
		{"its week locked, a result counted", false, true, lock1, apperr.CodeWeekLocked},
	} {
		t.Run(tt.name, func(t *testing.T) {
			storedWOD := StoredWOD{Day: storedDay, ResultCounted: tt.resultCounted}
			if got := code(DeleteRefusal(window(t, tt.now), storedWOD, stored(tt.scored))); got != tt.want {
				t.Errorf("DeleteRefusal() = %q, want %q", got, tt.want)
			}
		})
	}
	if err := DeleteRefusal(window(t, lock1.Add(-time.Second)), StoredWOD{Day: storedDay}, notCounted()); err != nil {
		t.Errorf("scores that no longer count: DeleteRefusal() = %v, want nil", err)
	}
}

func TestChangeRefusal(t *testing.T) {
	tests := []struct {
		name           string
		scored, locked bool
		change         func(*Draft)
		want           apperr.Code
	}{
		{"without a score, anything", false, false, func(d *Draft) {
			d.Day, d.Parts = "2026-03-11", []PartDraft{{Description: "Max reps", ScoreType: scoring.ScoreReps}}
		}, ""},
		{"a part scored: the title and the descriptions (Q9)", true, false, func(d *Draft) {
			d.Title, d.Description, d.Parts[0].Description, d.Parts[1].Description = ptr("Fran"), ptr("Fran"), "21-15-9 thrusters", "Squat"
		}, ""},
		{"a part scored: the description removed (Q-K)", true, false, func(d *Draft) { d.Description = nil }, ""},
		{"its week locked, a part scored: not even a description removed", true, true, func(d *Draft) { d.Description = nil }, apperr.CodeWeekLocked},
		{"a part scored: not moved to another week", true, false, func(d *Draft) { d.Day = "2026-03-10" }, apperr.CodeWODScored},
		{"a part scored: no part added", true, false, func(draft *Draft) { draft.Parts = append(draft.Parts, newPart()) }, apperr.CodeWODScored},
		{"a part scored: no part removed", true, false, func(d *Draft) { d.Parts = d.Parts[:1] }, apperr.CodeWODScored},
		{"a part scored: not removed", true, false, func(draft *Draft) { draft.Parts = draft.Parts[1:] }, apperr.CodeWODScored},
		{"a part scored: no part replaced by a new one", true, false, func(draft *Draft) { draft.Parts[1].ID = "" }, apperr.CodeWODScored},
		{"a part scored: its score type stays", true, false, func(d *Draft) { d.Parts[0].ScoreType, d.Parts[0].TimeCapSeconds = scoring.ScoreReps, nil }, apperr.CodeWODPartScored},
		{"a part scored: its time cap stays", true, false, func(d *Draft) { d.Parts[0].TimeCapSeconds = ptr(900) }, apperr.CodeWODPartScored},
		{"a part scored: its time cap is not removed", true, false, func(d *Draft) { d.Parts[0].TimeCapSeconds = nil }, apperr.CodeWODPartScored},
		{"a part scored: its unit stays", true, false, func(d *Draft) { d.Parts[0].LoadUnit = ptr("lbs") }, apperr.CodeWODPartScored},
		{"a part scored: the same time cap by another pointer", true, false, func(d *Draft) { d.Parts[0].TimeCapSeconds = ptr(600) }, ""},
		{"a part scored: the parts reordered", true, false, func(draft *Draft) { draft.Parts[0], draft.Parts[1] = draft.Parts[1], draft.Parts[0] }, ""},
		{"a part scored: reordered, its time cap stays", true, false, func(draft *Draft) {
			draft.Parts[0], draft.Parts[1] = draft.Parts[1], draft.Parts[0]
			draft.Parts[1].TimeCapSeconds = ptr(900)
		}, apperr.CodeWODPartScored},
		{"a part scored: reordered, the part without a score changes its unit", true, false, func(draft *Draft) {
			draft.Parts[0], draft.Parts[1] = draft.Parts[1], draft.Parts[0]
			draft.Parts[0].LoadUnit = ptr("lbs")
		}, ""},
		{"without a score: a part left out and a new one", false, false, func(draft *Draft) { draft.Parts = append(draft.Parts[1:], newPart()) }, ""},
		{"a part scored: a part without a score changes", true, false, func(d *Draft) { d.Parts[1].LoadUnit = ptr("lbs") }, ""},
		{"every score of the WOD gone: it changes again (Q10)", false, false, func(d *Draft) { d.Parts[0].ScoreType, d.Parts[0].TimeCapSeconds = scoring.ScoreReps, nil }, ""},
		{"its week locked, without a score: not even the title", false, true, func(d *Draft) { d.Title = ptr("Fran") }, apperr.CodeWeekLocked},
		{"its week locked, without a score: not moved to an open week", false, true, func(d *Draft) { d.Day = "2026-03-11" }, apperr.CodeWeekLocked},
		{"its week locked, a part scored: not even a description", true, true, func(d *Draft) { d.Description = ptr("Fran") }, apperr.CodeWeekLocked},
		{"its week locked, every score gone: frozen (Q10 before the lock only)", false, true, func(d *Draft) { d.Parts[0].ScoreType, d.Parts[0].TimeCapSeconds = scoring.ScoreReps, nil }, apperr.CodeWeekLocked},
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
			if got := code(ChangeRefusal(window(t, now), StoredWOD{Day: storedDay}, stored(tt.scored), draft)); got != tt.want {
				t.Errorf("ChangeRefusal() = %q, want %q", got, tt.want)
			}
		})
	}
	// Scores that no longer count lock nothing (README §2.5).
	for name, change := range map[string]func(*Draft){
		"moved":          func(draft *Draft) { draft.Day = "2026-03-10" },
		"a part added":   func(draft *Draft) { draft.Parts = append(draft.Parts, newPart()) },
		"a part removed": func(draft *Draft) { draft.Parts = draft.Parts[1:] },
		"another type":   func(draft *Draft) { draft.Parts[0].ScoreType, draft.Parts[0].TimeCapSeconds = scoring.ScoreReps, nil },
		"a lower cap":    func(draft *Draft) { draft.Parts[0].TimeCapSeconds = ptr(60) },
		"reordered, another type": func(draft *Draft) {
			draft.Parts[0], draft.Parts[1] = draft.Parts[1], draft.Parts[0]
			draft.Parts[1].ScoreType, draft.Parts[1].TimeCapSeconds = scoring.ScoreReps, nil
		},
	} {
		draft := kept()
		draft.Day = storedDay
		change(&draft)
		if err := ChangeRefusal(window(t, lock1.Add(-time.Second)), StoredWOD{Day: storedDay}, notCounted(), draft); err != nil {
			t.Errorf("scores that no longer count, %s: ChangeRefusal() = %v, want nil", name, err)
		}
	}
	// Moved from an open week into a locked one, even if not validated.
	draft := kept()
	draft.Day = storedDay
	if got := code(ChangeRefusal(window(t, lock1), StoredWOD{Day: "2026-03-10"}, stored(false), draft)); got != apperr.CodeWeekLocked {
		t.Errorf("into a locked week: ChangeRefusal() = %q, want week_locked", got)
	}
}

// A part scored without counting is still a part: with another that counts,
// leaving it out changes the parts (wod_scored), and reordering it changes
// nothing it is judged on (README §2.5).
func TestChangeRefusalCountedAndNotCounted(t *testing.T) {
	lock1 := window(t, time.Time{}).WeekLocksAt(1)
	for _, tt := range []struct {
		name   string
		change func(*Draft)
		want   apperr.Code
	}{
		{"the part not counted left out", func(draft *Draft) { draft.Parts = draft.Parts[:1] }, apperr.CodeWODScored},
		{"reordered, the part not counted changes type", func(draft *Draft) {
			draft.Parts[0], draft.Parts[1] = draft.Parts[1], draft.Parts[0]
			draft.Parts[0].ScoreType, draft.Parts[0].LoadUnit = scoring.ScoreReps, nil
		}, ""},
		{"reordered, the counted part changes type", func(draft *Draft) {
			draft.Parts[0], draft.Parts[1] = draft.Parts[1], draft.Parts[0]
			draft.Parts[1].ScoreType, draft.Parts[1].TimeCapSeconds = scoring.ScoreReps, nil
		}, apperr.CodeWODPartScored},
	} {
		t.Run(tt.name, func(t *testing.T) {
			parts := stored(true)
			parts[1].Scored = true // scored, no longer counting
			draft := kept()
			draft.Day = storedDay
			tt.change(&draft)
			if got := code(ChangeRefusal(window(t, lock1.Add(-time.Second)), StoredWOD{Day: storedDay}, parts, draft)); got != tt.want {
				t.Errorf("ChangeRefusal() = %q, want %q", got, tt.want)
			}
		})
	}
}

// Once a result counts, its creator no longer changes the format, variant, duration or time cap
// of a WOD, nor its parts; its texts still change, and a result no longer counting locks nothing (Q-H).
func TestChangeRefusalOnResults(t *testing.T) {
	lock1 := window(t, time.Time{}).WeekLocksAt(1)
	during := time.Date(2026, 3, 5, 17, 0, 0, 0, time.UTC)
	emom := StoredWOD{Day: storedDay, Format: ptr(FormatEMOM), Variant: ptr(VariantMaxReps), DurationSeconds: ptr(600)}
	forTime := StoredWOD{Day: storedDay, Format: ptr(FormatForTime), TimeCapSeconds: ptr(600)}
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
		{"another format", emom, func(draft *Draft) { draft.Format, draft.Variant = ptr(FormatAMRAP), nil }, apperr.CodeWODScored},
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
				parts := []StoredPart{{PartDraft: PartDraft{ID: "first", Description: "10 burpees"}}, {PartDraft: PartDraft{ID: "second", Description: "10 squats"}}}
				draft := Draft{
					Day: storedDay, Format: stored.Format, Variant: stored.Variant, DurationSeconds: stored.DurationSeconds, TimeCapSeconds: stored.TimeCapSeconds,
					Parts: []PartDraft{parts[0].PartDraft, parts[1].PartDraft},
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
	return PartDraft{Description: "Max pull-ups", ScoreType: scoring.ScoreReps}
}

// The parts are found by their ids, as for an admin (README §2.5): an
// unknown or repeated one answers validation_failed on it, before any other
// refusal.
func TestChangeRefusalPartIDs(t *testing.T) {
	lock1 := window(t, time.Time{}).WeekLocksAt(1)
	for _, tt := range []struct {
		name           string
		scored, locked bool
		change         func(*Draft)
		want           string
	}{
		{"an unknown id", false, false, func(draft *Draft) { draft.Parts[1].ID = "elsewhere" }, "parts.1.id"},
		{"an unknown id, a part scored", true, false, func(draft *Draft) { draft.Parts[1].ID = "elsewhere" }, "parts.1.id"},
		{"an id twice", false, false, func(draft *Draft) { draft.Parts = append(draft.Parts, draft.Parts[0]) }, "parts.2.id"},
		{"an id twice, a part scored", true, false, func(draft *Draft) { draft.Parts[1].ID = "first" }, "parts.1.id"},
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
		if got := outcome(ChangeRefusal(window(t, now), StoredWOD{Day: storedDay}, stored(tt.scored), draft)); got != tt.want {
			t.Errorf("%s: ChangeRefusal() = %q, want %q", tt.name, got, tt.want)
		}
	}
}

// A WOD moves to today or a later day only (README §2.5); one of a past day
// that keeps it changes as before, and the other refusals come first. Once a
// score counts, it moves within its week only (Q-H), keeping its scores.
func TestChangeRefusalPastDay(t *testing.T) {
	now := time.Date(2026, 3, 5, 17, 0, 0, 0, time.UTC)
	for _, tt := range []struct {
		name, day string
		scored    bool
		want      apperr.Code
	}{
		{"moved to yesterday", "2026-03-03", false, apperr.CodeValidationFailed},
		{"moved to today", "2026-03-05", false, ""},
		{"moved to tomorrow", "2026-03-06", false, ""},
		{"its past day kept", storedDay, false, ""},
		{"its past day kept, a part scored", storedDay, true, ""},
		{"a part scored, moved to a past day of its week", "2026-03-03", true, apperr.CodeValidationFailed},
		{"a part scored, moved to today", "2026-03-05", true, ""},
		{"a part scored, moved to the last day of its week", "2026-03-08", true, ""},
		{"a part scored, moved to the next week", "2026-03-09", true, apperr.CodeWODScored},
		{"without a score, moved to the next week", "2026-03-10", false, ""},
	} {
		draft := kept()
		draft.Day, draft.Title = tt.day, ptr("Fran")
		err := ChangeRefusal(window(t, now), StoredWOD{Day: storedDay}, stored(tt.scored), draft)
		if got := code(err); got != tt.want || got == apperr.CodeValidationFailed && outcome(err) != "day" {
			t.Errorf("%s: ChangeRefusal() = %v, want %q", tt.name, err, tt.want)
		}
	}
	// Scored on Monday 9 March before week 1 locks: another week comes first.
	draft := kept()
	draft.Day = "2026-03-08"
	monday := window(t, time.Time{}).WeekLocksAt(1).Add(-time.Second)
	if got := code(ChangeRefusal(window(t, monday), StoredWOD{Day: "2026-03-09"}, stored(true), draft)); got != apperr.CodeWODScored {
		t.Errorf("a part scored, moved to a past day of another week: ChangeRefusal() = %q, want wod_scored", got)
	}
	draft = kept() // the week lock comes before the past day
	draft.Day = "2026-03-03"
	if got := code(ChangeRefusal(window(t, now.AddDate(0, 0, 5)), StoredWOD{Day: storedDay}, stored(false), draft)); got != apperr.CodeWeekLocked {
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
		if got := code(DeleteRefusal(challengeWindow, StoredWOD{Day: tt.day}, stored(false))); got != tt.want {
			t.Errorf("%s: DeleteRefusal() = %q, want %q", tt.name, got, tt.want)
		}
		if got := code(ChangeRefusal(challengeWindow, StoredWOD{Day: tt.day}, stored(false), draft)); got != tt.want {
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

func TestAdminChangeRefusal(t *testing.T) {
	for _, tt := range []struct {
		name            string
		scored, stopped bool // the first part, its longest time 300 s
		change          func(*Draft)
		want            apperr.Code
	}{
		{"scored: the texts, the day in its week and the unit", true, false, func(d *Draft) {
			d.Title, d.Day, d.Parts[0].Description, d.Parts[1].LoadUnit = ptr("Fran"), "2026-03-08", "Thrusters", ptr("lbs")
		}, ""},
		{"scored: another week", true, false, func(d *Draft) { d.Day = "2026-03-09" }, apperr.CodeWODSessionSeparated},
		{"without a score: another week, another type", false, false, func(d *Draft) { d.Day, d.Parts[0].ScoreType = "2026-03-09", scoring.ScoreReps }, ""},
		{"scored: another type", true, false, func(d *Draft) { d.Parts[0].ScoreType = scoring.ScoreReps }, ""},
		{"a time cap of the longest time", true, true, func(d *Draft) { d.Parts[0].TimeCapSeconds = ptr(300) }, ""},
		{"a time cap below the longest time", true, false, func(d *Draft) { d.Parts[0].TimeCapSeconds = ptr(299) }, apperr.CodeWODPartScored},
		{"a longer time cap, reps done at the former one", true, true, func(d *Draft) { d.Parts[0].TimeCapSeconds = ptr(900) }, ""},
		{"no time cap, times only", true, false, func(d *Draft) { d.Parts[0].TimeCapSeconds = nil }, ""},
		{"no time cap, reps done at the cap", true, true, func(d *Draft) { d.Parts[0].TimeCapSeconds = nil }, apperr.CodeWODPartScored},
		{"scored: parts swapped, a cap below a time", true, false, func(d *Draft) {
			d.Parts[0].TimeCapSeconds = ptr(299)
			d.Parts[0], d.Parts[1] = d.Parts[1], d.Parts[0]
		}, apperr.CodeWODPartScored},
		{"scored: a part removed, a new one", true, false, func(d *Draft) { d.Parts[0].ID = "" }, ""},
		{"scored: type changed, a cap below its times", true, false, func(d *Draft) {
			d.Parts[0].ScoreType, d.Parts[0].TimeCapSeconds = scoring.ScoreReps, ptr(299)
		}, ""},
		{"scored: every part new", true, false, func(d *Draft) { d.Parts[0].ID, d.Parts[1].ID = "", "" }, ""},
		{"scored: a part of another WOD and a part left out", true, false, func(d *Draft) { d.Parts = d.Parts[:1]; d.Parts[0].ID = "elsewhere" }, apperr.CodeValidationFailed},
		{"a part by another id", true, false, func(d *Draft) { d.Parts[1].ID = "new" }, apperr.CodeValidationFailed},
		{"a part twice", true, false, func(d *Draft) { d.Parts = append(d.Parts, d.Parts[1]) }, apperr.CodeValidationFailed},
	} {
		t.Run(tt.name, func(t *testing.T) {
			parts, draft := stored(tt.scored), valid()
			parts[0].ID, parts[1].ID, draft.Parts[0].ID, draft.Parts[1].ID = "first", "second", "first", "second"
			parts[0].LongestSeconds, parts[0].Stopped, parts[1].Scored, draft.Day = ptr(300), tt.stopped, tt.scored, storedDay
			parts[0].CountedLongestSeconds, parts[0].CountedStopped = parts[0].LongestSeconds, parts[0].Stopped
			tt.change(&draft)
			// At any time: both weeks are locked.
			if got := code(AdminChangeRefusal(window(t, time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)), storedDay, parts, draft)); got != tt.want {
				t.Errorf("AdminChangeRefusal() = %q, want %q", got, tt.want)
			}
		})
	}
}

// A time cap changed or removed by an admin is refused for a score that
// counts only: those that no longer count and do not fit go (README §2.12).
func TestAdminChangeRefusalOnCountedScores(t *testing.T) {
	for _, tt := range []struct {
		name           string
		countedLongest *int // of the scores that count; every time is 300 s at most
		countedStopped bool // a score that counts is the reps done at the cap
		timeCap        *int
		want           apperr.Code
	}{
		{"a cap below a time that counts", ptr(300), false, ptr(299), apperr.CodeWODPartScored},
		{"a cap below a time that no longer counts", nil, false, ptr(299), ""},
		{"a cap below a time that no longer counts, above those that count", ptr(250), false, ptr(299), ""},
		{"a cap below a time that no longer counts and one that counts", ptr(300), false, ptr(250), apperr.CodeWODPartScored},
		{"no cap, reps done at it that count", ptr(250), true, nil, apperr.CodeWODPartScored},
		{"no cap, reps done at it that no longer count", ptr(250), false, nil, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			parts, draft := stored(true), kept()
			parts[0].LongestSeconds, parts[0].Stopped, draft.Day = ptr(300), true, storedDay
			parts[0].CountedLongestSeconds, parts[0].CountedStopped = tt.countedLongest, tt.countedStopped
			draft.Parts[0].TimeCapSeconds = tt.timeCap
			if got := code(AdminChangeRefusal(window(t, time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)), storedDay, parts, draft)); got != tt.want {
				t.Errorf("AdminChangeRefusal() = %q, want %q", got, tt.want)
			}
		})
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

// An admin moves a WOD out of its week unless a score that remains after the
// change counts in that week (README §2.5, §2.12).
func TestAdminChangeRefusalOnMove(t *testing.T) {
	lock1 := window(t, time.Time{}).WeekLocksAt(1)
	for _, tt := range []struct {
		name    string
		counted bool       // the first part, the only one scored
		left    *time.Time // when its scorer who left did
		change  func(*Draft)
		want    apperr.Code
	}{
		{"a score that counts, its part kept", true, nil, func(*Draft) {}, apperr.CodeWODSessionSeparated},
		{"its type changed", true, nil, func(draft *Draft) { draft.Parts[0].ScoreType = scoring.ScoreReps }, ""},
		{"its part removed", true, nil, func(draft *Draft) { draft.Parts = draft.Parts[1:] }, ""},
		{"its scorer left before the lock of the week", false, ptr(lock1.Add(-time.Second)), func(*Draft) {}, ""},
		{"its scorer left at the lock of the week", false, ptr(lock1), func(*Draft) {}, apperr.CodeWODSessionSeparated},
		{"moved in its week", true, nil, func(draft *Draft) { draft.Day = "2026-03-08" }, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			parts, draft := stored(true), kept()
			parts[0].Counted, parts[0].LatestDeparture, draft.Day = tt.counted, tt.left, "2026-03-09"
			tt.change(&draft)
			if got := code(AdminChangeRefusal(window(t, time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)), storedDay, parts, draft)); got != tt.want {
				t.Errorf("AdminChangeRefusal() = %q, want %q", got, tt.want)
			}
		})
	}
	// From a day out of the challenge (Q7), in no week, a departure ranks nobody.
	parts := stored(true)
	parts[0].Counted, parts[0].LatestDeparture = false, ptr(lock1)
	if got := code(AdminChangeRefusal(window(t, time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)), "2026-03-01", parts, kept())); got != "" {
		t.Errorf("AdminChangeRefusal(from a day out of the challenge) = %q, want accepted", got)
	}
}

// A WOD stored with a format keeps one, its parts all typed or not; one of
// the model before typed WODs may get one (README §5.4).
func TestFormatRemovalRefusal(t *testing.T) {
	for _, tt := range []struct {
		name          string
		stored, draft *string
		want          string
	}{
		{"typed, sent back without a format", ptr(FormatTabata), nil, "format"},
		{"typed, changed to another format", ptr(FormatTabata), ptr(FormatAMRAP), ""},
		{"typed, the same format", ptr(FormatForTime), ptr(FormatForTime), ""},
		{"of the former model, typed", nil, ptr(FormatEMOM), ""},
		{"of the former model, kept so", nil, nil, ""},
	} {
		draft := valid()
		draft.Format = tt.draft
		if got := outcome(FormatRemovalRefusal(tt.stored, draft)); got != tt.want {
			t.Errorf("%s: FormatRemovalRefusal() = %q, want %q", tt.name, got, tt.want)
		}
	}
}
