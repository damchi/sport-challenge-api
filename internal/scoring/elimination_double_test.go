package scoring

import (
	"reflect"
	"slices"
	"testing"
	"time"
)

// The double-or-nothing week (README §2.3, SC-API-715): a first miss gives
// a week at twice the missed minimum, once per challenge.
func TestEliminationJudge(t *testing.T) {
	tests := []struct {
		name string
		// distances from week 1.
		distances    []int
		judged       int
		firstWeekMin int
		arrivalWeek  int
		wantMinimums []int
		wantDouble   int
		wantOut      int
	}{
		{name: "exactly the minimum", distances: []int{5000, 7000, 9000, 11000}, judged: 4, wantMinimums: []int{0, 7000, 9000, 11000}},
		{name: "above the minimum raises the next one", distances: []int{5000, 10000, 12000, 14000}, judged: 4, wantMinimums: []int{0, 7000, 12000, 14000}},
		{
			name: "one meter below, then the double missed", distances: []int{5000, 6999, 9000, 11000}, judged: 4,
			wantMinimums: []int{0, 7000, 14000, 0}, wantDouble: 3, wantOut: 3,
		},
		{
			name: "never run: out at the first judged week, without a double", distances: []int{0, 0, 0, 0}, judged: 4,
			wantMinimums: []int{0, 2000, 0, 0}, wantOut: 2,
		},
		{
			name: "week 1 judged at 0 km, never run, gives no double", distances: []int{0, 5000, 7000, 9000}, judged: 4, firstWeekMin: 1000,
			wantMinimums: []int{1000, 0, 0, 0}, wantOut: 1,
		},
		{
			name: "0 km in the last week eliminates there", distances: []int{1000, 3000, 5000, 0}, judged: 4, firstWeekMin: 1000,
			wantMinimums: []int{1000, 3000, 5000, 7000}, wantOut: 4,
		},
		{
			name: "0 km after a double reached eliminates at once", distances: []int{8000, 9000, 20000, 0, 30000, 30000}, judged: 6, firstWeekMin: 1000,
			wantMinimums: []int{1000, 10000, 20000, 12000, 0, 0}, wantDouble: 3, wantOut: 4,
		},
		{
			// README §2.3, SC-API-736: having run once is enough, even at 0 km in the missed week.
			name: "0 km after having run gives the double, reached: then M + X", distances: []int{5000, 0, 14000, 16000}, judged: 4,
			wantMinimums: []int{0, 7000, 14000, 9000}, wantDouble: 3,
		},
		{
			name: "0 km after having run, double missed: out in the double week", distances: []int{5000, 0, 13999, 0}, judged: 4,
			wantMinimums: []int{0, 7000, 14000, 0}, wantDouble: 3, wantOut: 3,
		},
		{
			name: "1 m in a week 1 not judged, then 0 km, gives the double", distances: []int{1, 0, 0, 0}, judged: 4,
			wantMinimums: []int{0, 2001, 4002, 0}, wantDouble: 3, wantOut: 3,
		},
		{
			name: "a meter in the missed week gives the double", distances: []int{5000, 1, 0, 0}, judged: 4,
			wantMinimums: []int{0, 7000, 14000, 0}, wantDouble: 3, wantOut: 3,
		},
		{
			name: "week 1 judged under its minimum, then the double missed", distances: []int{999, 0, 0, 0}, judged: 4, firstWeekMin: 1000,
			wantMinimums: []int{1000, 2000, 0, 0}, wantDouble: 2, wantOut: 2,
		},
		{
			name:         "double reached: the next minimum is the missed one plus X, whatever was run",
			distances:    []int{8000, 9000, 25000, 12000, 14000, 16000},
			judged:       6,
			firstWeekMin: 1000,
			wantMinimums: []int{1000, 10000, 20000, 12000, 14000, 16000},
			wantDouble:   3,
		},
		{
			name:         "exactly twice the missed minimum is enough",
			distances:    []int{8000, 9000, 20000, 12000, 14000, 16000},
			judged:       6,
			firstWeekMin: 1000,
			wantMinimums: []int{1000, 10000, 20000, 12000, 14000, 16000},
			wantDouble:   3,
		},
		{
			name:         "double missed: eliminated in the double week",
			distances:    []int{8000, 9000, 19999, 30000, 30000, 30000},
			judged:       6,
			firstWeekMin: 1000,
			wantMinimums: []int{1000, 10000, 20000, 0, 0, 0},
			wantDouble:   3,
			wantOut:      3,
		},
		{
			name:         "a second miss, after a double reached, eliminates at once",
			distances:    []int{8000, 9000, 20000, 11999, 30000, 30000},
			judged:       6,
			firstWeekMin: 1000,
			wantMinimums: []int{1000, 10000, 20000, 12000, 0, 0},
			wantDouble:   3,
			wantOut:      4,
		},
		{
			name:         "a miss in the last week eliminates at once",
			distances:    []int{1000, 3000, 5000, 7000, 9000, 10999},
			judged:       6,
			firstWeekMin: 1000,
			wantMinimums: []int{1000, 3000, 5000, 7000, 9000, 11000},
			wantOut:      6,
		},
		{
			name:         "the double week can be the last one",
			distances:    []int{1000, 3000, 5000, 7000, 8999, 18000},
			judged:       6,
			firstWeekMin: 1000,
			wantMinimums: []int{1000, 3000, 5000, 7000, 9000, 18000},
			wantDouble:   6,
		},
		{
			name:         "week 1 missed: 2 km in week 2, then 1 km plus X",
			distances:    []int{300, 2000, 3000, 5000, 7000, 9000},
			judged:       6,
			firstWeekMin: 1000,
			wantMinimums: []int{1000, 2000, 3000, 5000, 7000, 9000},
			wantDouble:   2,
		},
		{
			name:         "late joiner: not judged in week 1, judged from week 2",
			distances:    []int{0, 1000, 4000, 4000, 6000, 8000},
			judged:       6,
			wantMinimums: []int{0, 2000, 4000, 4000, 6000, 8000},
			wantDouble:   3,
		},
		{
			// README §2.3: 0.5 km in the week of arrival, 4 km in the double, then 2 + 2.
			name:         "arrived in week 3: not judged before, then the double from the week of arrival",
			distances:    []int{0, 0, 500, 4000, 4000, 6000},
			judged:       6,
			arrivalWeek:  3,
			wantMinimums: []int{0, 0, 2000, 4000, 4000, 6000},
			wantDouble:   4,
		},
		{
			name: "arrived in week 2: judged from week 2", distances: []int{0, 2000, 4000, 6000}, judged: 4, arrivalWeek: 2,
			wantMinimums: []int{0, 2000, 4000, 6000},
		},
		{
			name:         "arrived in week 3 after runs in week 2: they set the minimum, and give the double at 0 km",
			distances:    []int{0, 5000, 0, 14000, 9000, 11000},
			judged:       6,
			arrivalWeek:  3,
			wantMinimums: []int{0, 0, 7000, 14000, 9000, 11000},
			wantDouble:   4,
		},
		{
			name:         "a miss is not judged before its lock: the next minimum stays the distance plus X",
			distances:    []int{8000, 9000, 3000, 0, 0, 0},
			judged:       1,
			firstWeekMin: 1000,
			wantMinimums: []int{1000, 10000, 11000, 5000, 2000, 2000},
		},
		{
			name:         "a double week not judged yet eliminates nobody",
			distances:    []int{8000, 9000, 5000, 0, 0, 0},
			judged:       2,
			firstWeekMin: 1000,
			wantMinimums: []int{1000, 10000, 20000, 12000, 2000, 2000},
			wantDouble:   3,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Elimination{StepMeters: 2000}.judge(append([]int{0}, tt.distances...), tt.judged, tt.firstWeekMin, tt.arrivalWeek)
			if !reflect.DeepEqual(got.minimums[1:], tt.wantMinimums) || got.doubleWeek != tt.wantDouble || got.eliminatedWeek != tt.wantOut {
				t.Fatalf("judge = minimums %v, double %d, out %d; want %v, %d, %d",
					got.minimums[1:], got.doubleWeek, got.eliminatedWeek, tt.wantMinimums, tt.wantDouble, tt.wantOut)
			}
		})
	}
}

func TestEliminationsDoubleOrNothing(t *testing.T) {
	period := window(t, "America/Toronto", [3]int{2026, 3, 2}, 6)
	locked := period.WeekLocksAt
	left := func(user string, at time.Time) Participant {
		return Participant{UserID: user, Abandoned: true, AbandonedAt: &at}
	}
	runs := slices.Concat(weeklyRuns(period, "a", 8000, 9000, 19999), weeklyRuns(period, "b", 8000, 9000, 19999))

	tests := []struct {
		name         string
		now          time.Time
		participants []Participant
		want         []Eliminated
	}{
		{
			name:         "the miss is not an elimination",
			now:          locked(2),
			participants: []Participant{{UserID: "a"}},
		},
		{
			name:         "the double missed is, at the lock of the double week",
			now:          locked(3),
			participants: []Participant{{UserID: "a"}},
			want:         []Eliminated{{UserID: "a", Week: 3, DistanceMeters: 19999, MinimumMeters: 20000}},
		},
		{
			name:         "left before the double week locks: not judged in it; left after: judged",
			now:          locked(6),
			participants: []Participant{left("a", locked(3).Add(-time.Second)), left("b", locked(3))},
			want:         []Eliminated{{UserID: "b", Week: 3, DistanceMeters: 19999, MinimumMeters: 20000}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := period
			w.Now = tt.now
			got := Elimination{Sport: "run", StepMeters: 2000, FirstWeekMinMeters: 1000}.Eliminations(w, tt.participants, runs)
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("Eliminations = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestEliminationLiveMinimumAroundADouble(t *testing.T) {
	period := window(t, "America/Toronto", [3]int{2026, 3, 2}, 6)
	runs := weeklyRuns(period, "a", 8000, 9000, 25000)
	minimumAt := func(now time.Time) int {
		t.Helper()
		w := period
		w.Now = now
		entries := Elimination{Sport: "run", StepMeters: 2000, FirstWeekMinMeters: 1000}.Score(w, []Participant{{UserID: "a"}}, runs)
		return *entries[0].Progress.MinimumMeters
	}
	if got := minimumAt(period.WeekLocksAt(2)); got != 20000 {
		t.Fatalf("minimum of the double week = %d, want 20000", got)
	}
	if got := minimumAt(period.WeekLocksAt(3)); got != 12000 {
		t.Fatalf("minimum after the double week = %d, want 12000", got)
	}
}
