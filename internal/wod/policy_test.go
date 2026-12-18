package wod

import (
	"errors"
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
			d.Day, d.Format, d.TimeCapSeconds = "2026-03-11", FormatTabata, nil
		}, ""},
		{"a result counted: the title, description and coach note (Q-H, Q-N)", true, false, func(d *Draft) {
			d.Title, d.Description, d.CoachNote = ptr("Fran"), ptr("21-15-9 thrusters"), ptr("Build to a heavy triple")
		}, ""},
		{"its week locked, a result counted: not the coach note", true, true, func(d *Draft) { d.CoachNote = ptr("Unbroken") }, apperr.CodeWeekLocked},
		{"a result counted: not moved to another week", true, false, func(d *Draft) { d.Day = "2026-03-10" }, apperr.CodeWODScored},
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
			draft := valid()
			draft.Day = storedDay
			tt.change(&draft)
			if got := code(ChangeRefusal(window(t, now), counted(tt.resultCounted), draft)); got != tt.want {
				t.Errorf("ChangeRefusal() = %q, want %q", got, tt.want)
			}
		})
	}
	// Moved from an open week into a locked one, even if not validated.
	draft := valid()
	draft.Day = storedDay
	if got := code(ChangeRefusal(window(t, lock1), StoredWOD{Day: "2026-03-10"}, draft)); got != apperr.CodeWeekLocked {
		t.Errorf("into a locked week: ChangeRefusal() = %q, want week_locked", got)
	}
}

// Once a result counts, its creator no longer changes the format, variant, duration or time cap
// of a WOD; its texts still change, and a result no longer counting locks nothing (Q-H).
func TestChangeRefusalOnResults(t *testing.T) {
	lock1 := window(t, time.Time{}).WeekLocksAt(1)
	during := time.Date(2026, 3, 5, 17, 0, 0, 0, time.UTC)
	emom := StoredWOD{Day: storedDay, Format: FormatEMOM, Variant: ptr(VariantMaxReps), DurationSeconds: ptr(600)}
	forTime := StoredWOD{Day: storedDay, Format: FormatForTime, TimeCapSeconds: ptr(600)}
	maxKg := StoredWOD{Day: storedDay, Format: FormatMax, MaxUnit: ptr("kg")}
	timedMax := StoredWOD{Day: storedDay, Format: FormatMax, MaxUnit: ptr("kg"), DurationSeconds: ptr(600)}
	// sets is a fresh copy of the exercises of a WOD, each change its own.
	sets := func() []Part {
		return []Part{{Rounds: ptr(3), Exercises: []Exercise{
			{Code: ptr("back_squat"), Unit: "reps", Quantity: &Quantity{Men: 10}, Load: &Measure{Men: 135, Unit: "lbs"}, Scaled: &Scaled{Load: &Measure{Men: 95, Unit: "lbs"}}},
			{Code: ptr("box_jump"), Unit: "reps", Quantity: &Quantity{Men: 15}},
		}}}
	}
	withSets := StoredWOD{Day: storedDay, Format: FormatForTime, Parts: sets()}
	withHeight := StoredWOD{Day: storedDay, Format: FormatForTime, Parts: []Part{{Exercises: []Exercise{{Code: ptr("box_jump"), Unit: "reps", Height: &Measure{Men: 24, Unit: "in"}}}}}}
	withScheme := StoredWOD{Day: storedDay, Format: FormatForTime, Parts: []Part{{Rounds: ptr(3), RepsScheme: []int{21, 15, 9}, Exercises: []Exercise{{Code: ptr("thruster"), Unit: "reps"}}}}}
	deadlift := StoredWOD{Day: storedDay, Format: FormatMax, MaxUnit: ptr("lbs"), Parts: []Part{{Rounds: ptr(5), Exercises: []Exercise{{Code: ptr("deadlift"), Unit: "reps"}}}}, StartIntervalSeconds: ptr(120)}
	changed := func(change func(parts []Part) []Part) func(*Draft) {
		return func(draft *Draft) { draft.Parts = change(sets()) }
	}
	for _, tt := range []struct {
		name   string
		stored StoredWOD
		change func(*Draft)
		want   apperr.Code
	}{
		{"the title and the texts", emom, func(draft *Draft) {
			draft.Title, draft.Description = ptr("Fran"), ptr("15 burpees")
		}, ""},
		{"moved within its week", emom, func(draft *Draft) { draft.Day = "2026-03-08" }, ""},
		{"another format", emom, func(draft *Draft) { draft.Format, draft.Variant = FormatAMRAP, nil }, apperr.CodeWODScored},
		{"another variant", emom, func(draft *Draft) { draft.Variant = ptr(VariantDeathBy) }, apperr.CodeWODScored},
		{"another duration", emom, func(draft *Draft) { draft.DurationSeconds = ptr(720) }, apperr.CodeWODScored},
		{"another time cap", forTime, func(draft *Draft) { draft.TimeCapSeconds = ptr(900) }, apperr.CodeWODScored},
		{"the time cap removed", forTime, func(draft *Draft) { draft.TimeCapSeconds = nil }, apperr.CodeWODScored},
		{"moved to another week", emom, func(draft *Draft) { draft.Day = "2026-03-10" }, apperr.CodeWODScored},
		{"another unit", maxKg, func(draft *Draft) { draft.MaxUnit = ptr("lbs") }, apperr.CodeWODScored},
		{"a time given added to a max (Q-Y)", maxKg, func(draft *Draft) { draft.DurationSeconds = ptr(600) }, apperr.CodeWODScored},
		{"another time given of a max", timedMax, func(draft *Draft) { draft.DurationSeconds = ptr(720) }, apperr.CodeWODScored},
		{"the time given of a max removed", timedMax, func(draft *Draft) { draft.DurationSeconds = nil }, apperr.CodeWODScored},
		// Its exercises (Q-AI).
		{"the same exercises sent again", withSets, changed(func(parts []Part) []Part { return parts }), ""},
		{"the title, its exercises kept", withSets, func(draft *Draft) { draft.Title = ptr("Squats") }, ""},
		{"another exercise", withSets, changed(func(parts []Part) []Part { parts[0].Exercises[1].Code = ptr("toes_to_bar"); return parts }), apperr.CodeWODScored},
		{"its exercises in another order", withSets, changed(func(parts []Part) []Part {
			parts[0].Exercises[0], parts[0].Exercises[1] = parts[0].Exercises[1], parts[0].Exercises[0]
			return parts
		}), apperr.CodeWODScored},
		{"another quantity", withSets, changed(func(parts []Part) []Part { parts[0].Exercises[1].Quantity.Men = 20; return parts }), apperr.CodeWODScored},
		{"another load", withSets, changed(func(parts []Part) []Part { parts[0].Exercises[0].Load.Men = 155; return parts }), apperr.CodeWODScored},
		{"another scaled version", withSets, changed(func(parts []Part) []Part {
			parts[0].Exercises[0].Scaled = &Scaled{Name: ptr("Air squats")}
			return parts
		}), apperr.CodeWODScored},
		{"a height added", withSets, changed(func(parts []Part) []Part { parts[0].Exercises[1].Height = &Measure{Men: 24, Unit: "in"}; return parts }), apperr.CodeWODScored},
		{"another height", withHeight, func(draft *Draft) {
			draft.Parts = []Part{{Exercises: []Exercise{{Code: ptr("box_jump"), Unit: "reps", Height: &Measure{Men: 30, Unit: "in"}}}}}
		}, apperr.CodeWODScored},
		{"the height unit", withHeight, func(draft *Draft) {
			draft.Parts = []Part{{Exercises: []Exercise{{Code: ptr("box_jump"), Unit: "reps", Height: &Measure{Men: 24, Unit: "cm"}}}}}
		}, apperr.CodeWODScored},
		{"a women quantity added", withSets, changed(func(parts []Part) []Part { parts[0].Exercises[0].Quantity.Women = ptr(8); return parts }), apperr.CodeWODScored},
		{"a women load added", withSets, changed(func(parts []Part) []Part { parts[0].Exercises[0].Load.Women = ptr(95.0); return parts }), apperr.CodeWODScored},
		{"another scaled quantity", withSets, changed(func(parts []Part) []Part {
			parts[0].Exercises[0].Scaled.Quantity = &Quantity{Men: 5}
			return parts
		}), apperr.CodeWODScored},
		{"the scaled version removed", withSets, changed(func(parts []Part) []Part { parts[0].Exercises[0].Scaled = nil; return parts }), apperr.CodeWODScored},
		{"another reps scheme", withScheme, func(draft *Draft) {
			draft.Parts = []Part{{Rounds: ptr(3), RepsScheme: []int{21, 15, 10}, Exercises: []Exercise{{Code: ptr("thruster"), Unit: "reps"}}}}
		}, apperr.CodeWODScored},
		{"the reps scheme removed", withScheme, func(draft *Draft) {
			draft.Parts = []Part{{Rounds: ptr(3), Exercises: []Exercise{{Code: ptr("thruster"), Unit: "reps"}}}}
		}, apperr.CodeWODScored},
		{"the same reps scheme sent again", withScheme, func(draft *Draft) {
			draft.Parts = []Part{{Rounds: ptr(3), RepsScheme: []int{21, 15, 9}, Exercises: []Exercise{{Code: ptr("thruster"), Unit: "reps"}}}}
		}, ""},
		{"another number of sets", withSets, changed(func(parts []Part) []Part { parts[0].Rounds = ptr(4); return parts }), apperr.CodeWODScored},
		{"a part added", withSets, changed(func(parts []Part) []Part { return append(parts, parts[0]) }), apperr.CodeWODScored},
		{"its exercises removed", withSets, func(draft *Draft) { draft.Parts = nil }, apperr.CodeWODScored},
		{"exercises added", forTime, func(draft *Draft) { draft.Parts = sets() }, apperr.CodeWODScored},
		{"another start interval", deadlift, func(draft *Draft) { draft.StartIntervalSeconds = ptr(180) }, apperr.CodeWODScored},
		{"the start interval removed", deadlift, func(draft *Draft) { draft.StartIntervalSeconds = nil }, apperr.CodeWODScored},
		{"a start interval added to a for time of sets (Q-AG)", withSets, func(draft *Draft) { draft.StartIntervalSeconds = ptr(210) }, apperr.CodeWODScored},
	} {
		t.Run(tt.name, func(t *testing.T) {
			for _, counted := range []bool{true, false} {
				stored := tt.stored
				stored.ResultCounted = counted
				draft := Draft{
					Day: storedDay, Description: ptr("10 burpees"), Format: stored.Format, Variant: stored.Variant, DurationSeconds: stored.DurationSeconds, TimeCapSeconds: stored.TimeCapSeconds,
					MaxUnit: stored.MaxUnit, Parts: []Part(stored.Parts), StartIntervalSeconds: stored.StartIntervalSeconds,
				}
				tt.change(&draft)
				want := map[bool]apperr.Code{true: tt.want}[counted] // none counts: everything changes
				if got := code(ChangeRefusal(window(t, during), stored, draft)); got != want {
					t.Errorf("result counted %v: ChangeRefusal() = %q, want %q", counted, got, want)
				}
				if got := code(ChangeRefusal(window(t, lock1), stored, draft)); got != apperr.CodeWeekLocked {
					t.Errorf("result counted %v, its week locked: ChangeRefusal() = %q, want week_locked", counted, got)
				}
			}
		})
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
		draft := valid()
		draft.Day, draft.Title = tt.day, ptr("Fran")
		err := ChangeRefusal(window(t, now), counted(tt.resultCounted), draft)
		if got := code(err); got != tt.want || got == apperr.CodeValidationFailed && outcome(err) != "day" {
			t.Errorf("%s: ChangeRefusal() = %v, want %q", tt.name, err, tt.want)
		}
	}
	// A result counted on Monday 9 March before week 1 locks: another week comes first.
	draft := valid()
	draft.Day = "2026-03-08"
	monday := window(t, time.Time{}).WeekLocksAt(1).Add(-time.Second)
	if got := code(ChangeRefusal(window(t, monday), StoredWOD{Day: "2026-03-09", ResultCounted: true}, draft)); got != apperr.CodeWODScored {
		t.Errorf("a result counted, moved to a past day of another week: ChangeRefusal() = %q, want wod_scored", got)
	}
	draft = valid() // the week lock comes before the past day
	draft.Day = "2026-03-03"
	if got := code(ChangeRefusal(window(t, now.AddDate(0, 0, 5)), StoredWOD{Day: storedDay}, draft)); got != apperr.CodeWeekLocked {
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
		challengeWindow, draft := window(t, tt.now), valid()
		draft.Day = tt.day
		if got := code(DeleteRefusal(challengeWindow, StoredWOD{Day: tt.day})); got != tt.want {
			t.Errorf("%s: DeleteRefusal() = %q, want %q", tt.name, got, tt.want)
		}
		if got := code(ChangeRefusal(challengeWindow, StoredWOD{Day: tt.day}, draft)); got != tt.want {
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

// An admin changes anything of a WOD at any time (README §2.12).
func TestAdminChangeRefusal(t *testing.T) {
	for _, tt := range []struct {
		name   string
		change func(*Draft)
		want   apperr.Code
	}{
		{"the texts, another week, format and time cap", func(d *Draft) {
			d.Title, d.Day, d.Format, d.TimeCapSeconds = ptr("Fran"), "2026-03-09", FormatTabata, nil
		}, ""},
		{"the description and coach note", func(d *Draft) { d.Description, d.CoachNote = ptr("Fran"), ptr("Unbroken") }, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			draft := valid()
			draft.Day = storedDay
			tt.change(&draft)
			if got := code(AdminChangeRefusal(window(t, time.Time{}), StoredWOD{}, draft)); got != tt.want {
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
	maxKg := StoredWOD{Format: FormatMax, MaxUnit: ptr("kg")}
	// 5 sets for time, every 3 min 30 (Q-AG), and without a start interval.
	sets := StoredWOD{Format: FormatForTime, Parts: Parts{{Rounds: ptr(5)}}, StartIntervalSeconds: ptr(210)}
	unstarted := StoredWOD{Format: FormatForTime, Parts: Parts{{Rounds: ptr(5)}}}
	setTimes := ResultDraft{SetTimes: SetTimes{ptr(200), ptr(205), nil, ptr(190), nil}}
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
		{"another unit", maxKg, []ResultDraft{{}}, func(changed *Draft) { changed.MaxUnit = ptr("cm") }, apperr.CodeWODScored},
		{"another unit, no result counted", maxKg, nil, func(changed *Draft) { changed.MaxUnit = ptr("cm") }, ""},
		{"a time given added to a max (Q-Y)", maxKg, []ResultDraft{{MaxValue: ptr(100.0)}}, func(changed *Draft) { changed.DurationSeconds = ptr(600) }, ""},
		{"another time given of a max", StoredWOD{Format: FormatMax, MaxUnit: ptr("kg"), DurationSeconds: ptr(600)}, []ResultDraft{{MaxValue: ptr(100.0)}}, func(changed *Draft) { changed.DurationSeconds = ptr(60) }, ""},
		{"the time given of a max removed", StoredWOD{Format: FormatMax, MaxUnit: ptr("kg"), DurationSeconds: ptr(600)}, []ResultDraft{{MaxValue: ptr(100.0)}}, func(changed *Draft) { changed.DurationSeconds = nil }, ""},
		{"a duration at the minutes done", deathBy, []ResultDraft{{Rounds: ptr(10), Reps: ptr(3)}}, func(changed *Draft) { changed.DurationSeconds = ptr(600) }, ""},
		{"the start interval removed, set times", sets, []ResultDraft{setTimes}, func(changed *Draft) { changed.StartIntervalSeconds = nil }, apperr.CodeWODScored},
		{"a start interval added, a time", unstarted, []ResultDraft{{TimeSeconds: ptr(900)}}, func(changed *Draft) { changed.StartIntervalSeconds = ptr(210) }, apperr.CodeWODScored},
		{"a start interval under a set time", sets, []ResultDraft{setTimes}, func(changed *Draft) { changed.StartIntervalSeconds = ptr(204) }, apperr.CodeWODScored},
		{"a start interval at the longest set time", sets, []ResultDraft{setTimes}, func(changed *Draft) { changed.StartIntervalSeconds = ptr(205) }, ""},
		{"another number of sets, set times", sets, []ResultDraft{setTimes}, func(changed *Draft) { changed.Parts = []Part{{Rounds: ptr(6)}} }, apperr.CodeWODScored},
		{"the start interval removed, no result counted", sets, nil, func(changed *Draft) { changed.StartIntervalSeconds = nil }, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			for _, result := range tt.results {
				tt.stored.CountedResults = append(tt.stored.CountedResults, CountedResult{ResultDraft: result, StartedAt: storedSession})
			}
			tt.stored.Day = storedDay
			draft := valid()
			draft.Day = storedDay
			draft.Format, draft.Variant, draft.DurationSeconds, draft.TimeCapSeconds, draft.MaxUnit = tt.stored.Format, tt.stored.Variant, tt.stored.DurationSeconds, tt.stored.TimeCapSeconds, tt.stored.MaxUnit
			draft.Parts, draft.StartIntervalSeconds = tt.stored.Parts, tt.stored.StartIntervalSeconds
			tt.change(&draft)
			if got := code(AdminChangeRefusal(window(t, time.Time{}), tt.stored, draft)); got != tt.want {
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
			draft := valid()
			draft.Day = tt.day
			if got := code(AdminChangeRefusal(window(t, time.Time{}), storedWOD, draft)); got != tt.want {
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
	draft := valid()
	draft.Day = "2026-03-10"
	draft.Format, draft.TimeCapSeconds = FormatAMRAP, nil
	if got := code(AdminChangeRefusal(window(t, time.Time{}), storedWOD, draft)); got != apperr.CodeWODSessionSeparated {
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
