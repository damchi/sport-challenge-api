package scoring

import (
	"reflect"
	"slices"
	"testing"
	"time"
)

// Edge cases of the week 1 minimum (README §2.3, SC-API-447) that the main
// tests do not reach: late arrivals through the later weeks, abandons, week
// boundaries across the time change, and a computation made long after.

func TestEliminationsFirstWeekEdges(t *testing.T) {
	// 4 weeks across the time change of March 8, 2026 (Toronto).
	period := window(t, "America/Toronto", [3]int{2026, 3, 2}, 4)
	oneWeek := window(t, "America/Toronto", [3]int{2026, 3, 2}, 1)
	loc := period.Location
	late := period.Start.Add(time.Second)
	weekThree, _ := period.WeekBounds(3)
	run := func(user string, at time.Time, distance *int) Activity {
		return Activity{UserID: user, SportCode: "run", StartedAt: at, DurationSeconds: 1800, DistanceMeters: distance}
	}
	abandonedAt := func(id string, joined, left time.Time) Participant {
		return Participant{UserID: id, JoinedAt: joined, Abandoned: true, AbandonedAt: &left}
	}
	out := func(user string, week, distance, minimum int) Eliminated {
		return Eliminated{UserID: user, Week: week, DistanceMeters: distance, MinimumMeters: minimum}
	}
	// Last local instant of March 8 (the day of the time change) and the
	// first of March 9.
	beforeMidnight := time.Date(2026, 3, 8, 23, 59, 59, 0, loc)
	afterMidnight := time.Date(2026, 3, 9, 0, 0, 1, 0, loc)

	tests := []struct {
		name         string
		window       *Window
		now          time.Time
		participants []Participant
		activities   []Activity
		want         []Eliminated
	}{
		{
			name:         "week 1 minimum: two runs of the week add up to exactly 1000 m",
			now:          period.WeekLocksAt(1),
			participants: []Participant{{UserID: "a"}},
			activities:   []Activity{run("a", period.Start, meters(600)), run("a", period.Start.Add(48*time.Hour), meters(400))},
		},
		{
			name:         "week 1 minimum: a run without a distance counts for nothing",
			window:       &oneWeek,
			now:          period.WeekLocksAt(1),
			participants: []Participant{{UserID: "a"}},
			activities:   []Activity{run("a", period.Start.Add(time.Hour), nil)},
			want:         []Eliminated{out("a", 1, 0, 1000)},
		},
		{
			name:         "week 1 minimum: the day of the time change is still week 1, the next local midnight is week 2",
			now:          period.WeekLocksAt(2),
			participants: []Participant{{UserID: "a"}, {UserID: "b"}},
			// a: 1000 m at the last second of week 1, then 3000 m in week 2.
			// b: the 1000 m start week 2 (just after midnight), so week 1 is empty.
			activities: []Activity{
				run("a", beforeMidnight, meters(1000)), run("a", afterMidnight.Add(24*time.Hour), meters(3000)),
				run("b", afterMidnight, meters(1000)),
			},
			// b misses week 1 at 0 km: eliminated at once (no double).
			want: []Eliminated{out("b", 1, 0, 1000)},
		},
		{
			name:         "week 1 minimum: the last second of week 1 counts for week 1",
			now:          period.WeekLocksAt(1),
			participants: []Participant{{UserID: "a"}},
			activities:   []Activity{run("a", beforeMidnight, meters(1000))},
		},
		{
			name:         "week 1 minimum: a participant with a zero JoinedAt (older rows) is judged",
			window:       &oneWeek,
			now:          period.WeekLocksAt(1),
			participants: []Participant{{UserID: "a"}},
			want:         []Eliminated{out("a", 1, 0, 1000)},
		},
		{
			name:         "late arrival: week 2 minimum is the step when week 1 is empty, exactly the step is enough",
			now:          period.WeekLocksAt(3),
			participants: []Participant{{UserID: "a", JoinedAt: late}, {UserID: "b", JoinedAt: late}},
			activities:   slices.Concat(weeklyRuns(period, "a", 0, 2000, 1), weeklyRuns(period, "b", 0, 1999, 1)),
			want:         []Eliminated{out("b", 3, 1, 4000)},
		},
		{
			name:         "late arrival: week 2 minimum is week 1 distance plus the step, even below 1 km",
			now:          period.WeekLocksAt(3),
			participants: []Participant{{UserID: "a", JoinedAt: late}, {UserID: "b", JoinedAt: late}},
			activities:   slices.Concat(weeklyRuns(period, "a", 500, 2500, 1), weeklyRuns(period, "b", 500, 2499, 1)),
			want:         []Eliminated{out("b", 3, 1, 5000)},
		},
		{
			name:         "late arrival: week 1 distance above 1 km raises the week 2 minimum like for anyone",
			now:          period.WeekLocksAt(3),
			participants: []Participant{{UserID: "a", JoinedAt: late}},
			activities:   weeklyRuns(period, "a", 5000, 6999),
			want:         []Eliminated{out("a", 3, 0, 14000)},
		},
		{
			name:         "arrived in week 3: judged from week 3, the step exactly is enough, at 0 km out without a double",
			now:          period.WeekLocksAt(3),
			participants: []Participant{{UserID: "a", JoinedAt: weekThree}, {UserID: "b", JoinedAt: weekThree}, {UserID: "c", JoinedAt: weekThree}},
			activities:   slices.Concat(weeklyRuns(period, "a", 0, 0, 2000), weeklyRuns(period, "b", 0, 0, 500)),
			want:         []Eliminated{out("c", 3, 0, 2000)},
		},
		{
			name:         "arrived in week 3: the double missed in week 4",
			now:          period.WeekLocksAt(4),
			participants: []Participant{{UserID: "a", JoinedAt: weekThree}, {UserID: "b", JoinedAt: weekThree}},
			activities:   slices.Concat(weeklyRuns(period, "a", 0, 0, 500, 4000), weeklyRuns(period, "b", 0, 0, 500, 3999)),
			want:         []Eliminated{out("b", 4, 3999, 4000)},
		},
		{
			name:         "arrived in the last week: missed after a run, out without a double",
			now:          period.WeekLocksAt(4),
			participants: []Participant{{UserID: "a", JoinedAt: period.WeekLocksAt(3)}},
			activities:   weeklyRuns(period, "a", 0, 0, 0, 500),
			want:         []Eliminated{out("a", 4, 500, 2000)},
		},
		{
			name:         "arrived 1 ns before week 3: arrival week 2, judged from it at 0 km, while one at the start of week 3 is not",
			now:          period.WeekLocksAt(2),
			participants: []Participant{{UserID: "a", JoinedAt: weekThree.Add(-time.Nanosecond)}, {UserID: "b", JoinedAt: weekThree}},
			want:         []Eliminated{out("a", 2, 0, 2000)},
		},
		{
			name:         "arrived in week 3 and left before its lock: not judged in it",
			now:          period.WeekLocksAt(4),
			participants: []Participant{abandonedAt("a", weekThree, period.WeekLocksAt(3).Add(-time.Nanosecond))},
		},
		{
			name:         "late arrival: not judged before week 2 locks",
			now:          period.WeekLocksAt(2).Add(-time.Nanosecond),
			participants: []Participant{{UserID: "a", JoinedAt: late}},
		},
		{
			name:         "late arrival abandoned at the lock of week 1: week 1 is not judged for them",
			now:          period.WeekLocksAt(1),
			participants: []Participant{abandonedAt("a", late, period.WeekLocksAt(1))},
		},
		{
			name:         "late arrival abandoned before the lock of its double week 3: not judged in it, at the lock: judged",
			now:          period.WeekLocksAt(3),
			participants: []Participant{abandonedAt("a", late, period.WeekLocksAt(3).Add(-time.Nanosecond)), abandonedAt("b", late, period.WeekLocksAt(3))},
			activities:   slices.Concat(weeklyRuns(period, "a", 0, 1), weeklyRuns(period, "b", 0, 1)),
			want:         []Eliminated{out("b", 3, 0, 4000)},
		},
		{
			name:         "one-week challenge: a late arrival is not judged, the others are",
			window:       &oneWeek,
			now:          oneWeek.WeekLocksAt(1),
			participants: []Participant{{UserID: "a", JoinedAt: oneWeek.Start.Add(time.Second)}, {UserID: "b"}},
			want:         []Eliminated{out("b", 1, 0, 1000)},
		},
		{
			name: "computed long after: the eliminations of weeks 2 and 3 stay, whatever happens later",
			now:  period.WeekLocksAt(4),
			participants: []Participant{
				{UserID: "a"},
				{UserID: "b"},
				abandonedAt("c", period.Start, period.WeekLocksAt(2).Add(time.Hour)),
			},
			activities: slices.Concat(
				// a misses week 1, then its double, and runs a lot after.
				weeklyRuns(period, "a", 999, 0, 100000, 200000),
				// b survives week 1, misses week 2 (3000 needed), then its double, and runs a lot after.
				weeklyRuns(period, "b", 1000, 2999, 0, 90000),
				// c misses week 1, then its double, and leaves after the lock of week 2.
				weeklyRuns(period, "c", 10, 0, 90000),
			),
			want: []Eliminated{out("a", 2, 0, 2000), out("c", 2, 0, 2000), out("b", 3, 0, 6000)},
		},
		{
			name:         "computed long after: the same result at the lock of week 3 as the first weeks",
			now:          period.WeekLocksAt(3),
			participants: []Participant{{UserID: "a"}, {UserID: "b"}},
			activities:   slices.Concat(weeklyRuns(period, "a", 999, 0, 100000), weeklyRuns(period, "b", 1000, 2999, 0)),
			want:         []Eliminated{out("a", 2, 0, 2000), out("b", 3, 0, 6000)},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			period := period
			if tt.window != nil {
				period = *tt.window
			}
			period.Now = tt.now
			scorer := Elimination{Sport: "run", StepMeters: firstWeekStep, FirstWeekMinMeters: firstWeekMinimum}
			got := scorer.Eliminations(period, tt.participants, tt.activities)
			if !reflect.DeepEqual(got, tt.want) && (len(got) != 0 || len(tt.want) != 0) {
				t.Fatalf("Eliminations() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

// Eliminations of a window computed at a later instant keep the earlier ones:
// the list at each lock is a prefix of the list at the next.
func TestEliminationsFirstWeekKeptWhenComputedLater(t *testing.T) {
	period := window(t, "America/Toronto", [3]int{2026, 3, 2}, 4)
	participants := []Participant{{UserID: "a"}, {UserID: "b"}, {UserID: "c", JoinedAt: period.Start.Add(time.Second)}}
	activities := slices.Concat(
		weeklyRuns(period, "a", 999, 9000, 9000, 9000),
		weeklyRuns(period, "b", 1000, 2999, 9000, 9000),
		weeklyRuns(period, "c", 0, 5000, 5000, 5000),
	)
	scorer := Elimination{Sport: "run", StepMeters: firstWeekStep, FirstWeekMinMeters: firstWeekMinimum}

	var previous []Eliminated
	for week := 1; week <= 4; week++ {
		period.Now = period.WeekLocksAt(week)
		got := scorer.Eliminations(period, participants, activities)
		if len(got) < len(previous) {
			t.Fatalf("week %d lost eliminations: %+v after %+v", week, got, previous)
		}
		for _, elimination := range previous {
			if !slices.Contains(got, elimination) {
				t.Fatalf("week %d dropped %+v: %+v", week, elimination, got)
			}
		}
		previous = got
	}
}

func TestEliminationScoreFirstWeekEdges(t *testing.T) {
	period := window(t, "America/Toronto", [3]int{2026, 3, 2}, 4)
	late := period.Start.Add(time.Second)
	scorer := Elimination{Sport: "run", StepMeters: firstWeekStep, FirstWeekMinMeters: firstWeekMinimum}

	tests := []struct {
		name         string
		now          time.Time
		participants []Participant
		activities   []Activity
		want         []Entry
	}{
		{
			name:         "a late arrival eliminated in week 3 ranks below the survivors and above those eliminated in week 2",
			now:          period.WeekLocksAt(3),
			participants: []Participant{{UserID: "early"}, {UserID: "late", JoinedAt: late}, {UserID: "survivor"}},
			activities: slices.Concat(
				weeklyRuns(period, "early", 999, 0, 50000),
				weeklyRuns(period, "late", 0, 1999),
				weeklyRuns(period, "survivor", 1000, 3000, 5000),
			),
			want: []Entry{
				{UserID: "survivor", Rank: 1, Value: 9000},
				{UserID: "late", Rank: 2, Value: 1999},
				{UserID: "early", Rank: 3, Value: 999},
			},
		},
		{
			name:         "a late arrival eliminated in week 3 ranks below the survivors even with a larger distance than theirs",
			now:          period.WeekLocksAt(3),
			participants: []Participant{{UserID: "late", JoinedAt: late}, {UserID: "survivor"}},
			activities:   slices.Concat(weeklyRuns(period, "late", 3000, 4999, 9999), weeklyRuns(period, "survivor", 1000, 3000, 5000)),
			want:         []Entry{{UserID: "survivor", Rank: 1, Value: 9000}, {UserID: "late", Rank: 2, Value: 17998}},
		},
		{
			name:         "a late arrival survives week 1 with its distance of week 1 counted",
			now:          period.WeekLocksAt(1),
			participants: []Participant{{UserID: "late", JoinedAt: late}, {UserID: "present"}},
			activities:   slices.Concat(weeklyRuns(period, "late", 500), weeklyRuns(period, "present", 1000)),
			want:         []Entry{{UserID: "present", Rank: 1, Value: 1000}, {UserID: "late", Rank: 2, Value: 500}},
		},
		{
			name:         "week 1 missed, then its double: a value frozen at week 2 weeks later",
			now:          period.WeekLocksAt(4),
			participants: []Participant{{UserID: "a"}, {UserID: "b"}},
			activities:   slices.Concat(weeklyRuns(period, "a", 999, 0, 99999, 99999), weeklyRuns(period, "b", 1000, 3000, 5000, 7000)),
			want:         []Entry{{UserID: "b", Rank: 1, Value: 16000}, {UserID: "a", Rank: 2, Value: 999}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			period := period
			period.Now = tt.now
			got := scorer.Score(period, tt.participants, tt.activities)
			for index := range got {
				got[index].Progress = nil
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("Score() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestEliminationProgressFirstWeekEdges(t *testing.T) {
	period := window(t, "America/Toronto", [3]int{2026, 3, 2}, 4)
	oneWeek := window(t, "America/Toronto", [3]int{2026, 3, 2}, 1)
	_, weekEnd := period.WeekBounds(1)
	_, secondWeekEnd := period.WeekBounds(2)
	_, thirdWeekEnd := period.WeekBounds(3)
	_, oneWeekEnd := oneWeek.WeekBounds(1)
	late := Participant{UserID: "a", JoinedAt: period.Start.Add(time.Second)}

	tests := []struct {
		name        string
		window      Window
		now         time.Time
		participant Participant
		distances   []int
		want        *Progress
	}{
		{
			name:        "late arrival in week 2: minimum is week 1 distance plus the step",
			window:      period,
			now:         secondWeekEnd.Add(-3 * 24 * time.Hour),
			participant: late,
			distances:   []int{500, 1000},
			want:        &Progress{Status: StatusInProgress, MinimumMeters: meters(2500), DistanceMeters: 1000, WeekEndsAt: secondWeekEnd},
		},
		{
			name:        "late arrival in week 2 with nothing in week 1: minimum is the step",
			window:      period,
			now:         secondWeekEnd.Add(-24 * time.Hour),
			participant: late,
			want:        &Progress{Status: StatusAtRisk, MinimumMeters: meters(2000), WeekEndsAt: secondWeekEnd},
		},
		{
			name:        "late arrival: no status in week 1 even at the 24 h threshold",
			window:      period,
			now:         weekEnd.Add(-24 * time.Hour),
			participant: late,
			want:        &Progress{WeekEndsAt: weekEnd},
		},
		{
			name:        "arrived in week 3, seen in week 2 (clock behind): no minimum and no status",
			window:      period,
			now:         secondWeekEnd.Add(-time.Hour),
			participant: Participant{UserID: "a", JoinedAt: secondWeekEnd},
			distances:   []int{0, 500},
			want:        &Progress{DistanceMeters: 500, WeekEndsAt: secondWeekEnd},
		},
		{
			name:        "arrived in week 3: minimum is week 2 distance plus the step",
			window:      period,
			now:         secondWeekEnd.Add(48 * time.Hour),
			participant: Participant{UserID: "a", JoinedAt: secondWeekEnd},
			distances:   []int{0, 500, 1000},
			want:        &Progress{Status: StatusInProgress, MinimumMeters: meters(2500), DistanceMeters: 1000, WeekEndsAt: thirdWeekEnd},
		},
		{
			name:        "week 1 missed, then its double: eliminated in week 2, still in week 3",
			window:      period,
			now:         period.WeekLocksAt(2).Add(24 * time.Hour),
			participant: Participant{UserID: "a"},
			distances:   []int{999, 0},
			want:        &Progress{Status: StatusEliminated, EliminatedWeek: 2},
		},
		{
			name:        "one-week challenge: at risk 24 h before the end under the minimum",
			window:      oneWeek,
			now:         oneWeekEnd.Add(-24 * time.Hour),
			participant: Participant{UserID: "a"},
			distances:   []int{999},
			want:        &Progress{Status: StatusAtRisk, MinimumMeters: meters(1000), DistanceMeters: 999, WeekEndsAt: oneWeekEnd},
		},
		{
			name:        "one-week challenge: reached at exactly 1000 m",
			window:      oneWeek,
			now:         oneWeekEnd.Add(-time.Hour),
			participant: Participant{UserID: "a"},
			distances:   []int{1000},
			want:        &Progress{Status: StatusReached, MinimumMeters: meters(1000), DistanceMeters: 1000, WeekEndsAt: oneWeekEnd},
		},
		{
			name:        "one-week challenge: a late arrival has no minimum and no status",
			window:      oneWeek,
			now:         oneWeekEnd.Add(-time.Hour),
			participant: Participant{UserID: "a", JoinedAt: oneWeek.Start.Add(time.Second)},
			distances:   []int{10},
			want:        &Progress{DistanceMeters: 10, WeekEndsAt: oneWeekEnd},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			window := tt.window
			window.Now = tt.now
			scorer := Elimination{Sport: "run", StepMeters: firstWeekStep, FirstWeekMinMeters: firstWeekMinimum, AtRisk: 24 * time.Hour}
			entries := scorer.Score(window, []Participant{tt.participant}, weeklyRuns(window, "a", tt.distances...))
			if got := entries[0].Progress; !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("Progress = %+v, want %+v", got, tt.want)
			}
		})
	}
}
