package leaderboard

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/platform/auth"
	"github.com/damchi/sport-challenge-api/internal/platform/clock"
	"github.com/damchi/sport-challenge-api/internal/scoring"
)

// TestWeekPage: a week of the WOD category ranks its participants by the
// points of the week, men, women and scratch, from the leaderboard kept;
// a week not locked yet is provisional (README §2.3).
func TestWeekPage(t *testing.T) {
	c, repo, now := crossFit(t)
	loc := toronto(t)
	// e, of the men, scores nothing: ranked at 0. d left after the lock of
	// week 1: in week 1, out of week 2.
	repo.participants = append(repo.participants, scoring.Participant{UserID: "e", Division: scoring.DivisionMen})
	repo.workouts = append(repo.workouts, scoring.Workout{ID: "w2", Day: scoring.StartOfDay(2026, 6, 9, loc), Parts: []scoring.WODPart{
		{ID: "p2", ScoreType: scoring.ScoreReps, Scores: []scoring.PartScore{{UserID: "a", Reps: 10}, {UserID: "b", Reps: 20}, {UserID: "c", Reps: 5}}},
	}})
	svc := NewService(&fakeChallenges{c: c}, pseudos, repo, clock.NewFake(now), 24*time.Hour)
	if _, err := svc.Get(t.Context(), auth.Actor{ID: "a"}, "c1"); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name   string
		week   int
		locked bool
		want   []string
	}{
		{"week 1, locked", 1, true, []string{"men d:1:25:- a:2:18:- e:3:0:-", "women b:1:25:-", "scratch d:1:25:- b:2:18:- c:3:15:- a:4:12:- e:5:0:-"}},
		{"week 2, provisional, without d", 2, false, []string{"men a:1:25:- e:2:0:-", "women b:1:25:-", "scratch b:1:25:- a:2:18:- c:3:15:- e:4:0:-"}},
	} {
		got, err := svc.Page(t.Context(), auth.Actor{ID: "a"}, "c1", PageRequest{Category: CategoryWOD, Week: tt.week})
		if err != nil {
			t.Fatalf("%s: %v", tt.name, err)
		}
		if got.Week == nil || *got.Week != (PageWeek{Number: tt.week, Locked: tt.locked}) || len(got.Categories) != len(tt.want) {
			t.Fatalf("%s: week %+v, %d rankings", tt.name, got.Week, len(got.Categories))
		}
		for i, cat := range got.Categories {
			line := cat.Division + " " + partLines(cat.Entries)
			if len(cat.Entries) > 0 && cat.Entries[0].Abandoned { // d left after the lock of week 1: unmarked
				t.Errorf("%s: ranking %d marks %s abandoned", tt.name, i, cat.Entries[0].UserID)
			}
			if cat.Type != CategoryWOD || line != tt.want[i] || cat.RankedCount != len(cat.Entries) || (cat.Me == nil) != (cat.Division == scoring.DivisionWomen) {
				t.Errorf("%s: ranking %d = %q (%d ranked, me %+v), want %q", tt.name, i, line, cat.RankedCount, cat.Me, tt.want[i])
			}
		}
	}
	if repo.calls != 3 {
		t.Errorf("%d reads; want the leaderboard kept", repo.calls)
	}

	// Pages: the cursor carries the week.
	first, err := svc.Page(t.Context(), auth.Actor{ID: "a"}, "c1", PageRequest{Category: CategoryWOD, Division: scoring.RankingScratch, Week: 1, Limit: 1})
	if err != nil || len(first.Categories) != 1 || partLines(first.Categories[0].Entries) != "a:4:12:-" || first.Categories[0].Next == nil || first.Categories[0].Next.Week != 1 {
		t.Fatalf("first page %+v, %v", first, err)
	}
	next, err := svc.Page(t.Context(), auth.Actor{ID: "a"}, "c1", PageRequest{Category: CategoryWOD, Division: scoring.RankingScratch, Week: 1, Limit: 1, After: first.Categories[0].Next})
	if err != nil || partLines(next.Categories[0].Entries) != "e:5:0:-" || next.Categories[0].Next != nil {
		t.Fatalf("next page %+v, %v", next, err)
	}
	if general, err := svc.Page(t.Context(), auth.Actor{ID: "a"}, "c1", PageRequest{}); err != nil || general.Week != nil {
		t.Errorf("leaderboard: week %+v, %v; want none", general.Week, err)
	}
}

func TestWeekPageRefusals(t *testing.T) {
	c, repo, now := crossFit(t)
	svc := NewService(&fakeChallenges{c: c}, pseudos, repo, clock.NewFake(now), 24*time.Hour)
	early := NewService(&fakeChallenges{c: c}, pseudos, repo, clock.NewFake(time.Date(2026, 6, 7, 12, 0, 0, 0, toronto(t))), 24*time.Hour)
	notCrossFit := NewService(&fakeChallenges{c: twoWeeks(t)}, pseudos, &fakeRepo{}, clock.NewFake(now), 24*time.Hour)
	invisible := NewService(&fakeChallenges{err: apperr.New(apperr.CodeChallengeNotFound, nil)}, pseudos, &fakeRepo{}, clock.NewFake(now), 24*time.Hour)
	week2 := &Position{Category: CategoryWOD, Week: 2, Offset: 1, Version: "x"}
	general := &Position{Category: CategoryWOD, Offset: 1, Version: "x"}
	for _, tt := range []struct {
		name, fields string
		svc          *Service
		req          PageRequest
		code         apperr.Code
	}{
		{"a week without a category", "week", svc, PageRequest{Week: 1}, apperr.CodeValidationFailed},
		{"a week of another category", "week", svc, PageRequest{Category: CategoryAttendance, Week: 1}, apperr.CodeValidationFailed},
		{"a negative week", "week", svc, PageRequest{Category: CategoryWOD, Week: -1}, apperr.CodeValidationFailed},
		{"a week after the challenge", "week", svc, PageRequest{Category: CategoryWOD, Week: 3}, apperr.CodeValidationFailed},
		{"a week not started", "week", early, PageRequest{Category: CategoryWOD, Week: 2}, apperr.CodeValidationFailed},
		{"a challenge without a WOD", "category", notCrossFit, PageRequest{Category: CategoryWOD, Week: 1}, apperr.CodeValidationFailed},
		{"a challenge the actor may not read", "", invisible, PageRequest{Category: CategoryWOD, Week: 1}, apperr.CodeChallengeNotFound},
		{"a cursor of another week", "cursor", svc, PageRequest{Category: CategoryWOD, Week: 1, Limit: 1, After: week2}, apperr.CodeValidationFailed},
		{"a cursor of the general ranking", "cursor", svc, PageRequest{Category: CategoryWOD, Week: 1, Limit: 1, After: general}, apperr.CodeValidationFailed},
		{"a cursor of a week for the general ranking", "cursor", svc, PageRequest{Category: CategoryWOD, Limit: 1, After: week2}, apperr.CodeValidationFailed},
	} {
		if _, err := tt.svc.Page(t.Context(), auth.Actor{ID: "a"}, "c1", tt.req); !isCode(err, tt.code, tt.fields) {
			t.Errorf("%s: err = %v, want %s %s", tt.name, err, tt.code, tt.fields)
		}
	}
}

// categoryWeeks is challenge twoWeeks at noon on June 10, 2026 (week 2 in
// progress, week 1 locked), with a and b running in both weeks.
func categoryWeeks(t *testing.T) (Challenge, *fakeRepo, time.Time) {
	t.Helper()
	loc := toronto(t)
	run := func(user string, day, distance, seconds int) scoring.Activity {
		return scoring.Activity{UserID: user, SportCode: "run", StartedAt: time.Date(2026, 6, day, 7, 0, 0, 0, loc).UTC(), DurationSeconds: seconds, DistanceMeters: meters(distance)}
	}
	return twoWeeks(t), &fakeRepo{
		participants: []scoring.Participant{{UserID: "a"}, {UserID: "b"}},
		activities:   []scoring.Activity{run("a", 2, 3000, 1000), run("b", 3, 5000, 2000), run("a", 9, 6000, 1500), run("b", 10, 4000, 1200)},
	}, time.Date(2026, 6, 10, 12, 0, 0, 0, loc).UTC()
}

// TestCategoryWeekPage: a week of a category ranks its participants by the
// result of the week, the value of its weekly podium (README §2.3), from the
// leaderboard kept; a week not locked yet is provisional.
func TestCategoryWeekPage(t *testing.T) {
	challenge, repo, now := categoryWeeks(t)
	svc := NewService(&fakeChallenges{c: challenge}, pseudos, repo, clock.NewFake(now), 24*time.Hour)
	if _, err := svc.Get(t.Context(), auth.Actor{ID: "a"}, "c1"); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name, category string
		week           int
		locked         bool
		want           string
	}{
		{"time, week 1 locked", CategoryCumulativeTime, 1, true, "b:1:2000:- a:2:1000:-"},
		{"time, week 2 provisional", CategoryCumulativeTime, 2, false, "a:1:1500:- b:2:1200:-"},
		{"distance of the week", CategoryCumulativeDistance, 2, false, "a:1:6000:- b:2:4000:-"},
		{"elimination, base week: nobody ranked", CategoryElimination, 1, true, ""},
		{"elimination, progress of the week", CategoryElimination, 2, false, "a:1:3000:- b:2:-1000:-"},
	} {
		got, err := svc.Page(t.Context(), auth.Actor{ID: "a"}, "c1", PageRequest{Category: tt.category, Week: tt.week})
		if err != nil {
			t.Fatalf("%s: %v", tt.name, err)
		}
		if got.Week == nil || *got.Week != (PageWeek{Number: tt.week, Locked: tt.locked}) || got.Overall != nil || len(got.Categories) != 1 {
			t.Fatalf("%s: week %+v, overall %+v, %d rankings", tt.name, got.Week, got.Overall, len(got.Categories))
		}
		cat := got.Categories[0]
		if cat.Type != tt.category || partLines(cat.Entries) != tt.want || cat.RankedCount != len(cat.Entries) || (cat.Me == nil) != (tt.want == "") {
			t.Errorf("%s: %s %q (%d ranked, me %+v), want %q", tt.name, cat.Type, partLines(cat.Entries), cat.RankedCount, cat.Me, tt.want)
		}
	}
	if repo.calls != 2 {
		t.Errorf("%d reads; want the leaderboard kept", repo.calls)
	}

	// The podium keeps a value above 0; the cursor carries the week.
	first, err := svc.Page(t.Context(), auth.Actor{ID: "b"}, "c1", PageRequest{Category: CategoryElimination, Week: 2, Limit: 1})
	if err != nil || partLines(first.Categories[0].Podium) != "a:1:3000:-" || partLines(first.Categories[0].Entries) != "b:2:-1000:-" || first.Categories[0].Next != nil {
		t.Fatalf("elimination page %+v, %v", first, err)
	}
	time1, err := svc.Page(t.Context(), auth.Actor{ID: "b"}, "c1", PageRequest{Category: CategoryCumulativeTime, Week: 1, Limit: 1})
	if err != nil || len(time1.Categories[0].Podium) != 2 || time1.Categories[0].Next != nil {
		t.Fatalf("time page %+v, %v", time1, err)
	}
}

// TestCategoryWeekPageOnceFrozen: once the results are frozen, a week is
// still ranked from the activities, with the participants still there: a
// deleted account is left out and the others move up (README §2.3).
func TestCategoryWeekPageOnceFrozen(t *testing.T) {
	challenge, repo, _ := categoryWeeks(t)
	repo.snapshots = map[string]json.RawMessage{
		CategoryCumulativeTime:     json.RawMessage(`{"entries":[{"user_id":"b","rank":1,"value":3200},{"user_id":"a","rank":2,"value":2500}]}`),
		CategoryCumulativeDistance: json.RawMessage(`{"entries":[{"user_id":"a","rank":1,"value":9000},{"user_id":"b","rank":2,"value":9000}]}`),
		CategoryElimination:        json.RawMessage(`{"entries":[]}`),
	}
	// b's account was deleted: their participation and activities are gone.
	repo.participants = repo.participants[:1]
	repo.activities = []scoring.Activity{repo.activities[0], repo.activities[2]}
	svc := NewService(&fakeChallenges{c: challenge}, pseudos, repo, clock.NewFake(challenge.EndsAt.Add(24*time.Hour)), 24*time.Hour)
	got, err := svc.Page(t.Context(), auth.Actor{ID: "a"}, "c1", PageRequest{Category: CategoryCumulativeTime, Week: 1})
	if err != nil || got.Week == nil || !got.Week.Locked || partLines(got.Categories[0].Entries) != "a:1:1000:-" {
		t.Fatalf("frozen week 1 %+v, %v; want a first, from the activities", got, err)
	}
}

// TestCategoryWeekPageAfterLeaving: one who left once week 1 was locked is
// ranked in it, unmarked, equal values sharing the rank, and out of week 2
// (README §2.3).
func TestCategoryWeekPageAfterLeaving(t *testing.T) {
	challenge, repo, now := categoryWeeks(t)
	loc := toronto(t)
	left := time.Date(2026, 6, 8, 8, 0, 0, 0, loc)
	repo.participants = append(repo.participants, scoring.Participant{UserID: "q", Abandoned: true, AbandonedAt: &left})
	repo.activities = append(repo.activities, scoring.Activity{UserID: "q", SportCode: "run", StartedAt: time.Date(2026, 6, 4, 7, 0, 0, 0, loc).UTC(), DurationSeconds: 1000, DistanceMeters: meters(1000)})
	svc := NewService(&fakeChallenges{c: challenge}, pseudos, repo, clock.NewFake(now), 24*time.Hour)
	for _, tt := range []struct {
		week int
		want string
	}{
		{1, "b:1:2000:- a:2:1000:- q:2:1000:-"},
		{2, "a:1:1500:- b:2:1200:-"},
	} {
		got, err := svc.Page(t.Context(), auth.Actor{ID: "a"}, "c1", PageRequest{Category: CategoryCumulativeTime, Week: tt.week})
		if err != nil {
			t.Fatalf("week %d: %v", tt.week, err)
		}
		entries := got.Categories[0].Entries
		if partLines(entries) != tt.want || slices.ContainsFunc(entries, func(line Ranked) bool { return line.Abandoned }) {
			t.Errorf("week %d = %q (%+v), want %q, nobody marked abandoned", tt.week, partLines(entries), entries, tt.want)
		}
	}
}

func TestCategoryWeekPageRefusals(t *testing.T) {
	challenge, repo, now := categoryWeeks(t)
	svc := NewService(&fakeChallenges{c: challenge}, pseudos, repo, clock.NewFake(now), 24*time.Hour)
	early := NewService(&fakeChallenges{c: challenge}, pseudos, repo, clock.NewFake(time.Date(2026, 6, 7, 12, 0, 0, 0, toronto(t))), 24*time.Hour)
	before := NewService(&fakeChallenges{c: challenge}, pseudos, repo, clock.NewFake(challenge.StartsAt.Add(-time.Hour)), 24*time.Hour)
	unread := &fakeRepo{}
	invisible := NewService(&fakeChallenges{err: apperr.New(apperr.CodeChallengeNotFound, nil)}, pseudos, unread, clock.NewFake(now), 24*time.Hour)
	week2 := &Position{Category: CategoryCumulativeTime, Week: 2, Offset: 1, Version: "x"}
	for _, tt := range []struct {
		name, fields string
		svc          *Service
		req          PageRequest
		code         apperr.Code
	}{
		{"a week without a category", "week", svc, PageRequest{Week: 1}, apperr.CodeValidationFailed},
		{"a week of the overall ranking", "week", svc, PageRequest{Category: CategoryOverall, Week: 1}, apperr.CodeValidationFailed},
		{"a week after the challenge", "week", svc, PageRequest{Category: CategoryCumulativeTime, Week: 3}, apperr.CodeValidationFailed},
		{"a week not started", "week", early, PageRequest{Category: CategoryCumulativeTime, Week: 2}, apperr.CodeValidationFailed},
		{"a challenge not started", "week", before, PageRequest{Category: CategoryCumulativeTime, Week: 1}, apperr.CodeValidationFailed},
		{"a category not in the challenge", "category", svc, PageRequest{Category: CategoryPoints, Week: 1}, apperr.CodeValidationFailed},
		{"a challenge the actor may not read", "", invisible, PageRequest{Category: CategoryCumulativeTime, Week: 1}, apperr.CodeChallengeNotFound},
		{"a cursor of another week", "cursor", svc, PageRequest{Category: CategoryCumulativeTime, Week: 1, Limit: 1, After: week2}, apperr.CodeValidationFailed},
	} {
		if _, err := tt.svc.Page(t.Context(), auth.Actor{ID: "a"}, "c1", tt.req); !isCode(err, tt.code, tt.fields) {
			t.Errorf("%s: err = %v, want %s %s", tt.name, err, tt.code, tt.fields)
		}
	}
	if unread.calls != 0 {
		t.Errorf("%d reads for a challenge the actor may not read; want none", unread.calls)
	}
}
