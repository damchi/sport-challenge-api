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
	return Draft{
		Day: "2026-03-10", Description: ptr("Fran, then a heavy squat"), Format: FormatForTime, TimeCapSeconds: ptr(600),
		Parts: []PartDraft{{Description: "21-15-9"}, {Description: "Back squat\n5 x 3"}},
	}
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
		{"no description (Q-K)", during, func(d *Draft) { d.Description = nil }, ""},
		{"a description of spaces only", during, func(d *Draft) { d.Description = ptr(" \n") }, "description"},
		{"an empty description", during, func(d *Draft) { d.Description = ptr("") }, "description"},
		{"a part description of a joiner only", during, func(d *Draft) { d.Parts[0].Description = "\u200d" }, "parts.0.description"},
		{"a description of 2000 characters", during, func(d *Draft) { d.Description = ptr(strings.Repeat("a", 2000)) }, ""},
		{"a description of 2001 characters", during, func(d *Draft) { d.Description = ptr(strings.Repeat("a", 2001)) }, "description"},
		{"a description that turns around", during, func(d *Draft) { d.Description = ptr("Fran\u202e") }, "description"},
		{"no part", during, func(d *Draft) { d.Parts = nil }, "parts"},
		{"10 parts", during, func(d *Draft) { d.Parts = slices.Repeat(d.Parts[:1], 10) }, ""},
		{"11 parts", during, func(d *Draft) { d.Parts = slices.Repeat([]PartDraft{{}}, 11) }, "parts"},
		{"a part without description", during, func(d *Draft) { d.Parts[1].Description = "" }, "parts.1.description"},
		{"a part named, trimmed, of a kind, with a coach note", during, func(draft *Draft) {
			draft.Parts[0].Name, draft.Parts[0].Kind, draft.Parts[0].CoachNote = ptr("  Partie A  "), ptr("metcon"), ptr("Scale the thrusters\nto 30 kg")
		}, ""},
		{"a part name of 60 characters", during, func(draft *Draft) { draft.Parts[0].Name = ptr(strings.Repeat("é", 60)) }, ""},
		{"a part name of 60 characters once trimmed", during, func(draft *Draft) { draft.Parts[0].Name = ptr(" " + strings.Repeat("é", 60) + " ") }, ""},
		{"a part name of 61 characters", during, func(draft *Draft) { draft.Parts[0].Name = ptr(strings.Repeat("é", 61)) }, "parts.0.name"},
		{"a blank part name", during, func(draft *Draft) { draft.Parts[1].Name = ptr("  ") }, "parts.1.name"},
		{"a part name on two lines", during, func(draft *Draft) { draft.Parts[0].Name = ptr("Partie\nA") }, "parts.0.name"},
		{"a part name with a hidden character", during, func(draft *Draft) { draft.Parts[0].Name = ptr("Partie A\u200b") }, "parts.0.name"},
		{"each kind of part", during, func(draft *Draft) { draft.Parts[0].Kind, draft.Parts[1].Kind = ptr("strength_skill"), ptr("other") }, ""},
		{"an unknown kind of part", during, func(draft *Draft) { draft.Parts[1].Kind = ptr("cardio") }, "parts.1.kind"},
		{"a coach note of 500 characters", during, func(draft *Draft) { draft.Parts[0].CoachNote = ptr(strings.Repeat("é", 500)) }, ""},
		{"a coach note of 501 characters", during, func(draft *Draft) { draft.Parts[0].CoachNote = ptr(strings.Repeat("é", 501)) }, "parts.0.coach_note"},
		{"a blank coach note", during, func(draft *Draft) { draft.Parts[0].CoachNote = ptr(" \n") }, "parts.0.coach_note"},
		{"a coach note that turns around", during, func(draft *Draft) { draft.Parts[0].CoachNote = ptr("Go\u202e") }, "parts.0.coach_note"},
		{"every invalid field of a part, sorted", during, func(draft *Draft) {
			draft.Parts[0].Description, draft.Parts[0].Name, draft.Parts[0].Kind, draft.Parts[0].CoachNote = "", ptr(""), ptr(""), ptr("")
		}, "parts.0.coach_note,parts.0.description,parts.0.kind,parts.0.name"},
		{"a WOD of each kind, with a coach note (Q-N)", during, func(d *Draft) { d.Kind, d.CoachNote = ptr("strength_skill"), ptr("Scale\nto 30 kg") }, ""},
		{"a WOD of kind metcon", during, func(d *Draft) { d.Kind = ptr("metcon") }, ""},
		{"a WOD of kind other", during, func(d *Draft) { d.Kind = ptr("other") }, ""},
		{"an unknown kind of WOD", during, func(d *Draft) { d.Kind = ptr("cardio") }, "kind"},
		{"a WOD coach note of 500 characters", during, func(d *Draft) { d.CoachNote = ptr(strings.Repeat("é", 500)) }, ""},
		{"a WOD coach note of 501 characters", during, func(d *Draft) { d.CoachNote = ptr(strings.Repeat("é", 501)) }, "coach_note"},
		{"a blank WOD coach note", during, func(d *Draft) { d.CoachNote = ptr(" \n") }, "coach_note"},
		{"a WOD coach note that turns around", during, func(d *Draft) { d.CoachNote = ptr("Go\u202e") }, "coach_note"},
		{"an invalid kind and coach note of the WOD, sorted", during, func(d *Draft) { d.Kind, d.CoachNote = ptr(""), ptr("") }, "coach_note,kind"},
		{"no format: a typed WOD stays typed (README §5.4)", during, func(d *Draft) { d.Format, d.TimeCapSeconds = "", nil }, "format"},
		{"no format on a day of a locked week: validation_failed before week_locked", lock1, func(d *Draft) { d.Day, d.Format, d.TimeCapSeconds = "2026-03-08", "", nil }, "format"},
		{"no format and an invalid part, sorted", during, func(d *Draft) { d.Format, d.TimeCapSeconds, d.Parts[0].Description = "", nil, "" }, "format,parts.0.description"},
		{"every invalid field, sorted", lock1, func(d *Draft) { d.Day, d.Description, d.Parts[1].Description = "2026-03-08", ptr(""), "" }, "description,parts.1.description"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := valid()
			tt.change(&d)
			got, err := Validate(d, window(t, tt.now))
			if outcome(err) != tt.want || (got.Title != nil && *got.Title != strings.TrimSpace(*got.Title)) {
				t.Errorf("Validate() = %v (title %v), want %q, the title trimmed", err, got.Title, tt.want)
			}
			for _, part := range got.Parts {
				if part.Name != nil && *part.Name != strings.TrimSpace(*part.Name) {
					t.Errorf("Validate() part name %q, want it trimmed", *part.Name)
				}
			}
		})
	}
}

// The format of a WOD, its variant, its duration and its time cap (README
// §2.5, Q-A, Q-B, Q-I): each valid combination, each refusal.
func TestValidateFormat(t *testing.T) {
	during := window(t, time.Time{}).WeekLocksAt(1).Add(-time.Second)
	tests := []struct {
		name              string
		format            string
		variant           *string
		duration, timeCap *int
		want              string // "" valid, or the fields of validation_failed
		wantVariant       *string
	}{
		{name: "no format", want: "format"},
		{name: "amrap of 1 min", format: FormatAMRAP, duration: ptr(60)},
		{name: "amrap of 3 h 59 min 59 s, to the second", format: FormatAMRAP, duration: ptr(14399)},
		{name: "amrap of 4 h", format: FormatAMRAP, duration: ptr(14400)},
		{name: "amrap of 0 s", format: FormatAMRAP, duration: ptr(0), want: "duration_seconds"},
		{name: "emom of 30 s, under the minimum", format: FormatEMOM, variant: ptr(VariantMaxReps), duration: ptr(30), want: "duration_seconds"},
		{name: "for time capped at -1", format: FormatForTime, timeCap: ptr(-1), want: "time_cap_seconds"},
		{name: "tabata with the total variant given", format: FormatTabata, variant: ptr(VariantTotal), wantVariant: ptr(VariantTotal)},
		{name: "amrap of 59 s", format: FormatAMRAP, duration: ptr(59), want: "duration_seconds"},
		{name: "amrap over 4 h", format: FormatAMRAP, duration: ptr(14401), want: "duration_seconds"},
		{name: "amrap without a duration", format: FormatAMRAP, want: "duration_seconds"},
		{name: "amrap with a variant", format: FormatAMRAP, variant: ptr(VariantTotal), duration: ptr(600), want: "variant"},
		{name: "amrap with a time cap", format: FormatAMRAP, duration: ptr(600), timeCap: ptr(600), want: "time_cap_seconds"},
		{name: "for time without a time cap", format: FormatForTime},
		{name: "for time capped at 1 s", format: FormatForTime, timeCap: ptr(1)},
		{name: "for time capped at 4 h", format: FormatForTime, timeCap: ptr(14400)},
		{name: "for time capped at 0", format: FormatForTime, timeCap: ptr(0), want: "time_cap_seconds"},
		{name: "for time capped over 4 h", format: FormatForTime, timeCap: ptr(14401), want: "time_cap_seconds"},
		{name: "for time with a duration", format: FormatForTime, duration: ptr(600), want: "duration_seconds"},
		{name: "for time with a variant", format: FormatForTime, variant: ptr(VariantMaxReps), want: "variant"},
		{name: "emom max reps of 1 min", format: FormatEMOM, variant: ptr(VariantMaxReps), duration: ptr(60)},
		{name: "emom death by of 240 min", format: FormatEMOM, variant: ptr(VariantDeathBy), duration: ptr(14400)},
		{name: "emom cumulative time", format: FormatEMOM, variant: ptr(VariantCumulativeTime), duration: ptr(720)},
		{name: "emom of 12 min 30 s", format: FormatEMOM, variant: ptr(VariantMaxReps), duration: ptr(750), want: "duration_seconds"},
		{name: "emom of 241 min", format: FormatEMOM, variant: ptr(VariantMaxReps), duration: ptr(14460), want: "duration_seconds"},
		{name: "emom without a duration", format: FormatEMOM, variant: ptr(VariantMaxReps), want: "duration_seconds"},
		{name: "emom without a variant", format: FormatEMOM, duration: ptr(720), want: "variant"},
		{name: "emom with a tabata variant", format: FormatEMOM, variant: ptr(VariantTotal), duration: ptr(720), want: "variant"},
		{name: "emom with a time cap", format: FormatEMOM, variant: ptr(VariantMaxReps), duration: ptr(720), timeCap: ptr(600), want: "time_cap_seconds"},
		{name: "tabata without a variant: total", format: FormatTabata, wantVariant: ptr(VariantTotal)},
		{name: "tabata lowest interval", format: FormatTabata, variant: ptr(VariantLowestInterval), wantVariant: ptr(VariantLowestInterval)},
		{name: "tabata with an emom variant", format: FormatTabata, variant: ptr(VariantDeathBy), want: "variant"},
		{name: "tabata with a duration", format: FormatTabata, duration: ptr(240), want: "duration_seconds"},
		{name: "tabata with a time cap", format: FormatTabata, timeCap: ptr(600), want: "time_cap_seconds"},
		{name: "empty variant", format: FormatEMOM, variant: ptr(""), duration: ptr(720), want: "variant"},
		{name: "emom of 0 s", format: FormatEMOM, variant: ptr(VariantMaxReps), duration: ptr(0), want: "duration_seconds"},
		{name: "tabata of an unknown variant", format: FormatTabata, variant: ptr("ladder"), want: "variant"},
		{name: "unknown format", format: "chipper", variant: ptr(VariantTotal), duration: ptr(600), want: "format"},
		{name: "unknown variant", format: FormatEMOM, variant: ptr("ladder"), duration: ptr(720), want: "variant"},
		{name: "a variant, a duration and a time cap without a format: not judged", variant: ptr(VariantTotal), duration: ptr(600), timeCap: ptr(600), want: "format"},
		{name: "every invalid field, sorted", format: FormatAMRAP, variant: ptr(VariantTotal), timeCap: ptr(600), want: "duration_seconds,time_cap_seconds,variant"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			draft := valid()
			draft.Format, draft.Variant, draft.DurationSeconds, draft.TimeCapSeconds = tt.format, tt.variant, tt.duration, tt.timeCap
			got, err := Validate(draft, window(t, during))
			if outcome(err) != tt.want {
				t.Fatalf("Validate() = %v, want %q", err, tt.want)
			}
			if err == nil && tt.wantVariant != nil && valueOf(got.Variant) != *tt.wantVariant {
				t.Errorf("Validate() variant = %v, want %s", got.Variant, *tt.wantVariant)
			}
		})
	}
}

// Each format and variant counts in one of three ways (README §2.3, Q-C).
func TestScoring(t *testing.T) {
	tests := []struct {
		format, variant, want string
	}{
		{FormatAMRAP, "", scoring.ScoreRoundsReps},
		{FormatForTime, "", scoring.ScoreTime},
		{FormatEMOM, VariantMaxReps, scoring.ScoreReps},
		{FormatEMOM, VariantDeathBy, scoring.ScoreRoundsReps},
		{FormatEMOM, VariantCumulativeTime, scoring.ScoreTime},
		{FormatTabata, VariantTotal, scoring.ScoreReps},
		{FormatTabata, VariantLowestInterval, scoring.ScoreReps},
		{"", "", ""},
		{FormatEMOM, "", ""},
		{FormatEMOM, "ladder", ""},
		{FormatTabata, VariantMaxReps, ""},
		{FormatAMRAP, VariantTotal, ""},
	}
	for _, tt := range tests {
		if got := Scoring(tt.format, tt.variant); got != tt.want {
			t.Errorf("Scoring(%q, %q) = %q, want %q", tt.format, tt.variant, got, tt.want)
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
