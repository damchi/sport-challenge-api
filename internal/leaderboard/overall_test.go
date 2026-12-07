package leaderboard

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/damchi/sport-challenge-api/internal/platform/auth"
	"github.com/damchi/sport-challenge-api/internal/platform/clock"
	"github.com/damchi/sport-challenge-api/internal/scoring"
)

// TestGetOverallWithoutDeletedAccounts: an account deleted after the freeze
// is not in the overall ranking and keeps no medal; the others move up in the
// categories first, and take the medals of the ranks they are given again.
func TestGetOverallWithoutDeletedAccounts(t *testing.T) {
	challenge := twoWeeks(t)
	// d, deleted, was first of the time, tied first of the distance and
	// second of the elimination; e, deleted, had abandoned.
	repo := &fakeRepo{snapshots: map[string]json.RawMessage{
		CategoryCumulativeTime: json.RawMessage(`{"entries":[{"user_id":"d","rank":1,"value":10000},` +
			`{"user_id":"a","rank":2,"value":9000},{"user_id":"b","rank":2,"value":9000},{"user_id":"e","rank":0,"value":0,"abandoned":true}]}`),
		CategoryCumulativeDistance: json.RawMessage(`{"entries":[{"user_id":"a","rank":1,"value":28000},` +
			`{"user_id":"d","rank":1,"value":28000},{"user_id":"b","rank":3,"value":5000}]}`),
		CategoryElimination: json.RawMessage(`{"entries":[{"user_id":"a","rank":1,"value":22000},` +
			`{"user_id":"d","rank":2,"value":9000,"eliminated_week":2},{"user_id":"b","rank":3,"value":5000,"eliminated_week":1}]}`),
	}, deleted: map[string]bool{"d": true, "e": true}}
	service := NewService(&fakeChallenges{c: challenge}, pseudos, repo, clock.NewFake(challenge.EndsAt), time.Hour)

	got, err := service.Get(t.Context(), auth.Actor{ID: "actor"}, "c1")
	if err != nil {
		t.Fatal(err)
	}
	want := []OverallRanked{
		{OverallEntry: scoring.OverallEntry{UserID: "a", Rank: 1, Gold: 3, Medals: []scoring.Medal{{Category: 0, Place: 1}, {Category: 1, Place: 1}, {Category: 2, Place: 1}}}, Name: annName},
		{OverallEntry: scoring.OverallEntry{UserID: "b", Rank: 2, Gold: 1, Silver: 2, Medals: []scoring.Medal{{Category: 0, Place: 1}, {Category: 1, Place: 2}, {Category: 2, Place: 2}}}, Name: bobName},
	}
	if !reflect.DeepEqual(got.Overall, want) {
		t.Fatalf("Overall = %+v, want %+v", got.Overall, want)
	}
	if repo.calls != 0 {
		t.Fatalf("activities read %d times, want the snapshots alone", repo.calls)
	}
}

// TestGetOverallCrossFit: a CrossFit challenge has no overall ranking
// (README §2.3).
func TestGetOverallCrossFit(t *testing.T) {
	challenge, repo, now := crossFit(t)
	service := NewService(&fakeChallenges{c: challenge}, pseudos, repo, clock.NewFake(now), 24*time.Hour)
	got, err := service.Get(t.Context(), auth.Actor{ID: "a"}, "c1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Overall != nil {
		t.Fatalf("Overall = %+v, want none in a CrossFit challenge", got.Overall)
	}
}

func TestOverallOfPresence(t *testing.T) {
	tests := []struct {
		name       string
		categories []CategoryRanking
		wantNil    bool
	}{
		{name: "no category: empty, not nil", categories: nil, wantNil: false},
		{name: "a category without entries: empty, not nil", categories: []CategoryRanking{{Type: CategoryElimination}}, wantNil: false},
		{name: "CrossFit attendance: nil", categories: []CategoryRanking{{Type: CategoryAttendance}}, wantNil: true},
		{name: "CrossFit WOD among others: nil", categories: []CategoryRanking{{Type: CategoryElimination}, {Type: CategoryWOD}}, wantNil: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := overallOf(test.categories); (got == nil) != test.wantNil {
				t.Errorf("overallOf(%v) = %v, want nil: %v", test.categories, got, test.wantNil)
			}
		})
	}
}
