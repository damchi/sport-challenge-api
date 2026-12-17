package wod

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestValidateParts(t *testing.T) {
	text := func(value string) *string { return &value }
	number := func(value int) *int { return &value }
	coded := func(code, unit string, quantity *Quantity) Exercise {
		return Exercise{Code: text(code), Unit: unit, Quantity: quantity}
	}
	men := func(value int) *Quantity { return &Quantity{Men: value} }
	one := func(exercises ...Exercise) []Part { return []Part{{Exercises: exercises}} }
	twenty := make([]Exercise, 20)
	for index := range twenty {
		twenty[index] = coded("thruster", "reps", men(1))
	}
	tests := []struct {
		name       string
		format     string
		parts      []Part
		wantFields []string
	}{
		{name: "no parts", format: FormatForTime},
		{name: "the amrap of tuesday", format: FormatAMRAP, parts: one(coded("strict_pull_up", "reps", men(6)), coded("dumbbell_bench_press", "reps", men(8)), coded("air_bike", "calories", &Quantity{Men: 12, Women: number(10)}))},
		{name: "a created exercise, any unit", format: FormatForTime, parts: one(Exercise{Name: text("Sled push"), Unit: "meters", Quantity: men(20)}, Exercise{Name: text("Ski erg"), Unit: "calories", Quantity: men(15)})},
		{name: "20 exercises", format: FormatForTime, parts: one(twenty...)},
		{name: "bounds of meters", format: FormatForTime, parts: one(coded("run", "meters", &Quantity{Men: 100000, Women: number(1)}))},
		{name: "bounds of reps", format: FormatForTime, parts: one(coded("thruster", "reps", &Quantity{Men: 10000, Women: number(1)}))},
		// The quantity is optional but in a For Time and an AMRAP of 2
		// exercises or more (SC-API-763).
		{name: "max reps of an amrap of one exercise", format: FormatAMRAP, parts: one(coded("double_under", "reps", nil))},
		{name: "an emom without a quantity", format: FormatEMOM, parts: one(coded("toes_to_bar", "reps", nil), coded("box_jump", "reps", nil))},
		{name: "a tabata without a quantity", format: FormatTabata, parts: one(coded("ghd_sit_up", "reps", nil))},
		{name: "a max without a quantity", format: FormatMax, parts: one(coded("deadlift", "reps", nil))},
		{name: "a for time without a quantity", format: FormatForTime, parts: one(coded("thruster", "reps", nil)), wantFields: []string{"parts.0.exercises.0.quantity"}},
		{name: "an amrap of 2 exercises without a quantity", format: FormatAMRAP, parts: one(coded("thruster", "reps", men(10)), coded("row", "calories", nil)), wantFields: []string{"parts.0.exercises.1.quantity"}},
		// Edges added for SC-API-763 (README §2.5, bounds of the content of a WOD).
		{name: "one exercise", format: FormatForTime, parts: one(coded("thruster", "reps", men(1)))},
		{name: "minimum quantity 1 for men and women", format: FormatForTime, parts: one(coded("thruster", "reps", &Quantity{Men: 1, Women: number(1)}))},
		{name: "the meters of a catalogue exercise take the meters bound", format: FormatForTime, parts: one(coded("air_bike", "meters", &Quantity{Men: 100000, Women: number(100000)}))},
		{name: "a name of 2 characters", format: FormatForTime, parts: one(Exercise{Name: text("Ab"), Unit: "reps", Quantity: men(1)})},
		{name: "a name of 60 characters", format: FormatForTime, parts: one(Exercise{Name: text(strings.Repeat("a", 60)), Unit: "reps", Quantity: men(1)})},
		{name: "an empty parts slice", format: FormatForTime, parts: []Part{}},
		{name: "a tabata of 2 exercises with a quantity partly absent", format: FormatTabata, parts: one(coded("thruster", "reps", men(5)), coded("row", "calories", nil))},
		{name: "an amrap of 2 exercises with every quantity", format: FormatAMRAP, parts: one(coded("thruster", "reps", men(5)), coded("row", "calories", men(5)))},
		{name: "an optional quantity still bounded", format: FormatEMOM, parts: one(coded("thruster", "reps", men(0))), wantFields: []string{"parts.0.exercises.0.quantity"}},
		{name: "an amrap of 2 exercises with no quantity at all", format: FormatAMRAP, parts: one(coded("thruster", "reps", nil), coded("row", "calories", nil)), wantFields: []string{"parts.0.exercises.0.quantity", "parts.0.exercises.1.quantity"}},
		{name: "a name of 61 characters", format: FormatForTime, parts: one(Exercise{Name: text(strings.Repeat("a", 61)), Unit: "reps", Quantity: men(1)}), wantFields: []string{"parts.0.exercises.0.name"}},
		{name: "an empty name", format: FormatForTime, parts: one(Exercise{Name: text(""), Unit: "reps", Quantity: men(1)}), wantFields: []string{"parts.0.exercises.0.name"}},
		{name: "an empty code", format: FormatForTime, parts: one(coded("", "reps", men(1))), wantFields: []string{"parts.0.exercises.0.code"}},
		{name: "an empty unit", format: FormatForTime, parts: one(coded("thruster", "", men(1))), wantFields: []string{"parts.0.exercises.0.unit"}},
		{name: "a negative quantity", format: FormatForTime, parts: one(coded("thruster", "reps", men(-1))), wantFields: []string{"parts.0.exercises.0.quantity"}},
		{name: "10001 reps for the women", format: FormatForTime, parts: one(coded("thruster", "reps", &Quantity{Men: 10, Women: number(10001)})), wantFields: []string{"parts.0.exercises.0.quantity"}},
		{name: "100001 m for the women", format: FormatForTime, parts: one(coded("run", "meters", &Quantity{Men: 10, Women: number(100001)})), wantFields: []string{"parts.0.exercises.0.quantity"}},
		{name: "100000 calories exceeds the calories bound", format: FormatForTime, parts: one(coded("air_bike", "calories", men(100000))), wantFields: []string{"parts.0.exercises.0.quantity"}},
		{name: "10001 reps of a created exercise", format: FormatForTime, parts: one(Exercise{Name: text("Sled push"), Unit: "reps", Quantity: men(10001)}), wantFields: []string{"parts.0.exercises.0.quantity"}},
		{name: "a bad name, unit and quantity on one created exercise", format: FormatForTime, parts: one(coded("thruster", "reps", men(1)), Exercise{Name: text("x"), Unit: "kilograms", Quantity: men(0)}), wantFields: []string{"parts.0.exercises.1.name", "parts.0.exercises.1.unit", "parts.0.exercises.1.quantity"}},
		{name: "an unknown code and an unknown unit report both", format: FormatForTime, parts: one(coded("burpee", "kilograms", men(1))), wantFields: []string{"parts.0.exercises.0.code", "parts.0.exercises.0.unit"}},
		// Refusals.
		{name: "2 parts", format: FormatForTime, parts: append(one(coded("run", "meters", men(1000))), one(coded("thruster", "reps", men(21)))...), wantFields: []string{"parts"}},
		{name: "a part without exercises", format: FormatForTime, parts: []Part{{}}, wantFields: []string{"parts.0.exercises"}},
		{name: "21 exercises", format: FormatForTime, parts: one(append(twenty, coded("thruster", "reps", men(1)))...), wantFields: []string{"parts.0.exercises"}},
		{name: "an unknown code", format: FormatForTime, parts: one(coded("burpee", "reps", men(10))), wantFields: []string{"parts.0.exercises.0.code"}},
		{name: "a code and a name", format: FormatForTime, parts: one(Exercise{Code: text("thruster"), Name: text("Thruster"), Unit: "reps", Quantity: men(10)}), wantFields: []string{"parts.0.exercises.0.code"}},
		{name: "neither a code nor a name", format: FormatForTime, parts: one(Exercise{Unit: "reps", Quantity: men(10)}), wantFields: []string{"parts.0.exercises.0.code"}},
		{name: "a name too short", format: FormatForTime, parts: one(Exercise{Name: text(" A "), Unit: "reps", Quantity: men(10)}), wantFields: []string{"parts.0.exercises.0.name"}},
		{name: "a name with a line break", format: FormatForTime, parts: one(Exercise{Name: text("Sled\npush"), Unit: "reps", Quantity: men(10)}), wantFields: []string{"parts.0.exercises.0.name"}},
		{name: "a name with a hidden character", format: FormatForTime, parts: one(Exercise{Name: text("Sled\u200bpush"), Unit: "reps", Quantity: men(10)}), wantFields: []string{"parts.0.exercises.0.name"}},
		{name: "a unit the catalogue refuses", format: FormatForTime, parts: one(coded("strict_pull_up", "calories", men(10))), wantFields: []string{"parts.0.exercises.0.unit"}},
		{name: "an unknown unit", format: FormatForTime, parts: one(Exercise{Name: text("Sled push"), Unit: "kilograms", Quantity: men(10)}), wantFields: []string{"parts.0.exercises.0.unit"}},
		{name: "0 reps", format: FormatForTime, parts: one(coded("thruster", "reps", men(0))), wantFields: []string{"parts.0.exercises.0.quantity"}},
		{name: "10001 calories", format: FormatForTime, parts: one(coded("row", "calories", men(10001))), wantFields: []string{"parts.0.exercises.0.quantity"}},
		{name: "100001 m", format: FormatForTime, parts: one(coded("run", "meters", men(100001))), wantFields: []string{"parts.0.exercises.0.quantity"}},
		{name: "0 for the women", format: FormatForTime, parts: one(coded("thruster", "reps", &Quantity{Men: 21, Women: number(0)})), wantFields: []string{"parts.0.exercises.0.quantity"}},
		{name: "every field of an exercise", format: FormatForTime, parts: one(coded("thruster", "reps", men(21)), Exercise{Unit: "kilograms"}), wantFields: []string{"parts.0.exercises.1.code", "parts.0.exercises.1.unit", "parts.0.exercises.1.quantity"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, fields := validateParts(tt.format, tt.parts)
			if !slices.Equal(fields, tt.wantFields) {
				t.Fatalf("fields %v, want %v", fields, tt.wantFields)
			}
		})
	}
}

// TestValidatePartsCleansNames: the name of a created exercise is cleaned
// in the copy returned, the parts given unchanged.
func TestValidatePartsCleansNames(t *testing.T) {
	name := "  Sled   push "
	parts := []Part{{Exercises: []Exercise{{Name: &name, Unit: "meters", Quantity: &Quantity{Men: 20}}}}}
	cleaned, fields := validateParts(FormatForTime, parts)
	if len(fields) > 0 || *cleaned[0].Exercises[0].Name != "Sled push" {
		t.Fatalf("got %+v, %v, want the name cleaned", cleaned, fields)
	}
	if *parts[0].Exercises[0].Name != "  Sled   push " {
		t.Fatalf("the parts given changed: %q", *parts[0].Exercises[0].Name)
	}
}

func TestPartsStorage(t *testing.T) {
	women := 10
	code, name := "air_bike", "Sled push"
	parts := Parts{{Exercises: []Exercise{
		{Code: &code, Unit: "calories", Quantity: &Quantity{Men: 12, Women: &women}},
		{Name: &name, Unit: "meters"},
	}}}
	stored, err := parts.Value()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(stored.([]byte)), `{"code":"air_bike","unit":"calories","quantity":{"men":12,"women":10}}`) {
		t.Fatalf("stored %s", stored)
	}
	var read Parts
	if err := read.Scan(stored); err != nil || !reflect.DeepEqual(read, parts) {
		t.Fatalf("read %+v, %v, want %+v", read, err, parts)
	}
	// None: NULL, read back as none.
	if stored, err := Parts(nil).Value(); stored != nil || err != nil {
		t.Fatalf("no parts stored as %v, %v, want NULL", stored, err)
	}
	if err := read.Scan(nil); err != nil || read != nil {
		t.Fatalf("NULL read as %+v, %v, want none", read, err)
	}
	if err := read.Scan(42); err == nil {
		t.Fatal("a number read as parts")
	}
}
