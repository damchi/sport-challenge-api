package wod

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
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
)

// Bounds of the content of a WOD (README §2.5).
const (
	// maxParts is one until a WOD takes several parts (SC-API-765).
	maxParts            = 1
	maxExercisesPerPart = 20
	maxRepsOrCalories   = 10000
	maxMeters           = 100000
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
// format, named after their place (parts.<i>.exercises.<j>.<field>): one
// part at most, of 1 to 20 exercises; each one a code of the catalogue or a
// name, never both nor none (code), with a unit the catalogue allows, and a
// quantity in its bounds (README §2.5, Q-AB to Q-AD), required in a For
// Time and in an AMRAP of 2 exercises or more (SC-API-763). parts is not
// changed. A Max of a single exercise comes with SC-API-765.
func validateParts(format string, parts []Part) ([]Part, []string) {
	if len(parts) > maxParts {
		return nil, []string{"parts"}
	}
	var fields []string
	cleaned := make([]Part, len(parts))
	for partIndex, part := range parts {
		prefix := fmt.Sprintf("parts.%d.", partIndex)
		if len(part.Exercises) == 0 || len(part.Exercises) > maxExercisesPerPart {
			fields = append(fields, prefix+"exercises")
			continue
		}
		quantityRequired := format == FormatForTime || (format == FormatAMRAP && len(part.Exercises) > 1)
		cleaned[partIndex].Exercises = make([]Exercise, len(part.Exercises))
		for index, item := range part.Exercises {
			var invalid []string
			cleaned[partIndex].Exercises[index], invalid = validateExercise(item, quantityRequired)
			for _, field := range invalid {
				fields = append(fields, fmt.Sprintf("%sexercises.%d.%s", prefix, index, field))
			}
		}
	}
	if len(parts) == 0 {
		cleaned = nil
	}
	return cleaned, fields
}

// validateExercise returns item with its name cleaned, and its invalid
// fields, as validateParts describes them.
func validateExercise(item Exercise, quantityRequired bool) (Exercise, []string) {
	var fields []string
	units := []string{string(exercise.Reps), string(exercise.Meters), string(exercise.Calories)}
	switch {
	case (item.Code == nil) == (item.Name == nil):
		fields = append(fields, "code")
	case item.Code != nil:
		base, ok := catalogued(*item.Code)
		if !ok {
			fields = append(fields, "code")
			break
		}
		units = units[:0]
		for _, unit := range base.Units {
			units = append(units, string(unit))
		}
	default:
		name, ok := exercise.CleanName(*item.Name)
		if !ok {
			fields = append(fields, "name")
		}
		item.Name = &name
	}
	if !slices.Contains(units, item.Unit) {
		fields = append(fields, "unit")
	}
	if !validQuantity(item.Quantity, item.Unit, quantityRequired) {
		fields = append(fields, "quantity")
	}
	return item, fields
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
