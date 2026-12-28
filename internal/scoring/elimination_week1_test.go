package scoring

import (
	"reflect"
	"slices"
	"testing"
	"time"
)

// Week 1 judged with a fixed minimum (README §2.3, SC-API-447).
const (
	firstWeekStep    = 2000
	firstWeekMinimum = 1000
)

// weeklyRuns is weeklySessions of runs.
func weeklyRuns(period Window, user string, distances ...int) []Activity {
	return weeklySessions(period, "run", user, distances...)
}

// weeklySessions is one activity of sport of user per week, an hour after its
// start, none for 0.
func weeklySessions(period Window, sport, user string, distances ...int) []Activity {
	var activities []Activity
	for index, distance := range distances {
		if distance > 0 {
			start, _ := period.WeekBounds(index + 1)
			activities = append(activities, Activity{
				UserID: user, SportCode: sport, StartedAt: start.Add(time.Hour),
				DurationSeconds: 1800, DistanceMeters: meters(distance),
			})
		}
	}
	return activities
}

func TestEliminationsFirstWeek(t *testing.T) {
	// 4 weeks across the time change of March 8.
	period := window(t, "America/Toronto", [3]int{2026, 3, 2}, 4)
	oneWeek := window(t, "America/Toronto", [3]int{2026, 3, 2}, 1)
	locked := period.WeekLocksAt
	joined := func(id string, at time.Time) Participant { return Participant{UserID: id, JoinedAt: at} }
	abandoned := func(id string, at time.Time) Participant {
		return Participant{UserID: id, Abandoned: true, AbandonedAt: &at}
	}
	out := func(user string, week, distance, minimum int) Eliminated {
		return Eliminated{UserID: user, Week: week, DistanceMeters: distance, MinimumMeters: minimum}
	}

	tests := []struct {
		name string
		// window is period when zero.
		window *Window
		// minimum is the minimum of week 1, 0 for a challenge under the
		// former rule.
		minimum int
		// createdAt is when the challenge was created, zero for before its
		// start.
		createdAt    time.Time
		now          time.Time
		participants []Participant
		activities   []Activity
		want         []Eliminated
	}{
		{
			name:         "created on its first day: joined at the creation is judged, a second later is not",
			window:       &oneWeek,
			minimum:      firstWeekMinimum,
			createdAt:    period.Start.Add(9 * time.Hour),
			now:          locked(1),
			participants: []Participant{joined("a", period.Start.Add(9*time.Hour)), joined("b", period.Start.Add(9*time.Hour+time.Second))},
			want:         []Eliminated{out("a", 1, 0, 1000)},
		},
		{
			name:         "0 km in week 1 is eliminated at once; 999 m misses its double of 2 km at the lock of week 2; 1000 m is not",
			minimum:      firstWeekMinimum,
			now:          locked(2),
			participants: []Participant{{UserID: "a"}, {UserID: "b"}, {UserID: "c"}},
			activities:   slices.Concat(weeklyRuns(period, "b", 999, 1999), weeklyRuns(period, "c", 1000, 3000)),
			want:         []Eliminated{out("a", 1, 0, 1000), out("b", 2, 1999, 2000)},
		},
		{
			name:         "nobody is eliminated before week 1 locks",
			minimum:      firstWeekMinimum,
			now:          locked(1).Add(-time.Nanosecond),
			participants: []Participant{{UserID: "a"}},
		},
		{
			name:         "a run of week 1 entered in the grace period counts",
			minimum:      firstWeekMinimum,
			now:          locked(1),
			participants: []Participant{{UserID: "a"}},
			activities: []Activity{{
				UserID: "a", SportCode: "run", StartedAt: locked(1).Add(-8 * time.Hour),
				DurationSeconds: 1800, DistanceMeters: meters(1000),
			}},
		},
		{
			name:         "only the reference sport counts",
			window:       &oneWeek,
			minimum:      firstWeekMinimum,
			now:          locked(1),
			participants: []Participant{{UserID: "a"}},
			activities: []Activity{{
				UserID: "a", SportCode: "ride", StartedAt: period.Start.Add(time.Hour),
				DurationSeconds: 1800, DistanceMeters: meters(20000),
			}},
			want: []Eliminated{out("a", 1, 0, 1000)},
		},
		{
			name:         "joined at the start is judged, a second later is not",
			window:       &oneWeek,
			minimum:      firstWeekMinimum,
			now:          locked(1),
			participants: []Participant{joined("a", period.Start), joined("b", period.Start.Add(time.Second)), joined("c", period.Start.Add(-time.Hour))},
			want:         []Eliminated{out("a", 1, 0, 1000), out("c", 1, 0, 1000)},
		},
		{
			name:         "a late arrival keeps the minimum of week 2: week 1 plus the step",
			minimum:      firstWeekMinimum,
			now:          locked(3),
			participants: []Participant{joined("a", period.Start.Add(time.Second)), joined("b", period.Start.Add(time.Second))},
			activities:   slices.Concat(weeklyRuns(period, "a", 0, 1999, 1), weeklyRuns(period, "b", 0, 2000, 1)),
			want:         []Eliminated{out("a", 3, 1, 4000)},
		},
		{
			name:         "a survivor of week 1 needs week 1 plus the step in week 2",
			minimum:      firstWeekMinimum,
			now:          locked(3),
			participants: []Participant{{UserID: "a"}, {UserID: "b"}},
			activities:   slices.Concat(weeklyRuns(period, "a", 1000, 2999, 1), weeklyRuns(period, "b", 1000, 3000, 1)),
			want:         []Eliminated{out("a", 3, 1, 6000)},
		},
		{
			name:    "abandoned before the lock of week 1: not judged; at the lock: judged",
			window:  &oneWeek,
			minimum: firstWeekMinimum,
			now:     locked(1),
			participants: []Participant{
				abandoned("a", locked(1).Add(-time.Nanosecond)), abandoned("b", locked(1)),
			},
			want: []Eliminated{out("b", 1, 0, 1000)},
		},
		{
			name:         "former rule: nobody is eliminated in week 1",
			now:          locked(1),
			participants: []Participant{{UserID: "a"}},
		},
		{
			name:         "started before its creation (start moved by the admin): joined by then, judged from week 1",
			minimum:      firstWeekMinimum,
			now:          locked(1),
			createdAt:    locked(2),
			participants: []Participant{{UserID: "a", JoinedAt: locked(2)}},
			want:         []Eliminated{out("a", 1, 0, 1000)},
		},
		{
			name:         "one-week challenge: judged at its only lock",
			window:       &oneWeek,
			minimum:      firstWeekMinimum,
			now:          oneWeek.WeekLocksAt(1),
			participants: []Participant{{UserID: "a"}, {UserID: "b"}},
			activities:   weeklyRuns(oneWeek, "b", 1000),
			want:         []Eliminated{out("a", 1, 0, 1000)},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			period := period
			if tt.window != nil {
				period = *tt.window
			}
			period.Now = tt.now
			scorer := Elimination{Sport: "run", StepMeters: firstWeekStep, FirstWeekMinMeters: tt.minimum, ChallengeCreatedAt: tt.createdAt}
			got := scorer.Eliminations(period, tt.participants, tt.activities)
			if !reflect.DeepEqual(got, tt.want) && (len(got) != 0 || len(tt.want) != 0) {
				t.Fatalf("Eliminations() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestEliminationScoreFirstWeek(t *testing.T) {
	period := window(t, "America/Toronto", [3]int{2026, 3, 2}, 4)
	oneWeek := window(t, "America/Toronto", [3]int{2026, 3, 2}, 1)

	tests := []struct {
		name         string
		window       Window
		minimum      int
		now          time.Time
		participants []Participant
		activities   []Activity
		want         []Entry
	}{
		{
			name:         "week 1 missed then its double: eliminated in week 2, behind eliminated in week 3, later runs not counted",
			window:       period,
			minimum:      firstWeekMinimum,
			now:          period.WeekLocksAt(3),
			participants: []Participant{{UserID: "a"}, {UserID: "b"}, {UserID: "c"}},
			activities: slices.Concat(
				weeklyRuns(period, "a", 999, 0, 50000), weeklyRuns(period, "b", 1000, 2999), weeklyRuns(period, "c", 1000, 3000, 5000),
			),
			want: []Entry{{UserID: "c", Rank: 1, Value: 9000}, {UserID: "b", Rank: 2, Value: 3999}, {UserID: "a", Rank: 3, Value: 999}},
		},
		{
			name:         "a late arrival at 0 km stays among the survivors",
			window:       period,
			minimum:      firstWeekMinimum,
			now:          period.WeekLocksAt(1),
			participants: []Participant{{UserID: "a"}, {UserID: "b", JoinedAt: period.Start.Add(time.Second)}},
			activities:   weeklyRuns(period, "a", 999),
			want:         []Entry{{UserID: "b", Rank: 1, Value: 0}, {UserID: "a", Rank: 2, Value: 999}},
		},
		{
			name:         "arrived in week 3, missed after a run: in the double, above one eliminated in week 3",
			window:       period,
			minimum:      firstWeekMinimum,
			now:          period.WeekLocksAt(3),
			participants: []Participant{{UserID: "a", JoinedAt: period.WeekLocksAt(2)}, {UserID: "b"}},
			activities:   slices.Concat(weeklyRuns(period, "a", 0, 0, 500), weeklyRuns(period, "b", 1000, 2999, 5000)),
			want:         []Entry{{UserID: "a", Rank: 1, Value: 500}, {UserID: "b", Rank: 2, Value: 8999}},
		},
		{
			name:         "former rule: everyone survives week 1",
			window:       period,
			now:          period.WeekLocksAt(1),
			participants: []Participant{{UserID: "a"}, {UserID: "b"}},
			activities:   weeklyRuns(period, "a", 999),
			want:         []Entry{{UserID: "a", Rank: 1, Value: 999}, {UserID: "b", Rank: 2, Value: 0}},
		},
		{
			name:         "one-week challenge: the survivors by distance, then the eliminated",
			window:       oneWeek,
			minimum:      firstWeekMinimum,
			now:          oneWeek.WeekLocksAt(1),
			participants: []Participant{{UserID: "a"}, {UserID: "b"}, {UserID: "c"}},
			activities:   slices.Concat(weeklyRuns(oneWeek, "a", 999), weeklyRuns(oneWeek, "b", 1000), weeklyRuns(oneWeek, "c", 5000)),
			want:         []Entry{{UserID: "c", Rank: 1, Value: 5000}, {UserID: "b", Rank: 2, Value: 1000}, {UserID: "a", Rank: 3, Value: 999}},
		},
		{
			name:         "one-week challenge: nobody is eliminated before its lock",
			window:       oneWeek,
			minimum:      firstWeekMinimum,
			now:          oneWeek.WeekLocksAt(1).Add(-time.Nanosecond),
			participants: []Participant{{UserID: "a"}, {UserID: "b"}},
			activities:   weeklyRuns(oneWeek, "b", 1000),
			want:         []Entry{{UserID: "b", Rank: 1, Value: 1000}, {UserID: "a", Rank: 2, Value: 0}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			period := tt.window
			period.Now = tt.now
			scorer := Elimination{Sport: "run", StepMeters: firstWeekStep, FirstWeekMinMeters: tt.minimum}
			got := scorer.Score(period, tt.participants, tt.activities)
			// The live progress has its own test.
			for index := range got {
				got[index].Progress = nil
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("Score() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestEliminationProgressFirstWeek(t *testing.T) {
	period := window(t, "America/Toronto", [3]int{2026, 3, 2}, 4)
	atRisk := 24 * time.Hour
	_, weekEnd := period.WeekBounds(1)
	_, secondWeekEnd := period.WeekBounds(2)
	present := Participant{UserID: "a"}
	late := Participant{UserID: "a", JoinedAt: period.Start.Add(time.Second)}

	tests := []struct {
		name        string
		minimum     int
		now         time.Time
		participant Participant
		distances   []int
		want        *Progress
	}{
		{
			name:        "more than 24 hours left under the minimum: in progress",
			minimum:     firstWeekMinimum,
			now:         weekEnd.Add(-24*time.Hour - time.Second),
			participant: present,
			distances:   []int{999},
			want:        &Progress{Status: StatusInProgress, MinimumMeters: meters(1000), DistanceMeters: 999, WeekEndsAt: weekEnd},
		},
		{
			name:        "24 hours left under the minimum: at risk",
			minimum:     firstWeekMinimum,
			now:         weekEnd.Add(-24 * time.Hour),
			participant: present,
			want:        &Progress{Status: StatusAtRisk, MinimumMeters: meters(1000), WeekEndsAt: weekEnd},
		},
		{
			name:        "exactly the minimum: reached",
			minimum:     firstWeekMinimum,
			now:         weekEnd.Add(-time.Hour),
			participant: present,
			distances:   []int{1000},
			want:        &Progress{Status: StatusReached, MinimumMeters: meters(1000), DistanceMeters: 1000, WeekEndsAt: weekEnd},
		},
		{
			name:        "late arrival: no minimum, no status",
			minimum:     firstWeekMinimum,
			now:         weekEnd.Add(-time.Hour),
			participant: late,
			distances:   []int{500},
			want:        &Progress{DistanceMeters: 500, WeekEndsAt: weekEnd},
		},
		{
			name:        "former rule: no minimum, no status",
			now:         weekEnd.Add(-time.Hour),
			participant: present,
			distances:   []int{500},
			want:        &Progress{DistanceMeters: 500, WeekEndsAt: weekEnd},
		},
		{
			name:        "between the end of week 1 and its lock: week 2, provisional minimum, not eliminated yet",
			minimum:     firstWeekMinimum,
			now:         period.WeekLocksAt(1).Add(-time.Nanosecond),
			participant: present,
			distances:   []int{500},
			want:        &Progress{Status: StatusInProgress, MinimumMeters: meters(2500), WeekEndsAt: secondWeekEnd},
		},
		{
			name:        "week 1 missed: once it locks, week 2 at twice its minimum",
			minimum:     firstWeekMinimum,
			now:         period.WeekLocksAt(1),
			participant: present,
			distances:   []int{500},
			want:        &Progress{Status: StatusInProgress, MinimumMeters: meters(2000), WeekEndsAt: secondWeekEnd, DoubleOrNothing: true},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			period := period
			period.Now = tt.now
			scorer := Elimination{Sport: "run", StepMeters: firstWeekStep, FirstWeekMinMeters: tt.minimum, AtRisk: atRisk}
			entries := scorer.Score(period, []Participant{tt.participant}, weeklyRuns(period, "a", tt.distances...))
			if got := entries[0].Progress; !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("Progress = %+v, want %+v", got, tt.want)
			}
		})
	}
}

// TestEliminationsFirstWeekNovember: week 1 lasts 169 h across the November
// time change. Its last second counts in it, the next second in week 2, and
// it is judged at 7:00 local on Monday 2026-11-02, never before.
func TestEliminationsFirstWeekNovember(t *testing.T) {
	period, lastSecond, nextSecond := novemberWindow(t, 2)
	run := func(user string, at time.Time, distance int) Activity {
		return Activity{UserID: user, SportCode: "run", StartedAt: at, DurationSeconds: 1800, DistanceMeters: meters(distance)}
	}
	// a runs the minimum on the last second of week 1, b on the next second
	// (week 2), c one meter short on the last second: c has run, so misses
	// into a double-or-nothing week, not an elimination (README §2.3).
	participants := []Participant{{UserID: "a"}, {UserID: "b"}, {UserID: "c"}}
	activities := []Activity{
		run("a", lastSecond, firstWeekMinimum),
		run("b", nextSecond, firstWeekMinimum),
		run("c", lastSecond, firstWeekMinimum-1),
	}
	lockOfWeek1 := time.Date(2026, 11, 2, 7, 0, 0, 0, period.Location)
	tests := []struct {
		name string
		now  time.Time
		want []Eliminated
	}{
		{
			name: "november: week 1 judged at its lock, 7:00 local on Monday",
			now:  lockOfWeek1,
			want: []Eliminated{
				{UserID: "b", Week: 1, DistanceMeters: 0, MinimumMeters: firstWeekMinimum},
			},
		},
		{
			name: "november: nobody is eliminated one second before the lock",
			now:  lockOfWeek1.Add(-time.Second),
		},
		{
			name: "november: nobody is eliminated at the end of the week, before the lock",
			now:  nextSecond,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			period := period
			period.Now = tt.now
			scorer := Elimination{Sport: "run", StepMeters: firstWeekStep, FirstWeekMinMeters: firstWeekMinimum}
			if got := scorer.Eliminations(period, participants, activities); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("Eliminations() = %+v, want %+v", got, tt.want)
			}
		})
	}
}
