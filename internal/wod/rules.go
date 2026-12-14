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
	maxPartName    = 60
	maxCoachNote   = 500
	maxTimeCap     = 4 * 60 * 60 // seconds
	// The duration of an AMRAP or an EMOM, in seconds (Q-I).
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

	VariantMaxReps        = "max_reps"
	VariantDeathBy        = "death_by"
	VariantCumulativeTime = "cumulative_time"
	VariantTotal          = "total"
	VariantLowestInterval = "lowest_interval"
)

// Draft is a WOD as a creator describes it: a local day of the challenge
// (YYYY-MM-DD), an optional title and description, an optional kind and
// coach note, displayed only (Q-N; nil without one), its format, required (""
// without one), with its variant, duration or time cap (nil without one), and
// its parts.
type Draft struct {
	Day             string
	Title           *string
	Description     *string
	Kind            *string
	CoachNote       *string
	Format          string
	Variant         *string
	DurationSeconds *int
	TimeCapSeconds  *int
	Parts           []PartDraft
}

// The kinds of a WOD and of a part (README §2.5, Q-N), displayed only.
var partKinds = []string{"strength_skill", "metcon", "other"}

// PartDraft is a part of a WOD, which only describes its exercises (README
// §2.5). ID is that of the stored part, for a change only (matchParts), empty
// for a new one. Name, Kind and CoachNote are displayed only, nil without one.
type PartDraft struct {
	ID          string
	Description string
	Name        *string
	Kind        *string
	CoachNote   *string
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
	if d := draft.Description; d != nil && !validText(*d, maxDescription) {
		fields = append(fields, "description")
	}
	if kind := draft.Kind; kind != nil && !slices.Contains(partKinds, *kind) {
		fields = append(fields, "kind")
	}
	if note := draft.CoachNote; note != nil && !validText(*note, maxCoachNote) {
		fields = append(fields, "coach_note")
	}
	if draft.Format == FormatTabata && draft.Variant == nil {
		total := VariantTotal // the default of a Tabata (Q-B)
		draft.Variant = &total
	}
	fields = append(fields, invalidFormat(draft)...)
	if len(draft.Parts) == 0 || len(draft.Parts) > maxParts {
		fields = append(fields, "parts") // its parts not listed: a bounded answer
	} else {
		draft.Parts = slices.Clone(draft.Parts) // names trimmed below, not those of the caller
		for index := range draft.Parts {
			for _, field := range invalidPart(&draft.Parts[index]) {
				fields = append(fields, fmt.Sprintf("parts.%d.%s", index, field))
			}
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

// invalidPart returns the invalid fields of part, trimming its name: a
// description; an optional name on one line, as the title; a known kind; an
// optional coach note, as a description (README §2.5).
func invalidPart(part *PartDraft) []string {
	var fields []string
	if !validText(part.Description, maxDescription) {
		fields = append(fields, "description")
	}
	if name := part.Name; name != nil {
		trimmed := strings.TrimSpace(*name)
		if textx.VisibleLen(trimmed) == 0 || utf8.RuneCountInString(trimmed) > maxPartName || textx.HasHidden(*name, "") {
			fields = append(fields, "name")
		}
		part.Name = &trimmed
	}
	if kind := part.Kind; kind != nil && !slices.Contains(partKinds, *kind) {
		fields = append(fields, "kind")
	}
	if note := part.CoachNote; note != nil && !validText(*note, maxCoachNote) {
		fields = append(fields, "coach_note")
	}
	return fields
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
// variant, its duration and its time cap (README §2.5, Q-A, Q-B, Q-I): the
// format, required, so a typed WOD stays typed (README §5.4); an EMOM and a
// Tabata have a variant of their own, an AMRAP and an EMOM a duration (an
// EMOM in whole minutes), a For Time an optional time cap.
func invalidFormat(draft Draft) []string {
	var variants []string
	switch draft.Format {
	case FormatAMRAP, FormatForTime:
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
// to the second, and an EMOM, in whole minutes, both within the bounds of
// Q-I; absent for the others.
func validDuration(format string, duration *int) bool {
	timed := format == FormatAMRAP || format == FormatEMOM
	if duration == nil || !timed {
		return duration == nil && !timed
	}
	if *duration < minDuration || *duration > maxDuration {
		return false
	}
	return format != FormatEMOM || *duration%secondsPerMinute == 0
}

// Scoring is the way a WOD of format and variant counts: a time, rounds and
// reps, or reps (README §2.3, Q-C); "" for a combination Validate refuses.
func Scoring(format, variant string) string {
	switch {
	case format == FormatForTime && variant == "", format == FormatEMOM && variant == VariantCumulativeTime:
		return scoring.ScoreTime
	case format == FormatAMRAP && variant == "", format == FormatEMOM && variant == VariantDeathBy:
		return scoring.ScoreRoundsReps
	case format == FormatEMOM && variant == VariantMaxReps,
		format == FormatTabata && (variant == VariantTotal || variant == VariantLowestInterval):
		return scoring.ScoreReps
	}
	return ""
}

// validText checks a description of a WOD or of a part, or a coach note:
// something visible (textx.VisibleLen), maxLength characters at most, no
// hidden character except line breaks and tabs.
func validText(text string, maxLength int) bool {
	return textx.VisibleLen(strings.TrimSpace(text)) > 0 && utf8.RuneCountInString(text) <= maxLength &&
		!textx.HasHidden(text, "\n\r\t\u2028\u2029")
}
