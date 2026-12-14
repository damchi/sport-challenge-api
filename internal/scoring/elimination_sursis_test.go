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
