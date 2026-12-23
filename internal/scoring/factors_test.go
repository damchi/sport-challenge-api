package scoring

import (
	"reflect"
	"testing"
)

// TestDistanceFactors: a challenge applies the factors of the catalogue,
// none when its reference sport has a factor other than 1 (README §2.4).
func TestDistanceFactors(t *testing.T) {
	catalogue := map[string]int{"run": 100, "ride": 30, "swim": 100}
	tests := []struct {
		name           string
		catalogue      map[string]int
		referenceSport string
		want           map[string]int
	}{
		{name: "run challenge: the catalogue", catalogue: catalogue, referenceSport: "run", want: catalogue},
		{name: "ride challenge: none", catalogue: catalogue, referenceSport: "ride", want: nil},
		{name: "reference sport missing from the catalogue: the catalogue", catalogue: catalogue, referenceSport: "yoga", want: catalogue},
		{name: "swim challenge (factor 1): the catalogue", catalogue: catalogue, referenceSport: "swim", want: catalogue},
		{name: "nil catalogue: none to apply", catalogue: nil, referenceSport: "run", want: nil},
		{name: "empty catalogue: none", catalogue: map[string]int{}, referenceSport: "run", want: map[string]int{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := DistanceFactors(tt.catalogue, tt.referenceSport); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("DistanceFactors() = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestWeighMeters: the equivalent distance of one activity, rounded to the
// meter, half a meter up (README §2.4).
func TestWeighMeters(t *testing.T) {
	tests := []struct {
		name           string
		meters, factor int
		want           int
	}{
		{name: "ride 50 km", meters: 50000, factor: 30, want: 15000},
		{name: "below half a meter: down", meters: 10001, factor: 30, want: 3000},
		{name: "half a meter: up", meters: 10005, factor: 30, want: 3002},
		{name: "above half a meter: up", meters: 10002, factor: 30, want: 3001},
		{name: "factor 1: unchanged", meters: 10001, factor: FactorScale, want: 10001},
		{name: "no distance", meters: 0, factor: 30, want: 0},
		{name: "0.3 m: down to 0", meters: 1, factor: 30, want: 0},
		{name: "0.6 m: up to 1", meters: 2, factor: 30, want: 1},
		{name: "exactly 1.5 m: up to 2", meters: 5, factor: 30, want: 2},
		{name: "exactly 4.5 m: up to 5", meters: 15, factor: 30, want: 5},
		{name: "just below 1.5 m: down to 1", meters: 4, factor: 30, want: 1},
		{name: "factor 0.01 at half a meter: up", meters: 50, factor: 1, want: 1},
		{name: "factor 0.01 below half a meter: down", meters: 49, factor: 1, want: 0},
		{name: "long ride, no overflow", meters: 1_000_000_000, factor: 30, want: 300_000_000},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := WeighMeters(tt.meters, tt.factor); got != tt.want {
				t.Fatalf("WeighMeters(%d, %d) = %d, want %d", tt.meters, tt.factor, got, tt.want)
			}
		})
	}
}

// TestWeighMetersRoundsPerActivity: each activity is rounded, then the
// activities add up (README §2.4), so the sum is not the rounded total.
func TestWeighMetersRoundsPerActivity(t *testing.T) {
	const factor = 30
	// Two rides of 5 m: 1.5 m each, 2 m once rounded.
	got := WeighMeters(5, factor) + WeighMeters(5, factor)
	if got != 4 {
		t.Fatalf("sum of rounded activities = %d, want 4", got)
	}
	// Rounding the total instead would give 3 m: the rule forbids it.
	if total := WeighMeters(10, factor); total != 3 {
		t.Fatalf("WeighMeters(10, %d) = %d, want 3", factor, total)
	}
}
