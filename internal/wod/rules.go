// Package wod manages the WODs of a CrossFit challenge (README §2.5).
package wod

import (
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
	maxCoachNote   = 500
	maxTimeCap     = 4 * 60 * 60 // seconds
	// The duration of an AMRAP or an EMOM, and the time given of a Max, in seconds (Q-I, Q-Y).
	minDuration      = 60
	maxDuration      = 4 * 60 * 60
	secondsPerMinute = 60
)

// The formats of a WOD (README §2.3, Q-A) and their variants (Q-B).
const (
	FormatAMRAP   = "amrap"
	FormatForTime = "for_time"
	FormatEMOM    = "emom"
	FormatTabata  = "tabata"
	FormatMax     = "max"

	VariantMaxReps        = "max_reps"
	VariantDeathBy        = "death_by"
	VariantCumulativeTime = "cumulative_time"
	VariantTotal          = "total"
	VariantLowestInterval = "lowest_interval"
)

// Draft is a WOD as a creator describes it: a local day of the challenge
// (YYYY-MM-DD), a title and a description, each optional but not both (Q-Z,
// nil without one), an optional coach note, displayed only (nil without
// one), its format, required ("" without one), with its variant, duration,
// time cap or unit (nil without one), its parts of exercises, optional for
// now (nil without any, Q-AB), and the start interval of its sets (nil
// without one, Q-AF).
type Draft struct {
	Day                  string
	Title                *string
	Description          *string
	CoachNote            *string
	Format               string
	Variant              *string
	DurationSeconds      *int
	TimeCapSeconds       *int
	MaxUnit              *string
	Parts                []Part
	StartIntervalSeconds *int
}

// The units of a Max (README §2.5, Q-O, Q-AD): a load in kg or lbs, a height
// in cm or in inches.
var maxUnits = []string{"kg", "lbs", "cm", "in"}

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
// time, and returns it with its title trimmed and the names of its created
// exercises cleaned (validateParts). Invalid fields answer
// validation_failed, naming them, a day out of the challenge included (before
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
	if d := draft.Description; d != nil && !validText(*d, maxDescription) {
		fields = append(fields, "description")
	}
	// A title or a description, at least one (Q-Z): the client shows the
	// error under the title.
	if draft.Title == nil && draft.Description == nil {
		fields = append(fields, "title")
	}
	if note := draft.CoachNote; note != nil && !validText(*note, maxCoachNote) {
		fields = append(fields, "coach_note")
	}
	if draft.Format == FormatTabata && draft.Variant == nil {
		total := VariantTotal // the default of a Tabata (Q-B)
		draft.Variant = &total
	}
	fields = append(fields, invalidFormat(draft)...)
	parts, partFields := validateParts(draft.Format, draft.Parts)
	fields = append(fields, partFields...)
	// The parts given, judged with their sets, even when invalid.
	if !validStartInterval(draft) {
		fields = append(fields, "start_interval_seconds")
	}
	draft.Parts = parts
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

// invalidFormat returns the invalid fields among the format of draft, its
// variant, its duration, its time cap and its unit (README §2.5, Q-A, Q-B,
// Q-I, Q-O): the format, required, so a typed WOD stays typed (README §5.4);
// an EMOM and a Tabata have a variant of their own, an AMRAP and an EMOM a
// duration (an EMOM in whole minutes), a For Time an optional time cap, a
// Max a unit and an optional duration (Q-Y).
func invalidFormat(draft Draft) []string {
	var variants []string
	switch draft.Format {
	case FormatAMRAP, FormatForTime, FormatMax:
	case FormatEMOM:
		variants = []string{VariantMaxReps, VariantDeathBy, VariantCumulativeTime}
	case FormatTabata:
		variants = []string{VariantTotal, VariantLowestInterval}
	default:
		// The other fields depend on the format: not judged without a known one.
		return []string{"format"}
	}
	format := draft.Format
	var fields []string
	if !validVariant(variants, draft.Variant) {
		fields = append(fields, "variant")
	}
	if !validDuration(format, draft.DurationSeconds) {
		fields = append(fields, "duration_seconds")
	}
	if timeCap := draft.TimeCapSeconds; timeCap != nil && (format != FormatForTime || *timeCap < 1 || *timeCap > maxTimeCap) {
		fields = append(fields, "time_cap_seconds")
	}
	if unit := draft.MaxUnit; (unit != nil) != (format == FormatMax) || (unit != nil && !slices.Contains(maxUnits, *unit)) {
		fields = append(fields, "max_unit")
	}
	return fields
}

// validVariant reports whether variant is one of variants, or absent when
// the format has none.
func validVariant(variants []string, variant *string) bool {
	if variant == nil {
		return len(variants) == 0
	}
	return slices.Contains(variants, *variant)
}

// validDuration reports whether duration fits format: required for an AMRAP,
// to the second, and an EMOM, in whole minutes, optional for a Max, to the
// second (Q-Y), all within the bounds of Q-I; absent for the others.
func validDuration(format string, duration *int) bool {
	required := format == FormatAMRAP || format == FormatEMOM
	switch {
	case duration == nil:
		return !required
	case !required && format != FormatMax, *duration < minDuration, *duration > maxDuration:
		return false
	}
	return format != FormatEMOM || *duration%secondsPerMinute == 0
}

// Scoring is the way a WOD of format and variant counts, with its start
// interval, nil without one: a time, rounds and reps, reps, a Max value, or
// one time per set of a For Time with a start interval (README §2.3, Q-C,
// Q-O, Q-AG); "" for a combination Validate refuses.
func Scoring(format, variant string, startInterval *int) string {
	switch {
	case format == FormatForTime && variant == "" && startInterval != nil:
		return scoring.ScoreSetTimes
	case format == FormatForTime && variant == "", format == FormatEMOM && variant == VariantCumulativeTime:
		return scoring.ScoreTime
	case format == FormatAMRAP && variant == "", format == FormatEMOM && variant == VariantDeathBy:
		return scoring.ScoreRoundsReps
	case format == FormatEMOM && variant == VariantMaxReps,
		format == FormatTabata && (variant == VariantTotal || variant == VariantLowestInterval):
		return scoring.ScoreReps
	case format == FormatMax && variant == "":
		return scoring.ScoreMax
	}
	return ""
}

// validText checks a description or a coach note of a WOD:
// something visible (textx.VisibleLen), maxLength characters at most, no
// hidden character except line breaks and tabs.
func validText(text string, maxLength int) bool {
	return textx.VisibleLen(strings.TrimSpace(text)) > 0 && utf8.RuneCountInString(text) <= maxLength &&
		!textx.HasHidden(text, "\n\r\t\u2028\u2029")
}
