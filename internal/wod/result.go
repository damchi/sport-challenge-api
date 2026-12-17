package wod

import (
	"fmt"
	"math"
	"slices"

	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/scoring"
)

// Technical bounds of a result (README §2.5, Q-I), a time being 4 h at most
// like a time cap (maxTimeCap), and its fields as validation_failed names them.
const (
	maxCount = 10000 // rounds, reps

	fieldTime   = "time_seconds"
	fieldRounds = "rounds"
	fieldReps   = "reps"
	fieldMax    = "max_value"
)

// ResultDraft is the result of a typed WOD as a participant enters it, each
// value nil when not entered.
type ResultDraft struct {
	TimeSeconds, Rounds, Reps *int
	MaxValue                  *float64
}

// ValidateResult checks result against the way wod counts (README §2.3,
// §2.5, Q-C, Q-D, Q-I), its bounds read on the stored WOD:
//   - time: a time of 1 s to 4 h; for a For Time with a time cap, at most the
//     cap, or instead the reps done at the cap (0 to 10 000); for an EMOM
//     Temps cumulé, at most its duration;
//   - rounds_reps: rounds and reps of 0 to 10 000, the rounds of an EMOM
//     Death by at most its minutes;
//   - reps: reps of 0 to 10 000;
//   - max: a value, a load in kg or lbs of 0.5 to 1 000 by 0.5, or a height
//     of 1 to 500 cm, a whole number, or of 0.5 to 200 in by 0.5 (Q-O, Q-AD).
//
// Missing, extra or out-of-bounds values answer validation_failed, naming
// them. A stored format and variant without a way of counting, an EMOM
// Temps cumulé or Death by without a duration, or a Max without a known
// unit, are an error.
func ValidateResult(wod WOD, result ResultDraft) error {
	var fields []string
	// within names value unless it is set and in [lower, upper].
	within := func(name string, value *int, lower, upper int) {
		if value == nil || *value < lower || *value > upper {
			fields = append(fields, name)
		}
	}
	variant := valueOf(wod.Variant)
	if wod.DurationSeconds == nil && (variant == VariantCumulativeTime || variant == VariantDeathBy) {
		return fmt.Errorf("wod: emom %s without a duration", variant)
	}
	var accepted []string
	switch Scoring(wod.Format, variant) {
	case scoring.ScoreTime:
		capped, limit := wod.TimeCapSeconds != nil, maxTimeCap
		accepted = []string{fieldTime}
		switch {
		case capped:
			accepted, limit = append(accepted, fieldReps), *wod.TimeCapSeconds
		case variant == VariantCumulativeTime:
			limit = *wod.DurationSeconds
		}
		switch {
		case capped && result.Reps != nil && result.TimeSeconds != nil:
			fields = append(fields, fieldReps, fieldTime)
		case capped && result.Reps != nil:
			within(fieldReps, result.Reps, 0, maxCount)
		default:
			within(fieldTime, result.TimeSeconds, 1, limit)
		}
	case scoring.ScoreRoundsReps:
		accepted = []string{fieldRounds, fieldReps}
		limit := maxCount
		if variant == VariantDeathBy {
			limit = *wod.DurationSeconds / secondsPerMinute
		}
		within(fieldRounds, result.Rounds, 0, limit)
		within(fieldReps, result.Reps, 0, maxCount)
	case scoring.ScoreReps:
		accepted = []string{fieldReps}
		within(fieldReps, result.Reps, 0, maxCount)
	case scoring.ScoreMax:
		accepted = []string{fieldMax}
		var lower, upper, step float64
		switch unit := valueOf(wod.MaxUnit); unit {
		case "kg", "lbs":
			lower, upper, step = 0.5, 1000, 0.5
		case "cm":
			lower, upper, step = 1, 500, 1
		case "in":
			lower, upper, step = 0.5, 200, 0.5
		default:
			return fmt.Errorf("wod: max without a known unit %q", unit)
		}
		if value := result.MaxValue; value == nil || *value < lower || *value > upper || math.Mod(*value, step) != 0 {
			fields = append(fields, fieldMax)
		}
	default:
		return fmt.Errorf("wod: no way of counting for format %q, variant %q", wod.Format, variant)
	}
	entered := map[string]bool{fieldTime: result.TimeSeconds != nil, fieldRounds: result.Rounds != nil, fieldReps: result.Reps != nil, fieldMax: result.MaxValue != nil}
	for name, set := range entered {
		if set && !slices.Contains(accepted, name) {
			fields = append(fields, name)
		}
	}
	if len(fields) > 0 {
		slices.Sort(fields)
		return apperr.InvalidFields(nil, fields...)
	}
	return nil
}
