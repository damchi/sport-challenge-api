package wod

import (
	"fmt"
	"slices"

	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/scoring"
)

// ResultDraft is the result of a typed WOD as a participant enters it, each
// value nil when not entered.
type ResultDraft struct {
	TimeSeconds, Rounds, Reps *int
}

// ValidateResult checks result against the way wod counts (README §2.3,
// §2.5, Q-C, Q-D, Q-I), its bounds read on the stored WOD:
//   - time: a time of 1 s to 4 h; for a For Time with a time cap, at most the
//     cap, or instead the reps done at the cap (0 to 10 000); for an EMOM
//     Temps cumulé, at most its duration;
//   - rounds_reps: rounds and reps of 0 to 10 000, the rounds of an EMOM
//     Death by at most its minutes;
//   - reps: reps of 0 to 10 000.
//
// Missing, extra or out-of-bounds values answer validation_failed, naming
// them; a WOD without a format, scored by its parts, on wod_id; a stored
// format and variant without a way of counting, an error.
func ValidateResult(wod WOD, result ResultDraft) error {
	var fields []string
	// within names value unless it is set and in [lower, upper].
	within := func(name string, value *int, lower, upper int) {
		if value == nil || *value < lower || *value > upper {
			fields = append(fields, name)
		}
	}
	var accepted []string
	switch Scoring(valueOf(wod.Format), valueOf(wod.Variant)) {
	case scoring.ScoreTime:
		capped, limit := wod.TimeCapSeconds != nil, maxTimeCap
		accepted = []string{fieldTime}
		switch {
		case capped:
			accepted, limit = append(accepted, fieldReps), *wod.TimeCapSeconds
		case valueOf(wod.Variant) == VariantCumulativeTime:
			limit = valueOf(wod.DurationSeconds)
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
		if valueOf(wod.Variant) == VariantDeathBy {
			limit = valueOf(wod.DurationSeconds) / secondsPerMinute
		}
		within(fieldRounds, result.Rounds, 0, limit)
		within(fieldReps, result.Reps, 0, maxCount)
	case scoring.ScoreReps:
		accepted = []string{fieldReps}
		within(fieldReps, result.Reps, 0, maxCount)
	case "":
		if wod.Format == nil {
			return apperr.InvalidFields(nil, "wod_id")
		}
		return fmt.Errorf("wod: no way of counting for format %q, variant %q", *wod.Format, valueOf(wod.Variant))
	}
	entered := map[string]bool{fieldTime: result.TimeSeconds != nil, fieldRounds: result.Rounds != nil, fieldReps: result.Reps != nil}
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
