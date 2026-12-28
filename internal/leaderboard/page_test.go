package leaderboard

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/platform/auth"
	"github.com/damchi/sport-challenge-api/internal/platform/clock"
	"github.com/damchi/sport-challenge-api/internal/scoring"
)

// line is a ranked line of user u at rank and value; rank 0 is an
// abandoned participant.
func line(u string, rank, value int) Ranked {
	return Ranked{Entry: scoring.Entry{UserID: u, Rank: rank, Value: value, Abandoned: rank == 0}}
}

// users of the lines, in order.
func usersOf(lines []Ranked) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = l.UserID
	}
	return out
}

// isCode reports whether err is an apperr of code, on fields when given.
func isCode(err error, code apperr.Code, fields string) bool {
	var e *apperr.Error
	return errors.As(err, &e) && e.Code == code && (fields == "" || e.Params[apperr.FieldsParam] == fields)
}

func TestPaginate(t *testing.T) {
	// a b tied 1st, c d tied 3rd: a podium of 4 lines; then e f g, and two
	// who abandoned.
	cat := CategoryRanking{Type: CategoryCumulativeTime, RankedCount: 7, Entries: []Ranked{
		line("a", 1, 90), line("b", 1, 90), line("c", 3, 80), line("d", 3, 80),
		line("e", 5, 70), line("f", 6, 60), line("g", 7, 50), line("x", 0, 0), line("y", 0, 0),
	}}
	version := versionOf(cat)
	tests := []struct {
		name        string
		user        string
		limit       int
		after       *Position
		wantPodium  []string
		wantEntries []string
		wantMe      string
		wantNext    *Position
	}{
		{
			name: "without limit, every line and no podium", user: "f",
			wantEntries: []string{"a", "b", "c", "d", "e", "f", "g", "x", "y"}, wantMe: "f",
		},
		{
			name: "the podium holds the equal ones at the 3rd rank", user: "a", limit: 2,
			wantPodium: []string{"a", "b", "c", "d"}, wantEntries: []string{"e", "f"}, wantMe: "a",
			wantNext: &Position{Category: CategoryCumulativeTime, Offset: 2, Version: version},
		},
		{
			name: "me out of the page", user: "y", limit: 2,
			wantPodium: []string{"a", "b", "c", "d"}, wantEntries: []string{"e", "f"}, wantMe: "y",
			wantNext: &Position{Category: CategoryCumulativeTime, Offset: 2, Version: version},
		},
		{
			name: "the next page, the abandoned ones last", user: "e", limit: 2,
			after:      &Position{Category: CategoryCumulativeTime, Offset: 2, Version: version},
			wantPodium: []string{"a", "b", "c", "d"}, wantEntries: []string{"g", "x"}, wantMe: "e",
			wantNext: &Position{Category: CategoryCumulativeTime, Offset: 4, Version: version},
		},
		{
			name: "the last page", user: "x", limit: 2,
			after:      &Position{Category: CategoryCumulativeTime, Offset: 4, Version: version},
			wantPodium: []string{"a", "b", "c", "d"}, wantEntries: []string{"y"}, wantMe: "x",
		},
		{
			name: "a page as long as the rest ends it", user: "a", limit: 5,
			wantPodium: []string{"a", "b", "c", "d"}, wantEntries: []string{"e", "f", "g", "x", "y"}, wantMe: "a",
		},
		{
			name: "not a participant: no line of mine", user: "admin", limit: 100,
			wantPodium: []string{"a", "b", "c", "d"}, wantEntries: []string{"e", "f", "g", "x", "y"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := paginate(cat, tt.user, tt.limit, tt.after)
			if err != nil {
				t.Fatal(err)
			}
			if got.Type != cat.Type || got.RankedCount != 7 {
				t.Fatalf("type %s, ranked %d, want the category's", got.Type, got.RankedCount)
			}
			if tt.wantPodium == nil && got.Podium != nil {
				t.Fatalf("podium %v, want none", usersOf(got.Podium))
			}
			if tt.wantPodium != nil && !reflect.DeepEqual(usersOf(got.Podium), tt.wantPodium) {
				t.Fatalf("podium %v, want %v", usersOf(got.Podium), tt.wantPodium)
			}
			if !reflect.DeepEqual(usersOf(got.Entries), tt.wantEntries) {
				t.Fatalf("entries %v, want %v", usersOf(got.Entries), tt.wantEntries)
			}
			switch {
			case tt.wantMe == "" && got.Me != nil:
				t.Fatalf("me %+v, want none", got.Me)
			case tt.wantMe != "" && (got.Me == nil || got.Me.UserID != tt.wantMe):
				t.Fatalf("me %+v, want %s", got.Me, tt.wantMe)
			}
			if !reflect.DeepEqual(got.Next, tt.wantNext) {
				t.Fatalf("next %+v, want %+v", got.Next, tt.wantNext)
			}
		})
	}
}

func TestPaginateEdges(t *testing.T) {
	t.Run("nobody ranked yet: an empty podium and page", func(t *testing.T) {
		got, err := paginate(CategoryRanking{Type: CategoryPoints}, "a", 10, nil)
		if err != nil || got.Podium == nil || len(got.Podium) != 0 || len(got.Entries) != 0 || got.Next != nil || got.Me != nil {
			t.Fatalf("paginate() = %+v, %v, want an empty podium and page", got, err)
		}
	})
	t.Run("everyone on the podium: an empty page", func(t *testing.T) {
		cat := CategoryRanking{Type: CategoryPoints, Entries: []Ranked{line("a", 1, 10), line("b", 2, 8)}}
		got, err := paginate(cat, "b", 10, nil)
		if err != nil || len(got.Podium) != 2 || len(got.Entries) != 0 || got.Next != nil || got.Me.UserID != "b" {
			t.Fatalf("paginate() = %+v, %v, want the podium alone", got, err)
		}
	})
	t.Run("a value of 0 is not on the podium", func(t *testing.T) {
		cat := CategoryRanking{Type: CategoryPoints, Entries: []Ranked{line("a", 1, 10), line("b", 2, 0), line("c", 2, 0), line("q", 0, 0)}}
		got, err := paginate(cat, "b", 10, nil)
		if err != nil || !reflect.DeepEqual(usersOf(got.Podium), []string{"a"}) || !reflect.DeepEqual(usersOf(got.Entries), []string{"b", "c", "q"}) {
			t.Fatalf("paginate() = %+v, %v, want a alone on the podium", got, err)
		}
	})
	t.Run("an eliminated participant is never on the podium", func(t *testing.T) {
		// A survives; B, eliminated in week 2 with 0 m, is ranked 2; C,
		// eliminated in week 1 with 500 m, 3 (README §2.6, SC-API-586).
		eliminated := func(userID string, rank, meters, week int) Ranked {
			ranked := line(userID, rank, meters)
			ranked.Progress = &scoring.Progress{Status: scoring.StatusEliminated, EliminatedWeek: week}
			return ranked
		}
		cat := CategoryRanking{Type: CategoryElimination, Entries: []Ranked{line("a", 1, 9000), eliminated("b", 2, 0, 2), eliminated("c", 3, 500, 1)}}
		got, err := paginate(cat, "a", 10, nil)
		if err != nil || !reflect.DeepEqual(usersOf(got.Podium), []string{"a"}) || !reflect.DeepEqual(usersOf(got.Entries), []string{"b", "c"}) {
			t.Fatalf("paginate() = %+v, %v, want a alone on the podium, b and c in the list", got, err)
		}
		// Eliminated with a distance above 0: not on the podium either.
		cat.Entries[1] = eliminated("b", 2, 3000, 2)
		got, err = paginate(cat, "a", 10, nil)
		if err != nil || !reflect.DeepEqual(usersOf(got.Podium), []string{"a"}) {
			t.Fatalf("podium %v, %v, want a alone", usersOf(got.Podium), err)
		}
	})
	t.Run("a participant in a double-or-nothing week is never on the podium", func(t *testing.T) {
		// Behind every survivor (README §2.3): ranked 3 after two of them, 4
		// after three.
		for _, survivors := range [][]string{{"a", "b"}, {"a", "b", "c"}} {
			cat := CategoryRanking{Type: CategoryElimination}
			for index, userID := range survivors {
				cat.Entries = append(cat.Entries, line(userID, index+1, 20000-index))
			}
			runner := line("r", len(survivors)+1, 10000)
			runner.Progress = &scoring.Progress{DoubleOrNothing: true}
			cat.Entries = append(cat.Entries, runner)
			got, err := paginate(cat, "r", 10, nil)
			if err != nil || !reflect.DeepEqual(usersOf(got.Podium), survivors) || !reflect.DeepEqual(usersOf(got.Entries), []string{"r"}) || got.Me.Rank != len(survivors)+1 {
				t.Fatalf("paginate() = %+v, %v, want %v on the podium, r in the list at its rank", got, err, survivors)
			}
		}
	})
	t.Run("everyone eliminated: an empty podium, every line in the list", func(t *testing.T) {
		eliminated := func(userID string, rank, meters, week int) Ranked {
			ranked := line(userID, rank, meters)
			ranked.Progress = &scoring.Progress{Status: scoring.StatusEliminated, EliminatedWeek: week}
			return ranked
		}
		cat := CategoryRanking{Type: CategoryElimination, Entries: []Ranked{eliminated("a", 1, 9000, 2), eliminated("b", 2, 5000, 1)}}
		got, err := paginate(cat, "a", 10, nil)
		if err != nil || got.Podium == nil || len(got.Podium) != 0 || !reflect.DeepEqual(usersOf(got.Entries), []string{"a", "b"}) {
			t.Fatalf("paginate() = %+v, %v, want an empty podium and a, b in the list", got, err)
		}
	})
	t.Run("a survivor at 0 then an eliminated participant above 0: an empty podium", func(t *testing.T) {
		survivor := line("a", 1, 0)
		survivor.Progress = &scoring.Progress{}
		out := line("b", 2, 5000)
		out.Progress = &scoring.Progress{Status: scoring.StatusEliminated, EliminatedWeek: 1}
		got, err := paginate(CategoryRanking{Type: CategoryElimination, Entries: []Ranked{survivor, out}}, "a", 10, nil)
		if err != nil || len(got.Podium) != 0 || !reflect.DeepEqual(usersOf(got.Entries), []string{"a", "b"}) {
			t.Fatalf("paginate() = %+v, %v, want an empty podium", got, err)
		}
	})
	t.Run("a line at 0 before a podium place: the podium takes the place after it", func(t *testing.T) {
		// Survivors ranked by progress: b ranked 2 with 0 m, c 3 with 5 km.
		cat := CategoryRanking{Type: CategoryElimination, Entries: []Ranked{line("a", 1, 9000), line("b", 2, 0), line("c", 3, 5000)}}
		got, err := paginate(cat, "a", 10, nil)
		if err != nil || !reflect.DeepEqual(usersOf(got.Podium), []string{"a", "c"}) || !reflect.DeepEqual(usersOf(got.Entries), []string{"b"}) {
			t.Fatalf("paginate() = %+v, %v, want a and c on the podium, b in the list", got, err)
		}
	})
	t.Run("a survivor with a negative progress and a distance: on the podium", func(t *testing.T) {
		// Ranked by progress, the zero value is the cumulative distance
		// (README §2.6, SC-API-682): at the start of a week, b's progress is
		// below 0, but b has run 9 km.
		survivor := line("b", 2, 9000)
		survivor.Progress = &scoring.Progress{ProgressMeters: new(-4000)}
		cat := CategoryRanking{Type: CategoryElimination, Entries: []Ranked{line("a", 1, 12000), survivor}}
		got, err := paginate(cat, "a", 10, nil)
		if err != nil || !reflect.DeepEqual(usersOf(got.Podium), []string{"a", "b"}) {
			t.Fatalf("podium %v, %v, want a and b", usersOf(got.Podium), err)
		}
	})
	t.Run("everyone at 0, at the start: an empty podium, every line paginated", func(t *testing.T) {
		cat := CategoryRanking{Type: CategoryCumulativeTime, Entries: []Ranked{line("a", 1, 0), line("b", 1, 0), line("c", 1, 0), line("d", 1, 0)}}
		got, err := paginate(cat, "a", 2, nil)
		if err != nil || len(got.Podium) != 0 || !reflect.DeepEqual(usersOf(got.Entries), []string{"a", "b"}) || got.Next == nil {
			t.Fatalf("paginate() = %+v, %v, want no podium and a first page of 2", got, err)
		}
	})
	t.Run("the abandoned one is my line", func(t *testing.T) {
		cat := CategoryRanking{Type: CategoryPoints, Entries: []Ranked{line("a", 1, 10), line("q", 0, 0)}}
		got, err := paginate(cat, "q", 1, nil)
		if err != nil || got.Me == nil || !got.Me.Abandoned {
			t.Fatalf("me %+v, %v, want the abandoned line", got.Me, err)
		}
	})
	cat := CategoryRanking{Type: CategoryCumulativeTime, Entries: []Ranked{
		line("a", 1, 9), line("b", 2, 8), line("c", 3, 7), line("d", 4, 6), line("e", 5, 5),
	}}
	version := versionOf(cat)
	t.Run("a ranking that changed refuses the cursor", func(t *testing.T) {
		moved := CategoryRanking{Type: cat.Type, Entries: []Ranked{
			line("a", 1, 9), line("b", 2, 8), line("c", 3, 7), line("d", 4, 6), line("e", 5, 6),
		}}
		_, err := paginate(moved, "a", 1, &Position{Category: cat.Type, Offset: 1, Version: version})
		if !isCode(err, apperr.CodeCursorInvalid, "") {
			t.Fatalf("err = %v, want cursor_invalid", err)
		}
	})
	t.Run("an elimination refuses the cursor, rank and value unchanged", func(t *testing.T) {
		// c leaves the podium: the lines after it move, so the cursor too.
		eliminated := CategoryRanking{Type: cat.Type, Entries: append([]Ranked(nil), cat.Entries...)}
		eliminated.Entries[2].Progress = &scoring.Progress{Status: scoring.StatusEliminated, EliminatedWeek: 2}
		_, err := paginate(eliminated, "a", 1, &Position{Category: cat.Type, Offset: 1, Version: version})
		if !isCode(err, apperr.CodeCursorInvalid, "") {
			t.Fatalf("err = %v, want cursor_invalid", err)
		}
	})
	t.Run("a double-or-nothing week starting or ending refuses the cursor, rank and value unchanged", func(t *testing.T) {
		running := CategoryRanking{Type: cat.Type, Entries: append([]Ranked(nil), cat.Entries...)}
		running.Entries[2].Progress = &scoring.Progress{DoubleOrNothing: true}
		for _, change := range []struct {
			now    CategoryRanking
			before string
		}{{running, version}, {cat, versionOf(running)}} {
			_, err := paginate(change.now, "a", 1, &Position{Category: cat.Type, Offset: 1, Version: change.before})
			if !isCode(err, apperr.CodeCursorInvalid, "") {
				t.Fatalf("err = %v, want cursor_invalid", err)
			}
		}
	})
	t.Run("a cursor past the end is refused", func(t *testing.T) {
		_, err := paginate(cat, "a", 1, &Position{Category: cat.Type, Offset: 3, Version: version})
		if !isCode(err, apperr.CodeValidationFailed, "cursor") {
			t.Fatalf("err = %v, want validation_failed on cursor", err)
		}
	})
	t.Run("the provisional points do not change the version", func(t *testing.T) {
		later := CategoryRanking{Type: cat.Type, Entries: append([]Ranked(nil), cat.Entries...)}
		p := 12
		later.Entries[0].Provisional = &p
		if versionOf(later) != version {
			t.Fatal("version changed with the provisional points alone")
		}
	})
}

func TestPage(t *testing.T) {
	c := twoWeeks(t)
	run := func(user string, seconds int) scoring.Activity {
		return scoring.Activity{UserID: user, SportCode: "run", StartedAt: c.StartsAt, DurationSeconds: seconds, DistanceMeters: meters(seconds)}
	}
	participants := []scoring.Participant{{UserID: "a"}, {UserID: "b"}, {UserID: "c"}, {UserID: "d"}, {UserID: "e"}, {UserID: "q", Abandoned: true}}
	activities := []scoring.Activity{run("a", 900), run("b", 800), run("c", 700), run("d", 600), run("e", 500)}
	service := func() *Service {
		return NewService(&fakeChallenges{c: c}, fakeProfiles{}, &fakeRepo{participants: participants, activities: activities}, clock.NewFake(c.StartsAt.Add(24*time.Hour)), 24*time.Hour)
	}
	actor := auth.Actor{ID: "e"}

	t.Run("limit absent: the whole leaderboard, as Get", func(t *testing.T) {
		got, err := service().Page(t.Context(), actor, "c1", PageRequest{})
		if err != nil {
			t.Fatal(err)
		}
		want, err := service().Get(t.Context(), actor, "c1")
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Categories) != len(want.Categories) {
			t.Fatalf("%d categories, want %d", len(got.Categories), len(want.Categories))
		}
		for i, cat := range got.Categories {
			if cat.Podium != nil || cat.Next != nil || !reflect.DeepEqual(cat.Entries, want.Categories[i].Entries) || cat.Me == nil || cat.Me.UserID != "e" {
				t.Fatalf("category %s = %+v, want every line, no podium nor cursor, and my line", cat.Type, cat)
			}
		}
	})

	t.Run("a category alone, a page, then the next", func(t *testing.T) {
		first, err := service().Page(t.Context(), actor, "c1", PageRequest{Category: CategoryCumulativeTime, Limit: 1})
		if err != nil {
			t.Fatal(err)
		}
		if len(first.Categories) != 1 || first.Categories[0].Type != CategoryCumulativeTime {
			t.Fatalf("categories %+v, want the time alone", first.Categories)
		}
		cat := first.Categories[0]
		if !reflect.DeepEqual(usersOf(cat.Podium), []string{"a", "b", "c"}) || !reflect.DeepEqual(usersOf(cat.Entries), []string{"d"}) || cat.Next == nil {
			t.Fatalf("first page %+v, want a b c, then d and a cursor", cat)
		}
		next, err := service().Page(t.Context(), actor, "c1", PageRequest{Category: CategoryCumulativeTime, Limit: 5, After: cat.Next})
		if err != nil {
			t.Fatal(err)
		}
		if got := next.Categories[0]; !reflect.DeepEqual(usersOf(got.Entries), []string{"e", "q"}) || got.Next != nil || len(got.Podium) != 3 {
			t.Fatalf("next page %+v, want e then q, the podium again, and the end", got)
		}
	})

	t.Run("refusals", func(t *testing.T) {
		timeCursor := &Position{Category: CategoryCumulativeTime, Offset: 1, Version: "x"}
		tests := []struct {
			name   string
			req    PageRequest
			code   apperr.Code
			fields string
		}{
			{"a negative limit", PageRequest{Limit: -1}, apperr.CodeValidationFailed, "limit"},
			{"a category not in the challenge", PageRequest{Category: CategoryPoints, Limit: 5}, apperr.CodeValidationFailed, "category"},
			{"a cursor of another category", PageRequest{Category: CategoryCumulativeDistance, Limit: 5, After: timeCursor}, apperr.CodeValidationFailed, "cursor"},
			{"a cursor of another state", PageRequest{Category: CategoryCumulativeTime, Limit: 5, After: timeCursor}, apperr.CodeCursorInvalid, ""},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				if _, err := service().Page(t.Context(), actor, "c1", tt.req); !isCode(err, tt.code, tt.fields) {
					t.Fatalf("err = %v, want %s %s", err, tt.code, tt.fields)
				}
			})
		}
	})

	t.Run("a challenge the actor may not see stays not found", func(t *testing.T) {
		notFound := apperr.New(apperr.CodeChallengeNotFound, nil)
		repo := &fakeRepo{}
		svc := NewService(&fakeChallenges{err: notFound}, fakeProfiles{}, repo, clock.NewFake(c.StartsAt), time.Hour)
		if _, err := svc.Page(t.Context(), actor, "c1", PageRequest{Category: CategoryPoints, Limit: 5}); !errors.Is(err, notFound) || repo.calls != 0 {
			t.Fatalf("err = %v after %d reads, want challenge_not_found before anything is read", err, repo.calls)
		}
	})
}

// TestPageWOD: each ranking of the WOD category has its own podium, pages,
// line of the reader and cursor (README §5.6, decision of 2026-12-01).
func TestPageWOD(t *testing.T) {
	c, repo, now := crossFit(t)
	loc := toronto(t)
	// e, of the men, has no score; a and b score the WOD of week 2, not
	// locked yet: provisional points.
	repo.participants = append(repo.participants, scoring.Participant{UserID: "e", Division: scoring.DivisionMen})
	repo.workouts = append(repo.workouts, scoring.Workout{
		Day: scoring.StartOfDay(2026, 6, 9, loc), Counting: scoring.ScoreReps,
		Results: []scoring.WODResult{{UserID: "a", Reps: 50}, {UserID: "b", Reps: 40}},
	})
	svc := NewService(&fakeChallenges{c: c}, fakeProfiles{}, repo, clock.NewFake(now), 24*time.Hour)
	actor := auth.Actor{ID: "b"}

	all, err := svc.Page(t.Context(), actor, "c1", PageRequest{})
	if err != nil {
		t.Fatal(err)
	}
	var divisions []string
	for _, cat := range all.Categories {
		divisions = append(divisions, cat.Division)
		if cat.Type != CategoryWOD || (cat.Me == nil) != (cat.Division == scoring.DivisionMen) {
			t.Errorf("%s = %+v, want b's line but in the men's ranking", cat.Division, cat)
		}
	}
	if !reflect.DeepEqual(divisions, []string{scoring.DivisionMen, scoring.DivisionWomen, scoring.RankingScratch}) {
		t.Fatalf("rankings of the WOD %v, want men, women, scratch", divisions)
	}
	if me := all.Categories[1].Me; me.Provisional == nil || *me.Provisional == 0 {
		t.Errorf("b in the women's ranking %+v, want provisional points", me)
	}
	// c, without a division, is only in the scratch.
	noDivision, err := svc.Page(t.Context(), auth.Actor{ID: "c"}, "c1", PageRequest{Category: CategoryWOD})
	if err != nil || noDivision.Categories[0].Me != nil || noDivision.Categories[1].Me != nil || noDivision.Categories[2].Me == nil {
		t.Errorf("c's lines %+v, %v; want the scratch one alone", noDivision, err)
	}

	for _, tt := range []struct {
		division             string
		podium, first, after []string
	}{
		{scoring.DivisionMen, []string{"a"}, []string{"e"}, []string{"d"}},
		{scoring.RankingScratch, []string{"b", "c", "a"}, []string{"e"}, []string{"d"}},
	} {
		first, err := svc.Page(t.Context(), actor, "c1", PageRequest{Category: CategoryWOD, Division: tt.division, Limit: 1})
		if err != nil || len(first.Categories) != 1 {
			t.Fatalf("%s: %+v, %v; want that ranking alone", tt.division, first, err)
		}
		cat := first.Categories[0]
		if cat.Division != tt.division || !reflect.DeepEqual(usersOf(cat.Podium), tt.podium) || !reflect.DeepEqual(usersOf(cat.Entries), tt.first) ||
			cat.Next == nil || cat.Next.Division != tt.division {
			t.Fatalf("%s, first page %+v; want podium %v, then %v and its cursor", tt.division, cat, tt.podium, tt.first)
		}
		next, err := svc.Page(t.Context(), actor, "c1", PageRequest{Category: CategoryWOD, Division: tt.division, Limit: 1, After: cat.Next})
		if err != nil || !reflect.DeepEqual(usersOf(next.Categories[0].Entries), tt.after) || next.Categories[0].Next != nil {
			t.Fatalf("%s, next page %+v, %v; want %v and the end", tt.division, next, err, tt.after)
		}
	}

	menCursor := &Position{Category: CategoryWOD, Division: scoring.DivisionMen, Offset: 1, Version: "x"}
	for _, tt := range []struct {
		name   string
		req    PageRequest
		fields string
	}{
		{"a division without a category", PageRequest{Division: scoring.DivisionMen}, "division"},
		{"a division of another category", PageRequest{Category: CategoryCumulativeTime, Division: scoring.DivisionMen}, "division"},
		{"an unknown division", PageRequest{Category: CategoryWOD, Division: "kids"}, "division"},
		{"a cursor of another division", PageRequest{Category: CategoryWOD, Division: scoring.DivisionWomen, Limit: 5, After: menCursor}, "cursor"},
		{"a cursor of a division, without it", PageRequest{Category: CategoryWOD, Limit: 5, After: menCursor}, "cursor"},
	} {
		if _, err := svc.Page(t.Context(), actor, "c1", tt.req); !isCode(err, apperr.CodeValidationFailed, tt.fields) {
			t.Errorf("%s: err = %v, want validation_failed on %s", tt.name, err, tt.fields)
		}
	}
}

// TestPageOverall: the overall ranking is cut as a category: its podium holds
// medallists only, and it comes with the categories or alone (README §2.6).
func TestPageOverall(t *testing.T) {
	challenge := twoWeeks(t)
	run := func(user string, seconds int) scoring.Activity {
		return scoring.Activity{UserID: user, SportCode: "run", StartedAt: challenge.StartsAt, DurationSeconds: seconds, DistanceMeters: meters(seconds)}
	}
	participants := []scoring.Participant{{UserID: "a"}, {UserID: "b"}, {UserID: "c"}, {UserID: "d"}, {UserID: "e"}, {UserID: "q", Abandoned: true}}
	// a, b and c take the gold, the silver and the bronze of week 1 of the time
	// and the distance; week 1 is the base week of the elimination: no medal.
	activities := []scoring.Activity{run("a", 900), run("b", 800), run("c", 700), run("d", 600), run("e", 500)}
	service := func(activities []scoring.Activity) *Service {
		repo := &fakeRepo{participants: participants, activities: activities}
		return NewService(&fakeChallenges{c: challenge}, fakeProfiles{}, repo, clock.NewFake(challenge.StartsAt.Add(24*time.Hour)), 24*time.Hour)
	}
	actor := auth.Actor{ID: "e"}
	page := func(t *testing.T, activities []scoring.Activity, request PageRequest) Page {
		t.Helper()
		got, err := service(activities).Page(t.Context(), actor, "c1", request)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	t.Run("without category: the categories and every line of the overall ranking", func(t *testing.T) {
		got := page(t, activities, PageRequest{})
		if len(got.Categories) != 3 || got.Overall == nil {
			t.Fatalf("%d categories, overall %+v, want the 3 categories and the overall ranking", len(got.Categories), got.Overall)
		}
		overall := got.Overall
		if overall.Type != CategoryOverall || overall.RankedCount != 5 || overall.Podium != nil || overall.Next != nil ||
			!reflect.DeepEqual(usersOf(overall.Entries), []string{"a", "b", "c", "d", "e", "q"}) {
			t.Fatalf("overall %+v, want every line, 5 ranked, no podium nor cursor", overall)
		}
		golds := []Medal{{Category: CategoryCumulativeTime, Week: 1, Place: 1}, {Category: CategoryCumulativeDistance, Week: 1, Place: 1}}
		if first := overall.Entries[0]; first.Rank != 1 || !reflect.DeepEqual(first.Medals, &Medals{Gold: 2, Won: golds}) {
			t.Fatalf("first line %+v, want rank 1 with the golds of week 1, no final medal before the end", first)
		}
		if overall.Me == nil || overall.Me.UserID != "e" || overall.Me.Rank != 4 || !reflect.DeepEqual(overall.Me.Medals, &Medals{}) {
			t.Fatalf("me %+v, want e at rank 4 without medal", overall.Me)
		}
	})

	t.Run("alone, a page, then the next, my line out of the page", func(t *testing.T) {
		first := page(t, activities, PageRequest{Category: CategoryOverall, Limit: 1})
		if len(first.Categories) != 0 || first.Overall == nil {
			t.Fatalf("page %+v, want the overall ranking alone", first)
		}
		overall := first.Overall
		if !reflect.DeepEqual(usersOf(overall.Podium), []string{"a", "b", "c"}) || !reflect.DeepEqual(usersOf(overall.Entries), []string{"d"}) ||
			overall.Next == nil || overall.Next.Category != CategoryOverall || overall.Me == nil || overall.Me.UserID != "e" {
			t.Fatalf("first page %+v, want a b c, then d, a cursor of the overall ranking and my line", overall)
		}
		next := page(t, activities, PageRequest{Category: CategoryOverall, Limit: 5, After: overall.Next}).Overall
		if !reflect.DeepEqual(usersOf(next.Entries), []string{"e", "q"}) || next.Next != nil || len(next.Podium) != 3 {
			t.Fatalf("next page %+v, want e then q, the podium again, and the end", next)
		}
		// b passes a: the ranks and the medals change, the cursor no longer holds.
		changed := []scoring.Activity{run("a", 800), run("b", 900), run("c", 700), run("d", 600), run("e", 500)}
		_, err := service(changed).Page(t.Context(), actor, "c1", PageRequest{Category: CategoryOverall, Limit: 5, After: overall.Next})
		if !isCode(err, apperr.CodeCursorInvalid, "") {
			t.Fatalf("err = %v, want cursor_invalid", err)
		}
	})

	t.Run("another category: no overall ranking", func(t *testing.T) {
		if got := page(t, activities, PageRequest{Category: CategoryCumulativeTime, Limit: 5}); got.Overall != nil {
			t.Fatalf("overall %+v, want none", got.Overall)
		}
	})

	t.Run("nobody has a medal: an empty podium", func(t *testing.T) {
		overall := page(t, nil, PageRequest{Category: CategoryOverall, Limit: 2}).Overall
		if overall.Podium == nil || len(overall.Podium) != 0 || !reflect.DeepEqual(usersOf(overall.Entries), []string{"a", "b"}) || overall.Entries[0].Rank != 1 {
			t.Fatalf("overall %+v, want an empty podium, then a and b tied first", overall)
		}
	})

	t.Run("a single medallist: those tied second without medal stay off the podium", func(t *testing.T) {
		overall := page(t, activities[:1], PageRequest{Limit: 1}).Overall
		if !reflect.DeepEqual(usersOf(overall.Podium), []string{"a"}) || !reflect.DeepEqual(usersOf(overall.Entries), []string{"b"}) || overall.Entries[0].Rank != 2 {
			t.Fatalf("overall %+v, want a alone on the podium, then b at rank 2", overall)
		}
	})

	t.Run("the cursor counts the medals", func(t *testing.T) {
		ranking := func(medals Medals) CategoryRanking {
			return CategoryRanking{Type: CategoryOverall, Entries: []Ranked{{Entry: scoring.Entry{UserID: "a", Rank: 1, Value: 2}, Medals: &medals}}}
		}
		if versionOf(ranking(Medals{Gold: 2})) == versionOf(ranking(Medals{Gold: 1, Silver: 1})) {
			t.Fatal("same version with other medals at the same rank and count")
		}
		fromTime := Medals{Gold: 1, Won: []Medal{{Category: CategoryCumulativeTime, Place: 1}}}
		fromPoints := Medals{Gold: 1, Won: []Medal{{Category: CategoryPoints, Place: 1}}}
		if versionOf(ranking(fromTime)) == versionOf(ranking(fromPoints)) {
			t.Fatal("same version with a medal from another category")
		}
	})

	t.Run("refusals", func(t *testing.T) {
		for name, test := range map[string]struct {
			request PageRequest
			fields  string
		}{
			"with a division": {PageRequest{Category: CategoryOverall, Division: scoring.DivisionMen}, "division"},
			"with a week":     {PageRequest{Category: CategoryOverall, Week: 1}, "week"},
		} {
			if _, err := service(activities).Page(t.Context(), actor, "c1", test.request); !isCode(err, apperr.CodeValidationFailed, test.fields) {
				t.Fatalf("%s: err = %v, want validation_failed on %s", name, err, test.fields)
			}
		}
	})

	t.Run("CrossFit challenge: none, and refused when asked for", func(t *testing.T) {
		crossFitChallenge, repo, now := crossFit(t)
		crossFitService := NewService(&fakeChallenges{c: crossFitChallenge}, fakeProfiles{}, repo, clock.NewFake(now), 24*time.Hour)
		got, err := crossFitService.Page(t.Context(), actor, "c1", PageRequest{})
		if err != nil || got.Overall != nil {
			t.Fatalf("overall %+v, err %v, want none", got.Overall, err)
		}
		if _, err := crossFitService.Page(t.Context(), actor, "c1", PageRequest{Category: CategoryOverall}); !isCode(err, apperr.CodeValidationFailed, "category") {
			t.Fatalf("err = %v, want validation_failed on category", err)
		}
	})
}
