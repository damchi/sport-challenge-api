package leaderboard

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/platform/auth"
	"github.com/damchi/sport-challenge-api/internal/platform/clock"
	"github.com/damchi/sport-challenge-api/internal/scoring"
)

// wodLines writes lines as "user:rank:points:result", the result as Rx or
// Scaled then the time (s) or the reps at the cap (r), or the value of a
// max (m), "-" when hidden.
func wodLines(lines []Ranked) string {
	out := make([]string, len(lines))
	for index, line := range lines {
		result := "-"
		if score := line.Score; score != nil {
			if score.Rx != nil {
				result = map[bool]string{true: "rx", false: "sc"}[*score.Rx]
			}
			if score.MaxValue != nil {
				result = fmt.Sprintf("%gm", *score.MaxValue)
			} else if score.TimeSeconds != nil {
				result += fmt.Sprintf("%ds", *score.TimeSeconds)
			} else {
				result += fmt.Sprintf("%dr", *score.Reps)
			}
		}
		out[index] = fmt.Sprintf("%s:%d:%d:%s", line.UserID, line.Rank, line.Value, result)
	}
	return strings.Join(out, " ")
}

// typedCrossFit is crossFit with e, f and g of the men, and two For Time
// WODs: w2 on June 9, in week 2, not locked at now, whose results rank a and
// b in Rx (b at the cap), then e, f and g in Scaled, c alone without a
// result (d left in week 2); and w1 on June 2, in week 1, locked at now,
// without any.
func typedCrossFit(t *testing.T) (Challenge, *fakeRepo, time.Time) {
	t.Helper()
	challenge, repo, now := crossFit(t)
	loc := toronto(t)
	for _, user := range []string{"e", "f", "g"} {
		repo.participants = append(repo.participants, scoring.Participant{UserID: user, Division: scoring.DivisionMen})
	}
	repo.workouts = nil
	repo.addWOD("w1", TypedWOD{Day: scoring.StartOfDay(2026, 6, 2, loc), Format: "for_time"}, nil)
	repo.addWOD("w2", TypedWOD{Day: scoring.StartOfDay(2026, 6, 9, loc), Format: "for_time"}, []scoring.WODResult{
		{UserID: "a", Rx: true, TimeSeconds: 300},
		{UserID: "b", Rx: true, Reps: 50},
		{UserID: "e", TimeSeconds: 200},
		{UserID: "f", TimeSeconds: 400},
		{UserID: "g", TimeSeconds: 500},
	})
	return challenge, repo, now
}

// TestWODPage: a typed WOD is ranked by the way it counts, men, women and
// scratch, from the leaderboard kept, at the same instant; the results go to
// the members alone, the participants without one to every reader until the
// week of the WOD locks (README §2.3, §5.6, Q15, Q-J).
func TestWODPage(t *testing.T) {
	challenge, repo, now := typedCrossFit(t)
	challenge.ReadsActivities = true
	challenges := &fakeChallenges{c: challenge}
	svc := NewService(challenges, pseudos, repo, clock.NewFake(now), 24*time.Hour)
	board, err := svc.Get(t.Context(), auth.Actor{ID: "a"}, "c1")
	if err != nil {
		t.Fatal(err)
	}
	wantWOD := &PageWOD{Format: "for_time", Counting: scoring.ScoreTime}
	got, err := svc.WODPage(t.Context(), auth.Actor{ID: "a"}, "c1", "w2", PageRequest{})
	if err != nil || repo.calls != 3 || !got.ComputedAt.Equal(board.ComputedAt) || !reflect.DeepEqual(got.WOD, wantWOD) {
		t.Fatalf("%v, %d reads, computed at %v, wod %+v; want the leaderboard kept, at %v, and %+v", err, repo.calls, got.ComputedAt, got.WOD, board.ComputedAt, wantWOD)
	}
	// Each ranking, then who has no result in it.
	want := []string{
		"men a:1:25:rx300s e:2:18:sc200s f:3:15:sc400s g:4:12:sc500s |",
		"women b:1:25:rx50r |",
		"scratch a:1:25:rx300s b:2:18:rx50r e:3:15:sc200s f:4:12:sc400s g:5:10:sc500s | c",
	}
	if len(got.Categories) != len(want) {
		t.Fatalf("%d rankings, want %d", len(got.Categories), len(want))
	}
	for index, cat := range got.Categories {
		unscored := make([]string, len(cat.Unscored))
		for position, named := range cat.Unscored {
			unscored[position] = named.UserID
		}
		line := strings.TrimSpace(fmt.Sprintf("%s %s | %s", cat.Division, wodLines(cat.Entries), strings.Join(unscored, ",")))
		if cat.Type != CategoryWOD || line != want[index] || cat.Unscored == nil || (cat.Me == nil) != (cat.Division == scoring.DivisionWomen) {
			t.Errorf("ranking %d = %q (me %+v), want %q, a's line but in the women's", index, line, cat.Me, want[index])
		}
	}

	// One division, cut: the podium, then a line at a time, the cursor carrying the WOD.
	first, err := svc.WODPage(t.Context(), auth.Actor{ID: "a"}, "c1", "w2", PageRequest{Division: scoring.RankingScratch, Limit: 1})
	if err != nil || len(first.Categories) != 1 || wodLines(first.Categories[0].Podium) != "a:1:25:rx300s b:2:18:rx50r e:3:15:sc200s" ||
		wodLines(first.Categories[0].Entries) != "f:4:12:sc400s" || first.Categories[0].Next == nil || first.Categories[0].Next.WOD != "w2" {
		t.Fatalf("first page %+v, %v", first, err)
	}
	next, err := svc.WODPage(t.Context(), auth.Actor{ID: "a"}, "c1", "w2", PageRequest{Division: scoring.RankingScratch, Limit: 1, After: first.Categories[0].Next})
	if err != nil || wodLines(next.Categories[0].Entries) != "g:5:10:sc500s" || next.Categories[0].Next != nil {
		t.Fatalf("next page %+v, %v", next, err)
	}

	// A reader who is not a member: the ranks, the points and who has no result, no value.
	challenges.c.ReadsActivities = false
	hidden, err := svc.WODPage(t.Context(), auth.Actor{ID: "x"}, "c1", "w2", PageRequest{Division: scoring.RankingScratch})
	if err != nil || wodLines(hidden.Categories[0].Entries) != "a:1:25:- b:2:18:- e:3:15:- f:4:12:- g:5:10:-" ||
		hidden.Categories[0].Me != nil || len(hidden.Categories[0].Unscored) != 1 || !reflect.DeepEqual(hidden.WOD, wantWOD) {
		t.Errorf("non member: %+v, %v; want no value, c without a result", hidden, err)
	}

	// w1, of week 1, locked at now: nobody may enter a result any more.
	locked, err := svc.WODPage(t.Context(), auth.Actor{ID: "a"}, "c1", "w1", PageRequest{})
	if err != nil {
		t.Fatal(err)
	}
	for _, cat := range locked.Categories {
		if len(cat.Entries) != 0 || cat.Unscored == nil || len(cat.Unscored) != 0 {
			t.Errorf("w1, %s: %+v; want nobody ranked, nobody without a result", cat.Division, cat)
		}
	}
}

// TestWODPageKept: a result entered while the leaderboard is kept does not
// change the ranking of its WOD before the leaderboard expires, then counts
// (README §5.6).
func TestWODPageKept(t *testing.T) {
	challenge, repo, now := typedCrossFit(t)
	fake := clock.NewFake(now)
	svc := NewService(&fakeChallenges{c: challenge}, pseudos, repo, fake, 24*time.Hour)
	scratch := func() Page {
		t.Helper()
		page, err := svc.WODPage(t.Context(), auth.Actor{ID: "a"}, "c1", "w2", PageRequest{Division: scoring.RankingScratch})
		if err != nil {
			t.Fatal(err)
		}
		return page
	}
	kept := scratch()
	// c enters the fastest time of w2, and w3 is created: new slices, so that
	// the kept leaderboard does not share them.
	repo.workouts = slices.Clone(repo.workouts)
	repo.workouts[1].Results = append(slices.Clone(repo.workouts[1].Results), scoring.WODResult{UserID: "c", Rx: true, TimeSeconds: 100})
	repo.addWOD("w3", repo.typed["w2"], nil)
	fake.Set(now.Add(keptFor - time.Nanosecond))
	if _, err := svc.WODPage(t.Context(), auth.Actor{ID: "a"}, "c1", "w3", PageRequest{}); !isCode(err, apperr.CodeNotFound, "") {
		t.Errorf("w3 within %s: err = %v, want not_found, not in the kept leaderboard", keptFor, err)
	}
	if again := scratch(); !again.ComputedAt.Equal(kept.ComputedAt) || len(again.Categories[0].Unscored) != 1 || again.Categories[0].Unscored[0].UserID != "c" ||
		wodLines(again.Categories[0].Entries) != wodLines(kept.Categories[0].Entries) {
		t.Errorf("within %s: computed at %v, %+v; want the ranking kept at %v, c without a result", keptFor, again.ComputedAt, again.Categories[0], kept.ComputedAt)
	}
	fake.Set(now.Add(keptFor))
	if fresh := scratch(); !fresh.ComputedAt.Equal(now.Add(keptFor)) || len(fresh.Categories[0].Unscored) != 0 ||
		len(fresh.Categories[0].Entries) == 0 || fresh.Categories[0].Entries[0].UserID != "c" {
		t.Errorf("after %s: computed at %v, %+v; want c first", keptFor, fresh.ComputedAt, fresh.Categories[0])
	}
	if _, err := svc.WODPage(t.Context(), auth.Actor{ID: "a"}, "c1", "w3", PageRequest{}); err != nil {
		t.Errorf("w3 after %s: err = %v, want its ranking", keptFor, err)
	}
}

func TestWODPageRefusals(t *testing.T) {
	challenge, repo, now := typedCrossFit(t)
	repo.typed["bare"] = TypedWOD{Day: repo.typed["w2"].Day, Format: "emom"}
	svc := NewService(&fakeChallenges{c: challenge}, pseudos, repo, clock.NewFake(now), 24*time.Hour)
	// June 7: week 2, that of w2, is not started.
	early := NewService(&fakeChallenges{c: challenge}, pseudos, repo, clock.NewFake(time.Date(2026, 6, 7, 12, 0, 0, 0, toronto(t))), 24*time.Hour)
	notCrossFit := NewService(&fakeChallenges{c: twoWeeks(t)}, pseudos, &fakeRepo{}, clock.NewFake(now), 24*time.Hour)
	invisible := NewService(&fakeChallenges{err: apperr.New(apperr.CodeChallengeNotFound, nil)}, pseudos, &fakeRepo{}, clock.NewFake(now), 24*time.Hour)
	cursor := func(wodID string) *Position {
		return &Position{Category: CategoryWOD, Division: scoring.DivisionMen, WOD: wodID, Offset: 1, Version: "x"}
	}
	for _, tt := range []struct {
		name, wodID, fields string
		svc                 *Service
		req                 PageRequest
		code                apperr.Code
	}{
		{"an unknown WOD, or one of another challenge", "nope", "", svc, PageRequest{}, apperr.CodeNotFound},
		{"a WOD of a week not started", "w2", "", early, PageRequest{}, apperr.CodeNotFound},
		{"a challenge without a WOD", "w2", "", notCrossFit, PageRequest{}, apperr.CodeNotFound},
		{"a challenge the actor may not read", "w2", "", invisible, PageRequest{}, apperr.CodeChallengeNotFound},
		{"an unknown division", "w2", "division", svc, PageRequest{Division: "kids"}, apperr.CodeValidationFailed},
		{"a negative limit", "w2", "limit", svc, PageRequest{Limit: -1}, apperr.CodeValidationFailed},
		{"a cursor of another division", "w2", "cursor", svc, PageRequest{Division: scoring.DivisionWomen, Limit: 1, After: cursor("w2")}, apperr.CodeValidationFailed},
		{"a cursor of another WOD", "w2", "cursor", svc, PageRequest{Division: scoring.DivisionMen, Limit: 1, After: cursor("w1")}, apperr.CodeValidationFailed},
		{"a cursor of the WOD category", "w2", "cursor", svc, PageRequest{Division: scoring.DivisionMen, Limit: 1, After: cursor("")}, apperr.CodeValidationFailed},
	} {
		for _, member := range []bool{false, true} {
			tt.svc.challenges.(*fakeChallenges).c.ReadsActivities = member
			if _, err := tt.svc.WODPage(t.Context(), auth.Actor{ID: "a"}, "c1", tt.wodID, tt.req); !isCode(err, tt.code, tt.fields) {
				t.Errorf("%s, member %v: err = %v, want %s %s", tt.name, member, err, tt.code, tt.fields)
			}
		}
	}
	// The cursor of a WOD is no cursor of the challenge's WOD category.
	if _, err := svc.Page(t.Context(), auth.Actor{ID: "a"}, "c1", PageRequest{Category: CategoryWOD, Division: scoring.DivisionMen, Limit: 1, After: cursor("w2")}); !isCode(err, apperr.CodeValidationFailed, "cursor") {
		t.Errorf("a WOD cursor in Page: err = %v, want validation_failed cursor", err)
	}
	// An EMOM without a variant has no way to count, no case of the product:
	// an internal error.
	if _, err := svc.WODPage(t.Context(), auth.Actor{ID: "a"}, "c1", "bare", PageRequest{}); err == nil || isCode(err, apperr.CodeNotFound, "") {
		t.Errorf("an EMOM without a variant: err = %v, want an internal error", err)
	}
}

// TestFrozenWODPage: once the challenge is over and frozen, a typed WOD is
// read from the frozen detail, its ranks, points and results as frozen; an
// account deleted since is left out, the others ranked again, equal ones
// sharing the rank (1, 1, 3), their points unchanged; nobody is without a
// result (README §2.2, §2.3).
func TestFrozenWODPage(t *testing.T) {
	challenge, repo, _ := typedCrossFit(t)
	// The frozen line of user: in week 1, w1 without a result; in week 2, w2
	// at rank with points and result.
	frozenLine := func(user string, rank, points int, result string) string {
		return fmt.Sprintf(`{"user_id":%q,"rank":%d,"value":%d,"wod_weeks":[`+
			`{"week":1,"points":0,"wods":[{"wod_id":"w1","rank":0,"points":0,"result":null}]},`+
			`{"week":2,"points":%[3]d,"wods":[{"wod_id":"w2","rank":%[2]d,"points":%[3]d,"result":%s}]}]}`, user, rank, points, result)
	}
	const fast, capped, scaled = `{"rx":true,"time_seconds":300}`, `{"rx":true,"reps":50}`, `{"rx":false,"time_seconds":200}`
	repo.snapshots = map[string]json.RawMessage{
		CategoryAttendance: json.RawMessage(`{"entries":[]}`),
		CategoryWOD: json.RawMessage(`{"rankings":[` +
			`{"division":"men","entries":[` + frozenLine("e", 2, 18, scaled) + `,` + frozenLine("a", 1, 25, fast) + `]},` +
			`{"division":"women","entries":[` + frozenLine("gone", 1, 25, `{"rx":true,"time_seconds":100}`) + `,` + frozenLine("b", 2, 18, capped) + `]},` +
			`{"division":"scratch","entries":[` + frozenLine("gone", 1, 25, `{"rx":true,"time_seconds":100}`) + `,` + frozenLine("b", 2, 18, capped) + `,` +
			frozenLine("a", 2, 18, fast) + `,` + frozenLine("e", 4, 15, scaled) + `,` + frozenLine("c", 5, 0, "null") + `]}]}`),
	}
	repo.deleted = map[string]bool{"gone": true}
	repo.frozenAt = challenge.EndsAt.Add(time.Hour)
	challenges := &fakeChallenges{c: challenge}
	challenges.c.ReadsActivities = true
	svc := NewService(challenges, pseudos, repo, clock.NewFake(challenge.EndsAt.AddDate(0, 1, 0)), 24*time.Hour)
	wantWOD := &PageWOD{Format: "for_time", Counting: scoring.ScoreTime}

	for _, tt := range []struct {
		name, actor string
		member      bool
		want        []string
	}{
		{"a member", "a", true, []string{"men a:1:25:rx300s e:2:18:sc200s", "women b:1:18:rx50r", "scratch a:1:18:rx300s b:1:18:rx50r e:3:15:sc200s"}},
		{"a reader who is not a member", "x", false, []string{"men a:1:25:- e:2:18:-", "women b:1:18:-", "scratch a:1:18:- b:1:18:- e:3:15:-"}},
	} {
		challenges.c.ReadsActivities = tt.member
		got, err := svc.WODPage(t.Context(), auth.Actor{ID: tt.actor}, "c1", "w2", PageRequest{})
		if err != nil || repo.calls != 0 || !got.ComputedAt.Equal(repo.frozenAt) || !reflect.DeepEqual(got.WOD, wantWOD) || len(got.Categories) != len(tt.want) {
			t.Fatalf("%s: %+v, %v, %d reads; want the frozen results at %v, %+v", tt.name, got, err, repo.calls, repo.frozenAt, wantWOD)
		}
		for index, cat := range got.Categories {
			ranking := cat.Division + " " + wodLines(cat.Entries)
			if ranking != tt.want[index] || cat.Unscored == nil || len(cat.Unscored) != 0 || (cat.Me == nil) != (tt.actor == "x" || cat.Division == scoring.DivisionWomen) {
				t.Errorf("%s: ranking %d = %q, %d without a result, me %+v; want %q, nobody", tt.name, index, ranking, len(cat.Unscored), cat.Me, tt.want[index])
			}
		}
	}

	// w1: nobody has a result, three empty rankings.
	empty, err := svc.WODPage(t.Context(), auth.Actor{ID: "a"}, "c1", "w1", PageRequest{})
	if err != nil || len(empty.Categories) != 3 {
		t.Fatalf("w1: %+v, %v; want three rankings", empty, err)
	}
	for _, cat := range empty.Categories {
		if len(cat.Entries) != 0 || cat.Unscored == nil || len(cat.Unscored) != 0 {
			t.Errorf("w1, %s: %+v; want nobody ranked, nobody without a result", cat.Division, cat)
		}
	}
	if _, err := svc.WODPage(t.Context(), auth.Actor{ID: "a"}, "c1", "nope", PageRequest{}); !isCode(err, apperr.CodeNotFound, "") {
		t.Errorf("an unknown WOD: err = %v, want not_found", err)
	}
	// A challenge the actor may not read stays unknown once frozen.
	invisible := NewService(&fakeChallenges{err: apperr.New(apperr.CodeChallengeNotFound, nil)}, pseudos, repo, clock.NewFake(challenge.EndsAt.AddDate(0, 1, 0)), 24*time.Hour)
	if _, err := invisible.WODPage(t.Context(), auth.Actor{ID: "x"}, "c1", "w2", PageRequest{}); !isCode(err, apperr.CodeChallengeNotFound, "") {
		t.Errorf("a challenge the actor may not read: err = %v, want challenge_not_found", err)
	}
	// Over but not frozen yet: the WOD is computed from its results.
	repo.snapshots = nil
	computed, err := svc.WODPage(t.Context(), auth.Actor{ID: "x"}, "c1", "w2", PageRequest{Division: scoring.RankingScratch})
	if err != nil || repo.calls == 0 || wodLines(computed.Categories[0].Entries) != "a:1:25:- b:2:18:- e:3:15:- f:4:12:- g:5:10:-" {
		t.Errorf("over, not frozen: %+v, %v, %d reads; want w2 computed", computed, err, repo.calls)
	}
}
