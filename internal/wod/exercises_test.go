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
	decimal := func(value float64) *float64 { return &value }
	loaded := func(item Exercise, load *Measure, scaled *Scaled) Exercise {
		item.Load, item.Scaled = load, scaled
		return item
	}
	raised := func(item Exercise, height *Measure) Exercise {
		item.Height = height
		return item
	}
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
		// Loads, heights and scaled versions (SC-API-764, Q-AD, Q-AE).
		{name: "back squats 135/95 lbs, scaled to 95/65 lbs", format: FormatForTime, parts: one(loaded(coded("back_squat", "reps", men(10)), &Measure{Men: 135, Women: decimal(95), Unit: "lbs"}, &Scaled{Load: &Measure{Men: 95, Women: decimal(65), Unit: "lbs"}}))},
		{name: "box jumps 30/24 in, scaled to 24/20 in", format: FormatForTime, parts: one(loaded(raised(coded("box_jump", "reps", men(15)), &Measure{Men: 30, Women: decimal(24), Unit: "in"}), nil, &Scaled{Height: &Measure{Men: 24, Women: decimal(20), Unit: "in"}}))},
		{name: "toes-to-bar scaled to hanging knee raises", format: FormatAMRAP, parts: one(loaded(coded("toes_to_bar", "reps", men(10)), nil, &Scaled{Name: text("Hanging knee raises")}))},
		{name: "another exercise of the catalogue and fewer reps", format: FormatForTime, parts: one(loaded(coded("bar_muscle_up", "reps", men(10)), nil, &Scaled{Code: text("strict_pull_up"), Quantity: men(15)}))},
		{name: "a weighted pull-up", format: FormatForTime, parts: one(loaded(coded("strict_pull_up", "reps", men(5)), &Measure{Men: 20, Unit: "kg"}, nil))},
		{name: "bounds of a load", format: FormatForTime, parts: one(loaded(coded("deadlift", "reps", men(5)), &Measure{Men: 1000, Women: decimal(0.5), Unit: "kg"}, nil))},
		{name: "bounds of a height in cm", format: FormatForTime, parts: one(raised(coded("box_jump", "reps", men(5)), &Measure{Men: 500, Women: decimal(1), Unit: "cm"}))},
		{name: "bounds of a height in inches", format: FormatForTime, parts: one(raised(coded("box_jump", "reps", men(5)), &Measure{Men: 200, Women: decimal(0.5), Unit: "in"}))},
		{name: "a load not by 0.5", format: FormatForTime, parts: one(loaded(coded("deadlift", "reps", men(5)), &Measure{Men: 100.25, Unit: "kg"}, nil)), wantFields: []string{"parts.0.exercises.0.load"}},
		{name: "a load of 0 for the women", format: FormatForTime, parts: one(loaded(coded("deadlift", "reps", men(5)), &Measure{Men: 100, Women: decimal(0), Unit: "lbs"}, nil)), wantFields: []string{"parts.0.exercises.0.load"}},
		{name: "a load over 1000", format: FormatForTime, parts: one(loaded(coded("deadlift", "reps", men(5)), &Measure{Men: 1000.5, Unit: "kg"}, nil)), wantFields: []string{"parts.0.exercises.0.load"}},
		{name: "a load in cm", format: FormatForTime, parts: one(loaded(coded("deadlift", "reps", men(5)), &Measure{Men: 100, Unit: "cm"}, nil)), wantFields: []string{"parts.0.exercises.0.load"}},
		{name: "a height in cm not whole", format: FormatForTime, parts: one(raised(coded("box_jump", "reps", men(5)), &Measure{Men: 60.5, Unit: "cm"})), wantFields: []string{"parts.0.exercises.0.height"}},
		{name: "a height of 0.5 cm", format: FormatForTime, parts: one(raised(coded("box_jump", "reps", men(5)), &Measure{Men: 0.5, Unit: "cm"})), wantFields: []string{"parts.0.exercises.0.height"}},
		{name: "a height over 200 in", format: FormatForTime, parts: one(raised(coded("box_jump", "reps", men(5)), &Measure{Men: 200.5, Unit: "in"})), wantFields: []string{"parts.0.exercises.0.height"}},
		{name: "a height in inches not by 0.5", format: FormatForTime, parts: one(raised(coded("box_jump", "reps", men(5)), &Measure{Men: 24, Women: decimal(20.2), Unit: "in"})), wantFields: []string{"parts.0.exercises.0.height"}},
		{name: "a height in kg", format: FormatForTime, parts: one(raised(coded("box_jump", "reps", men(5)), &Measure{Men: 24, Unit: "kg"})), wantFields: []string{"parts.0.exercises.0.height"}},
		{name: "an empty scaled version", format: FormatForTime, parts: one(loaded(coded("thruster", "reps", men(21)), nil, &Scaled{})), wantFields: []string{"parts.0.exercises.0.scaled"}},
		{name: "a scaled version with a code and a name", format: FormatForTime, parts: one(loaded(coded("toes_to_bar", "reps", men(10)), nil, &Scaled{Code: text("strict_pull_up"), Name: text("Knee raises")})), wantFields: []string{"parts.0.exercises.0.scaled.code"}},
		{name: "a scaled exercise refusing the unit", format: FormatForTime, parts: one(loaded(coded("toes_to_bar", "reps", men(10)), nil, &Scaled{Code: text("run")})), wantFields: []string{"parts.0.exercises.0.scaled.code"}},
		{name: "an invalid unit reported on the exercise alone", format: FormatForTime, parts: one(loaded(coded("toes_to_bar", "kilograms", men(10)), nil, &Scaled{Code: text("strict_pull_up")})), wantFields: []string{"parts.0.exercises.0.unit"}},
		{name: "a scaled exercise unknown", format: FormatForTime, parts: one(loaded(coded("toes_to_bar", "reps", men(10)), nil, &Scaled{Code: text("burpee")})), wantFields: []string{"parts.0.exercises.0.scaled.code"}},
		{name: "a scaled name too short", format: FormatForTime, parts: one(loaded(coded("toes_to_bar", "reps", men(10)), nil, &Scaled{Name: text("K")})), wantFields: []string{"parts.0.exercises.0.scaled.name"}},
		{name: "every field of a scaled version out of bounds", format: FormatForTime, parts: one(loaded(coded("thruster", "reps", men(21)), nil, &Scaled{Quantity: men(0), Load: &Measure{Men: 0.2, Unit: "kg"}, Height: &Measure{Men: 10, Unit: "lbs"}})), wantFields: []string{"parts.0.exercises.0.scaled.quantity", "parts.0.exercises.0.scaled.load", "parts.0.exercises.0.scaled.height"}},
		{name: "a max with a load, a height and a scaled version", format: FormatMax, parts: one(raised(loaded(coded("deadlift", "reps", nil), &Measure{Men: 100, Unit: "kg"}, &Scaled{Quantity: men(3)}), &Measure{Men: 20, Unit: "cm"})), wantFields: []string{"parts.0.exercises.0.load", "parts.0.exercises.0.height", "parts.0.exercises.0.scaled"}},
		{name: "a scaled name with a hidden character", format: FormatForTime, parts: one(loaded(coded("toes_to_bar", "reps", men(10)), nil, &Scaled{Name: text("Knee\u200braises")})), wantFields: []string{"parts.0.exercises.0.scaled.name"}},
		{name: "a negative load", format: FormatForTime, parts: one(loaded(coded("deadlift", "reps", men(5)), &Measure{Men: -5, Unit: "kg"}, nil)), wantFields: []string{"parts.0.exercises.0.load"}},
		{name: "a load over 1000 lbs for the women", format: FormatForTime, parts: one(loaded(coded("deadlift", "reps", men(5)), &Measure{Men: 100, Women: decimal(1000.5), Unit: "lbs"}, nil)), wantFields: []string{"parts.0.exercises.0.load"}},
		{name: "a height of 0 cm", format: FormatForTime, parts: one(raised(coded("box_jump", "reps", men(5)), &Measure{Men: 0, Unit: "cm"})), wantFields: []string{"parts.0.exercises.0.height"}},
		{name: "a height over 500 cm", format: FormatForTime, parts: one(raised(coded("box_jump", "reps", men(5)), &Measure{Men: 500, Women: decimal(501), Unit: "cm"})), wantFields: []string{"parts.0.exercises.0.height"}},
		{name: "a height of 0 in", format: FormatForTime, parts: one(raised(coded("box_jump", "reps", men(5)), &Measure{Men: 0, Unit: "in"})), wantFields: []string{"parts.0.exercises.0.height"}},
		{name: "a max with a load only", format: FormatMax, parts: one(loaded(coded("deadlift", "reps", nil), &Measure{Men: 100, Unit: "kg"}, nil)), wantFields: []string{"parts.0.exercises.0.load"}},
		{name: "a max with a scaled version only", format: FormatMax, parts: one(loaded(coded("deadlift", "reps", nil), nil, &Scaled{Name: text("Romanian deadlift")})), wantFields: []string{"parts.0.exercises.0.scaled"}},
		{name: "a max with an empty scaled version reports scaled once", format: FormatMax, parts: one(loaded(coded("deadlift", "reps", nil), nil, &Scaled{})), wantFields: []string{"parts.0.exercises.0.scaled"}},
		{name: "a scaled name for an exercise in meters", format: FormatForTime, parts: one(loaded(coded("run", "meters", men(800)), nil, &Scaled{Name: text("Ski erg")}))},
		{name: "a scaled exercise refusing the calories unit", format: FormatForTime, parts: one(loaded(coded("row", "calories", men(20)), nil, &Scaled{Code: text("strict_pull_up")})), wantFields: []string{"parts.0.exercises.0.scaled.code"}},
		{name: "a scaled quantity over 100000 m", format: FormatForTime, parts: one(loaded(coded("run", "meters", men(800)), nil, &Scaled{Quantity: men(100001)})), wantFields: []string{"parts.0.exercises.0.scaled.quantity"}},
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
		{Code: &code, Unit: "reps", Load: &Measure{Men: 62.5, Unit: "kg"}, Scaled: &Scaled{Name: &name, Height: &Measure{Men: 24, Unit: "in"}}},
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
