package leaderboard

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/damchi/sport-challenge-api/internal/platform/auth"
	"github.com/damchi/sport-challenge-api/internal/platform/clock"
	"github.com/damchi/sport-challenge-api/internal/scoring"
)

// TestGetOverallWithoutDeletedAccounts: an account deleted after the freeze
// is not in the overall ranking and keeps no medal; the others move up in the
// categories first, and take the medals of the ranks they are given again,
// but nobody moves up in the frozen weekly podiums (README §2.6).
func TestGetOverallWithoutDeletedAccounts(t *testing.T) {
	challenge := twoWeeks(t)
	// d, deleted, was first of the time, tied first of the distance and
	// second of the elimination, and first of week 1 of the time, before a
	// and b; e, deleted, had abandoned; c left after the lock of week 2,
	// second of it.
	repo := &fakeRepo{snapshots: map[string]json.RawMessage{
		CategoryCumulativeTime: json.RawMessage(`{"week_podiums":[{"week":1,"user_id":"d","rank":1,"value":6000},{"week":1,"user_id":"a","rank":2,"value":5000},` +
			`{"week":1,"user_id":"b","rank":3,"value":4000},{"week":2,"user_id":"a","rank":1,"value":4000},{"week":2,"user_id":"c","rank":2,"value":3000}],"entries":[{"user_id":"d","rank":1,"value":10000},` +
			`{"user_id":"a","rank":2,"value":9000},{"user_id":"b","rank":2,"value":9000},{"user_id":"e","rank":0,"value":0,"abandoned":true},` +
			`{"user_id":"c","rank":0,"value":0,"abandoned":true}]}`),
		CategoryCumulativeDistance: json.RawMessage(`{"week_podiums":[],"entries":[{"user_id":"a","rank":1,"value":28000},` +
			`{"user_id":"d","rank":1,"value":28000},{"user_id":"b","rank":3,"value":5000}]}`),
		CategoryElimination: json.RawMessage(`{"week_podiums":[],"entries":[{"user_id":"a","rank":1,"value":22000},` +
			`{"user_id":"d","rank":2,"value":9000,"eliminated_week":2},{"user_id":"b","rank":3,"value":5000,"eliminated_week":1}]}`),
	}, deleted: map[string]bool{"d": true, "e": true}}
	service := NewService(&fakeChallenges{c: challenge}, pseudos, repo, clock.NewFake(challenge.EndsAt), time.Hour)

	got, err := service.Get(t.Context(), auth.Actor{ID: "actor"}, "c1")
	if err != nil {
		t.Fatal(err)
	}
	want := []OverallRanked{
		// a keeps the silver of week 1, b its bronze: nobody moves up in it.
		{OverallEntry: scoring.OverallEntry{UserID: "a", Rank: 1, Gold: 4, Silver: 1, Medals: []scoring.Medal{
			{Category: 0, Week: 2, Place: 1}, {Category: 0, Place: 1}, {Category: 1, Place: 1}, {Category: 2, Place: 1}, {Category: 0, Week: 1, Place: 2},
		}}, Name: annName},
		// b, eliminated, has no medal of the elimination (README §2.6).
		{OverallEntry: scoring.OverallEntry{UserID: "b", Rank: 2, Gold: 1, Silver: 1, Bronze: 1, Medals: []scoring.Medal{
			{Category: 0, Place: 1}, {Category: 1, Place: 2}, {Category: 0, Week: 1, Place: 3},
		}}, Name: bobName},
		// c, who left, keeps the silver of week 2, without rank.
		{OverallEntry: scoring.OverallEntry{UserID: "c", Gold: 0, Silver: 1, Medals: []scoring.Medal{{Category: 0, Week: 2, Place: 2}}, Abandoned: true}},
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
		{name: "CrossFit WOD: nil", categories: []CategoryRanking{{Type: CategoryWOD}}, wantNil: true},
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

// TestGetOverallFrozenBeforeTheWeeklyPodiums: results frozen before the
// weekly podiums were (SC-API-690) have them computed from the activities
// when read (README §2.6).
func TestGetOverallFrozenBeforeTheWeeklyPodiums(t *testing.T) {
	challenge := twoWeeks(t)
	challenge.Categories = challenge.Categories[:1]
	loc := toronto(t)
	ride := func(user string, day, seconds int) scoring.Activity {
		return scoring.Activity{UserID: user, SportCode: "ride", StartedAt: time.Date(2026, 6, day, 7, 0, 0, 0, loc).UTC(), DurationSeconds: seconds}
	}
	repo := &fakeRepo{
		participants: []scoring.Participant{{UserID: "a"}, {UserID: "b"}},
		activities:   []scoring.Activity{ride("a", 2, 3000), ride("b", 3, 1000), ride("b", 9, 4000)},
		snapshots: map[string]json.RawMessage{
			CategoryCumulativeTime: json.RawMessage(`{"entries":[{"user_id":"b","rank":1,"value":5000},{"user_id":"a","rank":2,"value":3000}]}`),
		},
	}
	service := NewService(&fakeChallenges{c: challenge}, pseudos, repo, clock.NewFake(challenge.EndsAt.Add(24*time.Hour)), time.Hour)
	got, err := service.Get(t.Context(), auth.Actor{ID: "a"}, "c1")
	if err != nil {
		t.Fatal(err)
	}
	// b: gold of week 2 and the final one, silver of week 1; a: gold of week
	// 1, final silver.
	want := []OverallRanked{
		{OverallEntry: scoring.OverallEntry{UserID: "b", Rank: 1, Gold: 2, Silver: 1, Medals: []scoring.Medal{{Category: 0, Week: 2, Place: 1}, {Category: 0, Place: 1}, {Category: 0, Week: 1, Place: 2}}}, Name: bobName},
		{OverallEntry: scoring.OverallEntry{UserID: "a", Rank: 2, Gold: 1, Silver: 1, Medals: []scoring.Medal{{Category: 0, Week: 1, Place: 1}, {Category: 0, Place: 2}}}, Name: annName},
	}
	// One read of the participants, one of the activities.
	if !reflect.DeepEqual(got.Overall, want) || repo.calls != 2 {
		t.Fatalf("Overall = %+v, %d reads, want %+v from the participants and the activities", got.Overall, repo.calls, want)
	}
}

// TestFrozenWeeksBranches: a frozen weekly podium outside the weeks of the
// challenge is an error; one category frozen without its weekly podiums has
// every week computed from the activities; a challenge without an overall
// ranking has none, and reads nothing for them.
func TestFrozenWeeksBranches(t *testing.T) {
	ride := scoring.Activity{UserID: "a", SportCode: "ride", StartedAt: twoWeeks(t).StartsAt.Add(time.Hour), DurationSeconds: 600}
	outside := func(week string) map[string]string {
		return map[string]string{CategoryCumulativeTime: `{"week_podiums":[{"week":` + week + `,"user_id":"a","rank":1,"value":600}],"entries":[]}`}
	}
	tests := []struct {
		name       string
		categories []Category
		payloads   map[string]string
		wantErr    bool
		wantReads  int
		// wantFirstWeek is who each category ranks in week 1 (nil: no
		// weekly rankings at all).
		wantFirstWeek [][]string
	}{
		{name: "week 0", categories: []Category{{Type: CategoryCumulativeTime}}, payloads: outside("0"), wantErr: true},
		{name: "a week after the last one", categories: []Category{{Type: CategoryCumulativeTime}}, payloads: outside("3"), wantErr: true},
		{
			name:       "one category without its weekly podiums: every week computed, the frozen ones set aside",
			categories: []Category{{Type: CategoryCumulativeTime}, {Type: CategoryCumulativeDistance}},
			// The frozen podium of the time (z) differs from the computed one (a).
			payloads: map[string]string{
				CategoryCumulativeTime:     `{"week_podiums":[{"week":1,"user_id":"z","rank":1,"value":999}],"entries":[]}`,
				CategoryCumulativeDistance: `{"entries":[]}`,
			},
			wantReads: 2, wantFirstWeek: [][]string{{"a"}, {"a"}},
		},
		{name: "no overall ranking", categories: []Category{{Type: CategoryWOD}}, payloads: map[string]string{CategoryWOD: `{"rankings":[{"division":"men","entries":[]}]}`}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			challenge := twoWeeks(t)
			challenge.Categories = test.categories
			repo := &fakeRepo{participants: []scoring.Participant{{UserID: "a"}}, activities: []scoring.Activity{ride}}
			service := NewService(&fakeChallenges{c: challenge}, pseudos, repo, clock.NewFake(challenge.EndsAt), time.Hour)
			window, scorers, err := service.prepare(challenge, challenge.EndsAt)
			if err != nil {
				t.Fatal(err)
			}
			payloads := map[string]json.RawMessage{}
			for categoryType, payload := range test.payloads {
				payloads[categoryType] = json.RawMessage(payload)
			}
			rankings, _, err := decodeFrozen(challenge.Categories, payloads)
			if err != nil {
				t.Fatal(err)
			}
			weeks, err := service.frozenWeeks(t.Context(), challenge, window, scorers, rankings, nil)
			if (err != nil) != test.wantErr || (err != nil && !strings.Contains(err.Error(), "outside the 2 weeks")) {
				t.Fatalf("err = %v, want an error of a week outside the challenge: %v", err, test.wantErr)
			}
			if repo.calls != test.wantReads {
				t.Errorf("%d reads, want %d", repo.calls, test.wantReads)
			}
			var firstWeek [][]string
			for _, category := range weeks {
				firstWeek = append(firstWeek, usersOf(named(category[0], nil)))
			}
			if !reflect.DeepEqual(firstWeek, test.wantFirstWeek) {
				t.Errorf("week 1 of each category ranks %v, want %v", firstWeek, test.wantFirstWeek)
			}
		})
	}
}
