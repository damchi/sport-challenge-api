package wod

import (
	"errors"
	"fmt"
	"math"
	"slices"

	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/scoring"
)

// Technical bounds of a score (README §2.5, Q6), a time being 4 h at most
// like a time cap (maxTimeCap), and its fields as validation_failed names them.
const (
	maxCount = 10000   // rounds, reps, calories
	maxGrams = 500000  // 500 kg, whatever the unit of the part
	maxCM    = 1000000 // 10 000 m

	fieldTime           = "time_seconds"
	fieldRounds         = "rounds"
	fieldReps           = "reps"
	fieldCalories       = "calories"
	fieldLoad           = "load"
	fieldHeightDistance = "height_distance_meters"
)

// ScoreDraft is a score as a participant enters it for a part, each value nil
// when not entered: the load in the unit of the part, the height or distance
// in metres. Rx unchecked is Scaled (Q5).
type ScoreDraft struct {
	Rx                                  bool
	TimeSeconds, Rounds, Reps, Calories *int
	Load, HeightDistance                *float64
}

// Score is a valid score as stored: the load in grams and the height or
// distance in centimetres, both rounded, nil where the score type sets nothing.
type Score struct {
	Rx                                                               bool
	TimeSeconds, Rounds, Reps, Calories, LoadGrams, HeightDistanceCM *int
}

// ValidateScore checks score s against part p (README §2.5) and returns it as
// stored. Each type takes its fields only; for time with a cap, a time or the
// reps done at the cap (Q2). Invalid, missing or extra fields answer
// validation_failed, naming them, and so does a part without a score type,
// which takes none, on part_id; a part the database cannot hold, an error.
func ValidateScore(p Part, s ScoreDraft) (Score, error) {
	var fields []string
	// within returns v if it is set and in [lo, hi]; nil, naming it, if not.
	within := func(name string, v *int, lo, hi int) *int {
		if v == nil || *v < lo || *v > hi {
			fields = append(fields, name)
			return nil
		}
		return v
	}
	// scaled returns v times factor, rounded, if in [1, hi]; nil, naming it, if not.
	scaled := func(name string, v *float64, factor float64, hi int) *int {
		if v != nil {
			if n := math.Round(*v * factor); n >= 1 && n <= float64(hi) {
				i := int(n)
				return &i
			}
		}
		fields = append(fields, name)
		return nil
	}
	out := Score{Rx: s.Rx}
	var accepted []string
	switch p.ScoreType {
	case "":
		return Score{}, apperr.InvalidFields(nil, "part_id")
	case scoring.ScoreTime:
		capped, limit := p.TimeCapSeconds != nil, maxTimeCap
		accepted = []string{fieldTime}
		if capped {
			accepted, limit = append(accepted, fieldReps), *p.TimeCapSeconds
		}
		switch {
		case capped && s.Reps != nil && s.TimeSeconds != nil:
			fields = append(fields, fieldReps, fieldTime)
		case capped && s.Reps != nil:
			out.Reps = within(fieldReps, s.Reps, 1, maxCount)
		default:
			out.TimeSeconds = within(fieldTime, s.TimeSeconds, 1, limit)
		}
	case scoring.ScoreRoundsReps:
		accepted = []string{fieldRounds, fieldReps}
		out.Rounds, out.Reps = within(fieldRounds, s.Rounds, 0, maxCount), within(fieldReps, s.Reps, 0, maxCount)
		if out.Rounds != nil && out.Reps != nil && *out.Rounds+*out.Reps == 0 {
			fields = append(fields, fieldReps, fieldRounds)
		}
	case scoring.ScoreReps:
		accepted = []string{fieldReps}
		out.Reps = within(fieldReps, s.Reps, 1, maxCount)
	case scoring.ScoreCalories:
		accepted = []string{fieldCalories}
		out.Calories = within(fieldCalories, s.Calories, 1, maxCount)
	case scoring.ScoreLoad:
		accepted = []string{fieldLoad}
		switch u := p.LoadUnit; {
		case u != nil && *u == "kg":
			out.LoadGrams = scaled(fieldLoad, s.Load, 1000, maxGrams)
		case u != nil && *u == "lbs":
			out.LoadGrams = scaled(fieldLoad, s.Load, scoring.GramsPerPound, maxGrams)
		default:
			return Score{}, errors.New("wod: part for load without a known unit")
		}
	case scoring.ScoreHeightDistance:
		accepted = []string{fieldHeightDistance}
		out.HeightDistanceCM = scaled(fieldHeightDistance, s.HeightDistance, 100, maxCM)
	default:
		return Score{}, fmt.Errorf("wod: unknown score type %q", p.ScoreType)
	}
	entered := map[string]bool{
		fieldTime: s.TimeSeconds != nil, fieldRounds: s.Rounds != nil, fieldReps: s.Reps != nil,
		fieldCalories: s.Calories != nil, fieldLoad: s.Load != nil, fieldHeightDistance: s.HeightDistance != nil,
	}
	for name, set := range entered {
		if set && !slices.Contains(accepted, name) {
			fields = append(fields, name)
		}
	}
	if len(fields) > 0 {
		slices.Sort(fields)
		return Score{}, apperr.InvalidFields(nil, fields...)
	}
	return out, nil
}
