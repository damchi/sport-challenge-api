package wod

import (
	"context"
	"testing"
	"time"

	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/platform/clock"
)

func TestValidateResult(t *testing.T) {
	amrap := WOD{Format: FormatAMRAP, DurationSeconds: ptr(1200)}
	forTime := WOD{Format: FormatForTime}
	capped := WOD{Format: FormatForTime, TimeCapSeconds: ptr(600)}
	deathBy := WOD{Format: FormatEMOM, Variant: ptr(VariantDeathBy), DurationSeconds: ptr(1200)}
	cumulative := WOD{Format: FormatEMOM, Variant: ptr(VariantCumulativeTime), DurationSeconds: ptr(600)}
	maxReps := WOD{Format: FormatEMOM, Variant: ptr(VariantMaxReps), DurationSeconds: ptr(600)}
	tabata := WOD{Format: FormatTabata, Variant: ptr(VariantTotal)}
	lowest := WOD{Format: FormatTabata, Variant: ptr(VariantLowestInterval)}
	kg := WOD{Format: FormatMax, MaxUnit: ptr("kg")}
	lbs := WOD{Format: FormatMax, MaxUnit: ptr("lbs")}
	cm := WOD{Format: FormatMax, MaxUnit: ptr("cm")}
	inches := WOD{Format: FormatMax, MaxUnit: ptr("in"), DurationSeconds: ptr(600)}
	timedKg := WOD{Format: FormatMax, MaxUnit: ptr("kg"), DurationSeconds: ptr(600)}
	tests := []struct {
		name   string
		wod    WOD
		result ResultDraft
		want   string // "" valid, else the fields of validation_failed
	}{
		{"an AMRAP, 5 + 25", amrap, ResultDraft{Rounds: ptr(5), Reps: ptr(25)}, ""},
		{"an AMRAP, 10 000 + 10 000", amrap, ResultDraft{Rounds: ptr(10000), Reps: ptr(10000)}, ""},
		{"an AMRAP, 0 + 0", amrap, ResultDraft{Rounds: ptr(0), Reps: ptr(0)}, ""},
		{"an AMRAP without reps", amrap, ResultDraft{Rounds: ptr(5)}, "reps"},
		{"an AMRAP without rounds", amrap, ResultDraft{Reps: ptr(25)}, "rounds"},
		{"an AMRAP with a time", amrap, ResultDraft{Rounds: ptr(5), Reps: ptr(25), TimeSeconds: ptr(600)}, "time_seconds"},
		{"an AMRAP, too many rounds", amrap, ResultDraft{Rounds: ptr(10001), Reps: ptr(0)}, "rounds"},
		{"an AMRAP, negative reps", amrap, ResultDraft{Rounds: ptr(5), Reps: ptr(-1)}, "reps"},
		{"an AMRAP, negative rounds", amrap, ResultDraft{Rounds: ptr(-1), Reps: ptr(0)}, "rounds"},
		{"an AMRAP, too many reps", amrap, ResultDraft{Rounds: ptr(0), Reps: ptr(10001)}, "reps"},
		{"an AMRAP, rounds and reps both too many", amrap, ResultDraft{Rounds: ptr(10001), Reps: ptr(10001)}, "reps,rounds"},
		{"an AMRAP without a result", amrap, ResultDraft{}, "reps,rounds"},
		{"a For Time of 4 h", forTime, ResultDraft{TimeSeconds: ptr(14400)}, ""},
		{"a For Time over 4 h", forTime, ResultDraft{TimeSeconds: ptr(14401)}, "time_seconds"},
		{"a For Time of 1 s", forTime, ResultDraft{TimeSeconds: ptr(1)}, ""},
		{"a For Time of 0 s", forTime, ResultDraft{TimeSeconds: ptr(0)}, "time_seconds"},
		{"a For Time without a time", forTime, ResultDraft{}, "time_seconds"},
		{"reps of a For Time without a cap", forTime, ResultDraft{Reps: ptr(50)}, "reps,time_seconds"},
		{"a For Time without a cap, negative time", forTime, ResultDraft{TimeSeconds: ptr(-1)}, "time_seconds"},
		{"rounds of a For Time without a cap", forTime, ResultDraft{TimeSeconds: ptr(500), Rounds: ptr(3)}, "rounds"},
		{"a For Time at its cap, finished (Q-D)", capped, ResultDraft{TimeSeconds: ptr(600)}, ""},
		{"a For Time over its cap", capped, ResultDraft{TimeSeconds: ptr(601)}, "time_seconds"},
		{"reps at the cap, not finished (Q-D)", capped, ResultDraft{Reps: ptr(87)}, ""},
		{"0 rep at the cap", capped, ResultDraft{Reps: ptr(0)}, ""},
		{"too many reps at the cap", capped, ResultDraft{Reps: ptr(10001)}, "reps"},
		{"a time and reps at the cap", capped, ResultDraft{TimeSeconds: ptr(500), Reps: ptr(87)}, "reps,time_seconds"},
		{"rounds of a For Time", capped, ResultDraft{TimeSeconds: ptr(500), Rounds: ptr(3)}, "rounds"},
		{"a For Time of 1 s at its cap", capped, ResultDraft{TimeSeconds: ptr(1)}, ""},
		{"a For Time of 0 s at its cap", capped, ResultDraft{TimeSeconds: ptr(0)}, "time_seconds"},
		{"a For Time with a cap, without a result", capped, ResultDraft{}, "time_seconds"},
		{"a For Time with a cap, just under it", capped, ResultDraft{TimeSeconds: ptr(599)}, ""},
		{"10 000 reps at the cap", capped, ResultDraft{Reps: ptr(10000)}, ""},
		{"negative reps at the cap", capped, ResultDraft{Reps: ptr(-1)}, "reps"},
		{"a time over the cap and reps at the cap", capped, ResultDraft{TimeSeconds: ptr(601), Reps: ptr(87)}, "reps,time_seconds"},
		{"reps and rounds at the cap", capped, ResultDraft{Reps: ptr(87), Rounds: ptr(3)}, "rounds"},
		{"an EMOM Death by, its 20 minutes", deathBy, ResultDraft{Rounds: ptr(20), Reps: ptr(3)}, ""},
		{"an EMOM Death by beyond its minutes", deathBy, ResultDraft{Rounds: ptr(21), Reps: ptr(0)}, "rounds"},
		{"an EMOM Death by, 0 round", deathBy, ResultDraft{Rounds: ptr(0), Reps: ptr(0)}, ""},
		{"an EMOM Death by, negative rounds", deathBy, ResultDraft{Rounds: ptr(-1), Reps: ptr(0)}, "rounds"},
		{"an EMOM Death by, 10 000 reps", deathBy, ResultDraft{Rounds: ptr(20), Reps: ptr(10000)}, ""},
		{"an EMOM Death by, too many reps", deathBy, ResultDraft{Rounds: ptr(20), Reps: ptr(10001)}, "reps"},
		{"an EMOM Death by, just under its minutes", deathBy, ResultDraft{Rounds: ptr(19), Reps: ptr(0)}, ""},
		{"an EMOM Death by without reps", deathBy, ResultDraft{Rounds: ptr(5)}, "reps"},
		{"an EMOM Death by without rounds", deathBy, ResultDraft{Reps: ptr(5)}, "rounds"},
		{"an EMOM Death by with a time", deathBy, ResultDraft{Rounds: ptr(5), Reps: ptr(5), TimeSeconds: ptr(300)}, "time_seconds"},
		{"an EMOM Temps cumulé of its duration", cumulative, ResultDraft{TimeSeconds: ptr(600)}, ""},
		{"an EMOM Temps cumulé beyond its duration", cumulative, ResultDraft{TimeSeconds: ptr(601)}, "time_seconds"},
		{"reps of an EMOM Temps cumulé", cumulative, ResultDraft{TimeSeconds: ptr(300), Reps: ptr(10)}, "reps"},
		{"an EMOM Temps cumulé of 1 s", cumulative, ResultDraft{TimeSeconds: ptr(1)}, ""},
		{"an EMOM Temps cumulé of 0 s", cumulative, ResultDraft{TimeSeconds: ptr(0)}, "time_seconds"},
		{"an EMOM Temps cumulé just under its duration", cumulative, ResultDraft{TimeSeconds: ptr(599)}, ""},
		{"an EMOM Temps cumulé without a time", cumulative, ResultDraft{}, "time_seconds"},
		{"rounds of an EMOM Temps cumulé", cumulative, ResultDraft{TimeSeconds: ptr(300), Rounds: ptr(2)}, "rounds"},
		{"an EMOM Max reps", maxReps, ResultDraft{Reps: ptr(10000)}, ""},
		{"an EMOM Max reps, too many", maxReps, ResultDraft{Reps: ptr(10001)}, "reps"},
		{"an EMOM Max reps, 0 rep", maxReps, ResultDraft{Reps: ptr(0)}, ""},
		{"an EMOM Max reps, negative reps", maxReps, ResultDraft{Reps: ptr(-1)}, "reps"},
		{"an EMOM Max reps without reps", maxReps, ResultDraft{}, "reps"},
		{"an EMOM Max reps with rounds", maxReps, ResultDraft{Reps: ptr(50), Rounds: ptr(2)}, "rounds"},
		{"an EMOM Max reps with a time", maxReps, ResultDraft{Reps: ptr(50), TimeSeconds: ptr(300)}, "time_seconds"},
		{"a Tabata Total in reps", tabata, ResultDraft{Reps: ptr(150)}, ""},
		{"a Tabata without reps", tabata, ResultDraft{}, "reps"},
		{"a Tabata with rounds and a time", tabata, ResultDraft{Reps: ptr(150), Rounds: ptr(8), TimeSeconds: ptr(240)}, "rounds,time_seconds"},
		{"a Tabata Total, 10 000 reps", tabata, ResultDraft{Reps: ptr(10000)}, ""},
		{"a Tabata Total, too many reps", tabata, ResultDraft{Reps: ptr(10001)}, "reps"},
		{"a Tabata Total, negative reps", tabata, ResultDraft{Reps: ptr(-1)}, "reps"},
		{"a Tabata Total with a time", tabata, ResultDraft{Reps: ptr(150), TimeSeconds: ptr(240)}, "time_seconds"},
		{"a Tabata Pire intervalle, 0 rep", lowest, ResultDraft{Reps: ptr(0)}, ""},
		{"a Tabata Pire intervalle, too many reps", lowest, ResultDraft{Reps: ptr(10001)}, "reps"},
		{"a Tabata Pire intervalle without reps", lowest, ResultDraft{}, "reps"},
		{"a Tabata Pire intervalle with rounds", lowest, ResultDraft{Reps: ptr(10), Rounds: ptr(8)}, "rounds"},
		{"a Max in kg, 0.5", kg, ResultDraft{MaxValue: ptr(0.5)}, ""},
		{"a Max in kg, 1000", kg, ResultDraft{MaxValue: ptr(1000.0)}, ""},
		{"a Max in kg, 102.5", kg, ResultDraft{MaxValue: ptr(102.5)}, ""},
		{"a Max in kg, 0", kg, ResultDraft{MaxValue: ptr(0.0)}, "max_value"},
		{"a Max in kg, 1000.5", kg, ResultDraft{MaxValue: ptr(1000.5)}, "max_value"},
		{"a Max in kg, not by 0.5", kg, ResultDraft{MaxValue: ptr(102.3)}, "max_value"},
		{"a Max in lbs, 0.5", lbs, ResultDraft{MaxValue: ptr(0.5)}, ""},
		{"a Max in lbs, 1000.5", lbs, ResultDraft{MaxValue: ptr(1000.5)}, "max_value"},
		{"a Max in cm, 1", cm, ResultDraft{MaxValue: ptr(1.0)}, ""},
		{"a Max in cm, 500", cm, ResultDraft{MaxValue: ptr(500.0)}, ""},
		{"a Max in cm, 0.5", cm, ResultDraft{MaxValue: ptr(0.5)}, "max_value"},
		{"a Max in cm, 501", cm, ResultDraft{MaxValue: ptr(501.0)}, "max_value"},
		{"a Max in cm, not whole", cm, ResultDraft{MaxValue: ptr(60.5)}, "max_value"},
		// Box jumps in inches, by 0.5 (Q-AD).
		{"a Max in inches, 36", inches, ResultDraft{MaxValue: ptr(36.0)}, ""},
		{"a Max in inches, 36.5", inches, ResultDraft{MaxValue: ptr(36.5)}, ""},
		{"a Max in inches, 0.5", inches, ResultDraft{MaxValue: ptr(0.5)}, ""},
		{"a Max in inches, 200", inches, ResultDraft{MaxValue: ptr(200.0)}, ""},
		{"a Max in inches, 36.3", inches, ResultDraft{MaxValue: ptr(36.3)}, "max_value"},
		{"a Max in inches, 0", inches, ResultDraft{MaxValue: ptr(0.0)}, "max_value"},
		{"a Max in inches, 201", inches, ResultDraft{MaxValue: ptr(201.0)}, "max_value"},
		{"a Max in inches, 200.5", inches, ResultDraft{MaxValue: ptr(200.5)}, "max_value"},
		{"a Max in inches, 199.5", inches, ResultDraft{MaxValue: ptr(199.5)}, ""},
		{"a Max in inches, 0.25 is not by 0.5", inches, ResultDraft{MaxValue: ptr(0.25)}, "max_value"},
		{"a Max in inches, negative", inches, ResultDraft{MaxValue: ptr(-1.0)}, "max_value"},
		{"a Max in inches without a value", inches, ResultDraft{}, "max_value"},
		{"a timed Max counts the value like an untimed one (Q-Y)", timedKg, ResultDraft{MaxValue: ptr(102.5)}, ""},
		{"a timed Max with a time (the duration is not a cap)", timedKg, ResultDraft{MaxValue: ptr(100.0), TimeSeconds: ptr(300)}, "time_seconds"},
		{"a Max without a value", kg, ResultDraft{}, "max_value"},
		{"a Max with a time, rounds and reps", kg, ResultDraft{MaxValue: ptr(100.0), TimeSeconds: ptr(60), Rounds: ptr(1), Reps: ptr(1)}, "reps,rounds,time_seconds"},
		{"a For Time with a max value", forTime, ResultDraft{TimeSeconds: ptr(300), MaxValue: ptr(100.0)}, "max_value"},
		{"a Max without a unit, an internal error", WOD{Format: FormatMax}, ResultDraft{MaxValue: ptr(100.0)}, `wod: max without a known unit ""`},
		{"a Tabata without a variant, an internal error", WOD{Format: FormatTabata}, ResultDraft{Reps: ptr(10)}, `wod: no way of counting for format "tabata", variant ""`},
		{"an EMOM Death by without a duration, an internal error", WOD{Format: FormatEMOM, Variant: ptr(VariantDeathBy)}, ResultDraft{Rounds: ptr(1), Reps: ptr(0)}, "wod: emom death_by without a duration"},
		{"an EMOM Temps cumulé without a duration, an internal error", WOD{Format: FormatEMOM, Variant: ptr(VariantCumulativeTime)}, ResultDraft{TimeSeconds: ptr(60)}, "wod: emom cumulative_time without a duration"},
		{"a WOD without a format, an internal error (§5.4: always typed)", WOD{}, ResultDraft{Reps: ptr(10)}, `wod: no way of counting for format "", variant ""`},
		{"an EMOM without a variant, an internal error", WOD{Format: FormatEMOM, DurationSeconds: ptr(600)}, ResultDraft{Reps: ptr(10)}, `wod: no way of counting for format "emom", variant ""`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := ValidateResult(tt.wod, tt.result); outcome(err) != tt.want {
				t.Errorf("ValidateResult() = %v; want %q", err, tt.want)
			}
		})
	}
}

// racingResults is the storage of a WOD userID entered on another activity
// while their result was being recorded: not seen before, refused at the
// insertion.
type racingResults struct {
	repository
	wod WOD
}

func (r racingResults) PeekWODTargets(context.Context, []string) ([]WOD, error) {
	return []WOD{r.wod}, nil
}

func (r racingResults) WODTargets(context.Context, []string) ([]WOD, error) {
	return []WOD{r.wod}, nil
}

func (racingResults) CarriedElsewhere(context.Context, string, string, []string) (bool, error) {
	return false, nil
}

func (racingResults) DeleteReplacedResults(context.Context, string, []string) error { return nil }

func (racingResults) InsertResults(context.Context, []StoredResult) error { return errResultEntered }

// A WOD entered at the same time on another activity answers
// wod_already_entered too (Q3), once its result is valid: Rx/Scaled for every
// way of counting but a Max, which has none (Q-T).
func TestRecordResultsRace(t *testing.T) {
	forTime := WOD{ID: "wod", Format: FormatForTime}
	maxWOD := WOD{ID: "wod", Format: FormatMax, MaxUnit: ptr("kg")}
	timed, lifted := ResultDraft{TimeSeconds: ptr(300)}, ResultDraft{MaxValue: ptr(100.0)}
	tests := []struct {
		name  string
		wod   WOD
		entry ResultEntry
		want  string // the fields of validation_failed, "" for valid (then wod_already_entered)
	}{
		{"a For Time, Scaled", forTime, ResultEntry{WODID: "wod", Rx: ptr(false), ResultDraft: timed}, ""},
		{"a For Time without rx", forTime, ResultEntry{WODID: "wod", ResultDraft: timed}, "wod_results.0.rx"},
		{"a Max without rx", maxWOD, ResultEntry{WODID: "wod", ResultDraft: lifted}, ""},
		{"a Max with rx", maxWOD, ResultEntry{WODID: "wod", Rx: ptr(false), ResultDraft: lifted}, "wod_results.0.rx"},
		{"a Max without a value", maxWOD, ResultEntry{WODID: "wod"}, "wod_results.0.max_value"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := NewService(nil, racingResults{wod: tt.wod}, clock.NewFake(time.Time{}))
			err := svc.RecordResults(t.Context(), "activity", "user", []ResultEntry{tt.entry}, func([]*WOD) error { return nil })
			if tt.want == "" && code(err) != apperr.CodeWODAlreadyEntered || tt.want != "" && outcome(err) != tt.want {
				t.Errorf("RecordResults() = %v, want %s", err, tt.want)
			}
		})
	}
}
