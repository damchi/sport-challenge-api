package wod

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"math"
	"slices"

	"github.com/damchi/sport-challenge-api/internal/challenge"
	"github.com/damchi/sport-challenge-api/internal/exercise"
)

// The content of a WOD (README §2.5, Q-AB to Q-AD) is declared by module
// challenge, which converts the contract for a WOD created with its
// challenge too.
type (
	// Part is a part of a WOD, its exercises in order.
	Part = challenge.WODPart
	// Exercise is an exercise of a WOD, a copy.
	Exercise = challenge.WODExercise
	// Quantity is the quantity of an exercise for the men and the women.
	Quantity = challenge.WODQuantity
	// Measure is a load or a height of an exercise.
	Measure = challenge.WODMeasure
	// Scaled is the scaled version of an exercise.
	Scaled = challenge.WODScaledExercise
)

// Bounds of the content of a WOD (README §2.5).
const (
	maxParts            = 10
	maxExercisesPerPart = 20
	maxExercises        = 30
	maxRounds           = 50
	maxRepsOrCalories   = 10000
	maxMeters           = 100000
	minStartInterval    = 10
	maxStartInterval    = 60 * 60
)

// Parts are the parts of a WOD as wods.parts stores them: NULL for none.
type Parts []Part

// Value stores parts as a JSON array, NULL for none.
func (parts Parts) Value() (driver.Value, error) {
	if len(parts) == 0 {
		return nil, nil
	}
	return json.Marshal([]Part(parts))
}

// Scan reads parts from a JSON array; nil for NULL.
func (parts *Parts) Scan(src any) error {
	var data []byte
	switch value := src.(type) {
	case nil:
		*parts = nil
		return nil
	case []byte:
		data = value
	case string:
		data = []byte(value)
	default:
		return fmt.Errorf("wod parts: %T is not a JSON array", src)
	}
	if err := json.Unmarshal(data, (*[]Part)(parts)); err != nil {
		return fmt.Errorf("wod parts: %w", err)
	}
	return nil
}

// validateParts returns parts with the names of the created exercises
// cleaned (exercise.CleanName), and the invalid fields of parts for a WOD of
// format, named after their place (parts.<i>.exercises.<j>.<field>): 1 to
// 10 parts for a For Time or an AMRAP, one for the other formats (never
// none, Q-AB), that of a Max of a single exercise, 30 exercises at most in
// all (parts), each part
// of 1 to 20 exercises, with sets and reps that fit format (invalidSets,
// Q-AF, Q-AH); each exercise a code of the catalogue or a
// name, never both nor none (code), with a unit the catalogue allows, and a
// quantity in its bounds (README §2.5, Q-AB to Q-AD), required in a For
// Time and in an AMRAP of 2 exercises or more (SC-API-763); a load and a
// height in their bounds (validLoad, validHeight), and a scaled version that
// is not empty, as validateScaled describes it (Q-AE); none of the three in a
// Max, whose result is the load or the height (SC-API-764); no quantity
// with a rep scheme, which gives the reps of each set. parts is not changed.
func validateParts(format string, parts []Part) ([]Part, []string) {
	exercises := 0
	for _, part := range parts {
		exercises += len(part.Exercises)
	}
	severalParts := format == FormatForTime || format == FormatAMRAP
	if len(parts) == 0 || len(parts) > maxParts || (!severalParts && len(parts) > 1) || exercises > maxExercises {
		return nil, []string{"parts"}
	}
	var fields []string
	cleaned := make([]Part, len(parts))
	for partIndex, part := range parts {
		prefix := fmt.Sprintf("parts.%d.", partIndex)
		if len(part.Exercises) == 0 || len(part.Exercises) > maxExercisesPerPart || (format == FormatMax && len(part.Exercises) > 1) {
			fields = append(fields, prefix+"exercises")
			continue
		}
		for _, field := range invalidSets(format, part, partIndex == len(parts)-1) {
			fields = append(fields, prefix+field)
		}
		quantityRequired := (format == FormatForTime && part.RepsScheme == nil) || (format == FormatAMRAP && len(part.Exercises) > 1)
		cleaned[partIndex] = part
		cleaned[partIndex].Exercises = make([]Exercise, len(part.Exercises))
		for index, item := range part.Exercises {
			var invalid []string
			cleaned[partIndex].Exercises[index], invalid = validateExercise(item, format, quantityRequired)
			if part.RepsScheme != nil && item.Quantity != nil && !slices.Contains(invalid, "quantity") {
				invalid = append(invalid, "quantity")
			}
			for _, field := range invalid {
				fields = append(fields, fmt.Sprintf("%sexercises.%d.%s", prefix, index, field))
			}
		}
	}
	return cleaned, fields
}

// invalidSets returns the invalid fields of the sets of part, the last one
// of the WOD or not, in a WOD of format (README §2.5, Q-AF): its sets
// (rounds), 1 to 50, in a For Time, in a Max and in an AMRAP but in its last
// part, which repeats; its rep scheme (reps_scheme) in a For Time only, one
// value of 1 to 10000 reps per set.
func invalidSets(format string, part Part, last bool) []string {
	var fields []string
	sets := 1
	if rounds := part.Rounds; rounds != nil {
		sets = *rounds
		allowed := format == FormatForTime || format == FormatMax || (format == FormatAMRAP && !last)
		if !allowed || sets < 1 || sets > maxRounds {
			fields = append(fields, "rounds")
		}
	}
	if scheme := part.RepsScheme; scheme != nil && (format != FormatForTime || len(scheme) != sets ||
		slices.ContainsFunc(scheme, func(reps int) bool { return reps < 1 || reps > maxRepsOrCalories })) {
		fields = append(fields, "reps_scheme")
	}
	return fields
}

// validStartInterval reports whether the start interval of draft is absent,
// or of 10 s to 60 min, its sets times the interval 4 h at most, for a single
// part of 2 sets or more: of a Max, displayed only (Q-AF), or of a For Time
// without a time cap, entered one time per set (README §2.5, Q-AG).
func validStartInterval(draft Draft) bool {
	interval := draft.StartIntervalSeconds
	if interval == nil {
		return true
	}
	forTime := draft.Format == FormatForTime && draft.TimeCapSeconds == nil
	if (draft.Format != FormatMax && !forTime) || len(draft.Parts) != 1 || draft.Parts[0].Rounds == nil {
		return false
	}
	sets := *draft.Parts[0].Rounds
	return sets >= 2 && sets <= maxRounds && *interval >= minStartInterval && *interval <= maxStartInterval && sets**interval <= maxDuration
}

// validateExercise returns item with its name cleaned, and its invalid
// fields, as validateParts describes them.
func validateExercise(item Exercise, format string, quantityRequired bool) (Exercise, []string) {
	name, units, fields := identify(item.Code, item.Name)
	item.Name = name
	if !slices.Contains(units, item.Unit) {
		fields = append(fields, "unit")
	}
	if !validQuantity(item.Quantity, item.Unit, quantityRequired) {
		fields = append(fields, "quantity")
	}
	isMax := format == FormatMax
	if (isMax && item.Load != nil) || !validLoad(item.Load) {
		fields = append(fields, "load")
	}
	if (isMax && item.Height != nil) || !validHeight(item.Height) {
		fields = append(fields, "height")
	}
	switch {
	case isMax && item.Scaled != nil:
		fields = append(fields, "scaled")
	case item.Scaled != nil:
		var invalid []string
		item.Scaled, invalid = validateScaled(*item.Scaled, item.Unit)
		fields = append(fields, invalid...)
	}
	return item, fields
}

// validateScaled returns scaled with its name cleaned, and its invalid
// fields (scaled.<field>, scaled when it is empty; one that repeats the
// exercise is accepted, SC-API-833): another exercise as in
// validateExercise, whose catalogue allows unit, that of the exercise (code
// otherwise), and a quantity, a load and a height in their bounds, all
// optional (README §2.5, Q-AE).
func validateScaled(scaled Scaled, unit string) (*Scaled, []string) {
	if scaled == (Scaled{}) {
		return &scaled, []string{"scaled"}
	}
	var fields []string
	if scaled.Code != nil || scaled.Name != nil {
		name, units, invalid := identify(scaled.Code, scaled.Name)
		scaled.Name = name
		// An invalid unit is reported on the exercise alone.
		knownUnit := slices.Contains([]string{string(exercise.Reps), string(exercise.Meters), string(exercise.Calories)}, unit)
		if len(invalid) == 0 && knownUnit && !slices.Contains(units, unit) {
			invalid = []string{"code"}
		}
		fields = invalid
	}
	if !validQuantity(scaled.Quantity, unit, false) {
		fields = append(fields, "quantity")
	}
	if !validLoad(scaled.Load) {
		fields = append(fields, "load")
	}
	if !validHeight(scaled.Height) {
		fields = append(fields, "height")
	}
	for index := range fields {
		fields[index] = "scaled." + fields[index]
	}
	return &scaled, fields
}

// identify checks that an exercise is a code of the catalogue or a name,
// never both nor none (code), and returns the name cleaned
// (exercise.CleanName), the units the exercise allows and its invalid field.
func identify(code, name *string) (*string, []string, []string) {
	units := []string{string(exercise.Reps), string(exercise.Meters), string(exercise.Calories)}
	switch {
	case (code == nil) == (name == nil):
		return name, units, []string{"code"}
	case code != nil:
		base, ok := catalogued(*code)
		if !ok {
			return name, units, []string{"code"}
		}
		units = units[:0]
		for _, unit := range base.Units {
			units = append(units, string(unit))
		}
		return name, units, nil
	default:
		cleaned, ok := exercise.CleanName(*name)
		if !ok {
			return &cleaned, units, []string{"name"}
		}
		return &cleaned, units, nil
	}
}

// catalogued returns the exercise of the base catalogue of code.
func catalogued(code string) (exercise.Exercise, bool) {
	for _, base := range exercise.Catalogue() {
		if base.Code == code {
			return base, true
		}
	}
	return exercise.Exercise{}, false
}

// validLoad reports whether load is absent, or in lbs or kg and of 0.5 to
// 1000 by 0.5 for the men and the women (README §2.5, bounds of the content
// of a WOD, Q-AD).
func validLoad(load *Measure) bool {
	return load == nil || ((load.Unit == "lbs" || load.Unit == "kg") && measureWithin(*load, 0.5, 1000, 0.5))
}

// validHeight reports whether height is absent, or of 1 to 500 cm, a whole
// number, or of 0.5 to 200 in by 0.5, for the men and the women (README
// §2.5, bounds of the content of a WOD, Q-AD).
func validHeight(height *Measure) bool {
	if height == nil {
		return true
	}
	switch height.Unit {
	case "cm":
		return measureWithin(*height, 1, 500, 1)
	case "in":
		return measureWithin(*height, 0.5, 200, 0.5)
	}
	return false
}

// measureWithin reports whether the values of measure for the men and the
// women are in [lower, upper] and multiples of step.
func measureWithin(measure Measure, lower, upper, step float64) bool {
	inBounds := func(value float64) bool { return value >= lower && value <= upper && math.Mod(value, step) == 0 }
	return inBounds(measure.Men) && (measure.Women == nil || inBounds(*measure.Women))
}

// validQuantity reports whether quantity, in unit, is within its bounds (1
// to 100000 m, 1 to 10000 reps or calories) for the men and the women, or
// absent when not required.
func validQuantity(quantity *Quantity, unit string, required bool) bool {
	if quantity == nil {
		return !required
	}
	limit := maxRepsOrCalories
	if unit == string(exercise.Meters) {
		limit = maxMeters
	}
	inBounds := func(value int) bool { return value >= 1 && value <= limit }
	return inBounds(quantity.Men) && (quantity.Women == nil || inBounds(*quantity.Women))
}
