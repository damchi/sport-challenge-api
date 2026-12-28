package scoring

import (
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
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
			name:         "week progress over the week before, cumulative distance breaking ties",
			now:          period.End.Add(24 * time.Hour),
			participants: []Participant{{UserID: "a"}, {UserID: "b"}, {UserID: "c", JoinedAt: weekStart(2).Add(time.Hour)}, {UserID: "d"}},
			activities: slices.Concat(
				weeklyRuns(period, "a", 10000, 12000, 14000, 16000), weeklyRuns(period, "b", 10000, 13000, 13000, 20000),
				weeklyRuns(period, "c", 0, 5000, 9000, 12000), weeklyRuns(period, "d", 8000, 10000, 12000, 14000),
			),
			want: [][]Entry{
				{},
				{line("b", 1, 3000), line("a", 2, 2000), line("d", 3, 2000)},
				{line("c", 1, 4000), line("a", 2, 2000), line("d", 3, 2000)},
				{line("c", 1, 3000), line("a", 2, 2000), line("d", 3, 2000)},
			},
		},
		{
			name:         "joined in week 3 (its base): ranked in week 4 only",
			now:          period.End.Add(24 * time.Hour),
			participants: []Participant{{UserID: "a"}, {UserID: "c", JoinedAt: weekStart(3)}},
			activities:   slices.Concat(weeklyRuns(period, "a", 10000, 12000, 14000, 16000), weeklyRuns(period, "c", 0, 0, 2000, 5000)),
			want:         [][]Entry{{}, {line("a", 1, 2000)}, {line("a", 1, 2000)}, {line("c", 1, 3000), line("a", 2, 2000)}},
		},
		{
			name:         "same progress and cumulative distance share the rank",
			now:          weekStart(2).Add(48 * time.Hour),
			participants: users("a", "b"),
			activities:   slices.Concat(weeklyRuns(period, "a", 10000, 12000), weeklyRuns(period, "b", 10000, 12000)),
			want:         [][]Entry{{}, {line("a", 1, 2000), line("b", 1, 2000)}},
		},
		{
			name:         "the current week is ranked live, its progress below the week before included",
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
			want:         [][]Entry{{}, {line("z", 1, 5000), line("a", 2, 2000)}, {line("a", 1, 2000)}, {line("a", 1, 2000)}},
		},
		{
			name:         "week 1 missed then its double: eliminated in week 2, ranked in no week",
			now:          period.WeekLocksAt(2).Add(time.Hour),
			participants: users("a", "b"),
			activities:   slices.Concat(weeklyRuns(period, "a", 10000, 12000, 14000), weeklyRuns(period, "b", 500, 0, 30000)),
			want:         [][]Entry{{}, {line("a", 1, 2000)}, {line("a", 1, 2000)}},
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

// TestEliminationProgressFromWeek1: one who joined at the creation is there at
// the start, whatever week the admin moved the start back to, so their
// progress starts at week 1, as their judgement (SC-API-798); one who joined
// later starts at the week they joined in.
func TestEliminationProgressFromWeek1(t *testing.T) {
	period := window(t, "America/Toronto", [3]int{2026, 3, 2}, 4)
	period.Now = period.End.Add(24 * time.Hour)
	weekStart, _ := period.WeekBounds(3)
	created := weekStart.Add(10 * time.Hour)
	startDay := period.Start.Add(10 * time.Hour)
	activities := weeklyRuns(period, "a", 5000, 7000, 9000, 11000)
	line := []Entry{{UserID: "a", Rank: 1, Value: 2000}}
	tests := []struct {
		name         string
		createdAt    time.Time
		joinedAt     time.Time
		wantProgress int
		wantWeeks    [][]Entry
	}{
		{name: "joined at the creation, in week 3", createdAt: created, joinedAt: created, wantProgress: 6000, wantWeeks: [][]Entry{{}, line, line, line}},
		{name: "joined after the creation, in week 3", createdAt: created, joinedAt: created.Add(time.Second), wantProgress: 2000, wantWeeks: [][]Entry{{}, {}, {}, line}},
		{name: "created and joined on the start day, never moved back", createdAt: startDay, joinedAt: startDay, wantProgress: 6000, wantWeeks: [][]Entry{{}, line, line, line}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			category := Elimination{Sport: "run", StepMeters: 2000, FirstWeekMinMeters: 1000, ProgressRanking: true, ChallengeCreatedAt: tt.createdAt}
			participant := Participant{UserID: "a", JoinedAt: tt.joinedAt}
			entries := category.Score(period, []Participant{participant}, activities)
			if got := entries[0].Progress.ProgressMeters; got == nil || *got != tt.wantProgress {
				t.Errorf("Score() progress = %v, want %d", got, tt.wantProgress)
			}
			if got := category.WeekRankings(period, []Participant{participant}, activities); !reflect.DeepEqual(got, tt.wantWeeks) {
				t.Errorf("WeekRankings() = %v, want %v", got, tt.wantWeeks)
			}
			if _, total := ParticipantWeeks(category, period, participant, activities); total == nil || *total != tt.wantProgress {
				t.Errorf("ParticipantWeeks() total = %v, want %d", total, tt.wantProgress)
			}
		})
	}
}

// TestEliminationsDoubleInWeek1: one there at the start of a challenge moved
// back before its creation misses week 1 and gets the double-or-nothing week
// 2; a late one is not judged in week 1 (SC-API-798).
func TestEliminationsDoubleInWeek1(t *testing.T) {
	period := window(t, "America/Toronto", [3]int{2026, 3, 2}, 4)
	period.Now = period.End.Add(24 * time.Hour)
	weekStart, _ := period.WeekBounds(3)
	created := weekStart.Add(10 * time.Hour)
	category := Elimination{Sport: "run", StepMeters: 2000, FirstWeekMinMeters: 1000, ChallengeCreatedAt: created}
	tests := []struct {
		name      string
		joinedAt  time.Time
		distances []int
		want      []Eliminated
	}{
		{name: "present at the start, double reached", joinedAt: created, distances: []int{500, 2000, 3000, 5000}},
		{name: "present at the start, double missed", joinedAt: created, distances: []int{500, 1999, 3000, 5000}, want: []Eliminated{{UserID: "a", Week: 2, DistanceMeters: 1999, MinimumMeters: 2000}}},
		{name: "late, week 1 not judged", joinedAt: created.Add(time.Second), distances: []int{500, 1999, 5000, 9000}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := category.Eliminations(period, []Participant{{UserID: "a", JoinedAt: tt.joinedAt}}, weeklyRuns(period, "a", tt.distances...))
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Eliminations() = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestEliminationWeekRankingsAroundADouble: the missed week and the
// double-or-nothing week rank nobody once the missed week is locked, and the
// week after the double counts from the missed minimum, the base week
// included (README §2.3, SC-API-777).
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
			// (14 + 2: 2 km over the missed minimum) and 18 km; ties broken by
			// the larger cumulative distance, b's.
			name:         "double reached: ranked again from the week after the double",
			now:          period.End.Add(24 * time.Hour),
			participants: users("a", "b"),
			activities:   slices.Concat(reference, weeklyRuns(period, "b", 10000, 12000, 10000, 28000, 16000, 18000)),
			want: [][]Entry{
				{},
				{line("a", 1, 2000), line("b", 1, 2000)},
				{line("a", 1, 2000)},
				{line("a", 1, 2000)},
				{line("b", 1, 2000), line("a", 2, 2000)},
				{line("b", 1, 2000), line("a", 2, 2000)},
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
				{line("a", 1, 2000)},
				{line("a", 1, 2000)},
				{line("a", 1, 2000)},
				{line("a", 1, 2000)},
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
				{line("a", 1, 2000), line("b", 2, -2000)},
				{line("b", 1, -10000), line("a", 2, -14000)},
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
				{line("a", 1, 2000)},
				{line("a", 1, -14000)},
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
				{line("a", 1, 2000)},
				{line("a", 1, 2000)},
				{line("a", 1, 2000)},
				{line("a", 1, 2000)},
			},
		},
		{
			// b runs 0.3 km of its 1 km in week 1, its 2 km in week 2, then
			// 3 km (1 + 2): week 3 counts from 1 km, the next ones from the
			// week before.
			name:         "week 1 missed then its double: progress from the missed minimum",
			now:          period.End.Add(24 * time.Hour),
			participants: users("a", "b"),
			activities:   slices.Concat(reference, weeklyRuns(period, "b", 300, 2000, 3000, 5000, 7000, 9000)),
			want: [][]Entry{
				{},
				{line("a", 1, 2000)},
				{line("a", 1, 2000), line("b", 2, 2000)},
				{line("a", 1, 2000), line("b", 2, 2000)},
				{line("a", 1, 2000), line("b", 2, 2000)},
				{line("a", 1, 2000), line("b", 2, 2000)},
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

func TestParticipantWeeksOfASum(t *testing.T) {
	period := window(t, "America/Toronto", [3]int{2026, 3, 2}, 3)
	weekStart := func(week int) time.Time { start, _ := period.WeekBounds(week); return start }
	run := func(user string, week, seconds, distance int) Activity {
		return Activity{UserID: user, SportCode: "run", StartedAt: weekStart(week).Add(time.Hour), DurationSeconds: seconds, DistanceMeters: meters(distance)}
	}
	activities := []Activity{run("a", 1, 600, 2000), run("a", 3, 300, 1000), run("b", 2, 9000, 9000), run("a", 3, 100, 500)}
	tests := []struct {
		name        string
		scorer      Scorer
		now         time.Time
		participant Participant
		want        []WeekValue
		wantTotal   int
	}{
		{
			name:        "each week started, one without activity at 0, the current one live",
			scorer:      Duration{},
			now:         weekStart(3).Add(48 * time.Hour),
			participant: Participant{UserID: "a"},
			want:        []WeekValue{{Week: 1, Value: 600}, {Week: 2}, {Week: 3, Value: 400}},
			wantTotal:   1000,
		},
		{
			name:        "distance of each week",
			scorer:      Distance{},
			now:         period.End.Add(24 * time.Hour),
			participant: Participant{UserID: "a"},
			want:        []WeekValue{{Week: 1, Value: 2000}, {Week: 2}, {Week: 3, Value: 1500}},
			wantTotal:   3500,
		},
		{
			name:        "one who left after the lock of week 1 has week 1 alone",
			scorer:      Duration{},
			now:         period.End.Add(24 * time.Hour),
			participant: Participant{UserID: "a", Abandoned: true, AbandonedAt: at(period.WeekLocksAt(1))},
			want:        []WeekValue{{Week: 1, Value: 600}},
			wantTotal:   600,
		},
		{
			name:        "one who left before the lock of week 1 has none",
			scorer:      Duration{},
			now:         period.End.Add(24 * time.Hour),
			participant: Participant{UserID: "a", Abandoned: true, AbandonedAt: at(period.WeekLocksAt(1).Add(-time.Second))},
			want:        []WeekValue{},
		},
		{
			name:        "nothing before the start",
			scorer:      Duration{},
			now:         period.Start.Add(-time.Second),
			participant: Participant{UserID: "a"},
			want:        []WeekValue{},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			period := period
			period.Now = tc.now
			got, total := ParticipantWeeks(tc.scorer, period, tc.participant, activities)
			if !reflect.DeepEqual(got, tc.want) || total == nil || *total != tc.wantTotal {
				t.Errorf("ParticipantWeeks() = %v, %v, want %v, %d", got, total, tc.want, tc.wantTotal)
			}
		})
	}
}

func TestParticipantWeeksOfTheElimination(t *testing.T) {
	period := window(t, "America/Toronto", [3]int{2026, 3, 2}, 4)
	weekStart := func(week int) time.Time { start, _ := period.WeekBounds(week); return start }
	category := Elimination{Sport: "run", StepMeters: 2000, FirstWeekMinMeters: 1000, ProgressRanking: true}
	// judged is week n with distance value, its minimum and outcome; progress
	// nil when the week does not count in the total progress.
	judged := func(week, value, minimum int, outcome string, progress *int) WeekValue {
		return WeekValue{Week: week, Value: value, Elimination: &WeekJudgement{
			MinimumMeters: &minimum, Outcome: outcome, ProgressMeters: progress, Counts: progress != nil,
		}}
	}
	afterEnd := period.End.Add(24 * time.Hour)
	tests := []struct {
		name        string
		category    Elimination
		now         time.Time
		participant Participant
		distances   []int
		want        []WeekValue
		wantTotal   *int
	}{
		{
			name:      "base week, a week reached, the current one in progress",
			now:       weekStart(3).Add(48 * time.Hour),
			distances: []int{10000, 12000, 15000, 30000},
			want: []WeekValue{
				judged(1, 10000, 1000, StatusReached, nil),
				judged(2, 12000, 12000, StatusReached, meters(2000)),
				judged(3, 15000, 14000, StatusInProgress, meters(3000)),
			},
			wantTotal: meters(5000),
		},
		{
			name:      "a week without activity under the base counts 0",
			now:       weekStart(2).Add(48 * time.Hour),
			distances: []int{10000},
			want: []WeekValue{
				judged(1, 10000, 1000, StatusReached, nil),
				judged(2, 0, 12000, StatusInProgress, meters(0)),
			},
			wantTotal: meters(0),
		},
		{
			name:        "joined in week 2: week 1 not judged, week 2 its base",
			now:         weekStart(3).Add(48 * time.Hour),
			participant: Participant{JoinedAt: weekStart(2).Add(time.Hour)},
			distances:   []int{0, 5000, 9000},
			want: []WeekValue{
				{Week: 1, Elimination: &WeekJudgement{Outcome: OutcomeNotJudged}},
				judged(2, 5000, 2000, StatusReached, nil),
				judged(3, 9000, 7000, StatusInProgress, meters(4000)),
			},
			wantTotal: meters(4000),
		},
		{
			name:        "joined in week 3: weeks 1 and 2 not judged, week 3 its base",
			now:         afterEnd,
			participant: Participant{JoinedAt: weekStart(3).Add(time.Hour)},
			distances:   []int{0, 0, 2000, 5000},
			want: []WeekValue{
				{Week: 1, Elimination: &WeekJudgement{Outcome: OutcomeNotJudged}},
				{Week: 2, Elimination: &WeekJudgement{Outcome: OutcomeNotJudged}},
				judged(3, 2000, 2000, StatusReached, nil),
				judged(4, 5000, 4000, StatusReached, meters(3000)),
			},
			wantTotal: meters(3000),
		},
		{
			name:      "the double reached: neither the missed week nor the double counts, the next week from the missed minimum",
			now:       afterEnd,
			distances: []int{10000, 5000, 24000, 15000},
			want: []WeekValue{
				judged(1, 10000, 1000, StatusReached, nil),
				judged(2, 5000, 12000, OutcomeMissed, nil),
				judged(3, 24000, 24000, StatusReached, nil),
				judged(4, 15000, 14000, StatusReached, meters(3000)),
			},
			wantTotal: meters(3000),
		},
		{
			name:      "in the double-or-nothing week",
			now:       weekStart(3).Add(48 * time.Hour),
			distances: []int{10000, 5000, 8000},
			want: []WeekValue{
				judged(1, 10000, 1000, StatusReached, nil),
				judged(2, 5000, 12000, OutcomeMissed, nil),
				judged(3, 8000, 24000, StatusInProgress, nil),
			},
			wantTotal: meters(0),
		},
		{
			name:      "the double missed: eliminated, the weeks up to it, no total",
			now:       period.WeekLocksAt(3).Add(time.Hour),
			distances: []int{10000, 5000, 3000, 20000},
			want: []WeekValue{
				judged(1, 10000, 1000, StatusReached, nil),
				judged(2, 5000, 12000, OutcomeMissed, nil),
				judged(3, 3000, 24000, StatusEliminated, nil),
			},
		},
		{
			name:        "left after the lock of week 2: weeks 1 and 2",
			now:         afterEnd,
			participant: Participant{Abandoned: true, AbandonedAt: at(period.WeekLocksAt(2))},
			distances:   []int{10000, 13000, 20000, 25000},
			want: []WeekValue{
				judged(1, 10000, 1000, StatusReached, nil),
				judged(2, 13000, 12000, StatusReached, meters(3000)),
			},
			wantTotal: meters(3000),
		},
		{
			name:      "between the end of week 2 and its lock: both in progress, week 3 under week 2 at 0",
			now:       weekStart(3).Add(time.Hour),
			distances: []int{10000, 13000, 1000},
			want: []WeekValue{
				judged(1, 10000, 1000, StatusReached, nil),
				judged(2, 13000, 12000, StatusInProgress, meters(3000)),
				judged(3, 1000, 15000, StatusInProgress, meters(0)),
			},
			wantTotal: meters(3000),
		},
		{
			name:        "left during the double-or-nothing week: up to the missed week",
			now:         afterEnd,
			participant: Participant{Abandoned: true, AbandonedAt: at(period.WeekLocksAt(2))},
			distances:   []int{10000, 5000, 30000},
			want: []WeekValue{
				judged(1, 10000, 1000, StatusReached, nil),
				judged(2, 5000, 12000, OutcomeMissed, nil),
			},
			wantTotal: meters(0),
		},
		{
			name:      "eliminated, ranked by cumulative distance: the distance up to the elimination",
			category:  Elimination{Sport: "run", StepMeters: 2000, FirstWeekMinMeters: 1000},
			now:       period.WeekLocksAt(3).Add(time.Hour),
			distances: []int{10000, 5000, 3000, 20000},
			want: []WeekValue{
				judged(1, 10000, 1000, StatusReached, nil),
				judged(2, 5000, 12000, OutcomeMissed, nil),
				judged(3, 3000, 24000, StatusEliminated, nil),
			},
			wantTotal: meters(18000),
		},
		{
			name:      "ranked by cumulative distance: the total is the distance, no progress",
			category:  Elimination{Sport: "run", StepMeters: 2000, FirstWeekMinMeters: 1000},
			now:       weekStart(2).Add(48 * time.Hour),
			distances: []int{10000, 12000},
			want: []WeekValue{
				judged(1, 10000, 1000, StatusReached, nil),
				{Week: 2, Value: 12000, Elimination: &WeekJudgement{MinimumMeters: meters(12000), Outcome: StatusInProgress, Counts: true}},
			},
			wantTotal: meters(22000),
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			period := period
			period.Now = tc.now
			scorer := category
			if tc.category.Sport != "" {
				scorer = tc.category
			}
			participant := tc.participant
			participant.UserID = "a"
			activities := slices.Concat(weeklyRuns(period, "a", tc.distances...), weeklyRuns(period, "b", 90000))
			got, total := ParticipantWeeks(scorer, period, participant, activities)
			if !reflect.DeepEqual(got, tc.want) || !reflect.DeepEqual(total, tc.wantTotal) {
				t.Errorf("ParticipantWeeks() =\n%s, %v\nwant\n%s, %v", formatWeeks(got), total, formatWeeks(tc.want), tc.wantTotal)
			}
		})
	}
}

// formatWeeks shows weeks one per line, their judgement dereferenced.
func formatWeeks(weeks []WeekValue) string {
	var out strings.Builder
	for _, week := range weeks {
		fmt.Fprintf(&out, "\n  week %d: %d", week.Week, week.Value)
		if judgement := week.Elimination; judgement != nil {
			fmt.Fprintf(&out, " %s counts=%t minimum=%s progress=%s", judgement.Outcome, judgement.Counts, formatInt(judgement.MinimumMeters), formatInt(judgement.ProgressMeters))
		}
	}
	return out.String()
}

func formatInt(value *int) string {
	if value == nil {
		return "nil"
	}
	return strconv.Itoa(*value)
}

// TestParticipantWeeksTotalMatchesTheRanking checks that the total of
// ParticipantWeeks is what Score gives the same participant for the same
// window and activities (README §2.3, §2.6): the value, or the total progress
// of an elimination ranked by progress.
func TestParticipantWeeksTotalMatchesTheRanking(t *testing.T) {
	period := window(t, "America/Toronto", [3]int{2026, 3, 2}, 4)
	weekStart := func(week int) time.Time { start, _ := period.WeekBounds(week); return start }
	byProgress := Elimination{Sport: "run", StepMeters: 2000, FirstWeekMinMeters: 1000, ProgressRanking: true}
	byDistance := Elimination{Sport: "run", StepMeters: 2000, FirstWeekMinMeters: 1000}
	afterEnd := period.End.Add(24 * time.Hour)
	liveInWeek3 := weekStart(3).Add(48 * time.Hour)
	tests := []struct {
		name        string
		category    Elimination
		now         time.Time
		participant Participant
		distances   []int
		wantWeeks   int
		wantTotal   *int
	}{
		{name: "survivor live", category: byProgress, now: liveInWeek3, distances: []int{10000, 12000, 15000}, wantWeeks: 3, wantTotal: meters(5000)},
		{name: "survivor after the end", category: byProgress, now: afterEnd, distances: []int{10000, 12000, 14000, 16000}, wantWeeks: 4, wantTotal: meters(6000)},
		{name: "double reached", category: byProgress, now: afterEnd, distances: []int{10000, 5000, 24000, 15000}, wantWeeks: 4, wantTotal: meters(3000)},
		{name: "missed base week: the week after the double counts from its minimum", category: byProgress, now: afterEnd, distances: []int{500, 2500, 4000, 6500}, wantWeeks: 4, wantTotal: meters(5500)},
		{name: "late joiner", category: byProgress, now: afterEnd, participant: Participant{JoinedAt: weekStart(2).Add(time.Hour)}, distances: []int{0, 5000, 9000, 12000}, wantWeeks: 4, wantTotal: meters(7000)},
		{name: "a miss in the last week", category: byProgress, now: afterEnd, distances: []int{10000, 12000, 14000, 3000}, wantWeeks: 4},
		{name: "never ran: eliminated in week 1", category: byProgress, now: afterEnd, distances: nil, wantWeeks: 1},
		{name: "abandoned after the lock of week 3", category: byProgress, now: afterEnd, participant: Participant{Abandoned: true, AbandonedAt: at(period.WeekLocksAt(3))}, distances: []int{10000, 12000, 15000, 30000}, wantWeeks: 3, wantTotal: meters(5000)},
		{name: "ranked by distance, live", category: byDistance, now: liveInWeek3, distances: []int{10000, 12000, 15000}, wantWeeks: 3, wantTotal: meters(37000)},
		{name: "ranked by distance, after the end", category: byDistance, now: afterEnd, distances: []int{10000, 12000, 14000, 16000}, wantWeeks: 4, wantTotal: meters(52000)},
		{name: "ranked by distance, abandoned", category: byDistance, now: afterEnd, participant: Participant{Abandoned: true, AbandonedAt: at(period.WeekLocksAt(2))}, distances: []int{10000, 12000, 15000}, wantWeeks: 2, wantTotal: meters(22000)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			period := period
			period.Now = tc.now
			participant := tc.participant
			participant.UserID = "a"
			if participant.JoinedAt.IsZero() {
				participant.JoinedAt = period.Start
			}
			activities := slices.Concat(weeklyRuns(period, "a", tc.distances...), weeklyRuns(period, "b", 90000, 90000, 90000, 90000))
			weeks, total := ParticipantWeeks(tc.category, period, participant, activities)
			if len(weeks) != tc.wantWeeks {
				t.Fatalf("ParticipantWeeks() has %d weeks, want %d:%s", len(weeks), tc.wantWeeks, formatWeeks(weeks))
			}
			if tc.wantTotal != nil && !reflect.DeepEqual(total, tc.wantTotal) {
				t.Errorf("total = %s, want %s:%s", formatInt(total), formatInt(tc.wantTotal), formatWeeks(weeks))
			}
			if participant.Abandoned {
				return // an abandoned participant has rank and value 0 in Score
			}
			var entry Entry
			for _, candidate := range tc.category.Score(period, []Participant{participant, {UserID: "b", JoinedAt: period.Start}}, activities) {
				if candidate.UserID == "a" {
					entry = candidate
				}
			}
			var want *int
			switch {
			case entry.Progress != nil && entry.Progress.Status == StatusEliminated:
				want = nil
			case tc.category.ProgressRanking:
				want = entry.Progress.ProgressMeters
			default:
				want = &entry.Value
			}
			if !reflect.DeepEqual(total, want) {
				t.Errorf("total = %s, Score gives %s:%s", formatInt(total), formatInt(want), formatWeeks(weeks))
			}
		})
	}

	// The cumulative categories: the sum of the weeks is the value of Score
	// over the whole window.
	elevation := func(user string, week, gain int) Activity {
		return Activity{UserID: user, SportCode: "run", StartedAt: weekStart(week).Add(time.Hour), DurationSeconds: 600, ElevationMeters: meters(gain)}
	}
	activities := []Activity{elevation("a", 1, 120), elevation("a", 1, 30), elevation("a", 4, 80), elevation("b", 2, 500)}
	for _, now := range []time.Time{liveInWeek3, afterEnd} {
		for name, scorer := range map[string]Scorer{"elevation": Elevation{}, "duration": Duration{}, "distance": Distance{}} {
			t.Run(fmt.Sprintf("%s at %s", name, now.Format("2006-01-02")), func(t *testing.T) {
				period := period
				period.Now = now
				participants := []Participant{{UserID: "a"}, {UserID: "b"}}
				all := slices.Concat(activities, weeklyRuns(period, "a", 3000, 0, 2000, 1000))
				_, total := ParticipantWeeks(scorer, period, participants[0], all)
				// Score counts the activities of the window up to Now only.
				live := period
				live.End = minTime(period.End, now)
				var want int
				for _, entry := range scorer.Score(live, participants, all) {
					if entry.UserID == "a" {
						want = entry.Value
					}
				}
				if total == nil || *total != want {
					t.Errorf("total = %s, Score gives %d", formatInt(total), want)
				}
			})
		}
	}
}

func minTime(first, second time.Time) time.Time {
	if first.Before(second) {
		return first
	}
	return second
}
