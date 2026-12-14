package scoring

import (
	"reflect"
	"slices"
	"testing"
	"time"
)

// Survivors ranked by total progress over their base week (README §2.3,
// decision of 2026-12-10, SC-API-557).
func TestEliminationProgressRanking(t *testing.T) {
	// 6 weeks across the time change of March 8.
	period := window(t, "America/Toronto", [3]int{2026, 3, 2}, 6)
	weekStart := func(week int) time.Time { start, _ := period.WeekBounds(week); return start }
	locked := period.WeekLocksAt
	joined := func(user string, at time.Time) Participant { return Participant{UserID: user, JoinedAt: at} }
	line := func(user string, rank, value int) Entry { return Entry{UserID: user, Rank: rank, Value: value} }
	// The example of the README, X = 2 km: scores A 30, B 40, C 70, D 43 km.
	example := slices.Concat(
		weeklyRuns(period, "a", 10000, 12000, 14000, 16000, 18000, 20000),
		weeklyRuns(period, "b", 10000, 12000, 14000, 16000, 18000, 30000),
		weeklyRuns(period, "c", 10000, 20000, 22000, 24000, 26000, 28000),
		weeklyRuns(period, "d", 2000, 4000, 6000, 8000, 10000, 25000),
	)

	tests := []struct {
		name         string
		cumulative   bool // leaves the progress ranking off
		now          time.Time
		participants []Participant
		activities   []Activity
		want         []Entry
	}{
		{
			name:         "the example of the README, after the end, before the last lock: C, D, B, A",
			now:          period.End,
			participants: users("a", "b", "c", "d"),
			activities:   example,
			want:         []Entry{line("c", 1, 130000), line("d", 2, 55000), line("b", 3, 100000), line("a", 4, 90000)},
		},
		{
			name:         "the choice off ranks by cumulative distance, as before",
			cumulative:   true,
			now:          locked(6),
			participants: users("a", "b", "c", "d"),
			activities:   example,
			want:         []Entry{line("c", 1, 130000), line("b", 2, 100000), line("a", 3, 90000), line("d", 4, 55000)},
		},
		{
			name:         "in week 1 the score is 0 for all: the distance of the week ranks",
			now:          weekStart(1).Add(48 * time.Hour),
			participants: users("a", "b", "c", "d"),
			activities:   slices.Concat(weeklyRuns(period, "a", 10000), weeklyRuns(period, "b", 10000), weeklyRuns(period, "c", 10000), weeklyRuns(period, "d", 2000)),
			want:         []Entry{line("a", 1, 10000), line("b", 1, 10000), line("c", 1, 10000), line("d", 4, 2000)},
		},
		{
			name:         "before the start, no score: cumulative distance, all at 0",
			now:          period.Start.Add(-time.Hour),
			participants: users("a", "b"),
			want:         []Entry{line("a", 1, 0), line("b", 1, 0)},
		},
		{
			name:         "at 0 h on Monday of week 2, everyone loses their base until their first run",
			now:          weekStart(2),
			participants: users("a", "d"),
			activities:   slices.Concat(weeklyRuns(period, "a", 10000), weeklyRuns(period, "d", 2000)),
			want:         []Entry{line("d", 1, 2000), line("a", 2, 10000)},
		},
		{
			name:         "between the end of week 1 and its lock, week 2 already counts",
			now:          locked(1).Add(-time.Nanosecond),
			participants: users("a", "d"),
			activities:   slices.Concat(weeklyRuns(period, "a", 10000, 11000), weeklyRuns(period, "d", 2000, 5000)),
			want:         []Entry{line("d", 1, 7000), line("a", 2, 21000)},
		},
		{
			name:         "a late arrival in week 1 has week 1 for base",
			now:          weekStart(2).Add(48 * time.Hour),
			participants: []Participant{{UserID: "a"}, joined("e", weekStart(1).Add(48*time.Hour))},
			activities:   slices.Concat(weeklyRuns(period, "a", 10000, 11000), weeklyRuns(period, "e", 3000, 6000)),
			want:         []Entry{line("e", 1, 9000), line("a", 2, 21000)},
		},
		{
			name:         "a late arrival in week 3 has week 3 for base: weeks 1 and 2 do not count",
			now:          locked(6),
			participants: []Participant{{UserID: "a"}, joined("e", weekStart(3).Add(24*time.Hour))},
			activities: slices.Concat(
				weeklyRuns(period, "a", 10000, 12000, 14000, 16000, 18000, 20000),
				weeklyRuns(period, "e", 0, 2000, 10000, 12000, 14000, 16000),
			),
			// a: 30 km; e: 2 + 4 + 6 = 12 km over week 3 (54 km over week 1).
			want: []Entry{line("a", 1, 90000), line("e", 2, 54000)},
		},
		{
			name:         "at equal score the larger cumulative distance is ahead; equal on both, the same rank",
			now:          weekStart(2).Add(48 * time.Hour),
			participants: users("a", "b", "c"),
			activities:   slices.Concat(weeklyRuns(period, "c", 5000, 7000), weeklyRuns(period, "a", 10000, 12000), weeklyRuns(period, "b", 10000, 12000)),
			want:         []Entry{line("a", 1, 22000), line("b", 1, 22000), line("c", 3, 12000)},
		},
		{
			name:         "the eliminated come after every survivor, the abandoned last, as before",
			now:          locked(3).Add(time.Hour),
			participants: []Participant{{UserID: "a"}, {UserID: "b"}, {UserID: "c"}, {UserID: "d", Abandoned: true}, {UserID: "f"}},
			activities: slices.Concat(
				// a: 2 + 4 − 10 = −4 km in week 4; b: 2 + 4 − 2 = 4 km.
				weeklyRuns(period, "a", 10000, 12000, 14000), weeklyRuns(period, "b", 2000, 4000, 6000),
				// c misses week 2 then its double (eliminated in week 3), f week 1
				// then its double (week 2): ahead of them, c.
				weeklyRuns(period, "c", 30000, 31000), weeklyRuns(period, "d", 40000, 42000),
				weeklyRuns(period, "f", 500, 0, 90000),
			),
			want: []Entry{line("b", 1, 12000), line("a", 2, 36000), line("c", 3, 61000), line("f", 4, 500), {UserID: "d", Abandoned: true}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			current := period
			current.Now = tt.now
			scorer := Elimination{Sport: "run", StepMeters: firstWeekStep, FirstWeekMinMeters: firstWeekMinimum, ProgressRanking: !tt.cumulative}
			if got, want := formatEntries(scorer.Score(current, tt.participants, tt.activities)), formatEntries(tt.want); got != want {
				t.Errorf("Score() =\n%swant\n%s", got, want)
			}
		})
	}
}

// The total progress given with a survivor (SC-API-558): 0 in the base week,
// positive, zero or negative after it, the final one after the end; none when
// eliminated, before the start, or ranked by cumulative distance.
func TestEliminationProgressMeters(t *testing.T) {
	period := window(t, "America/Toronto", [3]int{2026, 3, 2}, 3)
	weekStart := func(week int) time.Time { start, _ := period.WeekBounds(week); return start }
	late := Participant{UserID: "late", JoinedAt: weekStart(2).Add(time.Hour)}
	runs := slices.Concat(weeklyRuns(period, "up", 5000, 8000, 11000), weeklyRuns(period, "flat", 5000, 5000), weeklyRuns(period, "late", 0, 4000), weeklyRuns(period, "base", 5000))
	tests := []struct {
		name         string
		cumulative   bool
		now          time.Time
		participants []Participant
		want         map[string]*int
	}{
		{name: "in week 1, the base week: 0", now: weekStart(1).Add(48 * time.Hour), participants: users("up"), want: map[string]*int{"up": meters(0)}},
		{name: "at the start of week 2: 0 − base", now: weekStart(2), participants: users("base"), want: map[string]*int{"base": meters(-5000)}},
		{name: "in week 2: positive, zero, and 0 in the base week of a late arrival", now: weekStart(2).Add(48 * time.Hour), participants: append(users("up", "flat"), late), want: map[string]*int{"up": meters(3000), "flat": meters(0), "late": meters(0)}},
		{name: "in week 3, a late arrival counts from its base week", now: weekStart(3).Add(48 * time.Hour), participants: []Participant{late}, want: map[string]*int{"late": meters(-4000)}},
		{name: "after the end, before the last lock: the final one", now: period.End, participants: users("up"), want: map[string]*int{"up": meters(9000)}},
		{name: "after the end: the final one; eliminated: none", now: period.WeekLocksAt(3), participants: users("up", "flat"), want: map[string]*int{"up": meters(9000), "flat": nil}},
		{name: "before the start: none", now: period.Start.Add(-time.Hour), participants: users("up"), want: map[string]*int{"up": nil}},
		{name: "ranked by cumulative distance: none", cumulative: true, now: weekStart(2).Add(48 * time.Hour), participants: users("up"), want: map[string]*int{"up": nil}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			current := period
			current.Now = tt.now
			scorer := Elimination{Sport: "run", StepMeters: firstWeekStep, FirstWeekMinMeters: firstWeekMinimum, ProgressRanking: !tt.cumulative}
			for _, entry := range scorer.Score(current, tt.participants, runs) {
				if got, want := entry.Progress.ProgressMeters, tt.want[entry.UserID]; !reflect.DeepEqual(got, want) {
					t.Errorf("%s: progress %v, want %v", entry.UserID, deref(got), deref(want))
				}
			}
		})
	}
}
