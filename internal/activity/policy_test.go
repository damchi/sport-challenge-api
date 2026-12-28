package activity

import (
	"errors"
	"reflect"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
)

func TestCanChange(t *testing.T) {
	tests := []struct {
		name     string
		actorID  string
		authorID string
		want     bool
	}{
		{name: "author", actorID: "u1", authorID: "u1", want: true},
		{name: "someone else: forbidden", actorID: "u2", authorID: "u1"},
		{name: "no actor: forbidden", actorID: "", authorID: "u1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := CanChange(tt.actorID, tt.authorID); got != tt.want {
				t.Fatalf("CanChange(%q, %q) = %v, want %v", tt.actorID, tt.authorID, got, tt.want)
			}
		})
	}
}

// participation is a challenge of weeks weeks from local midnight of day in
// Toronto, where the author is an active participant.
func participation(t *testing.T, day [3]int, weeks int) Participation {
	t.Helper()
	loc, err := time.LoadLocation("America/Toronto")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(day[0], time.Month(day[1]), day[2], 0, 0, 0, 0, loc)
	return Participation{StartsAt: start.UTC(), EndsAt: start.AddDate(0, 0, 7*weeks).UTC(), Location: loc, Active: true}
}

// toronto is local time in Toronto, in UTC as the clock gives it.
func toronto(t *testing.T, y, mo, d, h int) time.Time {
	t.Helper()
	loc, err := time.LoadLocation("America/Toronto")
	if err != nil {
		t.Fatal(err)
	}
	return time.Date(y, time.Month(mo), d, h, 0, 0, 0, loc).UTC()
}

func TestIsLocked(t *testing.T) {
	// Monday 2026-06-01, 3 weeks: week 1 ends on Monday 2026-06-08.
	monday := participation(t, [3]int{2026, 6, 1}, 3)
	// Thursday 2026-06-04, 3 weeks: its weeks are shifted by 3 days, week 1
	// ends on Thursday 2026-06-11.
	thursday := participation(t, [3]int{2026, 6, 4}, 3)
	// Clocks go forward on 2026-03-08, inside week 1 (167 h).
	springForward := participation(t, [3]int{2026, 3, 2}, 2)
	// Clocks go back on 2026-11-01, inside week 1 (169 h).
	fallBack := participation(t, [3]int{2026, 10, 26}, 2)
	// Finished on 2026-05-11 (2 weeks from 2026-04-27).
	finished := participation(t, [3]int{2026, 4, 27}, 2)

	// The same Monday in Vancouver, 3 hours behind Toronto.
	pacific, err := time.LoadLocation("America/Vancouver")
	if err != nil {
		t.Fatal(err)
	}
	vancouverStart := time.Date(2026, 6, 1, 0, 0, 0, 0, pacific)
	vancouver := Participation{StartsAt: vancouverStart.UTC(), EndsAt: vancouverStart.AddDate(0, 0, 21).UTC(), Location: pacific, Active: true}
	vancouverLock1 := time.Date(2026, 6, 8, 7, 0, 0, 0, pacific).UTC()

	noZone := monday
	noZone.Location = nil
	emptyWindow := monday
	emptyWindow.EndsAt = emptyWindow.StartsAt

	// Abandoned, excluded, or a creator who abandoned: no longer competes.
	notActive := monday
	notActive.Active = false

	// A week locks at 7 am, local time, on the day after it ends.
	tuesday := toronto(t, 2026, 6, 2, 10)       // week 1 of monday, before thursday starts
	friday := toronto(t, 2026, 6, 5, 10)        // week 1 of both
	endMonday1 := toronto(t, 2026, 6, 8, 0)     // end of week 1 of monday
	lockMonday1 := toronto(t, 2026, 6, 8, 7)    // week 1 of monday locks
	lockThursday1 := toronto(t, 2026, 6, 11, 7) // week 1 of thursday locks
	lockSpring1 := toronto(t, 2026, 3, 9, 7)    // in EDT, 11:00 UTC
	lockFall1 := toronto(t, 2026, 11, 2, 7)     // in EST, 12:00 UTC
	sec := time.Second

	tests := []struct {
		name       string
		now        time.Time
		startedAt  time.Time
		challenges []Participation
		want       bool
	}{
		{name: "no challenge", now: lockMonday1, startedAt: tuesday},
		{name: "at the end of the week: still open", now: endMonday1, startedAt: tuesday, challenges: []Participation{monday}},
		{name: "one second before 7 am", now: lockMonday1.Add(-sec), startedAt: tuesday, challenges: []Participation{monday}},
		{name: "at 7 am on the day after", now: lockMonday1, startedAt: tuesday, challenges: []Participation{monday}, want: true},
		{name: "across the end of the week: open until 7 am", now: lockMonday1.Add(-sec), startedAt: endMonday1.Add(-30 * time.Minute), challenges: []Participation{monday}},
		{name: "across the end of the week: locked with the week it starts in", now: lockMonday1, startedAt: endMonday1.Add(-sec), challenges: []Participation{monday}, want: true},
		{name: "first second of the next week stays open", now: lockMonday1, startedAt: endMonday1, challenges: []Participation{monday}},
		{name: "week 1 locked from the start of the window", now: lockMonday1, startedAt: monday.StartsAt, challenges: []Participation{monday}, want: true},
		{name: "week 2 open while week 1 is locked", now: lockMonday1.Add(time.Hour), startedAt: endMonday1.Add(time.Minute), challenges: []Participation{monday}},
		{name: "week 2 open at its end", now: toronto(t, 2026, 6, 15, 0), startedAt: endMonday1.Add(time.Minute), challenges: []Participation{monday}},
		{name: "week 2 locked at 7 am the day after", now: toronto(t, 2026, 6, 15, 7), startedAt: endMonday1.Add(time.Minute), challenges: []Participation{monday}, want: true},
		{name: "before the window: counts nowhere", now: lockMonday1, startedAt: monday.StartsAt.Add(-sec), challenges: []Participation{monday}},

		// Two challenges whose weeks are shifted: one is enough to lock.
		{name: "shifted weeks: open in both", now: lockMonday1.Add(-sec), startedAt: friday, challenges: []Participation{monday, thursday}},
		{name: "shifted weeks: locked by the first to lock", now: lockMonday1, startedAt: friday, challenges: []Participation{monday, thursday}, want: true},
		{name: "shifted weeks: order does not matter", now: lockMonday1, startedAt: friday, challenges: []Participation{thursday, monday}, want: true},
		{name: "shifted weeks: outside the second window", now: lockThursday1.Add(-sec), startedAt: tuesday, challenges: []Participation{thursday}},
		{name: "shifted weeks: second challenge only", now: lockThursday1, startedAt: friday, challenges: []Participation{thursday}, want: true},

		// Two time zones: each locks at 7 am in its own, 3 hours later in Vancouver.
		{name: "time zones: open in Vancouver after Toronto's 7 am", now: lockMonday1, startedAt: tuesday, challenges: []Participation{vancouver}},
		{name: "time zones: locked at Vancouver's 7 am", now: vancouverLock1, startedAt: tuesday, challenges: []Participation{vancouver}, want: true},
		{name: "time zones: Toronto locks first", now: lockMonday1, startedAt: tuesday, challenges: []Participation{vancouver, monday}, want: true},

		// Time changes: 7 am local, 7 local days after the start of the week.
		{name: "spring forward: one second before 7 am", now: lockSpring1.Add(-sec), startedAt: springForward.StartsAt, challenges: []Participation{springForward}},
		{name: "spring forward: at 7 am", now: lockSpring1, startedAt: springForward.StartsAt, challenges: []Participation{springForward}, want: true},
		{name: "spring forward: not 7 × 24 h + 7 h", now: springForward.StartsAt.Add(7*24*time.Hour + 7*time.Hour - sec), startedAt: springForward.StartsAt, challenges: []Participation{springForward}, want: true},
		{name: "fall back: one second before 7 am", now: lockFall1.Add(-sec), startedAt: fallBack.StartsAt, challenges: []Participation{fallBack}},
		{name: "fall back: at 7 am", now: lockFall1, startedAt: fallBack.StartsAt, challenges: []Participation{fallBack}, want: true},
		{name: "fall back: still open after 7 × 24 h + 7 h", now: fallBack.StartsAt.Add(7*24*time.Hour + 7*time.Hour), startedAt: fallBack.StartsAt, challenges: []Participation{fallBack}},

		// The last week of a finished challenge: open until 7 am the day after the end.
		{name: "finished challenge: last week open until 7 am", now: toronto(t, 2026, 5, 11, 6), startedAt: toronto(t, 2026, 5, 10, 8), challenges: []Participation{finished}},
		{name: "finished challenge: locked from 7 am the day after the end", now: toronto(t, 2026, 5, 11, 7), startedAt: toronto(t, 2026, 5, 10, 8), challenges: []Participation{finished}, want: true},
		{name: "finished challenge, long after", now: toronto(t, 2026, 11, 9, 12), startedAt: toronto(t, 2026, 5, 10, 8), challenges: []Participation{finished}, want: true},
		{name: "after a finished challenge: counts nowhere", now: toronto(t, 2026, 11, 9, 12), startedAt: finished.EndsAt, challenges: []Participation{finished}},

		// Broken data fails closed or counts nowhere, never panics.
		{name: "no time zone: locked", now: endMonday1.Add(-sec), startedAt: tuesday, challenges: []Participation{noZone}, want: true},
		{name: "no time zone: outside its window, counts nowhere", now: lockMonday1, startedAt: noZone.StartsAt.Add(-sec), challenges: []Participation{noZone}},
		{name: "empty window: counts nowhere", now: lockMonday1, startedAt: tuesday, challenges: []Participation{emptyWindow}},

		// Ignored: where the activity does not count.
		{name: "not an active participant: ignored", now: lockMonday1, startedAt: tuesday, challenges: []Participation{notActive}},
		{name: "ignored challenge does not hide an active one", now: lockMonday1, startedAt: tuesday, challenges: []Participation{notActive, monday}, want: true},

		// Left the challenge: the weeks locked by then stay locked (README §2.3).
		{name: "left before the week locked: open", now: lockMonday1.Add(24 * time.Hour), startedAt: tuesday, challenges: []Participation{leftAt(monday, lockMonday1.Add(-sec))}},
		{name: "left as the week locked: locked", now: lockMonday1.Add(24 * time.Hour), startedAt: tuesday, challenges: []Participation{leftAt(monday, lockMonday1)}, want: true},
		{name: "left after the week locked: locked", now: lockMonday1.Add(24 * time.Hour), startedAt: tuesday, challenges: []Participation{leftAt(monday, lockMonday1.Add(time.Hour))}, want: true},
		{name: "left after the week locked: a later week stays open", now: toronto(t, 2026, 6, 15, 7), startedAt: endMonday1.Add(time.Minute), challenges: []Participation{leftAt(monday, lockMonday1.Add(time.Hour))}},
		{name: "left after the week locked: outside the window, counts nowhere", now: lockMonday1.Add(time.Hour), startedAt: monday.StartsAt.Add(-sec), challenges: []Participation{leftAt(monday, lockMonday1)}},
		{name: "left, no time zone: locked", now: lockMonday1, startedAt: tuesday, challenges: []Participation{leftAt(noZone, lockMonday1)}, want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := IsLocked(tt.now, Activity{SportCode: "run", StartedAt: tt.startedAt}, tt.challenges); got != tt.want {
				t.Fatalf("IsLocked(now %s, started %s) = %v, want %v", tt.now, tt.startedAt, got, tt.want)
			}
		})
	}
}

func TestContributions(t *testing.T) {
	// Monday 2026-06-01 and Thursday 2026-06-04, 3 weeks each.
	monday := participation(t, [3]int{2026, 6, 1}, 3)
	monday.ChallengeID = "monday"
	thursday := participation(t, [3]int{2026, 6, 4}, 3)
	thursday.ChallengeID = "thursday"
	finished := participation(t, [3]int{2026, 4, 27}, 2)
	finished.ChallengeID = "finished"
	notActive := monday
	notActive.ChallengeID, notActive.Active = "abandoned", false

	tests := []struct {
		name       string
		startedAt  time.Time
		challenges []Participation
		want       []string
	}{
		{name: "no challenge", startedAt: toronto(t, 2026, 6, 2, 10)},
		{name: "outside every window", startedAt: toronto(t, 2026, 1, 2, 10), challenges: []Participation{monday, thursday, finished}},
		{name: "one window", startedAt: toronto(t, 2026, 6, 2, 10), challenges: []Participation{monday, thursday}, want: []string{"monday"}},
		{name: "two windows, in their order", startedAt: toronto(t, 2026, 6, 5, 10), challenges: []Participation{thursday, monday}, want: []string{"thursday", "monday"}},
		{name: "start of the window included", startedAt: monday.StartsAt, challenges: []Participation{monday}, want: []string{"monday"}},
		{name: "end of the window excluded", startedAt: monday.EndsAt, challenges: []Participation{monday}},
		{name: "finished challenge still holds its window", startedAt: toronto(t, 2026, 5, 1, 10), challenges: []Participation{finished}, want: []string{"finished"}},
		{name: "not active ignored", startedAt: toronto(t, 2026, 6, 2, 10), challenges: []Participation{notActive, monday}, want: []string{"monday"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := challengeIDs(Contributions(Activity{SportCode: "run", StartedAt: tt.startedAt, DurationSeconds: 60}, tt.challenges))
			if !slices.Equal(got, tt.want) {
				t.Fatalf("Contributions in %v, want %v", got, tt.want)
			}
		})
	}
}

// TestContributionsWeighedDistance checks what an activity brings to each
// challenge: its duration, and its distance weighed by the factor of its
// sport in the challenge, rounded to the meter (README §2.4); none in a
// challenge without the cumulative distance.
func TestContributionsWeighedDistance(t *testing.T) {
	// Both from Monday 2026-06-01: an activity on Tuesday counts in both.
	// The run challenge weighs the ride (0.3), the ride challenge nothing.
	run := participation(t, [3]int{2026, 6, 1}, 3)
	run.ChallengeID, run.Title, run.CumulativeDistance = "run", "Défi 100 km", true
	run.DistanceFactors = map[string]int{"ride": 30, "run": 100}
	bike := participation(t, [3]int{2026, 6, 1}, 3)
	bike.ChallengeID, bike.Title, bike.CumulativeDistance = "bike", "Vélo d'été", true
	timeOnly := participation(t, [3]int{2026, 6, 1}, 3)
	timeOnly.ChallengeID, timeOnly.Title = "time", "Temps seul"
	at := toronto(t, 2026, 6, 2, 10)
	metersOf := func(value int) *int { return &value }

	tests := []struct {
		name     string
		sport    string
		distance *int
		want     []Contribution
	}{
		{name: "ride: 15 km of 50 km in a run challenge, 50 km in a ride challenge", sport: "ride", distance: metersOf(50000), want: []Contribution{
			{ChallengeID: "run", ChallengeTitle: "Défi 100 km", DistanceMeters: metersOf(15000), DurationSeconds: 3600},
			{ChallengeID: "bike", ChallengeTitle: "Vélo d'été", DistanceMeters: metersOf(50000), DurationSeconds: 3600},
			{ChallengeID: "time", ChallengeTitle: "Temps seul", DurationSeconds: 3600},
		}},
		{name: "ride: rounded to the meter, half up", sport: "ride", distance: metersOf(20005), want: []Contribution{
			{ChallengeID: "run", ChallengeTitle: "Défi 100 km", DistanceMeters: metersOf(6002), DurationSeconds: 3600},
			{ChallengeID: "bike", ChallengeTitle: "Vélo d'été", DistanceMeters: metersOf(20005), DurationSeconds: 3600},
			{ChallengeID: "time", ChallengeTitle: "Temps seul", DurationSeconds: 3600},
		}},
		{name: "run: 10 km everywhere", sport: "run", distance: metersOf(10000), want: []Contribution{
			{ChallengeID: "run", ChallengeTitle: "Défi 100 km", DistanceMeters: metersOf(10000), DurationSeconds: 3600},
			{ChallengeID: "bike", ChallengeTitle: "Vélo d'été", DistanceMeters: metersOf(10000), DurationSeconds: 3600},
			{ChallengeID: "time", ChallengeTitle: "Temps seul", DurationSeconds: 3600},
		}},
		{name: "sport added to the catalogue after the creation", sport: "paragliding", distance: metersOf(5000), want: []Contribution{
			{ChallengeID: "run", ChallengeTitle: "Défi 100 km", DistanceMeters: metersOf(5000), DurationSeconds: 3600},
			{ChallengeID: "bike", ChallengeTitle: "Vélo d'été", DistanceMeters: metersOf(5000), DurationSeconds: 3600},
			{ChallengeID: "time", ChallengeTitle: "Temps seul", DurationSeconds: 3600},
		}},
		{name: "no distance: duration only", sport: "yoga", want: []Contribution{
			{ChallengeID: "run", ChallengeTitle: "Défi 100 km", DurationSeconds: 3600},
			{ChallengeID: "bike", ChallengeTitle: "Vélo d'été", DurationSeconds: 3600},
			{ChallengeID: "time", ChallengeTitle: "Temps seul", DurationSeconds: 3600},
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			activity := Activity{SportCode: tt.sport, StartedAt: at, DurationSeconds: 3600, DistanceMeters: tt.distance}
			got := Contributions(activity, []Participation{run, bike, timeOnly})
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("Contributions = %+v, want %+v", got, tt.want)
			}
		})
	}
}

// TestContributionsRetainedDuration checks the duration an activity brings
// to each challenge: a walk at most its distance at the pace cap of the
// challenge, rounded to the second, its real duration in a walk challenge
// and for the other sports (README §2.4 bis).
func TestContributionsRetainedDuration(t *testing.T) {
	run := participation(t, [3]int{2026, 6, 1}, 3)
	run.ChallengeID, run.Title = "run", "Défi course"
	run.PaceCaps = map[string]int{"walk": 900}
	walk := participation(t, [3]int{2026, 6, 1}, 3)
	walk.ChallengeID, walk.Title = "walk", "Défi marche"
	at := toronto(t, 2026, 6, 2, 10)
	metersOf := func(value int) *int { return &value }

	tests := []struct {
		name          string
		sport         string
		seconds       int
		distance      *int
		inRun, inWalk int
	}{
		{name: "slow walk: 4 h for 9 km brings 2 h 15 to a run challenge, 4 h to a walk challenge", sport: "walk", seconds: 14400, distance: metersOf(9000), inRun: 8100, inWalk: 14400},
		{name: "slow walk: 4 h for 11 km brings 2 h 45 to a run challenge", sport: "walk", seconds: 14400, distance: metersOf(11000), inRun: 9900, inWalk: 14400},
		{name: "walk at exactly 4 km/h: its real duration", sport: "walk", seconds: 8100, distance: metersOf(9000), inRun: 8100, inWalk: 8100},
		{name: "slow other sport with a distance: its real duration", sport: "other", seconds: 14400, distance: metersOf(9000), inRun: 14400, inWalk: 14400},
		{name: "walk: rounded to the second, half up", sport: "walk", seconds: 14400, distance: metersOf(10005), inRun: 9005, inWalk: 14400},
		{name: "walk at 5 km/h: its real duration", sport: "walk", seconds: 3600, distance: metersOf(5000), inRun: 3600, inWalk: 3600},
		{name: "walk without distance: its real duration", sport: "walk", seconds: 3600, inRun: 3600, inWalk: 3600},
		{name: "slow hike: its real duration", sport: "hike", seconds: 14400, distance: metersOf(9000), inRun: 14400, inWalk: 14400},
		{name: "slow run: its real duration", sport: "run", seconds: 14400, distance: metersOf(9000), inRun: 14400, inWalk: 14400},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			recorded := Activity{SportCode: tt.sport, StartedAt: at, DurationSeconds: tt.seconds, DistanceMeters: tt.distance}
			got := Contributions(recorded, []Participation{run, walk})
			want := []Contribution{
				{ChallengeID: "run", ChallengeTitle: "Défi course", DurationSeconds: tt.inRun},
				{ChallengeID: "walk", ChallengeTitle: "Défi marche", DurationSeconds: tt.inWalk},
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("Contributions = %+v, want %+v", got, want)
			}
		})
	}
}

// challengeIDs are the challenges of contributions, nil for none.
func challengeIDs(contributions []Contribution) []string {
	var ids []string
	for _, c := range contributions {
		ids = append(ids, c.ChallengeID)
	}
	return ids
}

// leftAt is c once its author left it (abandoned or excluded) at at.
func leftAt(c Participation, at time.Time) Participation {
	c.Active, c.AbandonedAt = false, &at
	return c
}

func TestTouched(t *testing.T) {
	// Monday 2026-06-01, 3 weeks: week 1 locks on Monday 2026-06-08 at 7 am.
	june := participation(t, [3]int{2026, 6, 1}, 3)
	june.ChallengeID = "june"
	// Monday 2026-07-06, 2 weeks.
	july := participation(t, [3]int{2026, 7, 6}, 2)
	july.ChallengeID = "july"
	inWeek1 := toronto(t, 2026, 6, 3, 12)
	inWeek2 := toronto(t, 2026, 6, 10, 12)
	inJuly := toronto(t, 2026, 7, 8, 12)
	outside := toronto(t, 2026, 9, 1, 12)

	// Left after week 1 locked: kept in it by the points category.
	leftLate := leftAt(june, toronto(t, 2026, 6, 9, 12))
	// Left before week 1 locked: the activity counts nowhere there.
	leftEarly := leftAt(june, toronto(t, 2026, 6, 5, 12))
	// Left at the very instant week 1 locked: still judged in it.
	leftAtLock := leftAt(june, toronto(t, 2026, 6, 8, 7))
	noZone := leftLate
	noZone.Location = nil

	tests := []struct {
		name       string
		challenges []Participation
		starts     []time.Time
		want       []string
	}{
		{name: "counts in the challenge", challenges: []Participation{june, july}, starts: []time.Time{inWeek1}, want: []string{"june"}},
		{name: "counts nowhere", challenges: []Participation{june, july}, starts: []time.Time{outside}},
		{name: "no challenge", starts: []time.Time{inWeek1}},
		{name: "moved from a challenge to another: both", challenges: []Participation{june, july}, starts: []time.Time{inWeek1, inJuly}, want: []string{"june", "july"}},
		{name: "moved within a challenge: once", challenges: []Participation{june, july}, starts: []time.Time{inWeek1, inWeek2}, want: []string{"june"}},
		{name: "moved out of every challenge", challenges: []Participation{june, july}, starts: []time.Time{inJuly, outside}, want: []string{"july"}},
		{name: "left once its week was locked: kept for the points", challenges: []Participation{leftLate}, starts: []time.Time{inWeek1}, want: []string{"june"}},
		{name: "left at the instant its week locked: kept", challenges: []Participation{leftAtLock}, starts: []time.Time{inWeek1}, want: []string{"june"}},
		{name: "left before its week was locked", challenges: []Participation{leftLate}, starts: []time.Time{inWeek2}},
		{name: "left before any lock", challenges: []Participation{leftEarly}, starts: []time.Time{inWeek1}},
		{name: "left, the zone unknown: touched rather than missed", challenges: []Participation{noZone}, starts: []time.Time{inWeek2}, want: []string{"june"}},
		{name: "in the order of the challenges", challenges: []Participation{july, june}, starts: []time.Time{inWeek1, inJuly}, want: []string{"july", "june"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			activities := make([]Activity, len(tt.starts))
			for index, start := range tt.starts {
				activities[index] = Activity{SportCode: "run", StartedAt: start}
			}
			if got := Touched(tt.challenges, activities...); !slices.Equal(got, tt.want) {
				t.Fatalf("Touched = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestCrossFitChallenge checks that a CrossFit challenge counts, locks and
// recomputes CrossFit sessions only, any other challenge every sport (README
// §2.3, SC-API-463).
func TestCrossFitChallenge(t *testing.T) {
	// Monday 2026-06-01, 3 weeks: week 1 locks on Monday 2026-06-08 at 7 am.
	crossFit := participation(t, [3]int{2026, 6, 1}, 3)
	crossFit.ChallengeID, crossFit.ReferenceSport = "crossfit", "crossfit"
	running := participation(t, [3]int{2026, 6, 1}, 3)
	running.ChallengeID, running.ReferenceSport = "running", "run"
	lock := toronto(t, 2026, 6, 8, 7)
	session := Activity{SportCode: "crossfit", StartedAt: toronto(t, 2026, 6, 3, 12), DurationSeconds: 3600}
	run := Activity{SportCode: "run", StartedAt: session.StartedAt, DurationSeconds: 1800}

	tests := []struct {
		name        string
		activity    Activity
		challenge   Participation
		now         time.Time
		wantCounts  bool
		wantLocked  bool
		wantTouched bool
	}{
		{name: "run in a CrossFit challenge, open week", activity: run, challenge: crossFit, now: lock.Add(-time.Second)},
		{name: "run in a CrossFit challenge, locked week", activity: run, challenge: crossFit, now: lock},
		{name: "run in a CrossFit challenge left after the lock", activity: run, challenge: leftAt(crossFit, lock), now: lock},
		{name: "session in a CrossFit challenge, open week", activity: session, challenge: crossFit, now: lock.Add(-time.Second), wantCounts: true, wantTouched: true},
		{name: "session in a CrossFit challenge, locked week", activity: session, challenge: crossFit, now: lock, wantCounts: true, wantLocked: true, wantTouched: true},
		{name: "session in a CrossFit challenge left after the lock", activity: session, challenge: leftAt(crossFit, lock), now: lock, wantLocked: true, wantTouched: true},
		{name: "run in a running challenge, locked week", activity: run, challenge: running, now: lock, wantCounts: true, wantLocked: true, wantTouched: true},
		{name: "session in a running challenge, open week", activity: session, challenge: running, now: lock.Add(-time.Second), wantCounts: true, wantTouched: true},
		{name: "session in a running challenge, locked week", activity: session, challenge: running, now: lock, wantCounts: true, wantLocked: true, wantTouched: true},
		{name: "session in a running challenge left after the lock", activity: session, challenge: leftAt(running, lock), now: lock, wantLocked: true, wantTouched: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			challenges := []Participation{tt.challenge}
			if got := len(Contributions(tt.activity, challenges)) == 1; got != tt.wantCounts {
				t.Errorf("counts = %v, want %v", got, tt.wantCounts)
			}
			if got := IsLocked(tt.now, tt.activity, challenges); got != tt.wantLocked {
				t.Errorf("IsLocked = %v, want %v", got, tt.wantLocked)
			}
			if got := len(Touched(challenges, tt.activity)) == 1; got != tt.wantTouched {
				t.Errorf("touched = %v, want %v", got, tt.wantTouched)
			}
		})
	}

	// A run keeps its place in the other challenges; turned into a session,
	// or a session into a run, an admin change recomputes the CrossFit one.
	if got := Touched([]Participation{crossFit, running}, run, session); !slices.Equal(got, []string{"crossfit", "running"}) {
		t.Fatalf("Touched(run to session) = %v, want both challenges", got)
	}
	if !IsLocked(lock, run, []Participation{leftAt(crossFit, lock), running}) {
		t.Fatal("run in a locked week of the running challenge: not locked")
	}
	if got := Contributions(run, []Participation{crossFit, running}); len(got) != 1 || got[0].ChallengeID != "running" || got[0].DurationSeconds != 1800 {
		t.Fatalf("Contributions(run) = %+v, want the running challenge only", got)
	}
	// The duration of a session is given for information (SC-API-831).
	if got := Contributions(session, []Participation{crossFit}); len(got) != 1 || got[0].DurationSeconds != 3600 || got[0].DistanceMeters != nil {
		t.Fatalf("Contributions(session) = %+v, want its duration alone", got)
	}
}

func TestAdminRefusal(t *testing.T) {
	if err := AdminRefusal(true); err != nil {
		t.Fatalf("admin: %v", err)
	}
	checkError(t, AdminRefusal(false), apperr.CodeNotFound, nil)
}

func TestScoresRefusal(t *testing.T) {
	// Two CrossFit challenges in Toronto, of 3 weeks: monday from Monday
	// 2026-03-02 (EDT from Sunday 8 March, in its week 1), thursday from
	// Thursday 2026-03-05, each cut into its own weeks.
	monday, thursday := participation(t, [3]int{2026, 3, 2}, 3), participation(t, [3]int{2026, 3, 5}, 3)
	monday.ChallengeID, thursday.ChallengeID = "monday", "thursday"
	left := monday
	left.Active, left.AbandonedAt = false, ptr(toronto(t, 2026, 3, 3, 9))
	// Week 1 of monday locks on Monday 2026-03-09 at 7 am.
	leftAfterLock := left
	leftAfterLock.AbandonedAt = ptr(toronto(t, 2026, 3, 9, 7))
	both := []Participation{monday, thursday}
	noZone := monday
	noZone.Location = nil
	november := participation(t, [3]int{2026, 10, 26}, 3)
	november.ChallengeID = "november"
	crossFit := func(at time.Time) Activity { return Activity{SportCode: "crossfit", StartedAt: at} }
	saturday := crossFit(toronto(t, 2026, 3, 7, 18))
	target := func(challengeID, day string) *ScoreTarget { return &ScoreTarget{ChallengeID: challengeID, Day: day} }
	for _, tt := range []struct {
		name       string
		a          Activity
		targets    []*ScoreTarget
		challenges []Participation
		want       apperr.Code
	}{
		{"no score, whatever the sport", Activity{SportCode: "run", StartedAt: saturday.StartedAt}, nil, both, ""},
		{"a WOD of the week, earlier day", saturday, []*ScoreTarget{target("monday", "2026-03-02")}, both, ""},
		{"a WOD of the week, later day", saturday, []*ScoreTarget{target("monday", "2026-03-08")}, both, ""},
		{"two CrossFit challenges, each its own week", saturday, []*ScoreTarget{target("monday", "2026-03-02"), target("thursday", "2026-03-11")}, both, ""},
		{"a sport that is not CrossFit", Activity{SportCode: "run", StartedAt: saturday.StartedAt}, []*ScoreTarget{target("monday", "2026-03-02")}, both, apperr.CodeScoresNotAllowed},
		{"a part not found", saturday, []*ScoreTarget{target("monday", "2026-03-02"), nil}, both, apperr.CodeWODPartUnavailable},
		{"a challenge the author is not in", saturday, []*ScoreTarget{target("other", "2026-03-02")}, both, apperr.CodeWODPartUnavailable},
		{"a challenge the author left", saturday, []*ScoreTarget{target("monday", "2026-03-02")}, []Participation{left}, apperr.CodeWODPartUnavailable},
		{"a challenge the author left once the week was locked: still ranked", saturday, []*ScoreTarget{target("monday", "2026-03-02")}, []Participation{leftAfterLock}, ""},
		{"a week after leaving, even after a lock", crossFit(toronto(t, 2026, 3, 10, 18)), []*ScoreTarget{target("monday", "2026-03-10")}, []Participation{leftAfterLock}, apperr.CodeWODPartUnavailable},
		{"an activity before the challenge", crossFit(toronto(t, 2026, 3, 1, 18)), []*ScoreTarget{target("monday", "2026-03-02")}, both, apperr.CodeWODPartUnavailable},
		{"a WOD of the next week", saturday, []*ScoreTarget{target("monday", "2026-03-09")}, both, apperr.CodeWODOtherWeek},
		{"a day before the challenge of the WOD", saturday, []*ScoreTarget{target("thursday", "2026-03-04")}, both, apperr.CodeWODOtherWeek},
		// Monday 9 March opens week 2 of monday, still week 1 of thursday.
		{"a day of the week in the other challenge's cut", saturday, []*ScoreTarget{target("thursday", "2026-03-09")}, both, ""},
		{"a day that cannot be read", saturday, []*ScoreTarget{target("monday", "2026-02-30")}, both, apperr.CodeWODOtherWeek},
		// Week 2 starts at midnight EDT, 04:00 UTC: not 7x24 h after the start.
		{"last minutes of week 1 after the DST change", crossFit(toronto(t, 2026, 3, 8, 23)), []*ScoreTarget{target("monday", "2026-03-09")}, both, apperr.CodeWODOtherWeek},
		{"first hour of week 2", crossFit(toronto(t, 2026, 3, 9, 0)), []*ScoreTarget{target("monday", "2026-03-09")}, both, ""},
		{"empty targets, not nil", Activity{SportCode: "run", StartedAt: saturday.StartedAt}, []*ScoreTarget{}, both, ""},
		{"exactly at the window start", crossFit(toronto(t, 2026, 3, 2, 0)), []*ScoreTarget{target("monday", "2026-03-02")}, both, ""},
		{"last instant of the window, last day", crossFit(monday.EndsAt.Add(-time.Nanosecond)), []*ScoreTarget{target("monday", "2026-03-22")}, both, ""},
		{"exactly at the window end", crossFit(monday.EndsAt), []*ScoreTarget{target("monday", "2026-03-22")}, both, apperr.CodeWODPartUnavailable},
		{"a WOD day after the window, same week as the cut", crossFit(toronto(t, 2026, 3, 22, 23)), []*ScoreTarget{target("monday", "2026-03-23")}, both, apperr.CodeWODOtherWeek},
		{"a WOD day before the window", crossFit(toronto(t, 2026, 3, 3, 12)), []*ScoreTarget{target("monday", "2026-03-01")}, both, apperr.CodeWODOtherWeek},
		{"a challenge whose zone is unknown", saturday, []*ScoreTarget{target("monday", "2026-03-02")}, []Participation{noZone}, apperr.CodeWODPartUnavailable},
		// DST ends Sunday 2026-11-01: that Sunday lasts 25 h, week 2 starts 05:00 UTC on Monday 2.
		{"last hour of week 1 after the November change", crossFit(toronto(t, 2026, 11, 1, 23)), []*ScoreTarget{target("november", "2026-11-02")}, []Participation{november}, apperr.CodeWODOtherWeek},
		{"first hour of week 2 after the November change", crossFit(toronto(t, 2026, 11, 2, 0)), []*ScoreTarget{target("november", "2026-11-02")}, []Participation{november}, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var got apperr.Code
			var refusal *apperr.Error
			if err := ScoresRefusal(tt.a, make([]string, len(tt.targets)), tt.targets, tt.challenges); errors.As(err, &refusal) {
				got = refusal.Code
			} else if err != nil {
				t.Fatalf("ScoresRefusal() = %v", err)
			}
			if got != tt.want {
				t.Errorf("ScoresRefusal() = %q, want %q", got, tt.want)
			}
		})
	}
}

// A refusal of a WOD names in params.wods every WOD refused, as sent, and
// only them, with the code of the first refused (SC-API-577), and in
// params.reasons the code of each, in the same order (SC-API-851).
func TestScoresRefusalNamesWODs(t *testing.T) {
	monday, thursday := participation(t, [3]int{2026, 3, 2}, 3), participation(t, [3]int{2026, 3, 5}, 3)
	monday.ChallengeID, thursday.ChallengeID = "monday", "thursday"
	both := []Participation{monday, thursday}
	saturday := Activity{SportCode: "crossfit", StartedAt: toronto(t, 2026, 3, 7, 18)}
	target := func(challengeID, day string) *ScoreTarget { return &ScoreTarget{ChallengeID: challengeID, Day: day} }
	for _, tt := range []struct {
		name       string
		activity   Activity
		targets    []*ScoreTarget
		challenges []Participation
		wantCode   apperr.Code
		wantParams map[string]string
	}{
		{"none refused", saturday, []*ScoreTarget{target("monday", "2026-03-02"), target("thursday", "2026-03-05")}, both, "", nil},
		{"one challenge of two refuses", saturday, []*ScoreTarget{target("monday", "2026-03-02"), target("thursday", "2026-03-05")}, []Participation{thursday}, apperr.CodeWODPartUnavailable, map[string]string{"wods": "wod-0", "reasons": "wod_part_unavailable"}},
		{"two refused, the code of the first", saturday, []*ScoreTarget{target("monday", "2026-03-09"), target("monday", "2026-03-02"), target("other", "2026-03-02")}, both, apperr.CodeWODOtherWeek, map[string]string{"wods": "wod-0,wod-2", "reasons": "wod_other_week,wod_part_unavailable"}},
		{"two refused, the other way round", saturday, []*ScoreTarget{target("other", "2026-03-02"), target("monday", "2026-03-09")}, both, apperr.CodeWODPartUnavailable, map[string]string{"wods": "wod-0,wod-1", "reasons": "wod_part_unavailable,wod_other_week"}},
		{"two refused alike, an unknown WOD and one that does not count", saturday, []*ScoreTarget{nil, target("other", "2026-03-02")}, both, apperr.CodeWODPartUnavailable, map[string]string{"wods": "wod-0,wod-1", "reasons": "wod_part_unavailable,wod_part_unavailable"}},
		{"an unknown WOD, as sent", saturday, []*ScoreTarget{target("monday", "2026-03-02"), nil}, both, apperr.CodeWODPartUnavailable, map[string]string{"wods": "wod-1", "reasons": "wod_part_unavailable"}},
		{"not CrossFit: no params", Activity{SportCode: "run", StartedAt: saturday.StartedAt}, []*ScoreTarget{target("monday", "2026-03-02")}, both, apperr.CodeScoresNotAllowed, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			wodIDs := make([]string, len(tt.targets))
			for index := range wodIDs {
				wodIDs[index] = "wod-" + strconv.Itoa(index)
			}
			err := ScoresRefusal(tt.activity, wodIDs, tt.targets, tt.challenges)
			if tt.wantCode == "" {
				if err != nil {
					t.Fatalf("ScoresRefusal() = %v, want nil", err)
				}
				return
			}
			var refusal *apperr.Error
			if !errors.As(err, &refusal) || refusal.Code != tt.wantCode || !reflect.DeepEqual(refusal.Params, tt.wantParams) {
				t.Fatalf("ScoresRefusal() = %v %v, want %s %v", err, refusal, tt.wantCode, tt.wantParams)
			}
		})
	}
}

// WOD ids not aligned with their targets are a programming error, never a
// refusal of the client.
func TestScoresRefusalIDsNotAligned(t *testing.T) {
	saturday := Activity{SportCode: "crossfit", StartedAt: toronto(t, 2026, 3, 7, 18)}
	var refusal *apperr.Error
	if err := ScoresRefusal(saturday, nil, []*ScoreTarget{nil}, nil); err == nil || errors.As(err, &refusal) {
		t.Fatalf("ScoresRefusal() = %v, want an internal error", err)
	}
}

// TestKeptAfterLeaving: an author who left a challenge once the week of the
// activity was locked is still judged there (README §2.2, §2.3, SC-API-329);
// left before, or still active, they are not kept.
func TestKeptAfterLeaving(t *testing.T) {
	// Monday 2026-06-01, 3 weeks: week 1 locks on Monday 2026-06-08 at 7:00.
	june := participation(t, [3]int{2026, 6, 1}, 3)
	june.ChallengeID = "june"
	left := func(at time.Time) Participation {
		gone := june
		gone.Active, gone.AbandonedAt = false, &at
		return gone
	}
	noZone := left(toronto(t, 2026, 6, 5, 12))
	noZone.Location = nil
	wednesday := toronto(t, 2026, 6, 3, 18) // in week 1
	// Week 1 of march spans the switch to daylight time (Sunday 2026-03-08):
	// it lasts 167 hours and locks on Monday 2026-03-09 at 7:00 EDT, 174
	// hours after its start.
	march := participation(t, [3]int{2026, 3, 2}, 3)
	marchLeft := func(hour int) Participation {
		gone := march
		at := toronto(t, 2026, 3, 9, hour)
		gone.Active, gone.AbandonedAt = false, &at
		return gone
	}
	marchDay := toronto(t, 2026, 3, 4, 18)
	for _, tt := range []struct {
		name          string
		participation Participation
		startedAt     time.Time
		kept          bool
	}{
		{"active", june, wednesday, false},
		{"left after the lock of the week", left(toronto(t, 2026, 6, 9, 12)), wednesday, true},
		{"left at the lock of the week", left(toronto(t, 2026, 6, 8, 7)), wednesday, true},
		{"left before the lock of the week", left(toronto(t, 2026, 6, 8, 6)), wednesday, false},
		{"left after the lock, an activity of a later week", left(toronto(t, 2026, 6, 9, 12)), toronto(t, 2026, 6, 10, 18), false},
		{"left, an activity outside the challenge", left(toronto(t, 2026, 6, 30, 12)), toronto(t, 2026, 5, 30, 18), false},
		{"left, an activity at the first instant of the challenge", left(toronto(t, 2026, 6, 9, 12)), june.StartsAt, true},
		{"left, an activity at the end of the challenge, excluded", left(toronto(t, 2026, 6, 30, 12)), june.EndsAt, false},
		{"left at the lock of a week with the switch to daylight time", marchLeft(7), marchDay, true},
		{"left an hour before the lock of a week with the switch to daylight time", marchLeft(6), marchDay, false},
		// Without a zone the lock cannot be told: kept.
		{"left, a challenge whose zone is unknown", noZone, wednesday, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if kept := keptAfterLeaving(tt.participation, tt.startedAt); kept != tt.kept {
				t.Errorf("keptAfterLeaving() = %v, want %v", kept, tt.kept)
			}
		})
	}
}
