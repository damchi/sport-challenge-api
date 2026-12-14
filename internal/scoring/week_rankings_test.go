package scoring

import (
	"reflect"
	"slices"
	"testing"
	"time"
)

func TestWeekRankings(t *testing.T) {
	// Three weeks from Monday 2026-03-02 in Toronto: week 2 starts on
	// 2026-03-09, the day after the spring time change.
	period := window(t, "America/Toronto", [3]int{2026, 3, 2}, 3)
	weekStart := func(week int) time.Time {
		start, _ := period.WeekBounds(week)
		return start
	}
	inWeek := func(week int) time.Time { return weekStart(week).Add(10 * time.Hour) }
	run := func(user string, at time.Time, seconds int) Activity {
		return Activity{UserID: user, SportCode: "run", StartedAt: at, DurationSeconds: seconds}
	}
	afterEnd := period.End.Add(24 * time.Hour)
	tests := []struct {
		name         string
		now          time.Time
		participants []Participant
		activities   []Activity
		want         [][]Entry
	}{
		{
			name:         "each week ranked on its own time",
			now:          afterEnd,
			participants: users("a", "b", "c"),
			activities: []Activity{
				run("a", inWeek(1), 3000), run("b", inWeek(1), 2000), run("c", inWeek(1), 1000),
				run("b", inWeek(2), 2000), run("c", inWeek(2), 1000),
				run("a", inWeek(3), 2000), run("b", inWeek(3), 500), run("c", inWeek(3), 3000),
			},
			want: [][]Entry{
				{{UserID: "a", Rank: 1, Value: 3000}, {UserID: "b", Rank: 2, Value: 2000}, {UserID: "c", Rank: 3, Value: 1000}},
				{{UserID: "b", Rank: 1, Value: 2000}, {UserID: "c", Rank: 2, Value: 1000}, {UserID: "a", Rank: 3}},
				{{UserID: "c", Rank: 1, Value: 3000}, {UserID: "a", Rank: 2, Value: 2000}, {UserID: "b", Rank: 3, Value: 500}},
			},
		},
		{
			name:         "the current week is ranked live, the next ones not yet",
			now:          inWeek(2),
			participants: users("a", "b"),
			activities:   []Activity{run("a", inWeek(1), 600), run("b", inWeek(2), 300), run("a", inWeek(3), 9000)},
			want: [][]Entry{
				{{UserID: "a", Rank: 1, Value: 600}, {UserID: "b", Rank: 2}},
				{{UserID: "b", Rank: 1, Value: 300}, {UserID: "a", Rank: 2}},
			},
		},
		{
			name:         "between the end of a week and its lock, the next week has started",
			now:          weekStart(2).Add(time.Hour),
			participants: users("a"),
			activities:   []Activity{run("a", inWeek(1), 600)},
			want:         [][]Entry{{{UserID: "a", Rank: 1, Value: 600}}, {{UserID: "a", Rank: 1}}},
		},
		{
			name:         "nothing before the start",
			now:          period.Start.Add(-time.Second),
			participants: users("a"),
			activities:   []Activity{run("a", inWeek(1), 600)},
			want:         nil,
		},
		{
			name: "one who left after the lock of week 1 is ranked in it, not after",
			now:  afterEnd,
			participants: []Participant{
				{UserID: "a", Abandoned: true, AbandonedAt: at(period.WeekLocksAt(1))},
				{UserID: "b"},
			},
			activities: []Activity{run("a", inWeek(1), 900), run("b", inWeek(1), 600), run("a", inWeek(2), 900), run("b", inWeek(2), 600)},
			want: [][]Entry{
				{{UserID: "a", Rank: 1, Value: 900}, {UserID: "b", Rank: 2, Value: 600}},
				{{UserID: "b", Rank: 1, Value: 600}},
				{{UserID: "b", Rank: 1}},
			},
		},
		{
			name: "one who left before the lock of week 1 is ranked in no week",
			now:  afterEnd,
			participants: []Participant{
				{UserID: "a", Abandoned: true, AbandonedAt: at(period.WeekLocksAt(1).Add(-time.Second))},
				{UserID: "b"},
			},
			activities: []Activity{run("a", inWeek(1), 900), run("b", inWeek(1), 600)},
			want:       [][]Entry{{{UserID: "b", Rank: 1, Value: 600}}, {{UserID: "b", Rank: 1}}, {{UserID: "b", Rank: 1}}},
		},
		{
			name:         "equal times share the rank",
			now:          inWeek(1),
			participants: users("a", "b", "c"),
			activities:   []Activity{run("a", inWeek(1), 600), run("b", inWeek(1), 600), run("c", inWeek(1), 300)},
			want:         [][]Entry{{{UserID: "a", Rank: 1, Value: 600}, {UserID: "b", Rank: 1, Value: 600}, {UserID: "c", Rank: 3, Value: 300}}},
		},
		{
			name:         "the last second of a week counts in it, across the time change",
			now:          inWeek(2),
			participants: users("a"),
			activities:   []Activity{run("a", weekStart(2).Add(-time.Second), 100), run("a", weekStart(2), 10)},
			want:         [][]Entry{{{UserID: "a", Rank: 1, Value: 100}}, {{UserID: "a", Rank: 1, Value: 10}}},
		},
		{
			name:         "now exactly at the start of week 2: week 2 started, live and empty",
			now:          weekStart(2),
			participants: users("a"),
			activities:   []Activity{run("a", weekStart(2).Add(-time.Second), 100)},
			want:         [][]Entry{{{UserID: "a", Rank: 1, Value: 100}}, {{UserID: "a", Rank: 1}}},
		},
		{
			name:         "one who left exactly at the lock of week 2 is ranked in weeks 1 and 2, not 3",
			now:          afterEnd,
			participants: []Participant{{UserID: "a", Abandoned: true, AbandonedAt: at(period.WeekLocksAt(2))}},
			want:         [][]Entry{{{UserID: "a", Rank: 1}}, {{UserID: "a", Rank: 1}}, {}},
		},
		{
			name:         "activities of non-participants ignored",
			now:          inWeek(1),
			participants: users("a"),
			activities:   []Activity{run("a", inWeek(1), 600), run("z", inWeek(1), 9000)},
			want:         [][]Entry{{{UserID: "a", Rank: 1, Value: 600}}},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			period := period
			period.Now = tc.now
			if got := WeekRankings(Duration{}, period, tc.participants, tc.activities); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("WeekRankings() =\n%v\nwant\n%v", got, tc.want)
			}
		})
	}
}

func TestWeekRankingsOfDistanceAndElevation(t *testing.T) {
	period := window(t, "America/Toronto", [3]int{2026, 3, 2}, 1)
	period.Now = period.End
	in := period.Start.Add(10 * time.Hour)
	activities := []Activity{
		{UserID: "a", SportCode: "run", StartedAt: in, DurationSeconds: 3600, DistanceMeters: meters(10000), ElevationMeters: meters(100)},
		{UserID: "b", SportCode: "bike", StartedAt: in, DurationSeconds: 3600, DistanceMeters: meters(30000)},
		{UserID: "b", SportCode: "yoga", StartedAt: in, DurationSeconds: 3600},
	}
	tests := []struct {
		name   string
		scorer Scorer
		want   [][]Entry
	}{
		{
			name:   "distance of the week, an activity without distance not counted",
			scorer: Distance{},
			want:   [][]Entry{{{UserID: "b", Rank: 1, Value: 30000}, {UserID: "a", Rank: 2, Value: 10000}}},
		},
		{
			name:   "elevation gain of the week, an activity without one at 0 m",
			scorer: Elevation{},
			want:   [][]Entry{{{UserID: "a", Rank: 1, Value: 100}, {UserID: "b", Rank: 2}}},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := WeekRankings(tc.scorer, period, users("a", "b"), activities); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("WeekRankings() =\n%v\nwant\n%v", got, tc.want)
			}
		})
	}
}

func TestPointsWeekRankings(t *testing.T) {
	period := window(t, "America/Toronto", [3]int{2026, 1, 5}, 3)
	inWeek := func(week int) time.Time { start, _ := period.WeekBounds(week); return start.Add(time.Hour) }
	category := Points{Criteria: []string{CriterionLongestDuration}, Podium: 5}
	participants := []Participant{{UserID: "a"}, {UserID: "b"}, {UserID: "c", Abandoned: true, AbandonedAt: at(period.WeekLocksAt(1))}}
	activities := []Activity{
		session("a", "run", inWeek(1), 3600, nil), session("b", "run", inWeek(1), 2400, nil), session("c", "run", inWeek(1), 1800, nil),
		session("b", "run", inWeek(2), 3000, nil), session("c", "run", inWeek(2), 9000, nil),
	}
	period.Now = inWeek(2).Add(12 * time.Hour) // after the lock of week 1
	want := [][]Entry{
		{{UserID: "a", Rank: 1, Value: 10}, {UserID: "b", Rank: 2, Value: 8}, {UserID: "c", Rank: 3, Value: 6}},
		{{UserID: "b", Rank: 1, Value: 10}, {UserID: "a", Rank: 2}},
	}
	if got := category.WeekRankings(period, participants, activities); !reflect.DeepEqual(got, want) {
		t.Errorf("WeekRankings() =\n%v\nwant\n%v", got, want)
	}
}

func TestPointsWeekRankingsWithoutActivity(t *testing.T) {
	period := window(t, "America/Toronto", [3]int{2026, 1, 5}, 1)
	period.Now = period.Start.Add(time.Hour)
	category := Points{Criteria: []string{CriterionLongestDuration}, Podium: 5}
	want := [][]Entry{{{UserID: "a", Rank: 1}, {UserID: "b", Rank: 1}}}
	if got := category.WeekRankings(period, users("a", "b"), nil); !reflect.DeepEqual(got, want) {
		t.Errorf("one-week challenge without activity: WeekRankings() = %v, want %v", got, want)
	}
}

func TestEliminationWeekRankings(t *testing.T) {
	period := window(t, "America/Toronto", [3]int{2026, 3, 2}, 4)
	weekStart := func(week int) time.Time { start, _ := period.WeekBounds(week); return start }
	category := Elimination{Sport: "run", StepMeters: 2000, FirstWeekMinMeters: 1000}
	line := func(user string, rank, value int) Entry { return Entry{UserID: user, Rank: rank, Value: value} }
	tests := []struct {
		name         string
		now          time.Time
		participants []Participant
		activities   []Activity
		want         [][]Entry
	}{
		{
			// b misses week 3 then its double: eliminated in week 4, ranked in
			// week 2 only (weeks 3 and 4 are around its double). c joined in
			// week 2 (its base), d ties a on the progress of each week with
			// less cumulative distance.
			name:         "week progress over the base week, cumulative distance breaking ties",
			now:          period.End.Add(24 * time.Hour),
			participants: []Participant{{UserID: "a"}, {UserID: "b"}, {UserID: "c", JoinedAt: weekStart(2).Add(time.Hour)}, {UserID: "d"}},
			activities: slices.Concat(
				weeklyRuns(period, "a", 10000, 12000, 14000, 16000), weeklyRuns(period, "b", 10000, 13000, 13000, 20000),
				weeklyRuns(period, "c", 0, 5000, 9000, 12000), weeklyRuns(period, "d", 8000, 10000, 12000, 14000),
			),
			want: [][]Entry{
				{},
				{line("b", 1, 3000), line("a", 2, 2000), line("d", 3, 2000)},
				{line("a", 1, 4000), line("d", 2, 4000), line("c", 3, 4000)},
				{line("c", 1, 7000), line("a", 2, 6000), line("d", 3, 6000)},
			},
		},
		{
			name:         "same progress and cumulative distance share the rank",
			now:          weekStart(2).Add(48 * time.Hour),
			participants: users("a", "b"),
			activities:   slices.Concat(weeklyRuns(period, "a", 10000, 12000), weeklyRuns(period, "b", 10000, 12000)),
			want:         [][]Entry{{}, {line("a", 1, 2000), line("b", 1, 2000)}},
		},
		{
			name:         "the current week is ranked live, its progress below the base included",
			now:          weekStart(2).Add(48 * time.Hour),
			participants: users("a", "b"),
			activities:   slices.Concat(weeklyRuns(period, "a", 10000, 3000), weeklyRuns(period, "b", 10000, 13000)),
			want:         [][]Entry{{}, {line("b", 1, 3000), line("a", 2, -7000)}},
		},
		{
			name:         "one who left after the lock of week 2 is ranked up to it",
			now:          period.End.Add(24 * time.Hour),
			participants: []Participant{{UserID: "a"}, {UserID: "z", Abandoned: true, AbandonedAt: at(period.WeekLocksAt(2))}},
			activities:   slices.Concat(weeklyRuns(period, "a", 10000, 12000, 14000, 16000), weeklyRuns(period, "z", 10000, 15000, 20000, 25000)),
			want:         [][]Entry{{}, {line("z", 1, 5000), line("a", 2, 2000)}, {line("a", 1, 4000)}, {line("a", 1, 6000)}},
		},
		{
			name:         "week 1 missed then its double: eliminated in week 2, ranked in no week",
			now:          period.WeekLocksAt(2).Add(time.Hour),
			participants: users("a", "b"),
			activities:   slices.Concat(weeklyRuns(period, "a", 10000, 12000, 14000), weeklyRuns(period, "b", 500, 0, 30000)),
			want:         [][]Entry{{}, {line("a", 1, 2000)}, {line("a", 1, 4000)}},
		},
		{
			name:         "joined in week 1 after the start, week 1 is its base",
			now:          weekStart(2).Add(48 * time.Hour),
			participants: []Participant{{UserID: "a"}, {UserID: "b", JoinedAt: weekStart(1).Add(time.Hour)}},
			activities:   slices.Concat(weeklyRuns(period, "a", 10000, 12000), weeklyRuns(period, "b", 10000, 15000)),
			want:         [][]Entry{{}, {line("b", 1, 5000), line("a", 2, 2000)}},
		},
		{
			name:         "not eliminated live before the lock, ranked in the current week",
			now:          weekStart(2).Add(48 * time.Hour),
			participants: users("a", "b"),
			activities:   slices.Concat(weeklyRuns(period, "a", 10000, 12000), weeklyRuns(period, "b", 10000, 10000)),
			want:         [][]Entry{{}, {line("a", 1, 2000), line("b", 2, 0)}},
		},
		{
			name:         "nothing before the start",
			now:          period.Start.Add(-time.Second),
			participants: users("a"),
			want:         nil,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			period := period
			period.Now = tc.now
			if got := category.WeekRankings(period, tc.participants, tc.activities); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("WeekRankings() =\n%v\nwant\n%v", got, tc.want)
			}
		})
	}
}

// TestEliminationWeekRankingsAroundADouble: the missed week and the
// double-or-nothing week rank nobody once the missed week is locked, and a
// missed base week counts the progress from its minimum (README §2.3).
func TestEliminationWeekRankingsAroundADouble(t *testing.T) {
	period := window(t, "America/Toronto", [3]int{2026, 3, 2}, 6)
	weekStart := func(week int) time.Time { start, _ := period.WeekBounds(week); return start }
	category := Elimination{Sport: "run", StepMeters: 2000, FirstWeekMinMeters: 1000}
	line := func(user string, rank, value int) Entry { return Entry{UserID: user, Rank: rank, Value: value} }
	reference := weeklyRuns(period, "a", 10000, 12000, 14000, 16000, 18000, 20000)
	tests := []struct {
		name         string
		now          time.Time
		participants []Participant
		activities   []Activity
		want         [][]Entry
	}{
		{
			// b misses 14 km in week 3, runs its 28 km in week 4, then 16 km
			// (14 + 2) and 18 km.
			name:         "double reached: ranked again from the week after the double",
			now:          period.End.Add(24 * time.Hour),
			participants: users("a", "b"),
			activities:   slices.Concat(reference, weeklyRuns(period, "b", 10000, 12000, 10000, 28000, 16000, 18000)),
			want: [][]Entry{
				{},
				{line("a", 1, 2000), line("b", 1, 2000)},
				{line("a", 1, 4000)},
				{line("a", 1, 6000)},
				{line("a", 1, 8000), line("b", 2, 6000)},
				{line("a", 1, 10000), line("b", 2, 8000)},
			},
		},
		{
			name:         "double missed: eliminated in week 4, ranked before week 3 only",
			now:          period.End.Add(24 * time.Hour),
			participants: users("a", "b"),
			activities:   slices.Concat(reference, weeklyRuns(period, "b", 10000, 12000, 10000, 20000, 30000, 30000)),
			want: [][]Entry{
				{},
				{line("a", 1, 2000), line("b", 1, 2000)},
				{line("a", 1, 4000)},
				{line("a", 1, 6000)},
				{line("a", 1, 8000)},
				{line("a", 1, 10000)},
			},
		},
		{
			name:         "before the lock of the missed week, still ranked in it",
			now:          weekStart(4).Add(time.Hour),
			participants: users("a", "b"),
			activities:   slices.Concat(weeklyRuns(period, "a", 10000, 12000, 14000), weeklyRuns(period, "b", 10000, 12000, 10000)),
			want: [][]Entry{
				{},
				{line("a", 1, 2000), line("b", 1, 2000)},
				{line("a", 1, 4000), line("b", 2, 0)},
				{line("a", 1, -10000), line("b", 2, -10000)},
			},
		},
		{
			name:         "after the lock of the missed week, out of it and of the double",
			now:          period.WeekLocksAt(3).Add(time.Hour),
			participants: users("a", "b"),
			activities:   slices.Concat(weeklyRuns(period, "a", 10000, 12000, 14000), weeklyRuns(period, "b", 10000, 12000, 10000)),
			want: [][]Entry{
				{},
				{line("a", 1, 2000), line("b", 1, 2000)},
				{line("a", 1, 4000)},
				{line("a", 1, -10000)},
			},
		},
		{
			name:         "left during the double: out of the missed week too",
			now:          period.End.Add(24 * time.Hour),
			participants: []Participant{{UserID: "a"}, {UserID: "z", Abandoned: true, AbandonedAt: at(weekStart(4).Add(48 * time.Hour))}},
			activities:   slices.Concat(reference, weeklyRuns(period, "z", 10000, 12000, 10000, 28000)),
			want: [][]Entry{
				{},
				{line("a", 1, 2000), line("z", 1, 2000)},
				{line("a", 1, 4000)},
				{line("a", 1, 6000)},
				{line("a", 1, 8000)},
				{line("a", 1, 10000)},
			},
		},
		{
			// b runs 0.3 km of its 1 km in week 1, its 2 km in week 2, then
			// 3 km (1 + 2) and more: its progress counts from 1 km.
			name:         "week 1 missed then its double: progress from the missed minimum",
			now:          period.End.Add(24 * time.Hour),
			participants: users("a", "b"),
			activities:   slices.Concat(reference, weeklyRuns(period, "b", 300, 2000, 3000, 5000, 7000, 9000)),
			want: [][]Entry{
				{},
				{line("a", 1, 2000)},
				{line("a", 1, 4000), line("b", 2, 2000)},
				{line("a", 1, 6000), line("b", 2, 4000)},
				{line("a", 1, 8000), line("b", 2, 6000)},
				{line("a", 1, 10000), line("b", 2, 8000)},
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			period := period
			period.Now = tc.now
			if got := category.WeekRankings(period, tc.participants, tc.activities); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("WeekRankings() =\n%v\nwant\n%v", got, tc.want)
			}
		})
	}
}

func TestWeekRankingsOf(t *testing.T) {
	period := window(t, "America/Toronto", [3]int{2026, 3, 2}, 2)
	period.Now = period.End
	participants := users("a", "b")
	activities := slices.Concat(weeklyRuns(period, "a", 10000, 13000), weeklyRuns(period, "b", 12000, 13000))
	points := Points{Criteria: []string{CriterionLongestDuration}, Podium: 5}
	elimination := Elimination{Sport: "run", StepMeters: 2000}
	tests := []struct {
		name   string
		scorer Scorer
		want   [][]Entry
	}{
		{name: "a cumulative category: the sum of each week", scorer: Distance{}, want: WeekRankings(Distance{}, period, participants, activities)},
		{name: "the points: the points of each week", scorer: points, want: points.WeekRankings(period, participants, activities)},
		{name: "the elimination: the progress of each week", scorer: elimination, want: elimination.WeekRankings(period, participants, activities)},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := WeekRankingsOf(test.scorer, period, participants, activities); !reflect.DeepEqual(got, test.want) {
				t.Errorf("WeekRankingsOf() =\n%v\nwant\n%v", got, test.want)
			}
		})
	}
}

func TestWeekRankingsBoundariesAcrossTimeChanges(t *testing.T) {
	tests := []struct {
		name string
		day  [3]int
	}{
		{name: "spring change inside week 1", day: [3]int{2026, 3, 2}},
		{name: "fall change inside week 1", day: [3]int{2026, 10, 26}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			period := window(t, "America/Toronto", tc.day, 3)
			period.Now = period.End.Add(time.Hour)
			second := time.Second
			w2, _ := period.WeekBounds(2)
			w3, _ := period.WeekBounds(3)
			// Listed from the last instant to the first, each of its own weight.
			activities := []Activity{
				{UserID: "a", StartedAt: period.End, DurationSeconds: 1000},
				{UserID: "a", StartedAt: period.End.Add(-second), DurationSeconds: 64},
				{UserID: "a", StartedAt: w3, DurationSeconds: 32},
				{UserID: "a", StartedAt: w3.Add(-second), DurationSeconds: 16},
				{UserID: "a", StartedAt: w2, DurationSeconds: 8},
				{UserID: "a", StartedAt: w2.Add(-second), DurationSeconds: 4},
				{UserID: "a", StartedAt: period.Start, DurationSeconds: 2},
				{UserID: "a", StartedAt: period.Start.Add(-second), DurationSeconds: 1000},
			}
			want := [][]Entry{{{UserID: "a", Rank: 1, Value: 6}}, {{UserID: "a", Rank: 1, Value: 24}}, {{UserID: "a", Rank: 1, Value: 96}}}
			if got := WeekRankings(Duration{}, period, users("a"), activities); !reflect.DeepEqual(got, want) {
				t.Errorf("WeekRankings() =\n%v\nwant\n%v", got, want)
			}
		})
	}
}
