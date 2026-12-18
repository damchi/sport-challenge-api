package wod

import (
	"database/sql/driver"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/scoring"
)

// Technical bounds of a result (README §2.5, Q-I), a time being 4 h at most
// like a time cap (maxTimeCap), and its fields as validation_failed names them.
const (
	maxCount = 10000 // rounds, reps

	fieldTime     = "time_seconds"
	fieldRounds   = "rounds"
	fieldReps     = "reps"
	fieldMax      = "max_value"
	fieldSetTimes = "set_times"
)

// ResultDraft is the result of a typed WOD as a participant enters it, each
// value nil when not entered.
type ResultDraft struct {
	TimeSeconds, Rounds, Reps *int
	MaxValue                  *float64
	// The type keeps GORM from taking the set times for a relation.
	SetTimes SetTimes `gorm:"type:integer[]"`
}

// SetTimes are the times of the sets of a For Time with a start interval, in
// seconds, in order, nil for a set not finished (README §2.5, Q-AG), as
// wod_results.set_times stores them: NULL for none.
type SetTimes []*int

// Value stores times as an integer array literal, `{60,NULL}`; NULL for none.
func (times SetTimes) Value() (driver.Value, error) {
	if times == nil {
		return nil, nil
	}
	items := make([]string, len(times))
	for index, setTime := range times {
		items[index] = "NULL"
		if setTime != nil {
			items[index] = strconv.Itoa(*setTime)
		}
	}
	return "{" + strings.Join(items, ",") + "}", nil
}

// Scan reads times from an integer array literal; nil for NULL.
func (times *SetTimes) Scan(src any) error {
	var literal string
	switch value := src.(type) {
	case nil:
		*times = nil
		return nil
	case string:
		literal = value
	case []byte:
		literal = string(value)
	default:
		return fmt.Errorf("set times: unexpected %T", src)
	}
	read := SetTimes{}
	if literal == "{}" {
		*times = read
		return nil
	}
	for item := range strings.SplitSeq(strings.Trim(literal, "{}"), ",") {
		if item == "NULL" {
			read = append(read, nil)
			continue
		}
		setTime, err := strconv.Atoi(item)
		if err != nil {
			return fmt.Errorf("set times %q: %w", literal, err)
		}
		read = append(read, &setTime)
	}
	*times = read
	return nil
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
//     of 1 to 500 cm, a whole number, or of 0.5 to 200 in by 0.5 (Q-O, Q-AD);
//   - set_times: one time per set of its single part, 1 s to its start
//     interval (equal to it, the set is finished), or nil for a set not
//     finished (Q-AG).
//
// Missing, extra or out-of-bounds values answer validation_failed, naming
// them. A stored format and variant without a way of counting, an EMOM
// Temps cumulé or Death by without a duration, a Max without a known unit,
// or a For Time with a start interval without a single part of sets, are an
// error.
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
	switch Scoring(wod.Format, variant, wod.StartIntervalSeconds) {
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
	case scoring.ScoreSetTimes:
		accepted = []string{fieldSetTimes}
		if len(wod.Parts) != 1 || wod.Parts[0].Rounds == nil {
			return fmt.Errorf("wod: for time with a start interval without a single part of sets")
		}
		interval := *wod.StartIntervalSeconds // set: Scoring counts set times only with one
		if len(result.SetTimes) != *wod.Parts[0].Rounds || slices.ContainsFunc(result.SetTimes, func(setTime *int) bool {
			return setTime != nil && (*setTime < 1 || *setTime > interval)
		}) {
			fields = append(fields, fieldSetTimes)
		}
	default:
		return fmt.Errorf("wod: no way of counting for format %q, variant %q", wod.Format, variant)
	}
	entered := map[string]bool{fieldTime: result.TimeSeconds != nil, fieldRounds: result.Rounds != nil, fieldReps: result.Reps != nil, fieldMax: result.MaxValue != nil, fieldSetTimes: result.SetTimes != nil}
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
