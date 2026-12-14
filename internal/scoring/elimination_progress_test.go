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
			name:         "at 0 h on Monday of week 2, nobody goes below 0: the cumulative distance ranks",
			now:          weekStart(2),
			participants: users("a", "d"),
			activities:   slices.Concat(weeklyRuns(period, "a", 10000), weeklyRuns(period, "d", 2000)),
			want:         []Entry{line("a", 1, 10000), line("d", 2, 2000)},
		},
		{
			name:         "at 0 h on Monday of week 3, the locked weeks rank, then the cumulative distance",
			now:          weekStart(3),
			participants: users("a", "d", "h"),
			// Progress a 2 km, d 3 km, h 2 km (week 3 counts 0, never 0 − base);
			// the lines below give the cumulative distance.
			activities: slices.Concat(weeklyRuns(period, "a", 10000, 12000), weeklyRuns(period, "d", 2000, 5000), weeklyRuns(period, "h", 20000, 22000)),
			want:       []Entry{line("d", 1, 7000), line("h", 2, 42000), line("a", 3, 22000)},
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
				// In week 4, under both bases: a 2 + 4 + 0 = 6 km, b 2 + 4 + 0 =
				// 6 km; the larger cumulative distance, a, is ahead.
				weeklyRuns(period, "a", 10000, 12000, 14000), weeklyRuns(period, "b", 2000, 4000, 6000),
				// c misses week 2 then its double (eliminated in week 3), f week 1
				// then its double (week 2): ahead of them, c.
				weeklyRuns(period, "c", 30000, 31000), weeklyRuns(period, "d", 40000, 42000),
				weeklyRuns(period, "f", 500, 0, 90000),
			),
			want: []Entry{line("a", 1, 36000), line("b", 2, 12000), line("c", 3, 61000), line("f", 4, 500), {UserID: "d", Abandoned: true}},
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
// positive or zero after it, never below 0 (SC-API-728: a week under the base
// counts 0), the final one after the end; none when eliminated, before the
// start, or ranked by cumulative distance.
func TestEliminationProgressMeters(t *testing.T) {
	period := window(t, "America/Toronto", [3]int{2026, 3, 2}, 3)
	weekStart := func(week int) time.Time { start, _ := period.WeekBounds(week); return start }
	late := Participant{UserID: "late", JoinedAt: weekStart(2).Add(time.Hour)}
	runs := slices.Concat(
		weeklyRuns(period, "up", 5000, 8000, 11000), weeklyRuns(period, "flat", 5000, 5000), weeklyRuns(period, "late", 0, 4000),
		weeklyRuns(period, "base", 5000), weeklyRuns(period, "under", 5000, 3000), weeklyRuns(period, "over", 5000, 5500),
	)
	tests := []struct {
		name         string
		cumulative   bool
		now          time.Time
		participants []Participant
		want         map[string]*int
	}{
		{name: "in week 1, the base week: 0", now: weekStart(1).Add(48 * time.Hour), participants: users("up"), want: map[string]*int{"up": meters(0)}},
		{name: "at the start of week 2: 0, not 0 − base", now: weekStart(2), participants: users("base"), want: map[string]*int{"base": meters(0)}},
		{name: "the running week under the base counts 0, above it only what is above", now: weekStart(2).Add(48 * time.Hour), participants: users("under", "over"), want: map[string]*int{"under": meters(0), "over": meters(500)}},
		{name: "in week 2: positive, zero, and 0 in the base week of a late arrival", now: weekStart(2).Add(48 * time.Hour), participants: append(users("up", "flat"), late), want: map[string]*int{"up": meters(3000), "flat": meters(0), "late": meters(0)}},
		{name: "in week 3, a late arrival under its base week: 0, not −4 km", now: weekStart(3).Add(48 * time.Hour), participants: []Participant{late}, want: map[string]*int{"late": meters(0)}},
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

// Edges of the floor at 0 (README §2.3, decision of 2026-12-14, SC-API-728).
func TestEliminationProgressFloorEdges(t *testing.T) {
	period := window(t, "America/Toronto", [3]int{2026, 3, 2}, 6)
	weekStart := func(week int) time.Time { start, _ := period.WeekBounds(week); return start }
	tests := []struct {
		name       string
		now        time.Time
		user       string
		distances  []int
		wantMeters int
	}{
		{name: "floor: a running week exactly at the base counts 0", now: weekStart(2).Add(48 * time.Hour), user: "u", distances: []int{5000, 5000}, wantMeters: 0},
		{name: "floor: one meter under the base counts 0", now: weekStart(2).Add(48 * time.Hour), user: "u", distances: []int{5000, 4999}, wantMeters: 0},
		{name: "floor: one meter over the base counts 1", now: weekStart(2).Add(48 * time.Hour), user: "u", distances: []int{5000, 5001}, wantMeters: 1},
		{
			// Base week 1 missed (500 < M = 1000), double week 2 reached: the
			// base is M, and week 3 under M counts 0, not 400 − 1000.
			name: "floor: after a reached double, base week missed, running week under M counts 0",
			now:  period.WeekLocksAt(2).Add(time.Hour), user: "m", distances: []int{500, 2500, 400}, wantMeters: 0,
		},
		{
			name: "floor: after a reached double, base week missed, running week over M counts the excess",
			now:  period.WeekLocksAt(2).Add(time.Hour), user: "m", distances: []int{500, 2500, 1500}, wantMeters: 500,
		},
		{
			name: "floor: between the end of week 2 and its lock, week 3 counts 0 and week 2 is kept",
			now:  weekStart(3).Add(time.Hour), user: "u", distances: []int{10000, 12000}, wantMeters: 2000,
		},
		{
			name: "floor: between the end of week 2 and its lock, a week 3 run under the base still counts 0",
			now:  weekStart(3).Add(time.Hour), user: "u", distances: []int{10000, 12000, 9000}, wantMeters: 2000,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			current := period
			current.Now = tt.now
			scorer := Elimination{Sport: "run", StepMeters: firstWeekStep, FirstWeekMinMeters: firstWeekMinimum, ProgressRanking: true}
			entries := scorer.Score(current, users(tt.user), weeklyRuns(period, tt.user, tt.distances...))
			if len(entries) != 1 {
				t.Fatalf("Score() = %d entries, want 1", len(entries))
			}
			if got := entries[0].Progress.ProgressMeters; got == nil || *got != tt.wantMeters {
				t.Errorf("progress %v, want %d", deref(got), tt.wantMeters)
			}
		})
	}
}

// The week medals keep the raw progress: the floor at 0 of the total does not
// apply to them, and a value at 0 or below gives no medal (SC-API-728). Only
// the running week can show such values: a locked week of a survivor is above
// its base.
func TestEliminationWeekRankingsKeepRawProgress(t *testing.T) {
	period := window(t, "America/Toronto", [3]int{2026, 3, 2}, 4)
	start, _ := period.WeekBounds(2)
	period.Now = start.Add(48 * time.Hour)
	category := Elimination{Sport: "run", StepMeters: 2000, FirstWeekMinMeters: 1000}
	participants := users("a", "b", "c", "d")
	activities := slices.Concat(
		weeklyRuns(period, "a", 10000, 12000), weeklyRuns(period, "b", 10000, 10000),
		weeklyRuns(period, "c", 10000, 11000), weeklyRuns(period, "d", 10000, 9000),
	)
	wantValues := map[string]int{"a": 2000, "c": 1000, "b": 0, "d": -1000}
	wantMedal := map[string]bool{"a": true, "c": true, "b": false, "d": false}
	rankings := category.WeekRankings(period, participants, activities)
	if len(rankings) != 2 {
		t.Fatalf("WeekRankings() = %d weeks, want 2", len(rankings))
	}
	for _, entry := range rankings[1] {
		if entry.Value != wantValues[entry.UserID] {
			t.Errorf("%s: week 2 value %d, want %d (raw, no floor)", entry.UserID, entry.Value, wantValues[entry.UserID])
		}
		if OnPodium(entry) != wantMedal[entry.UserID] {
			t.Errorf("%s: week 2 medal %v, want %v", entry.UserID, OnPodium(entry), wantMedal[entry.UserID])
		}
	}
}
