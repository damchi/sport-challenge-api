package exercise

import (
	"regexp"
	"testing"
)

var snakeCase = regexp.MustCompile(`^[a-z]+(_[a-z]+)*$`)

func TestCatalogue(t *testing.T) {
	catalogue := Catalogue()
	if len(catalogue) != 16 {
		t.Fatalf("%d exercises, want the 16 of README §2.5", len(catalogue))
	}
	known := map[Unit]bool{Reps: true, Meters: true, Calories: true}
	for index, exercise := range catalogue {
		if !snakeCase.MatchString(exercise.Code) {
			t.Errorf("code %q is not snake_case", exercise.Code)
		}
		// Strictly increasing codes: sorted, hence unique.
		if index > 0 && catalogue[index-1].Code >= exercise.Code {
			t.Errorf("code %q comes after %q, want sorted and unique", exercise.Code, catalogue[index-1].Code)
		}
		if len(exercise.Units) == 0 {
			t.Errorf("%s has no unit", exercise.Code)
		}
		for _, unit := range exercise.Units {
			if !known[unit] {
				t.Errorf("%s has unknown unit %q", exercise.Code, unit)
			}
		}
		if exercise.TakesLoad && exercise.TakesHeight {
			t.Errorf("%s takes a load and a height, want one at most", exercise.Code)
		}
	}
}
