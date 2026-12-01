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
// time only; LoadUnit, "kg" or "lbs", is set for a part for load only.
type PartDraft struct {
	Description    string
	ScoreType      string
	TimeCapSeconds *int
	LoadUnit       *string
}

// Validate checks draft for the challenge of window w at w.Now and returns
// it with its title trimmed. Invalid fields answer validation_failed, naming
// them (those of a part as parts.<index from 0>.<field>), a day out of the
// challenge included (before its start is allowed, Q7); a valid WOD on a day
// whose week is locked, where nobody could score it, week_locked.
func Validate(draft Draft, w scoring.Window) (Draft, error) {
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
	week := 0 // out of the challenge
	if day, err := time.Parse(time.DateOnly, draft.Day); err == nil {
		week = w.WeekOf(scoring.StartOfDay(day.Year(), day.Month(), day.Day(), w.Location))
	}
	if week == 0 {
		fields = append(fields, "day")
	}
	if len(fields) > 0 {
		slices.Sort(fields)
		return Draft{}, apperr.InvalidFields(nil, fields...)
	}
	if !w.Now.Before(w.WeekLocksAt(week)) {
		return Draft{}, apperr.New(apperr.CodeWeekLocked, nil)
	}
	return draft, nil
}

// invalidPart returns the invalid fields of part p, each after prefix.
func invalidPart(prefix string, p PartDraft) []string {
	var fields []string
	if !validDescription(p.Description) {
		fields = append(fields, prefix+"description")
	}
	switch p.ScoreType {
	case scoring.ScoreTime, scoring.ScoreRoundsReps, scoring.ScoreReps,
		scoring.ScoreCalories, scoring.ScoreLoad, scoring.ScoreHeightDistance:
	default:
		// The time cap and the unit depend on the type: not judged without one.
		return append(fields, prefix+"score_type")
	}
	if c := p.TimeCapSeconds; c != nil && (p.ScoreType != scoring.ScoreTime || *c < 1 || *c > maxTimeCap) {
		fields = append(fields, prefix+"time_cap_seconds")
	}
	if u := p.LoadUnit; (p.ScoreType == scoring.ScoreLoad) != (u != nil) || (u != nil && *u != "kg" && *u != "lbs") {
		fields = append(fields, prefix+"load_unit")
	}
	return fields
}

// validDescription checks the description of a WOD or of a part: something
// visible (textx.VisibleLen), 2000 characters at most, no hidden character
// except line breaks and tabs.
func validDescription(d string) bool {
	return textx.VisibleLen(strings.TrimSpace(d)) > 0 && utf8.RuneCountInString(d) <= maxDescription &&
		!textx.HasHidden(d, "\n\r\t\u2028\u2029")
}
