// Package wod manages the WODs of a CrossFit challenge (README §2.5).
package wod

import (
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/platform/textx"
	"github.com/damchi/sport-challenge-api/internal/scoring"
)

// Limits of README §2.5.
const (
	maxTitle       = 80
	maxDescription = 2000
	maxParts       = 10
	maxTimeCap     = 4 * 60 * 60 // seconds
)

// Draft is a WOD as a creator describes it: a local day of the challenge
// (YYYY-MM-DD), an optional title (nil without one), and its parts.
type Draft struct {
	Day         string
	Title       *string
	Description string
	Parts       []PartDraft
}

// PartDraft is a part of a WOD. TimeCapSeconds is optional, for a part for
// time only; LoadUnit, "kg" or "lbs", is set for a part for load only. ID is
// that of the stored part, for a change only (matchParts), empty for a new one.
type PartDraft struct {
	ID             string
	Description    string
	ScoreType      string
	TimeCapSeconds *int
	LoadUnit       *string
	// Without a score type (""), a part is for time, its cap with the reps
	// to do (Q-E), or of a fixed duration, its reps counted or not (Q-B).
	FixedDurationSeconds *int
	RepsCounted          bool
	TargetReps           *int
}

// Validate checks draft as validateDraft does; then a valid WOD on a day
// whose week is locked at w.Now, where nobody could score it, answers
// week_locked.
func Validate(draft Draft, w scoring.Window) (Draft, error) {
	draft, err := validateDraft(draft, w)
	if err != nil {
		return Draft{}, err
	}
	if weekLocked(w, draft.Day) {
		return Draft{}, apperr.New(apperr.CodeWeekLocked, nil)
	}
	return draft, nil
}

// ValidateNew checks a WOD to add as Validate does, then its day: today or a
// later one (README §2.5), else validation_failed on day.
func ValidateNew(draft Draft, w scoring.Window) (Draft, error) {
	draft, err := Validate(draft, w)
	if err != nil {
		return Draft{}, err
	}
	if pastDay(w, draft.Day) {
		return Draft{}, apperr.InvalidFields(nil, "day")
	}
	return draft, nil
}

// pastDay reports whether day, YYYY-MM-DD, is before the local day of the
// challenge of window w at w.Now; such days sort as text.
func pastDay(w scoring.Window, day string) bool {
	return day < w.Now.In(w.Location).Format(time.DateOnly)
}

// validateDraft checks draft for the challenge of window w, whatever the
// time, and returns it with its title trimmed. Invalid fields answer
// validation_failed, naming them (those of a part as
// parts.<index from 0>.<field>), a day out of the challenge included (before
// its start is allowed, Q7). An admin adds a WOD with no other check (§2.12).
func validateDraft(draft Draft, w scoring.Window) (Draft, error) {
	var fields []string
	if t := draft.Title; t != nil {
		trimmed := strings.TrimSpace(*t)
		if textx.VisibleLen(trimmed) == 0 || utf8.RuneCountInString(trimmed) > maxTitle || textx.HasHidden(*t, "") {
			fields = append(fields, "title")
		}
		draft.Title = &trimmed
	}
	if !validDescription(draft.Description) {
		fields = append(fields, "description")
	}
	if len(draft.Parts) == 0 || len(draft.Parts) > maxParts {
		fields = append(fields, "parts") // its parts not listed: a bounded answer
	} else {
		for i, p := range draft.Parts {
			fields = append(fields, invalidPart(fmt.Sprintf("parts.%d.", i), p)...)
		}
	}
	week := weekOf(w, draft.Day)
	if week == 0 {
		fields = append(fields, "day")
	}
	if len(fields) > 0 {
		slices.Sort(fields)
		return Draft{}, apperr.InvalidFields(nil, fields...)
	}
	return draft, nil
}

// weekOf is the week of the challenge of window w that day, YYYY-MM-DD,
// falls in; 0 for a day that is not one of the challenge.
func weekOf(w scoring.Window, day string) int {
	d, err := time.Parse(time.DateOnly, day)
	if err != nil {
		return 0
	}
	return w.WeekOf(scoring.StartOfDay(d.Year(), d.Month(), d.Day(), w.Location))
}

// weekLocked reports whether the week of day is locked at w.Now. A day
// that is not one of the challenge counts as locked: a stored WOD always is
// on one, so nothing unexpected is let through.
func weekLocked(w scoring.Window, day string) bool {
	n := weekOf(w, day)
	return n == 0 || !w.Now.Before(w.WeekLocksAt(n))
}

// invalidPart returns the invalid fields of part p, each after prefix.
func invalidPart(prefix string, p PartDraft) []string {
	var fields []string
	if !validDescription(p.Description) {
		fields = append(fields, prefix+"description")
	}
	switch p.ScoreType {
	case "", scoring.ScoreTime, scoring.ScoreRoundsReps, scoring.ScoreReps,
		scoring.ScoreCalories, scoring.ScoreLoad, scoring.ScoreHeightDistance:
	default:
		// The other fields depend on the type: not judged without a known one.
		return append(fields, prefix+"score_type")
	}
	typed, fixed, capped := p.ScoreType != "", p.FixedDurationSeconds != nil, p.TimeCapSeconds != nil
	// The cap of a part for time, with the type time or without a type (Q-E).
	if c := p.TimeCapSeconds; capped && (fixed || (typed && p.ScoreType != scoring.ScoreTime) || *c < 1 || *c > maxTimeCap) {
		fields = append(fields, prefix+"time_cap_seconds")
	}
	if u := p.LoadUnit; (p.ScoreType == scoring.ScoreLoad) != (u != nil) || (u != nil && *u != "kg" && *u != "lbs") {
		fields = append(fields, prefix+"load_unit")
	}
	// The fields of a part without a type: a fixed duration, its reps counted
	// or not (Q-B), or the reps to do with the cap of a part for time (Q-E).
	if d := p.FixedDurationSeconds; fixed && (typed || *d < 1 || *d > maxTimeCap) {
		fields = append(fields, prefix+"fixed_duration_seconds")
	}
	if p.RepsCounted && !fixed {
		fields = append(fields, prefix+"reps_counted")
	}
	if r := p.TargetReps; (r != nil) != (!typed && !fixed && capped) || (r != nil && (*r < 1 || *r > maxCount)) {
		fields = append(fields, prefix+"target_reps")
	}
	return fields
}

// repsCounted is whether a part counts its reps: as sent, else true for a
// part of a fixed duration, the box checked by default (README §2.5, Q-B).
func repsCounted(sent *bool, fixedDuration *int) bool {
	if sent == nil {
		return fixedDuration != nil
	}
	return *sent
}

// validDescription checks the description of a WOD or of a part: something
// visible (textx.VisibleLen), 2000 characters at most, no hidden character
// except line breaks and tabs.
func validDescription(d string) bool {
	return textx.VisibleLen(strings.TrimSpace(d)) > 0 && utf8.RuneCountInString(d) <= maxDescription &&
		!textx.HasHidden(d, "\n\r\t\u2028\u2029")
}
