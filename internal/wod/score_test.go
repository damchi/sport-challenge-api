package wod

import (
	"math"
	"reflect"
	"testing"

	"github.com/damchi/sport-challenge-api/internal/scoring"
)

func TestValidateScore(t *testing.T) {
	capped := Part{ScoreType: scoring.ScoreTime, TimeCapSeconds: ptr(600)}
	kg := Part{ScoreType: scoring.ScoreLoad, LoadUnit: ptr("kg")}
	lbs := Part{ScoreType: scoring.ScoreLoad, LoadUnit: ptr("lbs")}
	height := Part{ScoreType: scoring.ScoreHeightDistance}
	tests := []struct {
		name string
		part Part
		s    ScoreDraft
		want string // "" valid, the fields of validation_failed, or the internal error
		out  Score  // when valid
	}{
		{"a time of 4 h, Rx", Part{ScoreType: scoring.ScoreTime}, ScoreDraft{TimeSeconds: ptr(14400), Rx: true}, "", Score{TimeSeconds: ptr(14400), Rx: true}},
		{"a time over 4 h", Part{ScoreType: scoring.ScoreTime}, ScoreDraft{TimeSeconds: ptr(14401)}, "time_seconds", Score{}},
		{"a time of 0", Part{ScoreType: scoring.ScoreTime}, ScoreDraft{TimeSeconds: ptr(0)}, "time_seconds", Score{}},
		{"no time", Part{ScoreType: scoring.ScoreTime}, ScoreDraft{}, "time_seconds", Score{}},
		{"reps without a cap", Part{ScoreType: scoring.ScoreTime}, ScoreDraft{Reps: ptr(50)}, "reps,time_seconds", Score{}},
		{"a time at the cap", capped, ScoreDraft{TimeSeconds: ptr(600)}, "", Score{TimeSeconds: ptr(600)}},
		{"a time over the cap", capped, ScoreDraft{TimeSeconds: ptr(601)}, "time_seconds", Score{}},
		{"reps at the cap (Q2)", capped, ScoreDraft{Reps: ptr(10000)}, "", Score{Reps: ptr(10000)}},
		{"no rep at the cap", capped, ScoreDraft{Reps: ptr(0)}, "reps", Score{}},
		{"a time and reps at the cap", capped, ScoreDraft{TimeSeconds: ptr(500), Reps: ptr(87)}, "reps,time_seconds", Score{}},
		{"rounds and reps", Part{ScoreType: scoring.ScoreRoundsReps}, ScoreDraft{Rounds: ptr(10000), Reps: ptr(10000)}, "", Score{Rounds: ptr(10000), Reps: ptr(10000)}},
		{"rounds only", Part{ScoreType: scoring.ScoreRoundsReps}, ScoreDraft{Rounds: ptr(5), Reps: ptr(0)}, "", Score{Rounds: ptr(5), Reps: ptr(0)}},
		{"reps only", Part{ScoreType: scoring.ScoreRoundsReps}, ScoreDraft{Rounds: ptr(0), Reps: ptr(12)}, "", Score{Rounds: ptr(0), Reps: ptr(12)}},
		{"no round nor rep", Part{ScoreType: scoring.ScoreRoundsReps}, ScoreDraft{Rounds: ptr(0), Reps: ptr(0)}, "reps,rounds", Score{}},
		{"rounds without reps", Part{ScoreType: scoring.ScoreRoundsReps}, ScoreDraft{Rounds: ptr(5)}, "reps", Score{}},
		{"too many rounds", Part{ScoreType: scoring.ScoreRoundsReps}, ScoreDraft{Rounds: ptr(10001), Reps: ptr(1)}, "rounds", Score{}},
		{"negative reps", Part{ScoreType: scoring.ScoreRoundsReps}, ScoreDraft{Rounds: ptr(1), Reps: ptr(-1)}, "reps", Score{}},
		{"reps, Rx", Part{ScoreType: scoring.ScoreReps}, ScoreDraft{Reps: ptr(10000), Rx: true}, "", Score{Reps: ptr(10000), Rx: true}},
		{"too many reps", Part{ScoreType: scoring.ScoreReps}, ScoreDraft{Reps: ptr(10001)}, "reps", Score{}},
		{"calories", Part{ScoreType: scoring.ScoreCalories}, ScoreDraft{Calories: ptr(1)}, "", Score{Calories: ptr(1)}},
		{"no calorie", Part{ScoreType: scoring.ScoreCalories}, ScoreDraft{Calories: ptr(0)}, "calories", Score{}},
		{"a load in kg, to the gram", kg, ScoreDraft{Load: ptr(102.5)}, "", Score{LoadGrams: ptr(102500)}},
		{"500 kg", kg, ScoreDraft{Load: ptr(500.0)}, "", Score{LoadGrams: ptr(500000)}},
		{"a gram over 500 kg", kg, ScoreDraft{Load: ptr(500.001)}, "load", Score{}},
		{"1 102 lbs, rounded to the gram, under 500 kg", lbs, ScoreDraft{Load: ptr(1102.0)}, "", Score{LoadGrams: ptr(499859)}},
		{"1 103 lbs, over 500 kg", lbs, ScoreDraft{Load: ptr(1103.0)}, "load", Score{}},
		{"a load under half a gram", kg, ScoreDraft{Load: ptr(0.0004)}, "load", Score{}},
		{"a negative load", kg, ScoreDraft{Load: ptr(-10.0)}, "load", Score{}},
		{"not a number", kg, ScoreDraft{Load: ptr(math.NaN())}, "load", Score{}},
		{"a height, to the centimetre", height, ScoreDraft{HeightDistance: ptr(1.27)}, "", Score{HeightDistanceCM: ptr(127)}},
		{"10 000 m", height, ScoreDraft{HeightDistance: ptr(10000.0)}, "", Score{HeightDistanceCM: ptr(1000000)}},
		{"a centimetre over 10 000 m", height, ScoreDraft{HeightDistance: ptr(10000.01)}, "height_distance_meters", Score{}},
		{"no height", height, ScoreDraft{}, "height_distance_meters", Score{}},
		{"fields of other types", Part{ScoreType: scoring.ScoreReps}, ScoreDraft{
			Reps: ptr(10), TimeSeconds: ptr(1), Rounds: ptr(1), Calories: ptr(1), Load: ptr(1.0), HeightDistance: ptr(1.0),
		}, "calories,height_distance_meters,load,rounds,time_seconds", Score{}},
		{"a part without a score type (Q-B, Q-E)", Part{FixedDurationSeconds: ptr(900), RepsCounted: true}, ScoreDraft{Reps: ptr(10)}, "part_id", Score{}},
		{"an unknown score type, an internal error", Part{ScoreType: "weight"}, ScoreDraft{}, `wod: unknown score type "weight"`, Score{}},
		{"a load without unit", Part{ScoreType: scoring.ScoreLoad}, ScoreDraft{Load: ptr(1.0)}, "wod: part for load without a known unit", Score{}},
		{"a load in grams", Part{ScoreType: scoring.ScoreLoad, LoadUnit: ptr("g")}, ScoreDraft{Load: ptr(1.0)}, "wod: part for load without a known unit", Score{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ValidateScore(tt.part, tt.s)
			if outcome(err) != tt.want || (err == nil && !reflect.DeepEqual(got, tt.out)) {
				t.Errorf("ValidateScore() = %+v, %v; want %+v, %q", got, err, tt.out, tt.want)
			}
		})
	}
}
