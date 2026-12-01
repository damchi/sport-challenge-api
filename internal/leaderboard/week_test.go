package leaderboard

import (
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
