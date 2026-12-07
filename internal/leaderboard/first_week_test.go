package leaderboard

import (
	"reflect"
	"testing"
	"time"

	"github.com/damchi/sport-challenge-api/internal/platform/auth"
	"github.com/damchi/sport-challenge-api/internal/platform/clock"
	"github.com/damchi/sport-challenge-api/internal/scoring"
)

// TestGetFirstWeekOfTheElimination: in week 1, the ranking gives the minimum
// frozen on the challenge and the live status to a participant there at the
// start, nothing to one who joined after it, nor in a challenge whose week 1
// is not judged (README §2.3, SC-API-447).
func TestGetFirstWeekOfTheElimination(t *testing.T) {
	loc := toronto(t)
	weekEnd := time.Date(2026, 6, 8, 0, 0, 0, 0, loc).UTC()
	run := scoring.Activity{
		UserID: "a", SportCode: "run", StartedAt: time.Date(2026, 6, 2, 7, 0, 0, 0, loc).UTC(), DurationSeconds: 600, DistanceMeters: meters(1000),
	}
	reached := &scoring.Progress{Status: scoring.StatusReached, MinimumMeters: meters(1000), DistanceMeters: 1000, WeekEndsAt: weekEnd}
	noMinimum := func(distance int) *scoring.Progress {
		return &scoring.Progress{DistanceMeters: distance, WeekEndsAt: weekEnd}
	}

	tests := []struct {
		name    string
		minimum int
		now     time.Time
		// wantA and wantB are the progress of a, there at the start with
		// 1 km, and of b, who joined a second after the start, without a run.
		wantA, wantB *scoring.Progress
	}{
		{name: "judged, more than 24 hours left", minimum: 1000, now: weekEnd.Add(-25 * time.Hour), wantA: reached, wantB: noMinimum(0)},
		{name: "former rule", now: weekEnd.Add(-25 * time.Hour), wantA: noMinimum(1000), wantB: noMinimum(0)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			challenge := twoWeeks(t)
			challenge.Categories = []Category{{Type: CategoryElimination, Sport: "run", StepMeters: 2000, FirstWeekMinMeters: tt.minimum}}
			repo := &fakeRepo{
				participants: []scoring.Participant{{UserID: "a", JoinedAt: challenge.StartsAt}, {UserID: "b", JoinedAt: challenge.StartsAt.Add(time.Second)}},
				activities:   []scoring.Activity{run},
			}
			svc := NewService(&fakeChallenges{c: challenge}, pseudos, repo, clock.NewFake(tt.now), 24*time.Hour)
			got, err := svc.Get(t.Context(), auth.Actor{ID: "actor"}, "c1")
			if err != nil {
				t.Fatal(err)
			}
			entries := got.Categories[0].Entries
			if !reflect.DeepEqual(entries[0].Progress, tt.wantA) || !reflect.DeepEqual(entries[1].Progress, tt.wantB) {
				t.Fatalf("progress of a = %+v, of b = %+v; want %+v and %+v", entries[0].Progress, entries[1].Progress, tt.wantA, tt.wantB)
			}
		})
	}
}
