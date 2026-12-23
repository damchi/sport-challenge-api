package scoring

import (
	"reflect"
	"testing"
)

// TestPaceCaps: a challenge applies the pace caps of the catalogue, none
// when its reference sport has a cap itself (README §2.4 bis).
func TestPaceCaps(t *testing.T) {
	catalogue := map[string]int{"walk": 900}
	tests := []struct {
		name           string
		catalogue      map[string]int
		referenceSport string
		want           map[string]int
	}{
		{name: "run challenge: the catalogue", catalogue: catalogue, referenceSport: "run", want: catalogue},
		{name: "walk challenge: none", catalogue: catalogue, referenceSport: "walk", want: nil},
		{name: "hike challenge (no cap): the catalogue", catalogue: catalogue, referenceSport: "hike", want: catalogue},
		{name: "reference sport missing from the catalogue: the catalogue", catalogue: catalogue, referenceSport: "yoga", want: catalogue},
		{name: "nil catalogue: none to apply", catalogue: nil, referenceSport: "run", want: nil},
		{name: "two capped sports, run challenge: both caps", catalogue: map[string]int{"walk": 900, "hike": 800}, referenceSport: "run", want: map[string]int{"walk": 900, "hike": 800}},
		{name: "two capped sports, hike challenge: none for all", catalogue: map[string]int{"walk": 900, "hike": 800}, referenceSport: "hike", want: nil},
		{name: "empty reference sport: the catalogue", catalogue: catalogue, referenceSport: "", want: catalogue},
		{name: "empty catalogue: none", catalogue: map[string]int{}, referenceSport: "run", want: map[string]int{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := PaceCaps(tt.catalogue, tt.referenceSport); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("PaceCaps() = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestCapSeconds: the time one activity counts under a pace cap, at most its
// distance at that pace, rounded to the second, half a second up (README
// §2.4 bis); an activity without distance keeps its duration.
func TestCapSeconds(t *testing.T) {
	metersOf := func(meters int) *int { return &meters }
	tests := []struct {
		name    string
		seconds int
		meters  *int
		pace    int
		want    int
	}{
		{name: "4 h for 9 km: 2 h 15", seconds: 14400, meters: metersOf(9000), pace: 900, want: 8100},
		{name: "4 h for 11 km: 2 h 45", seconds: 14400, meters: metersOf(11000), pace: 900, want: 9900},
		{name: "1 h for 5 km: no cap", seconds: 3600, meters: metersOf(5000), pace: 900, want: 3600},
		{name: "4 h for 10 005 m: 9 004.5 s rounded up", seconds: 14400, meters: metersOf(10005), pace: 900, want: 9005},
		{name: "10 004 m: 9 003.6 s rounded up", seconds: 14400, meters: metersOf(10004), pace: 900, want: 9004},
		{name: "10 001 m: 9 000.9 s rounded up", seconds: 14400, meters: metersOf(10001), pace: 900, want: 9001},
		{name: "1 m: 0.9 s rounded up", seconds: 60, meters: metersOf(1), pace: 900, want: 1},
		{name: "just below the cap: its duration", seconds: 8099, meters: metersOf(9000), pace: 900, want: 8099},
		{name: "at the cap: its duration", seconds: 8100, meters: metersOf(9000), pace: 900, want: 8100},
		{name: "just above the cap: the cap", seconds: 8101, meters: metersOf(9000), pace: 900, want: 8100},
		{name: "exactly half a second (1 m at 500 s/km): rounded up", seconds: 60, meters: metersOf(1), pace: 500, want: 1},
		{name: "just under half a second (1 m at 499 s/km): rounded down", seconds: 60, meters: metersOf(1), pace: 499, want: 0},
		{name: "whole seconds (10 m at 900 s/km): no rounding", seconds: 60, meters: metersOf(10), pace: 900, want: 9},
		{name: "zero duration with distance: 0", seconds: 0, meters: metersOf(5000), pace: 900, want: 0},
		{name: "zero duration without distance: 0", seconds: 0, meters: nil, pace: 900, want: 0},
		{name: "ultra distance (100 km in 40 h): capped at 25 h", seconds: 144000, meters: metersOf(100000), pace: 900, want: 90000},
		{name: "distance 0: no time", seconds: 3600, meters: metersOf(0), pace: 900, want: 0},
		{name: "without distance: its duration", seconds: 14400, meters: nil, pace: 900, want: 14400},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := CapSeconds(tt.seconds, tt.meters, tt.pace); got != tt.want {
				t.Fatalf("CapSeconds(%d, %v, %d) = %d, want %d", tt.seconds, tt.meters, tt.pace, got, tt.want)
			}
		})
	}
}
