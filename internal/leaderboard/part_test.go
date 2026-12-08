package leaderboard

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/platform/auth"
	"github.com/damchi/sport-challenge-api/internal/platform/clock"
	"github.com/damchi/sport-challenge-api/internal/scoring"
)

// partLines writes lines as "user:rank:points:seconds", "-" for a hidden score.
func partLines(lines []Ranked) string {
	s := make([]string, len(lines))
	for i, l := range lines {
		score := "-"
		if l.Score != nil {
			score = fmt.Sprint(*l.Score.TimeSeconds)
		}
		s[i] = fmt.Sprintf("%s:%d:%d:%s", l.UserID, l.Rank, l.Value, score)
	}
	return strings.Join(s, " ")
}

// TestPartPage: a part of a WOD is ranked as the leaderboard ranks it, at
// the same instant, men, women and scratch, equal scores sharing the rank
// and the points; the values go to the members alone (README §2.3, Q15).
func TestPartPage(t *testing.T) {
	c, repo, now := crossFit(t)
	// e, of the men, ties with a; d left after the lock of week 1: kept.
	repo.participants = append(repo.participants, scoring.Participant{UserID: "e", Division: scoring.DivisionMen})
	repo.workouts[0].Parts[0].Scores = append(repo.workouts[0].Parts[0].Scores, scoring.PartScore{UserID: "e", Rx: true, TimeSeconds: 300})
	c.ReadsActivities = true
	repo.settings = map[string]PartSettings{"w1/p1": {ScoreType: scoring.ScoreTime}}
	challenges := &fakeChallenges{c: c}
	svc := NewService(challenges, pseudos, repo, clock.NewFake(now), 24*time.Hour)
	board, err := svc.Get(t.Context(), auth.Actor{ID: "a"}, "c1")
	if err != nil {
		t.Fatal(err)
	}
	got, err := svc.PartPage(t.Context(), auth.Actor{ID: "a"}, "c1", "w1", "p1", PageRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if repo.calls != 3 || !got.ComputedAt.Equal(board.ComputedAt) {
		t.Errorf("%d reads, computed at %v; want the leaderboard kept, at %v", repo.calls, got.ComputedAt, board.ComputedAt)
	}
	want := []string{"men d:1:25:100 a:2:18:300 e:2:18:300", "women b:1:25:200", "scratch d:1:25:100 b:2:18:200 c:3:15:250 a:4:12:300 e:4:12:300"}
	if len(got.Categories) != len(want) {
		t.Fatalf("%d rankings, want %d", len(got.Categories), len(want))
	}
	for i, cat := range got.Categories {
		line := cat.Division + " " + partLines(cat.Entries)
		if cat.Type != CategoryWOD || line != want[i] || cat.RankedCount != len(cat.Entries) || (cat.Me == nil) != (cat.Division == scoring.DivisionWomen) {
			t.Errorf("ranking %d = %q (%d ranked, me %+v), want %q, a's line but in the women's", i, line, cat.RankedCount, cat.Me, want[i])
		}
	}
	if l := got.Categories[0].Entries[1]; !reflect.DeepEqual(l.Name, annName) || !l.Score.Rx {
		t.Errorf("a's line %+v, want their name and Rx", l)
	}

	// Pages: the podium holds the ties at rank 3, then the lines after it.
	first, err := svc.PartPage(t.Context(), auth.Actor{ID: "a"}, "c1", "w1", "p1", PageRequest{Division: scoring.RankingScratch, Limit: 1})
	if err != nil || len(first.Categories) != 1 || partLines(first.Categories[0].Podium) != "d:1:25:100 b:2:18:200 c:3:15:250" ||
		partLines(first.Categories[0].Entries) != "a:4:12:300" || first.Categories[0].Next == nil || first.Categories[0].Next.Part != "p1" {
		t.Fatalf("first page %+v, %v", first, err)
	}
	next, err := svc.PartPage(t.Context(), auth.Actor{ID: "a"}, "c1", "w1", "p1", PageRequest{Division: scoring.RankingScratch, Limit: 1, After: first.Categories[0].Next})
	if err != nil || partLines(next.Categories[0].Entries) != "e:4:12:300" || next.Categories[0].Next != nil {
		t.Fatalf("next page %+v, %v", next, err)
	}

	// A reader who is not a member, from the same ranking kept: the ranks and the points alone.
	challenges.c.ReadsActivities = false
	repo.settingsCalls = 0
	hidden, err := svc.PartPage(t.Context(), auth.Actor{ID: "x"}, "c1", "w1", "p1", PageRequest{Division: scoring.RankingScratch})
	if err != nil || partLines(hidden.Categories[0].Entries) != "d:1:25:- b:2:18:- c:3:15:- a:4:12:- e:4:12:-" || hidden.Categories[0].Me != nil || repo.calls != 3 || repo.settingsCalls != 0 {
		t.Errorf("non member: %+v, %v; want no score, and the settings of the part not read", hidden, err)
	}
}

// TestPartSettingsEntered: a score is given back as it was entered, the
// values its type does not take null (README §2.3, Q4).
func TestPartSettingsEntered(t *testing.T) {
	number := func(value int) *int { return &value }
	decimal := func(value float64) *float64 { return &value }
	for _, tt := range []struct {
		name, scoreType, loadUnit string
		score                     scoring.PartScore
		want                      Score
	}{
		{"a time", scoring.ScoreTime, "", scoring.PartScore{Rx: true, TimeSeconds: 300}, Score{Rx: true, TimeSeconds: number(300)}},
		{"stopped at the cap", scoring.ScoreTime, "", scoring.PartScore{Reps: 50}, Score{Reps: number(50)}},
		{"rounds without more reps", scoring.ScoreRoundsReps, "", scoring.PartScore{Rounds: 5}, Score{Rounds: number(5), Reps: number(0)}},
		{"reps before a full round", scoring.ScoreRoundsReps, "", scoring.PartScore{Reps: 7}, Score{Rounds: number(0), Reps: number(7)}},
		{"reps", scoring.ScoreReps, "", scoring.PartScore{Reps: 30}, Score{Reps: number(30)}},
		{"calories", scoring.ScoreCalories, "", scoring.PartScore{Value: 45}, Score{Calories: number(45)}},
		{"a load in kg", scoring.ScoreLoad, "kg", scoring.PartScore{Value: 62500}, Score{Load: decimal(62.5)}},
		{"a load in lbs, 225 kept to the gram", scoring.ScoreLoad, "lbs", scoring.PartScore{Value: 102058}, Score{Load: decimal(225)}},
		{"a height", scoring.ScoreHeightDistance, "", scoring.PartScore{Value: 155}, Score{HeightDistance: decimal(1.55)}},
	} {
		settings := PartSettings{ScoreType: tt.scoreType, LoadUnit: tt.loadUnit}
		if got := settings.entered(tt.score); !reflect.DeepEqual(*got, tt.want) {
			t.Errorf("%s: %+v, want %+v", tt.name, *got, tt.want)
		}
	}
}

func TestPartPageRefusals(t *testing.T) {
	c, repo, now := crossFit(t)
	loc := toronto(t)
	// w2, of week 2: started at now, not on the last day of week 1 (early).
	repo.workouts = append(repo.workouts, scoring.Workout{ID: "w2", Day: scoring.StartOfDay(2026, 6, 9, loc), Parts: []scoring.WODPart{{ID: "p2", ScoreType: scoring.ScoreReps}}})
	repo.settings = map[string]PartSettings{"w2/p2": {ScoreType: scoring.ScoreReps}}
	svc := NewService(&fakeChallenges{c: c}, pseudos, repo, clock.NewFake(now), 24*time.Hour)
	early := NewService(&fakeChallenges{c: c}, pseudos, repo, clock.NewFake(time.Date(2026, 6, 7, 12, 0, 0, 0, loc)), 24*time.Hour)
	actor := auth.Actor{ID: "a"}
	notCrossFit := NewService(&fakeChallenges{c: twoWeeks(t)}, pseudos, &fakeRepo{}, clock.NewFake(now), 24*time.Hour)
	invisible := NewService(&fakeChallenges{err: apperr.New(apperr.CodeChallengeNotFound, nil)}, pseudos, &fakeRepo{}, clock.NewFake(now), 24*time.Hour)
	men := &Position{Category: CategoryWOD, Division: scoring.DivisionMen, Part: "p1", Offset: 1, Version: "x"}
	wodRanking := &Position{Category: CategoryWOD, Division: scoring.DivisionMen, Offset: 1, Version: "x"}
	otherPart := &Position{Category: CategoryWOD, Division: scoring.DivisionMen, Part: "p2", Offset: 1, Version: "x"}
	for _, tt := range []struct {
		name, wodID, partID, fields string
		svc                         *Service
		req                         PageRequest
		code                        apperr.Code
	}{
		{"an unknown WOD, or one of another challenge", "nope", "p1", "", svc, PageRequest{}, apperr.CodeNotFound},
		{"a part of another WOD", "w1", "p2", "", svc, PageRequest{}, apperr.CodeNotFound},
		{"a WOD of a week not started", "w2", "p2", "", early, PageRequest{}, apperr.CodeNotFound},
		{"a challenge without a WOD", "w1", "p1", "", notCrossFit, PageRequest{}, apperr.CodeNotFound},
		{"a challenge the actor may not read", "w1", "p1", "", invisible, PageRequest{}, apperr.CodeChallengeNotFound},
		{"an unknown division", "w1", "p1", "division", svc, PageRequest{Division: "kids"}, apperr.CodeValidationFailed},
		{"a negative limit", "w1", "p1", "limit", svc, PageRequest{Limit: -1}, apperr.CodeValidationFailed},
		{"a cursor of another division", "w1", "p1", "cursor", svc, PageRequest{Division: scoring.DivisionWomen, Limit: 1, After: men}, apperr.CodeValidationFailed},
		{"a cursor of a week", "w1", "p1", "cursor", svc, PageRequest{Division: scoring.DivisionMen, Limit: 1, After: &Position{Category: CategoryWOD, Division: scoring.DivisionMen, Part: "p1", Week: 1, Offset: 1, Version: "x"}}, apperr.CodeValidationFailed},
		{"a cursor of the WOD ranking", "w1", "p1", "cursor", svc, PageRequest{Division: scoring.DivisionMen, Limit: 1, After: wodRanking}, apperr.CodeValidationFailed},
		{"a cursor of another part", "w1", "p1", "cursor", svc, PageRequest{Division: scoring.DivisionMen, Limit: 1, After: otherPart}, apperr.CodeValidationFailed},
	} {
		for _, member := range []bool{false, true} {
			tt.svc.challenges.(*fakeChallenges).c.ReadsActivities = member
			if _, err := tt.svc.PartPage(t.Context(), actor, "c1", tt.wodID, tt.partID, tt.req); !isCode(err, tt.code, tt.fields) {
				t.Errorf("%s, member %v: err = %v, want %s %s", tt.name, member, err, tt.code, tt.fields)
			}
		}
	}
}

// TestFrozenPartPage: once frozen, a part of a WOD is read from the frozen
// detail, never computed: an account deleted since is left out and the
// others move up, their points unchanged (README §2.2); a line without a
// score is not ranked; the scores go to the members alone (Q15).
func TestFrozenPartPage(t *testing.T) {
	c := twoWeeks(t)
	c.Categories = []Category{{Type: CategoryAttendance}, {Type: CategoryWOD}}
	c.ReadsActivities = true
	// line is a line of the WOD (w before v, tied in p1) with, in week 1, part p1 of w1 at rank (no
	// score at rank 0) and, in week 2, part p2 of w2 first.
	line := func(user string, rank, points int) string {
		score := "null"
		if rank > 0 {
			score = fmt.Sprintf(`{"rx":true,"time_seconds":%d}`, 100+10*rank)
		}
		return fmt.Sprintf(`{"user_id":%q,"rank":1,"value":0,"wod_weeks":[`+
			`{"week":1,"points":%[2]d,"parts":[{"wod_id":"w1","part_id":"p1","rank":%[3]d,"points":%[2]d,"score":%[4]s}]},`+
			`{"week":2,"points":25,"parts":[{"wod_id":"w2","part_id":"p2","rank":1,"points":25,"score":{"rx":false,"value":9}}]}]}`, user, points, rank, score)
	}
	ranking := func(division string, lines ...string) string {
		return fmt.Sprintf(`{"division":%q,"entries":[%s]}`, division, strings.Join(lines, ","))
	}
	frozenAt := c.EndsAt.Add(7 * time.Hour)
	// p3 of w3 is in no frozen line: nobody was ranked in its week.
	settings := map[string]PartSettings{"w1/p1": {ScoreType: scoring.ScoreTime}, "w2/p2": {ScoreType: scoring.ScoreLoad, LoadUnit: "lbs"}, "w3/p3": {ScoreType: scoring.ScoreReps}}
	repo := &fakeRepo{frozenAt: frozenAt, settings: settings, deleted: map[string]bool{"gone": true}, snapshots: map[string]json.RawMessage{
		CategoryAttendance: json.RawMessage(`{"entries":[]}`),
		CategoryWOD: json.RawMessage(`{"rankings":[` +
			ranking(scoring.DivisionMen, line("m", 1, 25), line("none", 0, 0)) + `,` +
			ranking(scoring.DivisionWomen, line("gone", 1, 25), line("w", 2, 18), line("v", 2, 18), line("u", 4, 12)) + `,` +
			ranking(scoring.RankingScratch, line("gone", 1, 25), line("w", 2, 18), line("v", 2, 18), line("u", 4, 12), line("m", 5, 10), line("t", 6, 8), line("none", 0, 0)) + `]}`),
	}}
	challenges := &fakeChallenges{c: c}
	svc := NewService(challenges, pseudos, repo, clock.NewFake(c.EndsAt.AddDate(0, 1, 0)), time.Hour)

	got, err := svc.PartPage(t.Context(), auth.Actor{ID: "w"}, "c1", "w1", "p1", PageRequest{})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"men m:1:25:110", "women v:1:18:120 w:1:18:120 u:3:12:140", "scratch v:1:18:120 w:1:18:120 u:3:12:140 m:4:10:150 t:5:8:160"}
	if len(got.Categories) != len(want) || !got.ComputedAt.Equal(frozenAt) || repo.calls != 0 {
		t.Fatalf("%d rankings at %v, %d activity reads; want %d at %v, none", len(got.Categories), got.ComputedAt, repo.calls, len(want), frozenAt)
	}
	for i, cat := range got.Categories {
		if line := cat.Division + " " + partLines(cat.Entries); line != want[i] || cat.RankedCount != len(cat.Entries) {
			t.Errorf("ranking %d = %q (%d ranked), want %q", i, line, cat.RankedCount, want[i])
		}
	}
	if m := got.Categories[2].Entries[3]; !m.Score.Rx || m.UserID != "m" {
		t.Errorf("m's scratch line %+v, want their score, Rx", m)
	}
	if me := got.Categories[1].Me; me == nil || me.Rank != 1 {
		t.Errorf("w's line in the women's = %+v, want first", me)
	}

	// Pages cut it as the computed one: the podium holds the ties, then m,
	// and a cursor of the part to t.
	first, err := svc.PartPage(t.Context(), auth.Actor{ID: "w"}, "c1", "w1", "p1", PageRequest{Division: scoring.RankingScratch, Limit: 1})
	if err != nil || partLines(first.Categories[0].Podium) != "v:1:18:120 w:1:18:120 u:3:12:140" || partLines(first.Categories[0].Entries) != "m:4:10:150" ||
		first.Categories[0].Next == nil || first.Categories[0].Next.Part != "p1" {
		t.Fatalf("first frozen page %+v, %v; want the podium, then m and a cursor of p1", first, err)
	}
	next, err := svc.PartPage(t.Context(), auth.Actor{ID: "w"}, "c1", "w1", "p1", PageRequest{Division: scoring.RankingScratch, Limit: 1, After: first.Categories[0].Next})
	if err != nil || partLines(next.Categories[0].Entries) != "t:5:8:160" || next.Categories[0].Next != nil {
		t.Errorf("next frozen page %+v, %v; want t, last", next, err)
	}

	// The other part, in week 2, from the same detail.
	other, err := svc.PartPage(t.Context(), auth.Actor{ID: "w"}, "c1", "w2", "p2", PageRequest{Division: scoring.DivisionMen})
	if err != nil || len(other.Categories) != 1 || len(other.Categories[0].Entries) != 2 || *other.Categories[0].Entries[1].Score.Load != 0.02 {
		t.Errorf("part p2 of the men = %+v, %v; want m and none first with 9 g, in lbs", other, err)
	}

	// A reader who is not a member: the ranks and the points alone.
	challenges.c.ReadsActivities = false
	hidden, err := svc.PartPage(t.Context(), auth.Actor{ID: "x"}, "c1", "w1", "p1", PageRequest{Division: scoring.RankingScratch})
	if err != nil || partLines(hidden.Categories[0].Entries) != "v:1:18:- w:1:18:- u:3:12:- m:4:10:- t:5:8:-" {
		t.Errorf("non member: %+v, %v; want no score", hidden, err)
	}

	for _, member := range []bool{true, false} {
		challenges.c.ReadsActivities = member
		repo.settingsCalls = 0
		// A part nobody is ranked in: three empty rankings, as before the
		// freeze, its existence read once, for a member as for another reader.
		empty, err := svc.PartPage(t.Context(), auth.Actor{ID: "w"}, "c1", "w3", "p3", PageRequest{})
		if err != nil || len(empty.Categories) != 3 || repo.calls != 0 || repo.settingsCalls != 1 {
			t.Fatalf("member %v, part p3: %+v, %v, %d activity reads, %d part reads; want three empty rankings, none, one", member, empty, err, repo.calls, repo.settingsCalls)
		}
		for _, cat := range empty.Categories {
			if cat.Type != CategoryWOD || cat.RankedCount != 0 || len(cat.Entries) != 0 || cat.Me != nil || cat.Unscored == nil || len(cat.Unscored) != 0 {
				t.Errorf("member %v, part p3, %s: %+v; want nobody ranked, nobody unscored", member, cat.Division, cat)
			}
		}
		// A part of another WOD, or of no WOD of the challenge, is not found.
		for _, part := range [][2]string{{"w1", "p2"}, {"w9", "p1"}} {
			if _, err := svc.PartPage(t.Context(), auth.Actor{ID: "w"}, "c1", part[0], part[1], PageRequest{}); !isCode(err, apperr.CodeNotFound, "") || repo.calls != 0 {
				t.Errorf("member %v, part %v: err = %v, %d activity reads; want 404 not_found, none", member, part, err, repo.calls)
			}
		}
	}
}

// BenchmarkPartPage measures a page of the scratch ranking of a part, 50
// lines, for 1 000 and 10 000 participants (SC-API-479), the storage faked:
// its queries are not measured.
//   - live kept: the leaderboard of the challenge kept, what each page
//     computes again (the part, its unscored and their sort by name);
//   - live computed: the leaderboard computed for the page, as once in 5 s;
//   - frozen: from the frozen results, read and decoded for each page.
func BenchmarkPartPage(b *testing.B) {
	for _, count := range []int{1000, 10000} {
		challenge, repo, profiles := partFixture(b, count)
		now := clock.NewFake(time.Date(2026, 6, 3, 12, 0, 0, 0, toronto(b)))
		challenges := &fakeChallenges{c: challenge}
		page := PageRequest{Division: scoring.RankingScratch, Limit: 50}
		measure := func(bench *testing.B, service func() *Service, wantReads int) {
			bench.ReportAllocs()
			// Warmed up, and checked to measure what it says.
			reads := repo.calls
			got, err := service().PartPage(bench.Context(), auth.Actor{ID: "u00001"}, "c1", "w1", "p1", page)
			if err != nil || len(got.Categories[0].Entries) == 0 {
				bench.Fatalf("PartPage() = %+v, %v; want a page", got, err)
			}
			if repo.calls-reads != wantReads {
				bench.Fatalf("%d reads of the activities, want %d", repo.calls-reads, wantReads)
			}
			for bench.Loop() {
				if _, err := service().PartPage(bench.Context(), auth.Actor{ID: "u00001"}, "c1", "w1", "p1", page); err != nil {
					bench.Fatal(err)
				}
			}
		}
		keptService := NewService(challenges, profiles, repo, now, time.Hour)
		if _, err := keptService.PartPage(b.Context(), auth.Actor{ID: "u00001"}, "c1", "w1", "p1", page); err != nil {
			b.Fatal(err)
		}
		b.Run(fmt.Sprintf("live kept, %d", count), func(bench *testing.B) {
			measure(bench, func() *Service { return keptService }, 0)
		})
		// A new service has no leaderboard kept; building it costs little.
		b.Run(fmt.Sprintf("live computed, %d", count), func(bench *testing.B) {
			measure(bench, func() *Service { return NewService(challenges, profiles, repo, now, time.Hour) }, 3)
		})
		frozenService := NewService(challenges, profiles, frozenPartRepo(b, challenge, repo), clock.NewFake(challenge.EndsAt.AddDate(0, 1, 0)), time.Hour)
		b.Run(fmt.Sprintf("frozen, %d", count), func(bench *testing.B) {
			measure(bench, func() *Service { return frozenService }, 0)
		})
	}
}

// partFixture is a CrossFit challenge of count participants, a third of men,
// a third of women, a third without a division, each with a CrossFit session,
// and WOD w1 of one timed part, p1, that four in five of them scored.
func partFixture(tb testing.TB, count int) (Challenge, *fakeRepo, fakeProfiles) {
	tb.Helper()
	challenge := twoWeeks(tb)
	challenge.Categories = []Category{{Type: CategoryAttendance}, {Type: CategoryWOD}}
	challenge.ReadsActivities = true
	location := toronto(tb)
	divisions := []string{scoring.DivisionMen, scoring.DivisionWomen, ""}
	repo := &fakeRepo{settings: map[string]PartSettings{"p1": {ScoreType: scoring.ScoreTime}}}
	names := make(map[string]Name, count)
	var scores []scoring.PartScore
	for index := range count {
		userID := fmt.Sprintf("u%05d", index)
		names[userID] = Name{Pseudo: pseudo(fmt.Sprintf("Élodie %05d", count-index))}
		repo.participants = append(repo.participants, scoring.Participant{UserID: userID, Division: divisions[index%len(divisions)]})
		session := scoring.Activity{UserID: userID, SportCode: scoring.CrossFitSport, StartedAt: time.Date(2026, 6, 2, 18, 0, 0, 0, location).UTC(), DurationSeconds: 3600}
		repo.activities = append(repo.activities, session)
		if index%5 != 0 { // a fifth without a score yet
			scores = append(scores, scoring.PartScore{UserID: userID, Rx: index%2 == 0, TimeSeconds: 200 + index%300})
		}
	}
	repo.workouts = []scoring.Workout{{ID: "w1", Day: scoring.StartOfDay(2026, 6, 2, location), Parts: []scoring.WODPart{{ID: "p1", ScoreType: scoring.ScoreTime, Scores: scores}}}}
	return challenge, repo, fakeProfiles{names: names}
}

// frozenPartRepo is a storage whose frozen results are those of live, a
// fixture of partFixture, once over: the WOD category ranked by
// scoring.WOD.Score, each participant with a line, scored or not, as the
// closure freezes it.
func frozenPartRepo(tb testing.TB, challenge Challenge, live *fakeRepo) *fakeRepo {
	tb.Helper()
	window := scoring.Window{Start: challenge.StartsAt, End: challenge.EndsAt, Location: toronto(tb), Now: challenge.EndsAt.Add(7 * time.Hour)}
	rankings, scores, found := scoring.WOD{Workouts: live.workouts}.Part(window, live.participants, "w1", "p1")
	if !found {
		tb.Fatal("part p1 of w1 not found")
	}
	byDivision := map[string][]scoring.PartLine{scoring.DivisionMen: rankings.Men, scoring.DivisionWomen: rankings.Women, scoring.RankingScratch: rankings.Scratch}
	var frozen []string
	for _, division := range []string{scoring.DivisionMen, scoring.DivisionWomen, scoring.RankingScratch} {
		ranked := make(map[string]scoring.PartLine, len(byDivision[division]))
		for _, line := range byDivision[division] {
			ranked[line.UserID] = line
		}
		var lines []string
		for _, participant := range live.participants {
			if division != scoring.RankingScratch && participant.Division != division {
				continue
			}
			line, score := ranked[participant.UserID], "null"
			if entered, ok := scores[participant.UserID]; ok {
				score = fmt.Sprintf(`{"rx":%t,"time_seconds":%d}`, entered.Rx, entered.TimeSeconds)
			}
			lines = append(lines, fmt.Sprintf(`{"user_id":%q,"rank":%[2]d,"value":%[3]d,"wod_weeks":[{"week":1,"points":%[3]d,"parts":[`+
				`{"wod_id":"w1","part_id":"p1","rank":%[2]d,"points":%[3]d,"score":%[4]s}]}]}`, participant.UserID, line.Rank, line.Points, score))
		}
		frozen = append(frozen, fmt.Sprintf(`{"division":%q,"entries":[%s]}`, division, strings.Join(lines, ",")))
	}
	return &fakeRepo{frozenAt: window.Now, settings: live.settings, snapshots: map[string]json.RawMessage{
		CategoryAttendance: json.RawMessage(`{"entries":[]}`),
		CategoryWOD:        json.RawMessage(`{"rankings":[` + strings.Join(frozen, ",") + `]}`),
	}}
}

// TestByName: the participants without a score are sorted by display name,
// the pseudo, else the first and last names, case and accents ignored, then
// by ID for a stable order (README §2.3, SC-API-463).
func TestByName(t *testing.T) {
	text := func(value string) *string { return &value }
	tests := []struct {
		name  string
		names map[string]Name
		want  []string
	}{
		{
			name:  "accent first, same name without accent, by ID",
			names: map[string]Name{"u1": {Pseudo: text("Zed")}, "u2": {Pseudo: text("elodie")}, "u3": {Pseudo: text("Élodie")}},
			want:  []string{"u2", "u3", "u1"},
		},
		{
			name:  "same name, accent on the lower ID",
			names: map[string]Name{"u1": {Pseudo: text("Élodie")}, "u2": {Pseudo: text("elodie")}, "u3": {Pseudo: text("Zed")}},
			want:  []string{"u1", "u2", "u3"},
		},
		{
			name:  "accent in the middle",
			names: map[string]Name{"u1": {Pseudo: text("Lez")}, "u2": {Pseudo: text("Léa")}, "u3": {Pseudo: text("Leb")}},
			want:  []string{"u2", "u3", "u1"},
		},
		{
			name:  "upper case accented letters",
			names: map[string]Name{"u1": {FirstName: text("ÉRIC"), LastName: text("Zola")}, "u2": {FirstName: text("Emma"), LastName: text("Roy")}, "u3": {FirstName: text("Ève")}},
			want:  []string{"u2", "u1", "u3"},
		},
		{
			name:  "the pseudo before the first and last names",
			names: map[string]Name{"u1": {Pseudo: text("Ábel"), FirstName: text("Zoé")}, "u2": {FirstName: text("Bruno"), LastName: text("Àlvarez")}, "u3": {Pseudo: text("aaron"), LastName: text("Zz")}},
			want:  []string{"u3", "u1", "u2"},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			userIDs := make([]string, 0, len(test.names))
			for userID := range test.names {
				userIDs = append(userIDs, userID)
			}
			named := byName(userIDs, test.names)
			got := make([]string, len(named))
			for index, participant := range named {
				got[index] = participant.UserID
			}
			if !reflect.DeepEqual(got, test.want) {
				t.Errorf("byName: %v, want %v", got, test.want)
			}
		})
	}
}
