package wod

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
	_ "time/tzdata" // the tests do not depend on the machine's zones

	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/scoring"
)

func ptr[T any](v T) *T { return &v }

// window is a challenge of 2 weeks from Monday 2026-03-02 in Toronto: week 1
// crosses the time change of Sunday 2026-03-08 and locks on Monday 2026-03-09
// at 7 am, EDT.
func window(t *testing.T, now time.Time) scoring.Window {
	loc, err := time.LoadLocation("America/Toronto")
	if err != nil {
		t.Fatal(err)
	}
	return scoring.Window{Start: scoring.StartOfDay(2026, 3, 2, loc), End: scoring.StartOfDay(2026, 3, 16, loc), Location: loc, Now: now}
}

// outcome is what Validate answers: "" when valid, week_locked, or the
// fields of validation_failed.
func outcome(err error) string {
	var e *apperr.Error
	switch {
	case err == nil:
		return ""
	case errors.As(err, &e) && e.Code == apperr.CodeValidationFailed:
		return e.Params[apperr.FieldsParam]
	}
	return err.Error()
}

func valid() Draft {
	return Draft{Day: "2026-03-10", Description: "Fran, then a heavy squat", Parts: []PartDraft{
		{Description: "21-15-9", ScoreType: scoring.ScoreTime, TimeCapSeconds: ptr(600)},
		{Description: "Back squat\n5 x 3", ScoreType: scoring.ScoreLoad, LoadUnit: ptr("kg")},
	}}
}

func TestValidate(t *testing.T) {
	lock1 := window(t, time.Time{}).WeekLocksAt(1)
	during := lock1.Add(-time.Second)
	// A part without a score type (Q-B, Q-E): for time, or of a fixed duration.
	forTime := func(timeCap, targetReps *int) PartDraft {
		return PartDraft{Description: "100 back squats", TimeCapSeconds: timeCap, TargetReps: targetReps}
	}
	fixed := func(duration *int, repsCounted bool) PartDraft {
		return PartDraft{Description: "AMRAP", FixedDurationSeconds: duration, RepsCounted: repsCounted}
	}
	tests := []struct {
		name   string
		now    time.Time
		change func(*Draft)
		want   string // "" valid, the fields of validation_failed, or week_locked
	}{
		{"valid", during, func(*Draft) {}, ""},
		{"before the challenge starts (Q7)", time.Date(2026, 2, 20, 12, 0, 0, 0, time.UTC), func(d *Draft) { d.Day = "2026-03-02" }, ""},
		{"first day", during, func(d *Draft) { d.Day = "2026-03-02" }, ""},
		{"last day", during, func(d *Draft) { d.Day = "2026-03-15" }, ""},
		{"the day before the challenge", during, func(d *Draft) { d.Day = "2026-03-01" }, "day"},
		{"the day after the challenge", during, func(d *Draft) { d.Day = "2026-03-16" }, "day"},
		{"not a date", during, func(d *Draft) { d.Day = "2026-02-30" }, "day"},
		{"last day of week 1, the second before its lock", during, func(d *Draft) { d.Day = "2026-03-08" }, ""},
		{"last day of week 1, at its lock", lock1, func(d *Draft) { d.Day = "2026-03-08" }, "week_locked"},
		{"first day of week 2, at the lock of week 1", lock1, func(d *Draft) { d.Day = "2026-03-09" }, ""},
		{"a title, trimmed", during, func(d *Draft) { d.Title = ptr("  Fran  ") }, ""},
		{"a title of 80 characters", during, func(d *Draft) { d.Title = ptr(strings.Repeat("é", 80)) }, ""},
		{"a title of 81 characters", during, func(d *Draft) { d.Title = ptr(strings.Repeat("é", 81)) }, "title"},
		{"a blank title", during, func(d *Draft) { d.Title = ptr("   ") }, "title"},
		{"a title of joiners only, which shows empty", during, func(d *Draft) { d.Title = ptr("\u200d\u200d") }, "title"},
		{"a title with a hidden character", during, func(d *Draft) { d.Title = ptr("Fran\u200b") }, "title"},
		{"no description", during, func(d *Draft) { d.Description = " \n" }, "description"},
		{"a part description of a joiner only", during, func(d *Draft) { d.Parts[0].Description = "\u200d" }, "parts.0.description"},
		{"a description of 2000 characters", during, func(d *Draft) { d.Description = strings.Repeat("a", 2000) }, ""},
		{"a description of 2001 characters", during, func(d *Draft) { d.Description = strings.Repeat("a", 2001) }, "description"},
		{"a description that turns around", during, func(d *Draft) { d.Description = "Fran\u202e" }, "description"},
		{"no part", during, func(d *Draft) { d.Parts = nil }, "parts"},
		{"10 parts", during, func(d *Draft) { d.Parts = slices.Repeat(d.Parts[:1], 10) }, ""},
		{"11 parts", during, func(d *Draft) { d.Parts = slices.Repeat([]PartDraft{{}}, 11) }, "parts"},
		{"a part without description", during, func(d *Draft) { d.Parts[1].Description = "" }, "parts.1.description"},
		{"an unknown score type", during, func(d *Draft) { d.Parts[0].ScoreType = "weight" }, "parts.0.score_type"},
		{"a time cap of 4 h", during, func(d *Draft) { d.Parts[0].TimeCapSeconds = ptr(14400) }, ""},
		{"a time cap over 4 h", during, func(d *Draft) { d.Parts[0].TimeCapSeconds = ptr(14401) }, "parts.0.time_cap_seconds"},
		{"a time cap of 0", during, func(d *Draft) { d.Parts[0].TimeCapSeconds = ptr(0) }, "parts.0.time_cap_seconds"},
		{"a time cap on a part for reps", during, func(d *Draft) {
			d.Parts[1] = PartDraft{Description: "Max reps", ScoreType: scoring.ScoreReps, TimeCapSeconds: ptr(60)}
		}, "parts.1.time_cap_seconds"},
		{"a load in lbs", during, func(d *Draft) { d.Parts[1].LoadUnit = ptr("lbs") }, ""},
		{"a load without unit", during, func(d *Draft) { d.Parts[1].LoadUnit = nil }, "parts.1.load_unit"},
		{"a load in grams", during, func(d *Draft) { d.Parts[1].LoadUnit = ptr("g") }, "parts.1.load_unit"},
		{"a unit on a part for time", during, func(d *Draft) { d.Parts[0].LoadUnit = ptr("kg") }, "parts.0.load_unit"},
		{"a part for time", during, func(d *Draft) { d.Parts[0] = forTime(nil, nil) }, ""},
		{"a part for time capped at 1 s, 1 rep to do", during, func(d *Draft) { d.Parts[0] = forTime(ptr(1), ptr(1)) }, ""},
		{"a part for time capped at 4 h, 10 000 reps to do", during, func(d *Draft) { d.Parts[0] = forTime(ptr(14400), ptr(10000)) }, ""},
		{"a part for time capped over 4 h", during, func(d *Draft) { d.Parts[0] = forTime(ptr(14401), ptr(100)) }, "parts.0.time_cap_seconds"},
		{"a part for time capped at 0", during, func(d *Draft) { d.Parts[0] = forTime(ptr(0), ptr(100)) }, "parts.0.time_cap_seconds"},
		{"no rep to do", during, func(d *Draft) { d.Parts[0] = forTime(ptr(480), ptr(0)) }, "parts.0.target_reps"},
		{"10 001 reps to do", during, func(d *Draft) { d.Parts[0] = forTime(ptr(480), ptr(10001)) }, "parts.0.target_reps"},
		{"a cap without reps to do", during, func(d *Draft) { d.Parts[0] = forTime(ptr(480), nil) }, "parts.0.target_reps"},
		{"reps to do without a cap", during, func(d *Draft) { d.Parts[0] = forTime(nil, ptr(100)) }, "parts.0.target_reps"},
		{"a fixed duration of 1 s, its reps counted", during, func(d *Draft) { d.Parts[0] = fixed(ptr(1), true) }, ""},
		{"a fixed duration of 4 h, its reps not counted", during, func(d *Draft) { d.Parts[0] = fixed(ptr(14400), false) }, ""},
		{"a fixed duration over 4 h", during, func(d *Draft) { d.Parts[0] = fixed(ptr(14401), true) }, "parts.0.fixed_duration_seconds"},
		{"a fixed duration of 0", during, func(d *Draft) { d.Parts[0] = fixed(ptr(0), false) }, "parts.0.fixed_duration_seconds"},
		{"reps counted without a fixed duration", during, func(d *Draft) { d.Parts[0] = fixed(nil, true) }, "parts.0.reps_counted"},
		{"a cap on a part of a fixed duration", during, func(d *Draft) { d.Parts[0] = fixed(ptr(900), true); d.Parts[0].TimeCapSeconds = ptr(480) }, "parts.0.time_cap_seconds"},
		{"a unit on a part without a score type", during, func(d *Draft) { d.Parts[0] = forTime(nil, nil); d.Parts[0].LoadUnit = ptr("kg") }, "parts.0.load_unit"},
		{"a fixed duration with a score type", during, func(d *Draft) { d.Parts[1].FixedDurationSeconds = ptr(900) }, "parts.1.fixed_duration_seconds"},
		{"reps counted with a score type", during, func(d *Draft) { d.Parts[1].RepsCounted = true }, "parts.1.reps_counted"},
		{"reps to do on a part scored for time", during, func(d *Draft) { d.Parts[0].TargetReps = ptr(100) }, "parts.0.target_reps"},
		{"reps to do on a part of a fixed duration", during, func(d *Draft) { d.Parts[0] = fixed(ptr(900), true); d.Parts[0].TargetReps = ptr(100) }, "parts.0.target_reps"},
		{"a cap and reps to do on a part of a fixed duration", during, func(d *Draft) {
			d.Parts[0] = fixed(ptr(900), true)
			d.Parts[0].TimeCapSeconds, d.Parts[0].TargetReps = ptr(480), ptr(100)
		}, "parts.0.target_reps,parts.0.time_cap_seconds"},
		{"an unknown score type hides the fields of the new mode", during, func(d *Draft) { d.Parts[0] = fixed(ptr(0), true); d.Parts[0].ScoreType = "weight" }, "parts.0.score_type"},
		{"every invalid field, sorted", lock1, func(d *Draft) { d.Day, d.Description, d.Parts[1].ScoreType = "2026-03-08", "", "weight" }, "description,parts.1.score_type"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := valid()
			tt.change(&d)
			got, err := Validate(d, window(t, tt.now))
			if outcome(err) != tt.want || (got.Title != nil && *got.Title != strings.TrimSpace(*got.Title)) {
				t.Errorf("Validate() = %v (title %v), want %q, the title trimmed", err, got.Title, tt.want)
			}
		})
	}
}

func TestRepsCounted(t *testing.T) {
	for _, tt := range []struct {
		name          string
		sent          *bool
		fixedDuration *int
		want          bool
	}{
		{"not sent, a fixed duration: checked by default (Q-B)", nil, ptr(600), true},
		{"not sent, a part for time", nil, nil, false},
		{"unchecked with a fixed duration", ptr(false), ptr(600), false},
		{"checked without a fixed duration, refused later by invalidPart", ptr(true), nil, true},
	} {
		if got := repsCounted(tt.sent, tt.fixedDuration); got != tt.want {
			t.Errorf("%s: repsCounted() = %t, want %t", tt.name, got, tt.want)
		}
	}
}

// A creator adds a WOD for today or a later day only, the local day of the
// challenge (README §2.5); a locked week still answers week_locked.
func TestValidateNew(t *testing.T) {
	inZone := func(name string, now time.Time) scoring.Window {
		t.Helper()
		location, err := time.LoadLocation(name)
		if err != nil {
			t.Fatal(err)
		}
		return scoring.Window{Start: scoring.StartOfDay(2026, 3, 2, location), End: scoring.StartOfDay(2026, 3, 16, location), Location: location, Now: now}
	}
	at := func(day, hour, minute, second int) time.Time {
		return time.Date(2026, 3, day, hour, minute, second, 0, time.UTC)
	}
	for _, tt := range []struct {
		name, zone string
		now        time.Time
		day, want  string
	}{
		{"yesterday", "America/Toronto", at(5, 17, 0, 0), "2026-03-04", "day"},
		{"today", "America/Toronto", at(5, 17, 0, 0), "2026-03-05", ""},
		{"tomorrow", "America/Toronto", at(5, 17, 0, 0), "2026-03-06", ""},
		{"the last second of the day, behind UTC", "America/Toronto", at(6, 4, 59, 59), "2026-03-05", ""},
		{"midnight, behind UTC", "America/Toronto", at(6, 5, 0, 0), "2026-03-05", "day"},
		{"the last second of the day, ahead of UTC", "Pacific/Auckland", at(5, 10, 59, 59), "2026-03-05", ""},
		{"midnight, ahead of UTC", "Pacific/Auckland", at(5, 11, 0, 0), "2026-03-05", "day"},
		{"the last second of the day of the time change", "America/Toronto", at(9, 3, 59, 59), "2026-03-08", ""},
		{"midnight after the time change, its week not locked", "America/Toronto", at(9, 4, 0, 0), "2026-03-08", "day"},
		{"its week locked", "America/Toronto", at(9, 11, 0, 0), "2026-03-08", "week_locked"},
		{"before the challenge starts (Q7)", "America/Toronto", time.Date(2026, 2, 20, 12, 0, 0, 0, time.UTC), "2026-03-02", ""},
	} {
		draft := valid()
		draft.Day = tt.day
		if _, err := ValidateNew(draft, inZone(tt.zone, tt.now)); outcome(err) != tt.want {
			t.Errorf("%s: ValidateNew() = %v, want %q", tt.name, err, tt.want)
		}
	}
}

// The day of the time change of November lasts 25 hours in Toronto.
func TestPastDayLongDay(t *testing.T) {
	lastSecond := time.Date(2026, 11, 2, 4, 59, 59, 0, time.UTC)
	if pastDay(window(t, lastSecond), "2026-11-01") || !pastDay(window(t, lastSecond.Add(time.Second)), "2026-11-01") {
		t.Error("2026-11-01 is past at the midnight that ends it, EST, not before")
	}
}

func TestValidateDraftIgnoresTheWeekLock(t *testing.T) { // README §2.12: an admin has no other check
	draft := valid()
	draft.Day = "2026-03-08"
	lock := window(t, time.Time{}).WeekLocksAt(1)
	if _, err := validateDraft(draft, window(t, lock)); err != nil {
		t.Errorf("validateDraft() on a locked week = %v, want nil", err)
	}
}
