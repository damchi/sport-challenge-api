package scoring

import (
	"slices"
	"testing"
	"time"
)

// rankLine is what a ranking test compares: who, at which rank, with which
// value.
type rankLine struct {
	user  string
	rank  int
	value int
}

func rankLines(entries []Entry) []rankLine {
	out := make([]rankLine, len(entries))
	for index, entry := range entries {
		out[index] = rankLine{entry.UserID, entry.Rank, entry.Value}
	}
	return out
}

// The participants in a double-or-nothing week rank between the survivors
// and the eliminated, by how far they are towards their double (README
// §2.3, SC-API-715).
func TestEliminationScoreSursis(t *testing.T) {
	period := window(t, "America/Toronto", [3]int{2026, 3, 2}, 6)
	inWeek4 := period.WeekLocksAt(3).Add(48 * time.Hour)
	group := slices.Concat(
		weeklyRuns(period, "s", 10000, 12000, 14000, 16000),
		// Week 3 missed (minimum 14 km): 20 km of 28 in week 4.
		weeklyRuns(period, "c", 10000, 12000, 10000, 20000),
		// Week 3 missed (14 km): 14 km of 28, the same for a and d.
		weeklyRuns(period, "a", 10000, 12000, 13000, 14000),
		weeklyRuns(period, "d", 10000, 12000, 13000, 14000),
		// Week 3 missed (12 km): 12 km of 24, as far as a, less cumulated.
		weeklyRuns(period, "b", 8000, 10000, 10000, 12000),
		// Week 2 missed, then nothing in its double week 3.
		weeklyRuns(period, "e", 10000, 5000),
	)
	towardsDouble := slices.Concat(
		// 12 km of 20 (week 3 missed at 9 km of 10) ...
		weeklyRuns(period, "p", 6000, 8000, 9000, 12000),
		// ... ahead of 14 km of 28, though more run.
		weeklyRuns(period, "q", 10000, 12000, 13000, 14000),
	)

	tests := []struct {
		name         string
		cumulative   bool
		participants []Participant
		activities   []Activity
		want         []rankLine
	}{
		{
			name:         "behind the survivors, ahead of the eliminated; then cumulative distance, then a tie",
			participants: users("s", "c", "a", "d", "b", "e"),
			activities:   group,
			want: []rankLine{
				{"s", 1, 52000}, {"c", 2, 52000}, {"a", 3, 49000}, {"d", 3, 49000}, {"b", 5, 40000}, {"e", 6, 15000},
			},
		},
		{
			name:         "the same in a challenge ranked by cumulative distance",
			cumulative:   true,
			participants: users("s", "c", "a", "d", "b", "e"),
			activities:   group,
			want: []rankLine{
				{"s", 1, 52000}, {"c", 2, 52000}, {"a", 3, 49000}, {"d", 3, 49000}, {"b", 5, 40000}, {"e", 6, 15000},
			},
		},
		{
			// README §2.3, SC-API-736: having run, 0 km in week 2 is a sursis like 1 m;
			// both miss their double in week 3, the cumulative distance decides.
			name:         "0 km in a missed week after having run is a sursis, like 1 m",
			participants: users("z", "m"),
			activities:   slices.Concat(weeklyRuns(period, "z", 10000, 0, 6000), weeklyRuns(period, "m", 10000, 1, 5000)),
			want:         []rankLine{{"z", 1, 16000}, {"m", 2, 15001}},
		},
		{
			name:         "12 km of 20 ahead of 14 km of 28",
			participants: users("q", "p"),
			activities:   towardsDouble,
			want:         []rankLine{{"p", 1, 35000}, {"q", 2, 49000}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := period
			w.Now = inWeek4
			scorer := Elimination{Sport: "run", StepMeters: 2000, FirstWeekMinMeters: 1000, ProgressRanking: !tt.cumulative}
			if got := rankLines(scorer.Score(w, tt.participants, tt.activities)); !slices.Equal(got, tt.want) {
				t.Fatalf("Score = %v, want %v", got, tt.want)
			}
		})
	}
}

// At the lock of the double-or-nothing week, a participant goes back to the
// survivors or to the eliminated; an abandoned one stays apart, unranked.
func TestEliminationScoreAtTheLockOfTheDouble(t *testing.T) {
	period := window(t, "America/Toronto", [3]int{2026, 3, 2}, 6)
	left := period.WeekLocksAt(3).Add(time.Hour)
	runs := slices.Concat(
		weeklyRuns(period, "s", 10000, 12000, 14000, 16000, 18000),
		// Week 3 missed (14 km): 28 of 28 in week 4, then 16 km.
		weeklyRuns(period, "r", 10000, 12000, 13000, 28000, 16000),
		// Week 3 missed (14 km): 20 of 28 in week 4.
		weeklyRuns(period, "x", 10000, 12000, 13000, 20000),
		weeklyRuns(period, "y", 10000, 12000, 13000, 14000),
	)
	participants := append(users("s", "r", "x"), Participant{UserID: "y", Abandoned: true, AbandonedAt: &left})

	tests := []struct {
		name string
		now  time.Time
		want []rankLine
	}{
		{
			name: "the last second before the lock: still in the double-or-nothing week",
			now:  period.WeekLocksAt(4).Add(-time.Second),
			want: []rankLine{{"s", 1, 70000}, {"r", 2, 79000}, {"x", 3, 55000}, {"y", 0, 0}},
		},
		{
			name: "at the lock: the double reached survives, the double missed is eliminated",
			now:  period.WeekLocksAt(4),
			want: []rankLine{{"r", 1, 79000}, {"s", 2, 70000}, {"x", 3, 55000}, {"y", 0, 0}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := period
			w.Now = tt.now
			// Ranked by cumulative distance: the order shows the tiers alone.
			entries := Elimination{Sport: "run", StepMeters: 2000, FirstWeekMinMeters: 1000}.Score(w, participants, runs)
			if got := rankLines(entries); !slices.Equal(got, tt.want) {
				t.Fatalf("Score = %v, want %v", got, tt.want)
			}
		})
	}
}

// The live flag of the double-or-nothing week: from the lock of the missed
// week to the lock of the double week.
func TestEliminationDoubleOrNothingFlag(t *testing.T) {
	period := window(t, "America/Toronto", [3]int{2026, 3, 2}, 6)
	// Week 3 missed (14 km), 28 km in week 4: the minimum of week 5 is 16 km.
	runs := weeklyRuns(period, "r", 10000, 12000, 13000, 28000, 16000)
	_, endOfWeek3 := period.WeekBounds(3)
	_, endOfWeek4 := period.WeekBounds(4)

	tests := []struct {
		name        string
		now         time.Time
		wantFlag    bool
		wantMinimum int
	}{
		{name: "missed week ended, not locked: not yet", now: endOfWeek3.Add(time.Hour), wantMinimum: 15000},
		{name: "at the lock of the missed week", now: period.WeekLocksAt(3), wantFlag: true, wantMinimum: 28000},
		{name: "double week ended, not locked: still", now: endOfWeek4.Add(time.Hour), wantFlag: true, wantMinimum: 16000},
		{name: "at the lock of the double week: over", now: period.WeekLocksAt(4), wantMinimum: 16000},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := period
			w.Now = tt.now
			entries := Elimination{Sport: "run", StepMeters: 2000, FirstWeekMinMeters: 1000, ProgressRanking: true}.Score(w, users("r"), runs)
			got := entries[0].Progress
			if got.DoubleOrNothing != tt.wantFlag || *got.MinimumMeters != tt.wantMinimum {
				t.Fatalf("progress = flag %t, minimum %d; want %t, %d", got.DoubleOrNothing, *got.MinimumMeters, tt.wantFlag, tt.wantMinimum)
			}
		})
	}
}

// After the end of the challenge, before its last week locks, a participant
// in a double-or-nothing week takes no final medal.
func TestEliminationNoFinalMedalInSursis(t *testing.T) {
	period := window(t, "America/Toronto", [3]int{2026, 3, 2}, 6)
	runs := slices.Concat(
		weeklyRuns(period, "s", 1000, 3000, 5000, 7000, 9000, 11000),
		// Week 5 missed (9 km): 10 km of 18 in the last week.
		weeklyRuns(period, "t", 1000, 3000, 5000, 7000, 8000, 10000),
	)
	w := period
	w.Now = period.End.Add(time.Hour)
	entries := Elimination{Sport: "run", StepMeters: 2000, FirstWeekMinMeters: 1000, ProgressRanking: true}.Score(w, users("s", "t"), runs)
	if got := rankLines(entries); !slices.Equal(got, []rankLine{{"s", 1, 36000}, {"t", 2, 34000}}) {
		t.Fatalf("Score = %v", got)
	}
	if !OnPodium(entries[0]) || OnPodium(entries[1]) {
		t.Fatalf("OnPodium = %t, %t; want true, false", OnPodium(entries[0]), OnPodium(entries[1]))
	}
	medals := map[string][]Medal{}
	for _, line := range Overall(users("s", "t"), [][]Entry{entries}, nil) {
		medals[line.UserID] = line.Medals
	}
	if want := []Medal{{Category: 0, Week: 0, Place: 1}}; !slices.Equal(medals["s"], want) || len(medals["t"]) > 0 {
		t.Fatalf("medals = s %v, t %v; want s %v, t none", medals["s"], medals["t"], want)
	}
}

// The missed week and the double week stay out of the total progress, and
// the week after the double counts from the missed minimum (SC-API-777), the
// base week included.
func TestEliminationProgressAroundADouble(t *testing.T) {
	period := window(t, "America/Toronto", [3]int{2026, 3, 2}, 6)

	tests := []struct {
		name       string
		now        time.Time
		activities []Activity
		want       int
	}{
		{
			name:       "without a double: every week after the base, the last one minus the base",
			now:        period.WeekLocksAt(5),
			activities: weeklyRuns(period, "u", 10000, 12000, 14000, 16000, 18000, 20000),
			want:       10000,
		},
		{
			name:       "double reached: weeks 3 and 4 left out, week 5 from the missed minimum",
			now:        period.WeekLocksAt(5),
			activities: weeklyRuns(period, "u", 10000, 12000, 13000, 28000, 16000, 18000),
			want:       2000 + (16000 - 14000) + (18000 - 16000),
		},
		{
			name:       "in the double week: the missed week is already out",
			now:        period.WeekLocksAt(3),
			activities: weeklyRuns(period, "u", 10000, 12000, 13000, 5000),
			want:       2000,
		},
		{
			name:       "week 1 missed: the base is its minimum, 1 km",
			now:        period.WeekLocksAt(3).Add(24 * time.Hour),
			activities: weeklyRuns(period, "u", 300, 2000, 3000, 5000),
			want:       (3000 - 1000) + (5000 - 3000),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := period
			w.Now = tt.now
			entries := Elimination{Sport: "run", StepMeters: 2000, FirstWeekMinMeters: 1000, ProgressRanking: true}.Score(w, users("u"), tt.activities)
			if got := entries[0].Progress.ProgressMeters; got == nil || *got != tt.want {
				t.Fatalf("ProgressMeters = %v, want %d", got, tt.want)
			}
		})
	}
}
