package leaderboard

import (
	"encoding/json"
	"fmt"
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
			if got := overallOf(test.categories, nil, true); (got == nil) != test.wantNil {
				t.Errorf("overallOf(%v) = %v, want nil: %v", test.categories, got, test.wantNil)
			}
		})
	}
}

// TestGetOverallWeeklyMedals: live, the overall ranking counts the medals of
// each week started, and the final ones once the challenge is over; a
// participant who left keeps the medals of the weeks locked before they left,
// without rank nor podium place (README §2.3, §2.6).
func TestGetOverallWeeklyMedals(t *testing.T) {
	challenge := twoWeeks(t)
	challenge.Categories = challenge.Categories[:1]
	loc := toronto(t)
	at := func(day, hour int) time.Time { return time.Date(2026, 6, day, hour, 0, 0, 0, loc).UTC() }
	ride := func(user string, started time.Time, seconds int) scoring.Activity {
		return scoring.Activity{UserID: user, SportCode: "ride", StartedAt: started, DurationSeconds: seconds}
	}
	activities := []scoring.Activity{ride("q", at(2, 7), 5000), ride("a", at(2, 7), 3000), ride("b", at(3, 7), 1000), ride("b", at(9, 7), 4000), ride("a", at(10, 7), 2000)}
	// lines shows each line: rank, golds/silvers/bronzes, abandoned, and its
	// medals as week:place (week 0 for a final one).
	lines := func(ranked []Ranked) []string {
		out := make([]string, len(ranked))
		for index, line := range ranked {
			out[index] = fmt.Sprintf("%s %d %d/%d/%d %v", line.UserID, line.Rank, line.Medals.Gold, line.Medals.Silver, line.Medals.Bronze, line.Abandoned)
			for _, medal := range line.Medals.Won {
				out[index] += fmt.Sprintf(" %d:%d", medal.Week, medal.Place)
			}
		}
		return out
	}
	tests := []struct {
		name   string
		now    time.Time
		left   time.Time // when q left; zero: still in
		podium []string
		rest   []string
	}{
		{name: "week 1 running: its medals live", now: at(4, 12), podium: []string{"q 1 1/0/0 false 1:1", "a 2 0/1/0 false 1:2", "b 3 0/0/1 false 1:3"}, rest: []string{}},
		{
			name: "q left before the lock of week 1: no medal, the others move up", now: challenge.EndsAt.Add(-time.Second), left: at(8, 6),
			podium: []string{"a 1 1/1/0 false 1:1 2:2", "b 1 1/1/0 false 2:1 1:2"}, rest: []string{"q 0 0/0/0 true"},
		},
		{
			name: "q left after it: keeps the gold of week 1, off the podium", now: challenge.EndsAt.Add(-time.Second), left: at(8, 8),
			podium: []string{"b 1 1/0/1 false 2:1 1:3", "a 2 0/2/0 false 1:2 2:2"}, rest: []string{"q 0 1/0/0 true 1:1"},
		},
		{
			name: "once over: the final medals too", now: challenge.EndsAt, left: at(8, 8),
			podium: []string{"b 1 2/0/1 false 2:1 0:1 1:3", "a 2 1/2/0 false 0:1 1:2 2:2"}, rest: []string{"q 0 1/0/0 true 1:1"},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			quitter := scoring.Participant{UserID: "q"}
			if !test.left.IsZero() {
				quitter.Abandoned, quitter.AbandonedAt = true, &test.left
			}
			repo := &fakeRepo{participants: []scoring.Participant{{UserID: "a"}, {UserID: "b"}, quitter}, activities: activities}
			service := NewService(&fakeChallenges{c: challenge}, pseudos, repo, clock.NewFake(test.now), time.Hour)
			got, err := service.Page(t.Context(), auth.Actor{ID: "a"}, "c1", PageRequest{Category: CategoryOverall, Limit: 10})
			if err != nil {
				t.Fatal(err)
			}
			if podium, rest := lines(got.Overall.Podium), lines(got.Overall.Entries); !reflect.DeepEqual(podium, test.podium) || !reflect.DeepEqual(rest, test.rest) {
				t.Fatalf("podium %v then %v, want %v then %v", podium, rest, test.podium, test.rest)
			}
		})
	}
}
