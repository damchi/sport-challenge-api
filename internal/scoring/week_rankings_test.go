package scoring

import (
	"reflect"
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
