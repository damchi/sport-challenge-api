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
		{"every invalid field, sorted", lock1, func(d *Draft) { d.Day, d.Description, d.Parts[1].ScoreType = "2026-03-08", "", "" }, "description,parts.1.score_type"},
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

func TestValidateDraftIgnoresTheWeekLock(t *testing.T) { // README §2.12: an admin has no other check
	draft := valid()
	draft.Day = "2026-03-08"
	lock := window(t, time.Time{}).WeekLocksAt(1)
	if _, err := validateDraft(draft, window(t, lock)); err != nil {
		t.Errorf("validateDraft() on a locked week = %v, want nil", err)
	}
}
