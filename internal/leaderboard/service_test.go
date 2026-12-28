package leaderboard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/platform/auth"
	"github.com/damchi/sport-challenge-api/internal/platform/clock"
	"github.com/damchi/sport-challenge-api/internal/scoring"
	"github.com/damchi/sport-challenge-api/internal/wod"
)

type fakeChallenges struct {
	c   Challenge
	err error
	// actor and asked record the actor and the challenge of the last call.
	actor auth.Actor
	asked string
}

func (f *fakeChallenges) Challenge(_ context.Context, actor auth.Actor, id string) (Challenge, error) {
	f.actor, f.asked = actor, id
	return f.c, f.err
}

type fakeRepo struct {
	participants []scoring.Participant
	activities   []scoring.Activity
	// snapshots and frozenAt are what Snapshots gives; it is not counted in
	// calls, which count what a ranking is computed from.
	snapshots map[string]json.RawMessage
	frozenAt  time.Time
	// snapshotsErr is what Snapshots and SnapshotsOf fail with.
	snapshotsErr error
	// snapshotsOf is what SnapshotsOf gives, by challenge ID; snapshotsOfAsked
	// the IDs it was last asked for, snapshotsOfCalls how many times.
	snapshotsOf      map[string]map[string]json.RawMessage
	snapshotsOfAsked []string
	snapshotsOfCalls int
	// deletedCalls counts the calls of DeletedAccounts.
	deletedCalls int
	// deleted are the deleted accounts; deletedErr what DeletedAccounts
	// fails with.
	deleted    map[string]bool
	deletedErr error
	err        error
	calls      int
	// from and to are the window the activities were asked for, weekly the
	// sport summed per week.
	from, to time.Time
	weekly   string
	// participantsOf and activitiesOf replace participants and activities
	// for the challenges they hold; scopes are the last ones asked for.
	participantsOf map[string][]scoring.Participant
	activitiesOf   map[string][]scoring.Activity
	scopes         []Scope
	// workouts are the WODs WODsOf gives each challenge; wodsCalls counts
	// its calls, also counted in calls.
	workouts  []scoring.Workout
	wodsCalls int
	// typed are the WODs TypedWOD gives, by ID.
	typed map[string]TypedWOD
}

// addWOD makes WOD id typed as typed, and adds it with its results to the
// WODs WODsOf gives, counted by its format and variant.
func (f *fakeRepo) addWOD(id string, typed TypedWOD, results []scoring.WODResult) {
	if f.typed == nil {
		f.typed = make(map[string]TypedWOD)
	}
	f.typed[id] = typed
	f.workouts = append(f.workouts, scoring.Workout{ID: id, Day: typed.Day, Counting: wod.Scoring(typed.Format, typed.Variant, typed.StartIntervalSeconds), Results: results})
}

func (f *fakeRepo) ParticipantsOf(_ context.Context, ids []string) (map[string][]scoring.Participant, error) {
	f.calls++
	out := make(map[string][]scoring.Participant, len(ids))
	for _, id := range ids {
		out[id] = f.participants
		if p, ok := f.participantsOf[id]; ok {
			out[id] = p
		}
	}
	return out, f.err
}

func (f *fakeRepo) ActivitiesOf(_ context.Context, scopes []Scope) (map[string][]scoring.Activity, error) {
	f.calls++
	f.scopes = scopes
	out := make(map[string][]scoring.Activity, len(scopes))
	for _, sc := range scopes {
		f.from, f.to, f.weekly = sc.Window.Start, sc.Window.End, sc.WeeklySport
		out[sc.ChallengeID] = f.activities
		if a, ok := f.activitiesOf[sc.ChallengeID]; ok {
			out[sc.ChallengeID] = a
		}
	}
	return out, f.err
}

func (f *fakeRepo) WODsOf(_ context.Context, scopes []Scope) (map[string][]scoring.Workout, error) {
	f.calls++
	f.wodsCalls++
	out := make(map[string][]scoring.Workout, len(scopes))
	for _, sc := range scopes {
		out[sc.ChallengeID] = f.workouts
	}
	return out, f.err
}

func (f *fakeRepo) TypedWOD(_ context.Context, _, wodID string, _ scoring.Window) (TypedWOD, bool, error) {
	typed, ok := f.typed[wodID]
	return typed, ok, f.err
}

func (f *fakeRepo) Snapshots(context.Context, string) (map[string]json.RawMessage, time.Time, error) {
	return f.snapshots, f.frozenAt, f.snapshotsErr
}

func (f *fakeRepo) SnapshotsOf(_ context.Context, ids []string) (map[string]map[string]json.RawMessage, error) {
	f.snapshotsOfCalls++
	f.snapshotsOfAsked = ids
	out := make(map[string]map[string]json.RawMessage)
	for _, id := range ids {
		if p, ok := f.snapshotsOf[id]; ok {
			out[id] = p
		}
	}
	return out, f.snapshotsErr
}

func (f *fakeRepo) DeletedAccounts(context.Context, []string) (map[string]bool, error) {
	f.deletedCalls++
	return f.deleted, f.deletedErr
}

type fakeProfiles struct {
	names map[string]Name
	err   error
}

func (f fakeProfiles) Names(context.Context, []string) (map[string]Name, error) {
	return f.names, f.err
}

func toronto(t testing.TB) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("America/Toronto")
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func meters(m int) *int { return &m }

func pseudo(s string) *string { return &s }

// twoWeeks is a challenge of 2 weeks from June 1, 2026 (Toronto) with the
// three categories, the way the challenge module freezes them.
func twoWeeks(t testing.TB) Challenge {
	t.Helper()
	start := time.Date(2026, 6, 1, 0, 0, 0, 0, toronto(t))
	return Challenge{
		ID: "c1", Timezone: "America/Toronto", StartsAt: start.UTC(), EndsAt: start.AddDate(0, 0, 14).UTC(),
		Categories: []Category{
			{Type: CategoryCumulativeTime},
			{Type: CategoryCumulativeDistance},
			{Type: CategoryElimination, Sport: "run", StepMeters: 2000},
		},
	}
}

// annName and bobName are the public names of participants a and b.
var (
	annName = Name{Pseudo: pseudo("Ann"), FirstName: pseudo("Ann"), LastName: pseudo("Archer")}
	bobName = Name{Pseudo: pseudo("Bob"), FirstName: pseudo("Bob"), LastName: pseudo("Bélanger")}
	pseudos = fakeProfiles{names: map[string]Name{"a": annName, "b": bobName}}
)

func TestGetRanksEveryCategory(t *testing.T) {
	c := twoWeeks(t)
	loc := toronto(t)
	at := func(day, hour int) time.Time { return time.Date(2026, 6, day, hour, 0, 0, 0, loc).UTC() }
	act := func(user, sport string, started time.Time, seconds, distance int) scoring.Activity {
		return scoring.Activity{UserID: user, SportCode: sport, StartedAt: started, DurationSeconds: seconds, DistanceMeters: meters(distance)}
	}
	repo := &fakeRepo{
		participants: []scoring.Participant{{UserID: "a"}, {UserID: "b"}, {UserID: "c", Abandoned: true}},
		activities: []scoring.Activity{
			act("a", "run", at(2, 7), 3600, 10000), act("a", "run", at(9, 7), 3600, 12000), act("a", "ride", at(3, 7), 1800, 20000),
			act("b", "run", at(2, 7), 3600, 5000), // nothing in week 2: eliminated
			act("c", "run", at(2, 7), 3600, 99000),
		},
	}
	// The last week locks at 7 am on the day after the end.
	now := at(15, 7)
	svc := NewService(&fakeChallenges{c: c}, pseudos, repo, clock.NewFake(now), 24*time.Hour)

	got, err := svc.Get(t.Context(), auth.Actor{ID: "actor"}, "c1")
	if err != nil {
		t.Fatal(err)
	}
	// c abandoned, and the fake gives it no name: the live path lists it.
	want := Leaderboard{ComputedAt: now, Categories: []CategoryRanking{
		{Type: CategoryCumulativeTime, RankedCount: 2, Entries: []Ranked{
			{Entry: scoring.Entry{UserID: "a", Rank: 1, Value: 9000}, Name: annName},
			{Entry: scoring.Entry{UserID: "b", Rank: 2, Value: 3600}, Name: bobName},
			{Entry: scoring.Entry{UserID: "c", Abandoned: true}},
		}},
		{Type: CategoryCumulativeDistance, RankedCount: 2, Entries: []Ranked{
			{Entry: scoring.Entry{UserID: "a", Rank: 1, Value: 42000}, Name: annName}, // 10 + 12 km run, 20 km ride
			{Entry: scoring.Entry{UserID: "b", Rank: 2, Value: 5000}, Name: bobName},
			{Entry: scoring.Entry{UserID: "c", Abandoned: true}},
		}},
		{Type: CategoryElimination, RankedCount: 2, Entries: []Ranked{
			{Entry: scoring.Entry{UserID: "a", Rank: 1, Value: 22000, Progress: &scoring.Progress{}}, Name: annName},
			{Entry: scoring.Entry{UserID: "b", Rank: 2, Value: 5000, Progress: &scoring.Progress{Status: scoring.StatusEliminated, EliminatedWeek: 2}}, Name: bobName},
			{Entry: scoring.Entry{UserID: "c", Abandoned: true}},
		}},
	}, Overall: []OverallRanked{
		// The medals of the weeks (week 1 is the base week of the elimination,
		// b is eliminated in week 2), then the final ones: the challenge is over.
		{OverallEntry: scoring.OverallEntry{UserID: "a", Rank: 1, Gold: 8, Medals: []scoring.Medal{
			{Category: 0, Week: 1, Place: 1},
			{Category: 1, Week: 1, Place: 1},
			{Category: 0, Week: 2, Place: 1},
			{Category: 1, Week: 2, Place: 1},
			{Category: 2, Week: 2, Place: 1},
			{Category: 0, Place: 1},
			{Category: 1, Place: 1},
			{Category: 2, Place: 1},
		}}, Name: annName},
		// b, eliminated, has no medal of the elimination (README §2.6).
		{OverallEntry: scoring.OverallEntry{UserID: "b", Rank: 2, Silver: 4, Medals: []scoring.Medal{
			{Category: 0, Week: 1, Place: 2}, {Category: 1, Week: 1, Place: 2}, {Category: 0, Place: 2}, {Category: 1, Place: 2},
		}}, Name: bobName},
		{OverallEntry: scoring.OverallEntry{UserID: "c", Abandoned: true}},
	}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Get() = %+v, want %+v", got, want)
	}
	if !repo.from.Equal(c.StartsAt) || !repo.to.Equal(c.EndsAt) {
		t.Fatalf("activities asked for [%s, %s), want the window [%s, %s)", repo.from, repo.to, c.StartsAt, c.EndsAt)
	}
	// The totals per week are those of the elimination sport (SC-API-082).
	if repo.weekly != "run" {
		t.Fatalf("weekly sport = %q, want run, the sport of the elimination category", repo.weekly)
	}
}

// TestTimeOnlyChallenge: a challenge with the cumulative time alone is ranked,
// frozen and placed in that category only, and nothing is summed per week.
func TestTimeOnlyChallenge(t *testing.T) {
	c := threeWeeks(t)
	c.Categories = c.Categories[:1]
	loc := toronto(t)
	at := func(day, hour int) time.Time { return time.Date(2026, 6, day, hour, 0, 0, 0, loc).UTC() }
	activities := []scoring.Activity{
		{UserID: "a", SportCode: "ride", StartedAt: at(2, 7), DurationSeconds: 3600, DistanceMeters: meters(30000)},
		{UserID: "b", SportCode: "yoga", StartedAt: at(3, 7), DurationSeconds: 1800},
	}
	participants := []scoring.Participant{{UserID: "a"}, {UserID: "b"}}

	t.Run("live", func(t *testing.T) {
		repo := &fakeRepo{participants: participants, activities: activities}
		now := at(4, 12)
		svc := NewService(&fakeChallenges{c: c}, pseudos, repo, clock.NewFake(now), 24*time.Hour)
		got, err := svc.Get(t.Context(), auth.Actor{ID: "actor"}, "c1")
		if err != nil {
			t.Fatal(err)
		}
		want := Leaderboard{ComputedAt: now, Categories: []CategoryRanking{{Type: CategoryCumulativeTime, RankedCount: 2, Entries: []Ranked{
			{Entry: scoring.Entry{UserID: "a", Rank: 1, Value: 3600}, Name: annName},
			{Entry: scoring.Entry{UserID: "b", Rank: 2, Value: 1800}, Name: bobName},
		}}}, Overall: []OverallRanked{
			{OverallEntry: scoring.OverallEntry{UserID: "a", Rank: 1, Gold: 1, Medals: []scoring.Medal{{Category: 0, Week: 1, Place: 1}}}, Name: annName},
			{OverallEntry: scoring.OverallEntry{UserID: "b", Rank: 2, Silver: 1, Medals: []scoring.Medal{{Category: 0, Week: 1, Place: 2}}}, Name: bobName},
		}}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("Get() = %+v, want %+v", got, want)
		}
		if repo.weekly != "" {
			t.Fatalf("weekly sport = %q, want none without an elimination category", repo.weekly)
		}
	})

	t.Run("frozen", func(t *testing.T) {
		frozenAt := c.EndsAt.Add(time.Hour)
		repo := &fakeRepo{
			snapshots: map[string]json.RawMessage{
				CategoryCumulativeTime: json.RawMessage(`{"week_podiums":[],"entries":[{"user_id":"a","rank":1,"value":3600,"abandoned":false}]}`),
			},
			frozenAt: frozenAt,
		}
		svc := NewService(&fakeChallenges{c: c}, pseudos, repo, clock.NewFake(c.EndsAt.AddDate(0, 1, 0)), 24*time.Hour)
		got, err := svc.Get(t.Context(), auth.Actor{ID: "actor"}, "c1")
		if err != nil {
			t.Fatal(err)
		}
		want := Leaderboard{ComputedAt: frozenAt, Categories: []CategoryRanking{{Type: CategoryCumulativeTime, RankedCount: 1, Entries: []Ranked{
			{Entry: scoring.Entry{UserID: "a", Rank: 1, Value: 3600}, Name: annName},
		}}}, Overall: []OverallRanked{{OverallEntry: scoring.OverallEntry{UserID: "a", Rank: 1, Gold: 1, Medals: []scoring.Medal{{Category: 0, Place: 1}}}, Name: annName}}}
		if !reflect.DeepEqual(got, want) || repo.calls != 0 {
			t.Fatalf("Get() = %+v after %d reads, want %+v from the snapshot alone", got, repo.calls, want)
		}
	})

	t.Run("standings", func(t *testing.T) {
		repo := &fakeRepo{participants: participants, activities: activities}
		svc := NewService(&fakeChallenges{}, pseudos, repo, clock.NewFake(time.Time{}), 24*time.Hour)
		got, err := svc.Standings(t.Context(), "b", []Challenge{c}, at(4, 12))
		if err != nil {
			t.Fatal(err)
		}
		want := Standing{Week: 1, WeekEndsAt: at(8, 0), Categories: []Place{
			{Type: CategoryCumulativeTime, Entry: scoring.Entry{UserID: "b", Rank: 2, Value: 1800}, RankedCount: 2},
		}}
		if st := got["c1"]; !reflect.DeepEqual(st, want) {
			t.Fatalf("Standings() = %+v, want %+v", st, want)
		}
		if len(repo.scopes) != 1 || repo.scopes[0].WeeklySport != "" || repo.scopes[0].EveryWeek {
			t.Fatalf("scopes %+v, want one with no weekly sport, without every week: no overall ranking", repo.scopes)
		}
	})
}

// TestPointsChallenge: the points category is ranked on the points of the
// locked weeks, those of the running week apart; its groups are asked for
// with its minimum session; frozen, it has no provisional points; and the
// actor's place carries them.
func TestPointsChallenge(t *testing.T) {
	c := twoWeeks(t)
	c.Categories = []Category{
		{Type: CategoryCumulativeTime},
		{Type: CategoryPoints, Criteria: []string{scoring.CriterionLongestDuration}, Podium: 5, MinSessionSeconds: 1200},
	}
	loc := toronto(t)
	at := func(day, hour int) time.Time { return time.Date(2026, 6, day, hour, 0, 0, 0, loc).UTC() }
	group := func(user string, week time.Time, seconds, longest int) scoring.Activity {
		return scoring.Activity{UserID: user, SportCode: "run", StartedAt: week, DurationSeconds: seconds, LongestSeconds: longest, Sessions: 1}
	}
	// a has the longest session of week 1, b that of week 2 (running).
	activities := []scoring.Activity{
		group("a", at(1, 0), 3600, 3600), group("b", at(1, 0), 1800, 1800),
		group("a", at(8, 0), 1000, 1000), group("b", at(8, 0), 3000, 3000),
	}
	participants := []scoring.Participant{{UserID: "a"}, {UserID: "b"}}
	now := at(10, 12)
	ten, eight := 10, 8

	t.Run("live", func(t *testing.T) {
		repo := &fakeRepo{participants: participants, activities: activities}
		svc := NewService(&fakeChallenges{c: c}, pseudos, repo, clock.NewFake(now), 24*time.Hour)
		got, err := svc.Get(t.Context(), auth.Actor{ID: "actor"}, "c1")
		if err != nil {
			t.Fatal(err)
		}
		want := CategoryRanking{Type: CategoryPoints, RankedCount: 2, Entries: []Ranked{
			{Entry: scoring.Entry{UserID: "a", Rank: 1, Value: 10, Provisional: &eight}, Name: annName},
			{Entry: scoring.Entry{UserID: "b", Rank: 2, Value: 8, Provisional: &ten}, Name: bobName},
		}}
		if len(got.Categories) != 2 || !reflect.DeepEqual(got.Categories[1], want) {
			t.Fatalf("Get() = %+v, want the points %+v", got.Categories, want)
		}
		if len(repo.scopes) != 1 || repo.scopes[0].Points == nil || repo.scopes[0].Points.MinSessionSeconds != 1200 || repo.scopes[0].WeeklySport != "" {
			t.Fatalf("scopes %+v, want the points groups at 1200 s and no weekly sport", repo.scopes)
		}
	})

	t.Run("frozen", func(t *testing.T) {
		repo := &fakeRepo{snapshots: map[string]json.RawMessage{
			CategoryCumulativeTime: json.RawMessage(`{"week_podiums":[],"entries":[{"user_id":"a","rank":1,"value":4600,"abandoned":false}]}`),
			CategoryPoints:         json.RawMessage(`{"week_podiums":[],"entries":[{"user_id":"b","rank":1,"value":18,"abandoned":false},{"user_id":"a","rank":2,"value":10,"abandoned":false}]}`),
		}}
		svc := NewService(&fakeChallenges{c: c}, pseudos, repo, clock.NewFake(c.EndsAt.AddDate(0, 1, 0)), 24*time.Hour)
		got, err := svc.Get(t.Context(), auth.Actor{ID: "actor"}, "c1")
		if err != nil {
			t.Fatal(err)
		}
		want := CategoryRanking{Type: CategoryPoints, RankedCount: 2, Entries: []Ranked{
			{Entry: scoring.Entry{UserID: "b", Rank: 1, Value: 18}, Name: bobName},
			{Entry: scoring.Entry{UserID: "a", Rank: 2, Value: 10}, Name: annName},
		}}
		if !reflect.DeepEqual(got.Categories[1], want) || repo.calls != 0 {
			t.Fatalf("Get() = %+v after %d reads, want %+v from the snapshot alone", got.Categories, repo.calls, want)
		}
	})

	t.Run("standings", func(t *testing.T) {
		repo := &fakeRepo{participants: participants, activities: activities}
		svc := NewService(&fakeChallenges{}, pseudos, repo, clock.NewFake(time.Time{}), 24*time.Hour)
		got, err := svc.Standings(t.Context(), "b", []Challenge{c}, now)
		if err != nil {
			t.Fatal(err)
		}
		place := got["c1"].Categories[1]
		if want := (Place{Type: CategoryPoints, Entry: scoring.Entry{UserID: "b", Rank: 2, Value: 8, Provisional: &ten}, RankedCount: 2}); !reflect.DeepEqual(place, want) {
			t.Fatalf("points place %+v, want %+v", place, want)
		}
		if len(repo.scopes) != 1 || repo.scopes[0].Points == nil {
			t.Fatalf("scopes %+v, want the points groups", repo.scopes)
		}
	})
}

// TestElevationChallenge: the cumulative elevation category ranks the sums
// of the elevation gains read, live and in the standings, and its frozen
// ranking is served once the challenge is over.
func TestElevationChallenge(t *testing.T) {
	c := twoWeeks(t)
	c.Categories = []Category{{Type: CategoryCumulativeTime}, {Type: CategoryElevation}}
	gain := func(m int) *int { return &m }
	activities := []scoring.Activity{
		{UserID: "a", SportCode: "run", StartedAt: c.StartsAt, DurationSeconds: 3600, ElevationMeters: gain(400)},
		{UserID: "b", SportCode: "ride", StartedAt: c.StartsAt, DurationSeconds: 1800, ElevationMeters: gain(900)},
		{UserID: "b", SportCode: "swim", StartedAt: c.StartsAt, DurationSeconds: 1800},
	}
	participants := []scoring.Participant{{UserID: "a"}, {UserID: "b"}}
	now := c.StartsAt.Add(48 * time.Hour)

	t.Run("live", func(t *testing.T) {
		repo := &fakeRepo{participants: participants, activities: activities}
		svc := NewService(&fakeChallenges{c: c}, pseudos, repo, clock.NewFake(now), 24*time.Hour)
		got, err := svc.Get(t.Context(), auth.Actor{ID: "actor"}, "c1")
		if err != nil {
			t.Fatal(err)
		}
		want := CategoryRanking{Type: CategoryElevation, RankedCount: 2, Entries: []Ranked{
			{Entry: scoring.Entry{UserID: "b", Rank: 1, Value: 900}, Name: bobName},
			{Entry: scoring.Entry{UserID: "a", Rank: 2, Value: 400}, Name: annName},
		}}
		if len(got.Categories) != 2 || !reflect.DeepEqual(got.Categories[1], want) {
			t.Fatalf("Get() = %+v, want the elevation %+v", got.Categories, want)
		}
		if len(repo.scopes) != 1 || !repo.scopes[0].Elevation || repo.scopes[0].Points != nil || repo.scopes[0].WeeklySport != "" {
			t.Fatalf("scopes %+v, want the elevation gains alone", repo.scopes)
		}
	})

	t.Run("frozen", func(t *testing.T) {
		repo := &fakeRepo{snapshots: map[string]json.RawMessage{
			CategoryCumulativeTime: json.RawMessage(`{"week_podiums":[],"entries":[{"user_id":"a","rank":1,"value":3600,"abandoned":false}]}`),
			CategoryElevation:      json.RawMessage(`{"week_podiums":[],"entries":[{"user_id":"b","rank":1,"value":900,"abandoned":false},{"user_id":"a","rank":2,"value":400,"abandoned":false}]}`),
		}}
		svc := NewService(&fakeChallenges{c: c}, pseudos, repo, clock.NewFake(c.EndsAt.AddDate(0, 1, 0)), 24*time.Hour)
		got, err := svc.Get(t.Context(), auth.Actor{ID: "actor"}, "c1")
		if err != nil {
			t.Fatal(err)
		}
		want := CategoryRanking{Type: CategoryElevation, RankedCount: 2, Entries: []Ranked{
			{Entry: scoring.Entry{UserID: "b", Rank: 1, Value: 900}, Name: bobName},
			{Entry: scoring.Entry{UserID: "a", Rank: 2, Value: 400}, Name: annName},
		}}
		if !reflect.DeepEqual(got.Categories[1], want) || repo.calls != 0 {
			t.Fatalf("Get() = %+v after %d reads, want %+v from the snapshot alone", got.Categories, repo.calls, want)
		}
	})

	t.Run("standings", func(t *testing.T) {
		repo := &fakeRepo{participants: participants, activities: activities}
		svc := NewService(&fakeChallenges{}, pseudos, repo, clock.NewFake(time.Time{}), 24*time.Hour)
		got, err := svc.Standings(t.Context(), "a", []Challenge{c}, now)
		if err != nil {
			t.Fatal(err)
		}
		place := got["c1"].Categories[1]
		if want := (Place{Type: CategoryElevation, Entry: scoring.Entry{UserID: "a", Rank: 2, Value: 400}, RankedCount: 2}); !reflect.DeepEqual(place, want) {
			t.Fatalf("elevation place %+v, want %+v", place, want)
		}
	})
}

func TestScopeOf(t *testing.T) {
	c := twoWeeks(t)
	if got := scopeOf(Challenge{ID: "c1", ReferenceSport: "ride", Categories: c.Categories}, scoring.Window{}); got.ReferenceSport != "ride" {
		t.Fatalf("scope %+v, want the reference sport of the challenge, for its distance factors", got)
	}
	if got := scopeOf(Challenge{ID: "c1", Categories: c.Categories}, scoring.Window{}); got.ChallengeID != "c1" || got.WeeklySport != "run" || got.Points != nil || got.Elevation {
		t.Fatalf("with an elimination category: %+v, want run per week and no points", got)
	}
	c.Categories = []Category{{Type: CategoryCumulativeTime}, {Type: CategoryCumulativeDistance}}
	if got := scopeOf(Challenge{ID: "c1", Categories: c.Categories}, scoring.Window{}); got.WeeklySport != "" || got.Points != nil || !got.EveryWeek {
		t.Fatalf("without an elimination nor a points category: %+v, want neither, every sport per week for the overall ranking", got)
	}
	crossFit := []Category{{Type: CategoryWOD}}
	if got := scopeOf(Challenge{ID: "c1", Categories: crossFit}, scoring.Window{}); got.EveryWeek {
		t.Fatalf("CrossFit challenge: %+v, want no sport per week: no overall ranking", got)
	}
	c.Categories = append(c.Categories, Category{Type: CategoryPoints, Criteria: []string{scoring.CriterionSessionCount}, Podium: 5, MinSessionSeconds: 1200})
	if got := scopeOf(Challenge{ID: "c1", Categories: c.Categories}, scoring.Window{}); got.WeeklySport != "" || got.Points == nil || got.Points.MinSessionSeconds != 1200 {
		t.Fatalf("with a points category: %+v, want its groups at 1200 s", got)
	}
	if got := scopeOf(Challenge{ID: "c1", Categories: c.Categories}, scoring.Window{}); got.Elevation {
		t.Fatalf("with points without the weekly elevation: %+v, want no elevation gains", got)
	}
	if got := scopeOf(Challenge{ID: "c1", Categories: append(c.Categories, Category{Type: CategoryElevation})}, scoring.Window{}); !got.Elevation {
		t.Fatalf("with a cumulative elevation category: %+v, want its elevation gains", got)
	}
	weekly := []Category{{Type: CategoryCumulativeTime}, {Type: CategoryPoints, Criteria: []string{scoring.CriterionWeeklyElevation}, Podium: 5, MinSessionSeconds: 1200}}
	if got := scopeOf(Challenge{ID: "c1", Categories: weekly}, scoring.Window{}); !got.Elevation || got.Points == nil {
		t.Fatalf("with the weekly elevation criterion: %+v, want the points groups with their elevation gains", got)
	}
}

func TestGetJudgesWeeksAtTheClockInstant(t *testing.T) {
	c := twoWeeks(t)
	loc := toronto(t)
	// a runs 5 km then 6.999 km: eliminated, once week 2 locks. b runs 1 km
	// then 3 km: exactly the minimum.
	repo := &fakeRepo{
		participants: []scoring.Participant{{UserID: "a"}, {UserID: "b"}},
		activities: []scoring.Activity{
			{UserID: "a", SportCode: "run", StartedAt: time.Date(2026, 6, 2, 7, 0, 0, 0, loc), DurationSeconds: 60, DistanceMeters: meters(5000)},
			{UserID: "a", SportCode: "run", StartedAt: time.Date(2026, 6, 9, 7, 0, 0, 0, loc), DurationSeconds: 60, DistanceMeters: meters(6999)},
			{UserID: "b", SportCode: "run", StartedAt: time.Date(2026, 6, 2, 7, 0, 0, 0, loc), DurationSeconds: 60, DistanceMeters: meters(1000)},
			{UserID: "b", SportCode: "run", StartedAt: time.Date(2026, 6, 9, 7, 0, 0, 0, loc), DurationSeconds: 60, DistanceMeters: meters(3000)},
		},
	}
	// The last week locks at 7 am on the day after the end.
	lock := time.Date(2026, 6, 15, 7, 0, 0, 0, loc).UTC()
	fake := clock.NewFake(c.EndsAt)
	svc := NewService(&fakeChallenges{c: c}, pseudos, repo, fake, 24*time.Hour)

	rank := func() []Ranked {
		t.Helper()
		got, err := svc.Get(t.Context(), auth.Actor{ID: "actor"}, "c1")
		if err != nil {
			t.Fatal(err)
		}
		return got.Categories[2].Entries
	}
	if got := rank(); got[0].UserID != "a" {
		t.Fatalf("at the end: %+v, want a (not yet judged) first", got)
	}
	fake.Set(lock.Add(-time.Second))
	if got := rank(); got[0].UserID != "a" {
		t.Fatalf("one second before 7 am: %+v, want a (not yet judged) first", got)
	}
	fake.Set(lock)
	if got := rank(); got[0].UserID != "b" {
		t.Fatalf("at 7 am the day after week 2: %+v, want b first, a eliminated", got)
	}
}

func TestGetUsesTheAtRiskSetting(t *testing.T) {
	c := twoWeeks(t)
	loc := toronto(t)
	repo := &fakeRepo{
		participants: []scoring.Participant{{UserID: "a"}},
		activities: []scoring.Activity{
			{UserID: "a", SportCode: "run", StartedAt: time.Date(2026, 6, 2, 7, 0, 0, 0, loc), DurationSeconds: 60, DistanceMeters: meters(5000)},
			{UserID: "a", SportCode: "run", StartedAt: time.Date(2026, 6, 9, 7, 0, 0, 0, loc), DurationSeconds: 60, DistanceMeters: meters(6000)},
		},
	}
	// Two hours before the end of week 2, 1 km short of the minimum.
	now := c.EndsAt.Add(-2 * time.Hour)
	tests := []struct {
		name   string
		atRisk time.Duration
		want   string
	}{
		{name: "inside the setting", atRisk: 3 * time.Hour, want: scoring.StatusAtRisk},
		{name: "exactly the setting", atRisk: 2 * time.Hour, want: scoring.StatusAtRisk},
		{name: "outside the setting", atRisk: time.Hour, want: scoring.StatusInProgress},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := NewService(&fakeChallenges{c: c}, pseudos, repo, clock.NewFake(now), tt.atRisk)
			got, err := svc.Get(t.Context(), auth.Actor{ID: "actor"}, "c1")
			if err != nil {
				t.Fatal(err)
			}
			if status := got.Categories[2].Entries[0].Progress.Status; status != tt.want {
				t.Fatalf("status = %q, want %q", status, tt.want)
			}
		})
	}
}

func TestGetFailures(t *testing.T) {
	boom := errors.New("boom")
	oneCategory := Challenge{Timezone: "America/Toronto", Categories: []Category{{Type: CategoryCumulativeTime}}}
	tests := []struct {
		name       string
		challenges *fakeChallenges
		profiles   fakeProfiles
		repo       *fakeRepo
		wantCalls  int
	}{
		{name: "challenge the actor may not read: nothing is loaded", challenges: &fakeChallenges{err: boom}, repo: &fakeRepo{}},
		{name: "storage failure", challenges: &fakeChallenges{c: oneCategory}, repo: &fakeRepo{err: boom}, wantCalls: 1},
		{name: "profiles failure", challenges: &fakeChallenges{c: oneCategory}, profiles: fakeProfiles{err: boom}, repo: &fakeRepo{}, wantCalls: 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := NewService(tt.challenges, tt.profiles, tt.repo, clock.NewFake(time.Now()), time.Hour)
			if _, err := svc.Get(t.Context(), auth.Actor{ID: "actor"}, "c1"); !errors.Is(err, boom) {
				t.Fatalf("Get() error = %v, want %v", err, boom)
			}
			if tt.repo.calls != tt.wantCalls {
				t.Fatalf("storage called %d times, want %d", tt.repo.calls, tt.wantCalls)
			}
		})
	}
}

func TestGetRejectsWhatItCannotRank(t *testing.T) {
	tests := []struct {
		name string
		c    Challenge
	}{
		{name: "unknown category type", c: Challenge{Timezone: "America/Toronto", Categories: []Category{{Type: "swim_only"}}}},
		{name: "unknown time zone", c: Challenge{Timezone: "Mars/Olympus", Categories: []Category{{Type: CategoryCumulativeTime}}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := &fakeRepo{}
			svc := NewService(&fakeChallenges{c: tt.c}, pseudos, repo, clock.NewFake(time.Now()), time.Hour)
			if _, err := svc.Get(t.Context(), auth.Actor{ID: "actor"}, "c1"); err == nil {
				t.Fatal("Get() succeeded, want an error")
			}
			if repo.calls != 0 {
				t.Fatalf("storage called %d times, want none before the challenge is understood", repo.calls)
			}
		})
	}
}

func TestGetAsksForTheActorAndTheChallenge(t *testing.T) {
	challenges := &fakeChallenges{c: twoWeeks(t)}
	svc := NewService(challenges, pseudos, &fakeRepo{}, clock.NewFake(time.Now()), time.Hour)
	if _, err := svc.Get(t.Context(), auth.Actor{ID: "actor"}, "c1"); err != nil {
		t.Fatal(err)
	}
	if challenges.actor != (auth.Actor{ID: "actor"}) || challenges.asked != "c1" {
		t.Fatalf("challenge asked as %+v %s, want actor c1", challenges.actor, challenges.asked)
	}
}

func TestGetServesTheFrozenResults(t *testing.T) {
	c := twoWeeks(t)
	frozenAt := c.EndsAt.Add(time.Hour)
	// Activities that would change the ranking if it were computed.
	repo := &fakeRepo{
		participants: []scoring.Participant{{UserID: "a"}},
		activities:   []scoring.Activity{{UserID: "a", SportCode: "run", StartedAt: c.StartsAt, DurationSeconds: 1, DistanceMeters: meters(1)}},
		snapshots: map[string]json.RawMessage{
			CategoryCumulativeTime:     json.RawMessage(`{"week_podiums":[],"entries":[{"user_id":"a","rank":1,"value":9000,"abandoned":false},{"user_id":"c","rank":0,"value":0,"abandoned":true}]}`),
			CategoryCumulativeDistance: json.RawMessage(`{"week_podiums":[],"entries":[{"user_id":"a","rank":1,"value":28000,"abandoned":false},{"user_id":"c","rank":0,"value":0,"abandoned":true}]}`),
			CategoryElimination: json.RawMessage(`{"week_podiums":[],"entries":[{"user_id":"a","rank":1,"value":22000,"abandoned":false},` +
				`{"user_id":"b","rank":2,"value":5000,"abandoned":false,"eliminated_week":2},{"user_id":"c","rank":0,"value":0,"abandoned":true}]}`),
		},
		frozenAt: frozenAt,
	}
	// Long after the end, and c has no name: it is not deleted, still listed.
	svc := NewService(&fakeChallenges{c: c}, pseudos, repo, clock.NewFake(c.EndsAt.AddDate(0, 1, 0)), 24*time.Hour)

	got, err := svc.Get(t.Context(), auth.Actor{ID: "actor"}, "c1")
	if err != nil {
		t.Fatal(err)
	}
	want := Leaderboard{ComputedAt: frozenAt, Categories: []CategoryRanking{
		{Type: CategoryCumulativeTime, RankedCount: 1, Entries: []Ranked{
			{Entry: scoring.Entry{UserID: "a", Rank: 1, Value: 9000}, Name: annName},
			{Entry: scoring.Entry{UserID: "c", Abandoned: true}},
		}},
		{Type: CategoryCumulativeDistance, RankedCount: 1, Entries: []Ranked{
			{Entry: scoring.Entry{UserID: "a", Rank: 1, Value: 28000}, Name: annName},
			{Entry: scoring.Entry{UserID: "c", Abandoned: true}},
		}},
		{Type: CategoryElimination, RankedCount: 2, Entries: []Ranked{
			{Entry: scoring.Entry{UserID: "a", Rank: 1, Value: 22000, Progress: &scoring.Progress{}}, Name: annName},
			{Entry: scoring.Entry{UserID: "b", Rank: 2, Value: 5000, Progress: &scoring.Progress{Status: scoring.StatusEliminated, EliminatedWeek: 2}}, Name: bobName},
			{Entry: scoring.Entry{UserID: "c", Abandoned: true}},
		}},
	}, Overall: []OverallRanked{
		{OverallEntry: scoring.OverallEntry{UserID: "a", Rank: 1, Gold: 3, Medals: []scoring.Medal{{Category: 0, Place: 1}, {Category: 1, Place: 1}, {Category: 2, Place: 1}}}, Name: annName},
		// b, eliminated, has no medal of the elimination (README §2.6).
		{OverallEntry: scoring.OverallEntry{UserID: "b", Rank: 2}, Name: bobName},
		{OverallEntry: scoring.OverallEntry{UserID: "c", Abandoned: true}},
	}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Get() = %+v, want %+v", got, want)
	}
	if repo.calls != 0 {
		t.Fatalf("activities read %d times, want the snapshots alone", repo.calls)
	}
}

// TestGetFrozenLeavesOutDeletedAccounts: an account deleted after the end
// is left out of the frozen results, and the others move up, equal values
// still sharing a rank.
func TestGetFrozenLeavesOutDeletedAccounts(t *testing.T) {
	c := twoWeeks(t)
	repo := &fakeRepo{snapshots: map[string]json.RawMessage{
		CategoryCumulativeTime: json.RawMessage(`{"entries":[{"user_id":"d","rank":1,"value":10000},` +
			`{"user_id":"a","rank":2,"value":9000},{"user_id":"b","rank":2,"value":9000},{"user_id":"e","rank":0,"value":0,"abandoned":true}]}`),
		CategoryCumulativeDistance: json.RawMessage(`{"entries":[{"user_id":"a","rank":1,"value":28000},` +
			`{"user_id":"d","rank":1,"value":28000},{"user_id":"b","rank":3,"value":5000}]}`),
		CategoryElimination: json.RawMessage(`{"entries":[{"user_id":"a","rank":1,"value":22000},` +
			`{"user_id":"d","rank":2,"value":9000,"eliminated_week":2},{"user_id":"b","rank":3,"value":5000,"eliminated_week":1}]}`),
	}, deleted: map[string]bool{"d": true, "e": true}}
	profiles := &recordingProfiles{fakeProfiles: pseudos}
	svc := NewService(&fakeChallenges{c: c}, profiles, repo, clock.NewFake(c.EndsAt), time.Hour)

	got, err := svc.Get(t.Context(), auth.Actor{ID: "actor"}, "c1")
	if err != nil {
		t.Fatal(err)
	}
	want := []CategoryRanking{
		{Type: CategoryCumulativeTime, RankedCount: 2, Entries: []Ranked{
			{Entry: scoring.Entry{UserID: "a", Rank: 1, Value: 9000}, Name: annName},
			{Entry: scoring.Entry{UserID: "b", Rank: 1, Value: 9000}, Name: bobName},
		}},
		{Type: CategoryCumulativeDistance, RankedCount: 2, Entries: []Ranked{
			{Entry: scoring.Entry{UserID: "a", Rank: 1, Value: 28000}, Name: annName},
			{Entry: scoring.Entry{UserID: "b", Rank: 2, Value: 5000}, Name: bobName},
		}},
		{Type: CategoryElimination, RankedCount: 2, Entries: []Ranked{
			{Entry: scoring.Entry{UserID: "a", Rank: 1, Value: 22000, Progress: &scoring.Progress{}}, Name: annName},
			{Entry: scoring.Entry{UserID: "b", Rank: 2, Value: 5000, Progress: &scoring.Progress{Status: scoring.StatusEliminated, EliminatedWeek: 1}}, Name: bobName},
		}},
	}
	if !reflect.DeepEqual(got.Categories, want) {
		t.Fatalf("Get() = %+v, want %+v", got.Categories, want)
	}
	if want := []string{"a", "b"}; !reflect.DeepEqual(profiles.asked, want) {
		t.Fatalf("names asked for %v, want %v: never a deleted account", profiles.asked, want)
	}
}

// TestGetFrozenAfterTheErasure: once the deletion erased the entries of an
// account from the frozen results (README §2.2), the others move up as when
// they were only left out: the ranks frozen with it are given again.
func TestGetFrozenAfterTheErasure(t *testing.T) {
	c := twoWeeks(t)
	// The snapshots of TestGetFrozenLeavesOutDeletedAccounts, d erased.
	repo := &fakeRepo{snapshots: map[string]json.RawMessage{
		CategoryCumulativeTime:     json.RawMessage(`{"entries":[{"user_id":"a","rank":2,"value":9000},{"user_id":"b","rank":2,"value":9000}]}`),
		CategoryCumulativeDistance: json.RawMessage(`{"entries":[{"user_id":"a","rank":1,"value":28000},{"user_id":"b","rank":3,"value":5000}]}`),
		CategoryElimination:        json.RawMessage(`{"entries":[{"user_id":"a","rank":1,"value":22000,"progress_meters":7000},{"user_id":"b","rank":3,"value":5000,"eliminated_week":1}]}`),
	}}
	svc := NewService(&fakeChallenges{c: c}, pseudos, repo, clock.NewFake(c.EndsAt), time.Hour)

	got, err := svc.Get(t.Context(), auth.Actor{ID: "actor"}, "c1")
	if err != nil {
		t.Fatal(err)
	}
	want := []CategoryRanking{
		{Type: CategoryCumulativeTime, RankedCount: 2, Entries: []Ranked{
			{Entry: scoring.Entry{UserID: "a", Rank: 1, Value: 9000}, Name: annName},
			{Entry: scoring.Entry{UserID: "b", Rank: 1, Value: 9000}, Name: bobName},
		}},
		{Type: CategoryCumulativeDistance, RankedCount: 2, Entries: []Ranked{
			{Entry: scoring.Entry{UserID: "a", Rank: 1, Value: 28000}, Name: annName},
			{Entry: scoring.Entry{UserID: "b", Rank: 2, Value: 5000}, Name: bobName},
		}},
		{Type: CategoryElimination, RankedCount: 2, Entries: []Ranked{
			// The final total progress frozen with it (SC-API-558).
			{Entry: scoring.Entry{UserID: "a", Rank: 1, Value: 22000, Progress: &scoring.Progress{ProgressMeters: meters(7000)}}, Name: annName},
			{Entry: scoring.Entry{UserID: "b", Rank: 2, Value: 5000, Progress: &scoring.Progress{Status: scoring.StatusEliminated, EliminatedWeek: 1}}, Name: bobName},
		}},
	}
	if !reflect.DeepEqual(got.Categories, want) {
		t.Fatalf("Get() = %+v, want %+v", got.Categories, want)
	}
}

func TestGetComputesWhatIsNotFrozenYet(t *testing.T) {
	c := twoWeeks(t)
	tests := []struct {
		name      string
		now       time.Time
		snapshots map[string]json.RawMessage
	}{
		{name: "over, the worker has not run", now: c.EndsAt},
		{name: "over, a category is missing", now: c.EndsAt, snapshots: map[string]json.RawMessage{CategoryCumulativeTime: json.RawMessage(`{"entries":[]}`)}},
		{name: "still running, snapshots are not read", now: c.EndsAt.Add(-time.Second), snapshots: map[string]json.RawMessage{
			CategoryCumulativeTime:     json.RawMessage(`{"entries":[]}`),
			CategoryCumulativeDistance: json.RawMessage(`{"entries":[]}`),
			CategoryElimination:        json.RawMessage(`{"entries":[]}`),
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := &fakeRepo{participants: []scoring.Participant{{UserID: "a"}}, snapshots: tt.snapshots}
			svc := NewService(&fakeChallenges{c: c}, pseudos, repo, clock.NewFake(tt.now), 24*time.Hour)
			if _, err := svc.Get(t.Context(), auth.Actor{ID: "actor"}, "c1"); err != nil {
				t.Fatal(err)
			}
			if repo.calls != 2 {
				t.Fatalf("storage called %d times, want the ranking computed (2)", repo.calls)
			}
		})
	}
}

func TestGetFrozenFailures(t *testing.T) {
	boom := errors.New("boom")
	c := twoWeeks(t)
	bad := json.RawMessage(`not json`)
	tests := []struct {
		name string
		repo *fakeRepo
	}{
		{name: "storage failure", repo: &fakeRepo{snapshotsErr: boom}},
		{name: "deleted accounts not read", repo: &fakeRepo{deletedErr: boom, snapshots: map[string]json.RawMessage{
			CategoryCumulativeTime:     json.RawMessage(`{"entries":[]}`),
			CategoryCumulativeDistance: json.RawMessage(`{"entries":[]}`),
			CategoryElimination:        json.RawMessage(`{"entries":[]}`),
		}}},
		{name: "invalid payload: an error, not a computed ranking", repo: &fakeRepo{snapshots: map[string]json.RawMessage{
			CategoryCumulativeTime: bad, CategoryCumulativeDistance: bad, CategoryElimination: bad,
		}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := NewService(&fakeChallenges{c: c}, pseudos, tt.repo, clock.NewFake(c.EndsAt), time.Hour)
			if _, err := svc.Get(t.Context(), auth.Actor{ID: "actor"}, "c1"); err == nil {
				t.Fatal("Get() succeeded, want an error")
			}
			if tt.repo.calls != 0 {
				t.Fatalf("activities read %d times, want no fallback on a failure", tt.repo.calls)
			}
		})
	}
}

// TestGetFrozenNamesEveryCategory: the names are asked for the participants
// of all the categories, each once.
func TestGetFrozenNamesEveryCategory(t *testing.T) {
	c := twoWeeks(t)
	repo := &fakeRepo{snapshots: map[string]json.RawMessage{
		CategoryCumulativeTime:     json.RawMessage(`{"entries":[{"user_id":"a","rank":1,"value":1}]}`),
		CategoryCumulativeDistance: json.RawMessage(`{"entries":[{"user_id":"a","rank":1,"value":1},{"user_id":"b","rank":2,"value":0}]}`),
		CategoryElimination:        json.RawMessage(`{"entries":[{"user_id":"b","rank":1,"value":1}]}`),
	}}
	profiles := &recordingProfiles{fakeProfiles: pseudos}
	svc := NewService(&fakeChallenges{c: c}, profiles, repo, clock.NewFake(c.EndsAt), time.Hour)
	got, err := svc.Get(t.Context(), auth.Actor{ID: "actor"}, "c1")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"a", "b"}; !reflect.DeepEqual(profiles.asked, want) {
		t.Fatalf("names asked for %v, want %v", profiles.asked, want)
	}
	if n := got.Categories[2].Entries[0].Name; !reflect.DeepEqual(n, bobName) {
		t.Fatalf("name in the third category = %+v, want %+v", n, bobName)
	}
}

// recordingProfiles remembers the ids it was asked for.
type recordingProfiles struct {
	fakeProfiles
	asked []string
}

func (r *recordingProfiles) Names(ctx context.Context, ids []string) (map[string]Name, error) {
	r.asked = ids
	return r.fakeProfiles.Names(ctx, ids)
}

// threeWeeks is twoWeeks lasting 3 weeks: a week runs after an elimination.
func threeWeeks(t *testing.T) Challenge {
	t.Helper()
	c := twoWeeks(t)
	c.EndsAt = c.StartsAt.AddDate(0, 0, 21)
	return c
}

func TestStandings(t *testing.T) {
	c := threeWeeks(t)
	loc := toronto(t)
	at := func(day, hour int) time.Time { return time.Date(2026, 6, day, hour, 0, 0, 0, loc).UTC() }
	run := func(user string, day, distance int) scoring.Activity {
		return scoring.Activity{UserID: user, SportCode: "run", StartedAt: at(day, 7), DurationSeconds: 3600, DistanceMeters: meters(distance)}
	}
	endOf := func(week int) time.Time { return at(1+7*week, 0) }
	everyone := []scoring.Participant{{UserID: "a"}, {UserID: "b"}, {UserID: "c", Abandoned: true}}
	// a and b run 5 km in week 1: equal everywhere.
	week1 := []scoring.Activity{run("a", 2, 5000), run("b", 2, 5000), run("c", 2, 9000)}
	minimum := func(m int) *int { return &m }
	tests := []struct {
		name         string
		now          time.Time
		participants []scoring.Participant
		activities   []scoring.Activity
		// want is nil when the challenge is left out.
		want *Standing
	}{
		{
			name: "week 1: equal ones share the rank, no minimum nor status",
			now:  at(3, 12), participants: everyone, activities: week1,
			want: &Standing{Week: 1, WeekEndsAt: endOf(1), Categories: []Place{
				{Type: CategoryCumulativeTime, Entry: scoring.Entry{UserID: "a", Rank: 1, Value: 3600}, RankedCount: 2},
				{Type: CategoryCumulativeDistance, Entry: scoring.Entry{UserID: "a", Rank: 1, Value: 5000}, RankedCount: 2},
				{Type: CategoryElimination, Entry: scoring.Entry{UserID: "a", Rank: 1, Value: 5000, Progress: &scoring.Progress{DistanceMeters: 5000, WeekEndsAt: endOf(1)}}, RankedCount: 2},
			}},
		},
		{
			name: "week 2, under the minimum: in progress",
			now:  at(10, 12), participants: everyone, activities: append(week1, run("a", 9, 6000)),
			want: &Standing{Week: 2, WeekEndsAt: endOf(2), Categories: []Place{
				{Type: CategoryCumulativeTime, Entry: scoring.Entry{UserID: "a", Rank: 1, Value: 7200}, RankedCount: 2},
				{Type: CategoryCumulativeDistance, Entry: scoring.Entry{UserID: "a", Rank: 1, Value: 11000}, RankedCount: 2},
				{Type: CategoryElimination, Entry: scoring.Entry{UserID: "a", Rank: 1, Value: 11000, Progress: &scoring.Progress{
					Status: scoring.StatusInProgress, MinimumMeters: minimum(7000), DistanceMeters: 6000, WeekEndsAt: endOf(2),
				}}, RankedCount: 2},
			}},
		},
		{
			name: "week 2, under the minimum 24 h before the end: at risk",
			now:  endOf(2).Add(-24 * time.Hour), participants: everyone, activities: append(week1, run("a", 9, 6000)),
			want: &Standing{Week: 2, WeekEndsAt: endOf(2), Categories: []Place{
				{Type: CategoryCumulativeTime, Entry: scoring.Entry{UserID: "a", Rank: 1, Value: 7200}, RankedCount: 2},
				{Type: CategoryCumulativeDistance, Entry: scoring.Entry{UserID: "a", Rank: 1, Value: 11000}, RankedCount: 2},
				{Type: CategoryElimination, Entry: scoring.Entry{UserID: "a", Rank: 1, Value: 11000, Progress: &scoring.Progress{
					Status: scoring.StatusAtRisk, MinimumMeters: minimum(7000), DistanceMeters: 6000, WeekEndsAt: endOf(2),
				}}, RankedCount: 2},
			}},
		},
		{
			name: "week 2, the minimum run: reached",
			now:  endOf(2).Add(-time.Hour), participants: everyone, activities: append(week1, run("a", 9, 7000)),
			want: &Standing{Week: 2, WeekEndsAt: endOf(2), Categories: []Place{
				{Type: CategoryCumulativeTime, Entry: scoring.Entry{UserID: "a", Rank: 1, Value: 7200}, RankedCount: 2},
				{Type: CategoryCumulativeDistance, Entry: scoring.Entry{UserID: "a", Rank: 1, Value: 12000}, RankedCount: 2},
				{Type: CategoryElimination, Entry: scoring.Entry{UserID: "a", Rank: 1, Value: 12000, Progress: &scoring.Progress{
					Status: scoring.StatusReached, MinimumMeters: minimum(7000), DistanceMeters: 7000, WeekEndsAt: endOf(2),
				}}, RankedCount: 2},
			}},
		},
		{
			name: "week 3, week 2 missed: its double-or-nothing week, at twice the minimum",
			now:  at(16, 12), participants: everyone, activities: append(week1, run("a", 9, 6000), run("b", 9, 7000)),
			want: &Standing{Week: 3, WeekEndsAt: endOf(3), Categories: []Place{
				{Type: CategoryCumulativeTime, Entry: scoring.Entry{UserID: "a", Rank: 1, Value: 7200}, RankedCount: 2},
				{Type: CategoryCumulativeDistance, Entry: scoring.Entry{UserID: "a", Rank: 2, Value: 11000}, RankedCount: 2},
				{Type: CategoryElimination, Entry: scoring.Entry{UserID: "a", Rank: 2, Value: 11000, Progress: &scoring.Progress{
					Status: scoring.StatusInProgress, MinimumMeters: minimum(14000), WeekEndsAt: endOf(3), DoubleOrNothing: true,
				}}, RankedCount: 2},
			}},
		},
		{
			name: "two ahead with the same value: third, after the gap",
			now:  at(3, 12), participants: []scoring.Participant{{UserID: "a"}, {UserID: "b"}, {UserID: "d"}},
			activities: []scoring.Activity{run("a", 2, 5000), run("b", 2, 6000), run("d", 2, 6000)},
			want: &Standing{Week: 1, WeekEndsAt: endOf(1), Categories: []Place{
				{Type: CategoryCumulativeTime, Entry: scoring.Entry{UserID: "a", Rank: 1, Value: 3600}, RankedCount: 3},
				{Type: CategoryCumulativeDistance, Entry: scoring.Entry{UserID: "a", Rank: 3, Value: 5000}, RankedCount: 3},
				{Type: CategoryElimination, Entry: scoring.Entry{UserID: "a", Rank: 3, Value: 5000, Progress: &scoring.Progress{DistanceMeters: 5000, WeekEndsAt: endOf(1)}}, RankedCount: 3},
			}},
		},
		{
			name: "at the exact end of week 1: week 2, with its minimum",
			now:  endOf(1), participants: everyone, activities: week1,
			want: &Standing{Week: 2, WeekEndsAt: endOf(2), Categories: []Place{
				{Type: CategoryCumulativeTime, Entry: scoring.Entry{UserID: "a", Rank: 1, Value: 3600}, RankedCount: 2},
				{Type: CategoryCumulativeDistance, Entry: scoring.Entry{UserID: "a", Rank: 1, Value: 5000}, RankedCount: 2},
				{Type: CategoryElimination, Entry: scoring.Entry{UserID: "a", Rank: 1, Value: 5000, Progress: &scoring.Progress{
					Status: scoring.StatusInProgress, MinimumMeters: minimum(7000), DistanceMeters: 0, WeekEndsAt: endOf(2),
				}}, RankedCount: 2},
			}},
		},
		{
			name: "at the exact end of week 2: week 3, not eliminated before 7 am, a minimum that may still rise",
			now:  endOf(2), participants: everyone, activities: append(week1, run("a", 9, 6000), run("b", 9, 7000)),
			want: &Standing{Week: 3, WeekEndsAt: endOf(3), Categories: []Place{
				{Type: CategoryCumulativeTime, Entry: scoring.Entry{UserID: "a", Rank: 1, Value: 7200}, RankedCount: 2},
				{Type: CategoryCumulativeDistance, Entry: scoring.Entry{UserID: "a", Rank: 2, Value: 11000}, RankedCount: 2},
				{Type: CategoryElimination, Entry: scoring.Entry{UserID: "a", Rank: 2, Value: 11000, Progress: &scoring.Progress{
					Status: scoring.StatusInProgress, MinimumMeters: minimum(8000), DistanceMeters: 0, WeekEndsAt: endOf(3),
				}}, RankedCount: 2},
			}},
		},
		{
			name: "at 7 am the day after week 2: its miss judged, week 3 at twice the minimum",
			now:  at(15, 7), participants: everyone, activities: append(week1, run("a", 9, 6000), run("b", 9, 7000)),
			want: &Standing{Week: 3, WeekEndsAt: endOf(3), Categories: []Place{
				{Type: CategoryCumulativeTime, Entry: scoring.Entry{UserID: "a", Rank: 1, Value: 7200}, RankedCount: 2},
				{Type: CategoryCumulativeDistance, Entry: scoring.Entry{UserID: "a", Rank: 2, Value: 11000}, RankedCount: 2},
				{Type: CategoryElimination, Entry: scoring.Entry{UserID: "a", Rank: 2, Value: 11000, Progress: &scoring.Progress{
					Status: scoring.StatusInProgress, MinimumMeters: minimum(14000), WeekEndsAt: endOf(3), DoubleOrNothing: true,
				}}, RankedCount: 2},
			}},
		},
		{
			name: "abandoned: left out", now: at(3, 12), activities: week1,
			participants: []scoring.Participant{{UserID: "a", Abandoned: true}, {UserID: "b"}},
		},
		{
			name: "not a participant: left out", now: at(3, 12), activities: week1,
			participants: []scoring.Participant{{UserID: "b"}},
		},
		{name: "before the start: left out", now: c.StartsAt.Add(-time.Second), participants: everyone, activities: week1},
		{name: "at the end: left out", now: c.EndsAt, participants: everyone, activities: week1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := &fakeRepo{participants: tt.participants, activities: tt.activities}
			// The instant is the caller's, never the service's clock.
			svc := NewService(&fakeChallenges{}, pseudos, repo, clock.NewFake(time.Time{}), 24*time.Hour)
			got, err := svc.Standings(t.Context(), "a", []Challenge{c}, tt.now)
			if err != nil {
				t.Fatal(err)
			}
			st, ok := got["c1"]
			if tt.want == nil {
				if ok {
					t.Fatalf("Standings() = %+v, want c1 left out", st)
				}
				return
			}
			if !ok || !reflect.DeepEqual(st, *tt.want) {
				t.Fatalf("Standings() = %+v, want %+v", st, *tt.want)
			}
		})
	}
}

func TestStandingsReadsEveryChallengeAtOnce(t *testing.T) {
	first := threeWeeks(t)
	second := threeWeeks(t)
	second.ID = "c2"
	gone := threeWeeks(t)
	gone.ID = "c3"
	ended := threeWeeks(t)
	ended.ID, ended.StartsAt, ended.EndsAt = "c4", first.StartsAt.AddDate(0, 0, -21), first.StartsAt
	loc := toronto(t)
	repo := &fakeRepo{
		participants: []scoring.Participant{{UserID: "a"}},
		participantsOf: map[string][]scoring.Participant{
			"c2": {{UserID: "a"}, {UserID: "b"}},
			"c3": {{UserID: "a", Abandoned: true}},
		},
		activitiesOf: map[string][]scoring.Activity{
			"c2": {{UserID: "b", SportCode: "run", StartedAt: time.Date(2026, 6, 2, 7, 0, 0, 0, loc), DurationSeconds: 60, DistanceMeters: meters(1000)}},
		},
	}
	svc := NewService(&fakeChallenges{}, pseudos, repo, clock.NewFake(time.Time{}), 24*time.Hour)

	got, err := svc.Standings(t.Context(), "a", []Challenge{first, second, gone, ended}, time.Date(2026, 6, 3, 12, 0, 0, 0, loc))
	if err != nil {
		t.Fatal(err)
	}
	if repo.calls != 2 || repo.wodsCalls != 0 {
		t.Fatalf("%d reads, %d of the WODs; want 2 whatever the number of challenges, no WOD without a CrossFit one", repo.calls, repo.wodsCalls)
	}
	// Neither the abandoned challenge nor the ended one has its activities read.
	if len(repo.scopes) != 2 || repo.scopes[0].ChallengeID != "c1" || repo.scopes[1].ChallengeID != "c2" {
		t.Fatalf("activities read for %+v, want c1 and c2", repo.scopes)
	}
	if len(got) != 2 {
		t.Fatalf("Standings() = %+v, want c1 and c2", got)
	}
	if p := got["c2"].Categories[0]; p.Entry.Rank != 2 || p.RankedCount != 2 {
		t.Fatalf("c2 time ranking = %+v, want rank 2 of 2", p)
	}
	if p := got["c1"].Categories[0]; p.Entry.Rank != 1 || p.RankedCount != 1 {
		t.Fatalf("c1 time ranking = %+v, want rank 1 of 1", p)
	}
}

func TestStandingsFailures(t *testing.T) {
	boom := errors.New("boom")
	c := threeWeeks(t)
	now := c.StartsAt.Add(time.Hour)
	bad := c
	bad.Timezone = "Nowhere/Else"
	tests := []struct {
		name       string
		challenges []Challenge
		repo       *fakeRepo
		wantCalls  int
	}{
		{name: "unknown time zone: nothing is loaded", challenges: []Challenge{bad}, repo: &fakeRepo{}},
		{name: "storage failure", challenges: []Challenge{c}, repo: &fakeRepo{err: boom}, wantCalls: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := NewService(&fakeChallenges{}, pseudos, tt.repo, clock.NewFake(time.Time{}), time.Hour)
			if _, err := svc.Standings(t.Context(), "a", tt.challenges, now); err == nil {
				t.Fatal("Standings() error = nil, want one")
			}
			if tt.repo.calls != tt.wantCalls {
				t.Fatalf("%d reads, want %d", tt.repo.calls, tt.wantCalls)
			}
		})
	}
}

func TestStandingsWithoutChallengeInItsWeeks(t *testing.T) {
	repo := &fakeRepo{}
	svc := NewService(&fakeChallenges{}, pseudos, repo, clock.NewFake(time.Time{}), time.Hour)
	got, err := svc.Standings(t.Context(), "a", []Challenge{threeWeeks(t)}, time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 || repo.calls != 0 {
		t.Fatalf("Standings() = %+v after %d reads, want nothing read", got, repo.calls)
	}
}

// TestStandingsCrossFit: in a CrossFit challenge, the actor's places are
// those of the leaderboard at the same instant: the WOD in their division and at the scratch, at the scratch alone without a
// division; the WODs read in one more query (README §2.3).
func TestStandingsCrossFit(t *testing.T) {
	c, repo, now := crossFit(t)
	// A WOD of week 2, not locked at now: provisional points.
	repo.workouts = append(repo.workouts, scoring.Workout{
		ID: "w2", Day: scoring.StartOfDay(2026, 6, 9, toronto(t)), Counting: scoring.ScoreReps,
		Results: []scoring.WODResult{{UserID: "a", Reps: 10}, {UserID: "b", Reps: 20}, {UserID: "c", Reps: 5}},
	})
	// e, of the men, has no score: ranked at 0.
	repo.participants = append(repo.participants, scoring.Participant{UserID: "e", Division: scoring.DivisionMen})
	running := threeWeeks(t)
	running.ID = "c2"
	svc := NewService(&fakeChallenges{c: c}, pseudos, repo, clock.NewFake(now), 24*time.Hour)
	board, err := svc.Get(t.Context(), auth.Actor{ID: "a"}, "c1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Standings(t.Context(), "a", []Challenge{c}, now); err != nil || repo.scopes != nil {
		t.Fatalf("a CrossFit challenge alone: %v, activities read for %+v, want none", err, repo.scopes)
	}
	for _, tt := range []struct {
		actor, divisions string
		reads, wods      int
		provisional      bool
	}{
		{"a", "wod:men wod:scratch", 3, 1, true},
		{"b", "wod:women wod:scratch", 3, 1, true},
		{"c", "wod:scratch", 3, 1, true},
		{"e", "wod:men wod:scratch", 3, 1, false},
		{"d", "", 1, 0, false}, // left: neither challenge, nothing more read
	} {
		repo.calls, repo.wodsCalls = 0, 0
		got, err := svc.Standings(t.Context(), tt.actor, []Challenge{c, running}, now)
		if err != nil || repo.calls != tt.reads || repo.wodsCalls != tt.wods {
			t.Fatalf("%s: %v after %d reads, %d of the WODs; want %d, %d", tt.actor, err, repo.calls, repo.wodsCalls, tt.reads, tt.wods)
		}
		// The activities of the running challenge alone.
		if tt.wods > 0 && (len(repo.scopes) != 1 || repo.scopes[0].ChallengeID != "c2") {
			t.Fatalf("%s: activities read for %+v, want c2 alone", tt.actor, repo.scopes)
		}
		var divisions []string
		compared := 0
		for _, p := range got["c1"].Categories {
			divisions = append(divisions, p.Type+":"+p.Division)
			for _, cat := range board.Categories {
				for _, e := range cat.Entries {
					if cat.Type != p.Type || cat.Division != p.Division || e.UserID != tt.actor {
						continue
					}
					compared++
					if p.Type == CategoryWOD && (p.Entry.Provisional == nil || (*p.Entry.Provisional > 0) != tt.provisional) {
						t.Errorf("%s %s: provisional %v, want the points of week 2 (%t)", tt.actor, p.Division, p.Entry.Provisional, tt.provisional)
					}
					if !reflect.DeepEqual(e.Entry, p.Entry) || cat.RankedCount != p.RankedCount {
						t.Errorf("%s %s:%s = %+v of %d, want %+v of %d", tt.actor, p.Type, p.Division, p.Entry, p.RankedCount, e.Entry, cat.RankedCount)
					}
				}
			}
		}
		if s := strings.Join(divisions, " "); s != tt.divisions || compared != len(divisions) {
			t.Errorf("%s places %q (%d in the leaderboard), want %q", tt.actor, s, compared, tt.divisions)
		}
	}
}

// TestResults: the actor's lines of the frozen results of each challenge,
// read for every challenge at once, as Get serves them: a deleted account is
// left out and the participants after it move up, equal ones still sharing a
// rank; a challenge not frozen, or frozen in part, is left out.
func TestResults(t *testing.T) {
	cat := func(types ...string) []Category {
		out := make([]Category, len(types))
		for i, ty := range types {
			out[i] = Category{Type: ty}
		}
		return out
	}
	repo := &fakeRepo{
		snapshotsOf: map[string]map[string]json.RawMessage{
			"done": {
				CategoryCumulativeTime: json.RawMessage(`{"entries":[{"user_id":"gone","rank":1,"value":9000},` +
					`{"user_id":"b","rank":2,"value":5000},{"user_id":"actor","rank":2,"value":5000},{"user_id":"c","rank":0,"abandoned":true}]}`),
				CategoryElimination: json.RawMessage(`{"entries":[{"user_id":"b","rank":1,"value":22000},` +
					`{"user_id":"actor","rank":2,"value":5000,"eliminated_week":2},{"user_id":"c","rank":0,"abandoned":true}]}`),
			},
			// A CrossFit challenge has no best result (README §2.3).
			"crossfit": {
				CategoryWOD: json.RawMessage(`{"rankings":[{"division":"scratch","entries":[{"user_id":"actor","rank":1,"value":25}]}]}`),
			},
			// The elimination snapshot is missing: not all frozen.
			"partial": {
				CategoryCumulativeTime: json.RawMessage(`{"entries":[{"user_id":"actor","rank":1,"value":100}]}`),
			},
		},
		deleted: map[string]bool{"gone": true},
	}
	svc := NewService(&fakeChallenges{}, fakeProfiles{}, repo, clock.NewFake(time.Time{}), 24*time.Hour)
	got, err := svc.Results(t.Context(), "actor", []Challenge{
		{ID: "done", Categories: cat(CategoryCumulativeTime, CategoryElimination)},
		{ID: "crossfit", Categories: cat(CategoryWOD)},
		{ID: "partial", Categories: cat(CategoryCumulativeTime, CategoryElimination)},
		{ID: "pending", Categories: cat(CategoryCumulativeTime)},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]Place{"done": {
		{Type: CategoryCumulativeTime, Entry: scoring.Entry{UserID: "actor", Rank: 1, Value: 5000}, RankedCount: 2},
		{Type: CategoryElimination, Entry: scoring.Entry{
			UserID: "actor", Rank: 2, Value: 5000,
			Progress: &scoring.Progress{Status: scoring.StatusEliminated, EliminatedWeek: 2},
		}, RankedCount: 2},
	}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Results() = %+v, want %+v", got, want)
	}
	if repo.snapshotsOfCalls != 1 || repo.deletedCalls != 1 || !reflect.DeepEqual(repo.snapshotsOfAsked, []string{"done", "crossfit", "partial", "pending"}) {
		t.Fatalf("%d snapshot reads of %v and %d account reads, want one of each for every challenge",
			repo.snapshotsOfCalls, repo.snapshotsOfAsked, repo.deletedCalls)
	}
}

// TestResultsReadsNothingItDoesNotNeed: no challenge, no read; nothing
// frozen, no read of the accounts.
func TestResultsReadsNothingItDoesNotNeed(t *testing.T) {
	repo := &fakeRepo{}
	svc := NewService(&fakeChallenges{}, fakeProfiles{}, repo, clock.NewFake(time.Time{}), 24*time.Hour)
	got, err := svc.Results(t.Context(), "actor", nil)
	if err != nil || len(got) != 0 || repo.snapshotsOfCalls != 0 {
		t.Fatalf("Results(none) = %v, %v after %d reads, want nothing read", got, err, repo.snapshotsOfCalls)
	}
	got, err = svc.Results(t.Context(), "actor", []Challenge{{ID: "pending", Categories: []Category{{Type: CategoryCumulativeTime}}}})
	if err != nil || len(got) != 0 || repo.deletedCalls != 0 {
		t.Fatalf("Results(not frozen) = %v, %v after %d account reads, want none", got, err, repo.deletedCalls)
	}
}

// TestResultsFailures: a failed read, or a snapshot that cannot be decoded,
// fails Results.
func TestResultsFailures(t *testing.T) {
	boom := errors.New("boom")
	cats := []Category{{Type: CategoryCumulativeTime}}
	frozen := map[string]map[string]json.RawMessage{"c1": {CategoryCumulativeTime: json.RawMessage(`{"entries":[]}`)}}
	tests := []struct {
		name string
		repo *fakeRepo
	}{
		{"snapshots", &fakeRepo{snapshotsErr: boom}},
		{"accounts", &fakeRepo{snapshotsOf: frozen, deletedErr: boom}},
		{"payload", &fakeRepo{snapshotsOf: map[string]map[string]json.RawMessage{"c1": {CategoryCumulativeTime: json.RawMessage(`[`)}}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := NewService(&fakeChallenges{}, fakeProfiles{}, tt.repo, clock.NewFake(time.Time{}), 24*time.Hour)
			if _, err := svc.Results(t.Context(), "actor", []Challenge{{ID: "c1", Categories: cats}}); err == nil {
				t.Fatal("Results() succeeded, want an error")
			}
		})
	}
}

// crossFit is twoWeeks with the categories of a CrossFit challenge, at June
// 10, noon (week 1 locked), and its fakes: the WOD of June 2 is for time,
// scored by a and d (men), b (women) and c (no division); d abandoned
// on June 9, after week 1 locked.
func crossFit(t *testing.T) (Challenge, *fakeRepo, time.Time) {
	t.Helper()
	c := twoWeeks(t)
	c.Categories = []Category{{Type: CategoryWOD}}
	loc := toronto(t)
	left := time.Date(2026, 6, 9, 12, 0, 0, 0, loc)
	timed := func(user string, seconds int) scoring.WODResult {
		return scoring.WODResult{UserID: user, Rx: true, TimeSeconds: seconds}
	}
	return c, &fakeRepo{
		participants: []scoring.Participant{
			{UserID: "a", Division: scoring.DivisionMen},
			{UserID: "b", Division: scoring.DivisionWomen},
			{UserID: "c"},
			{UserID: "d", Division: scoring.DivisionMen, Abandoned: true, AbandonedAt: &left},
		},
		workouts: []scoring.Workout{{
			ID: "w1", Day: scoring.StartOfDay(2026, 6, 2, loc), Counting: scoring.ScoreTime,
			Results: []scoring.WODResult{timed("a", 300), timed("b", 200), timed("c", 250), timed("d", 100)},
		}},
	}, time.Date(2026, 6, 10, 12, 0, 0, 0, loc).UTC()
}

// TestWODChallenge: the WOD category of a CrossFit challenge has its three
// rankings, computed by scoring.WOD from the WODs read in one more query,
// with the division of each participation (README §2.3).
func TestWODChallenge(t *testing.T) {
	c, repo, now := crossFit(t)
	svc := NewService(&fakeChallenges{c: c}, pseudos, repo, clock.NewFake(now), 24*time.Hour)
	got, err := svc.Get(t.Context(), auth.Actor{ID: "a"}, "c1")
	if err != nil {
		t.Fatal(err)
	}
	if repo.calls != 2 || repo.wodsCalls != 1 || repo.scopes != nil {
		t.Fatalf("%d reads, %d of the WODs; want the participants and the WODs, no activity", repo.calls, repo.wodsCalls)
	}
	w := scoring.Window{Start: c.StartsAt, End: c.EndsAt, Location: toronto(t), Now: now}
	want := scoring.WOD{Workouts: repo.workouts}.Score(w, repo.participants)
	divisions := []string{scoring.DivisionMen, scoring.DivisionWomen, scoring.RankingScratch}
	if len(got.Categories) != len(divisions) {
		t.Fatalf("%d categories, want the %d rankings of the WOD", len(got.Categories), len(divisions))
	}
	users := map[string][]string{}
	for i, d := range divisions {
		cat := got.Categories[i]
		lines := make([]scoring.Entry, len(cat.Entries))
		for j, e := range cat.Entries {
			lines[j] = e.Entry
			users[d] = append(users[d], e.UserID)
			if !reflect.DeepEqual(e.Name, pseudos.names[e.UserID]) {
				t.Errorf("%s: name of %s = %+v", d, e.UserID, e.Name)
			}
		}
		if cat.Type != CategoryWOD || cat.Division != d || !reflect.DeepEqual(lines, want[d]) || cat.RankedCount != rankedCount(want[d]) {
			t.Errorf("ranking %d = %+v; want the %s one, %+v", i, cat, d, want[d])
		}
	}
	// c, without a division, is in the scratch only; d, abandoned, is listed.
	wantUsers := map[string][]string{scoring.DivisionMen: {"a", "d"}, scoring.DivisionWomen: {"b"}, scoring.RankingScratch: {"b", "c", "a", "d"}}
	if !reflect.DeepEqual(users, wantUsers) || got.Categories[2].Entries[0].Value == 0 {
		t.Errorf("rankings %v, want %v, with points", users, wantUsers)
	}

	// A challenge without a WOD category does not read them.
	other := &fakeRepo{}
	if _, err := NewService(&fakeChallenges{c: twoWeeks(t)}, pseudos, other, clock.NewFake(now), 24*time.Hour).Get(t.Context(), auth.Actor{ID: "a"}, "c1"); err != nil || other.wodsCalls != 0 {
		t.Errorf("Get() without a WOD category: %v, %d reads of the WODs", err, other.wodsCalls)
	}
}

// TestFrozenCrossFit: once frozen, a CrossFit challenge serves its three WOD
// rankings as stored; an account deleted since
// is left out and the others move up, their points unchanged (README §2.2).
func TestFrozenCrossFit(t *testing.T) {
	c := twoWeeks(t)
	c.Categories = []Category{{Type: CategoryWOD}}
	line := func(user string, rank, value int) string {
		// In week 1, the points of WOD w1, at its frozen rank.
		return fmt.Sprintf(`{"user_id":%q,"rank":%d,"value":%d,"wod_weeks":[{"week":1,"points":%[3]d,"wods":[`+
			`{"wod_id":"w1","rank":%[2]d,"points":%[3]d,"result":{"rx":true,"time_seconds":%d}}]}]}`, user, rank, value, 1000-value)
	}
	snapshots := map[string]json.RawMessage{
		CategoryWOD: json.RawMessage(`{"rankings":[{"division":"men","entries":[]},` +
			`{"division":"women","entries":[` + line("gone", 1, 25) + `,` + line("actor", 2, 18) + `]},` +
			`{"division":"scratch","entries":[` + line("gone", 1, 25) + `,` + line("b", 2, 18) + `,` + line("actor", 2, 18) + `]}]}`),
	}
	repo := &fakeRepo{snapshots: snapshots, deleted: map[string]bool{"gone": true}}
	svc := NewService(&fakeChallenges{c: c}, pseudos, repo, clock.NewFake(c.EndsAt.AddDate(0, 1, 0)), time.Hour)

	board, err := svc.Get(t.Context(), auth.Actor{ID: "actor"}, "c1")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, cat := range board.Categories {
		for _, e := range cat.Entries {
			got = append(got, fmt.Sprintf("%s/%s:%s#%d=%d", cat.Type, cat.Division, e.UserID, e.Rank, e.Value))
		}
	}
	want := []string{"wod/women:actor#1=18", "wod/scratch:b#1=18", "wod/scratch:actor#1=18"}
	if !reflect.DeepEqual(got, want) || len(board.Categories) != 3 || repo.calls != 0 {
		t.Fatalf("Get() = %v in %d rankings, %d activity reads; want %v in 3, none", got, len(board.Categories), repo.calls, want)
	}
	// The week, as frozen: b and actor tie once gone is left out.
	week, err := svc.Page(t.Context(), auth.Actor{ID: "actor"}, "c1", PageRequest{Category: CategoryWOD, Division: scoring.RankingScratch, Week: 1})
	if err != nil || week.Week == nil || !week.Week.Locked || len(week.Categories[0].Entries) != 2 || week.Categories[0].Entries[1].Rank != 1 || week.Categories[0].Entries[1].Value != 18 {
		t.Fatalf("week 1 at scratch = %+v, %v; want b and actor first with 18, locked", week, err)
	}
	_, err = svc.Page(t.Context(), auth.Actor{ID: "actor"}, "c1", PageRequest{Category: CategoryWOD, Week: 3})
	if e := (*apperr.Error)(nil); !errors.As(err, &e) || e.Code != apperr.CodeValidationFailed || e.Params[apperr.FieldsParam] != "week" {
		t.Fatalf("frozen week 3 of a 2-week challenge: %v, want 400 validation_failed on week", err)
	}
	// A WOD frozen without its rankings is computed rather than lost.
	empty := map[string]json.RawMessage{CategoryWOD: json.RawMessage(`{"rankings":[]}`)}
	if _, ok, err := decodeFrozen(c.Categories, empty); ok || err != nil {
		t.Fatalf("decodeFrozen() of a WOD without rankings = %v, %v; want not frozen", ok, err)
	}
}
