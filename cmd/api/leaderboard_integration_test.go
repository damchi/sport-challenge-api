//go:build integration

package main

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/damchi/sport-challenge-api/internal/challenge"
	"github.com/damchi/sport-challenge-api/internal/leaderboard"
	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/platform/auth"
	"github.com/damchi/sport-challenge-api/internal/platform/buildinfo"
	"github.com/damchi/sport-challenge-api/internal/platform/clock"
	"github.com/damchi/sport-challenge-api/internal/platform/db"
	"github.com/damchi/sport-challenge-api/internal/platform/db/testdb"
	"github.com/damchi/sport-challenge-api/internal/scoring"
)

// leaderboardFixture wires the modules as run does, at recordNow (week 2 of
// the challenges below, 3.5 days before it ends): a runner who created and
// joined two challenges, and a stranger who never joined any.
type leaderboardFixture struct {
	t          *testing.T
	pool       *pgxpool.Pool
	svc        *leaderboard.Service
	challenges *challenge.Service
	runner     string
	stranger   string
	// quitter abandoned the private challenge.
	quitter string
	public  string
	private string
	deleted string
}

func newLeaderboardFixture(t *testing.T) leaderboardFixture {
	t.Helper()
	pool := testdb.New(t)
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	gdb, err := db.NewGorm(pool, logger)
	if err != nil {
		t.Fatal(err)
	}
	clk := clock.NewFake(recordNow)
	services := wire(gdb, clk, logger, deletedAtAuth0{}, 24*time.Hour, buildinfo.Get(), testSubjectKey)
	f := leaderboardFixture{t: t, pool: pool, svc: services.leaderboards, challenges: services.challenges}
	pseudoProfile := userProfile{pseudo: true}
	f.runner, f.stranger, f.quitter = insertUser(t, pool, "runner", pseudoProfile), insertUser(t, pool, "stranger", pseudoProfile), insertUser(t, pool, "quitter", pseudoProfile)

	start := toronto(t, 2026, 6, 1, 0)
	end := weeksAfter(t, start, 3)
	insertChallenge := func(visibility string, deleted bool) string {
		var deletedAt *time.Time
		if deleted {
			deletedAt = &recordNow
		}
		var id string
		if err := pool.QueryRow(t.Context(), `INSERT INTO challenges (title, visibility, timezone, starts_at, ends_at, created_by, deleted_at)
			VALUES ('Spring', $1, 'America/Toronto', $2, $3, $4, $5) RETURNING id`, visibility, start, end, f.runner, deletedAt).Scan(&id); err != nil {
			t.Fatal(err)
		}
		// The categories as the challenge module creates them.
		for _, c := range []struct{ typ, params string }{
			{challenge.CategoryCumulativeTime, `{}`},
			{challenge.CategoryCumulativeDistance, `{}`},
			{challenge.CategoryElimination, `{"sport": "run", "step_meters": 2000}`},
		} {
			if _, err := pool.Exec(t.Context(), `INSERT INTO categories (challenge_id, type, position, params)
				VALUES ($1, $2, (SELECT count(*) + 1 FROM categories WHERE challenge_id = $1), $3::jsonb)`, id, c.typ, c.params); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := pool.Exec(t.Context(), "INSERT INTO challenge_creators (challenge_id, user_id) VALUES ($1, $2)", id, f.runner); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(t.Context(), "INSERT INTO participants (challenge_id, user_id, joined_at) VALUES ($1, $2, $3)", id, f.runner, start); err != nil {
			t.Fatal(err)
		}
		return id
	}
	f.public, f.private, f.deleted = insertChallenge("public", false), insertChallenge("private", false), insertChallenge("private", true)
	if _, err := pool.Exec(t.Context(), `INSERT INTO participants (challenge_id, user_id, status, joined_at, abandoned_at)
		VALUES ($1, $2, 'abandoned', $3, $4)`, f.private, f.quitter, start, start.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}

	for _, run := range []struct {
		at       time.Time
		distance int
	}{{toronto(t, 2026, 6, 2, 7), 5000}, {toronto(t, 2026, 6, 10, 7), 6000}} {
		if _, err := pool.Exec(t.Context(), `INSERT INTO activities (user_id, sport_code, started_at, duration_seconds, distance_meters)
			VALUES ($1, 'run', $2, 1800, $3)`, f.runner, run.at, run.distance); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func TestLeaderboardOfAPublicChallengeIsOpenToAStranger(t *testing.T) {
	f := newLeaderboardFixture(t)

	got, err := f.svc.Get(t.Context(), auth.Actor{ID: f.stranger}, f.public)
	if err != nil {
		t.Fatal(err)
	}
	if !got.ComputedAt.Equal(recordNow) || len(got.Categories) != 3 {
		t.Fatalf("Get() = %+v, want 3 categories computed at %s", got, recordNow)
	}
	want := []struct {
		typ   string
		value int
	}{
		{leaderboard.CategoryCumulativeTime, 3600},
		{leaderboard.CategoryCumulativeDistance, 11000},
		{leaderboard.CategoryElimination, 11000},
	}
	for i, w := range want {
		c := got.Categories[i]
		if c.Type != w.typ || len(c.Entries) != 1 {
			t.Fatalf("category %d = %+v, want %s with the runner alone", i, c, w.typ)
		}
		if e := c.Entries[0]; e.UserID != f.runner || e.Rank != 1 || e.Value != w.value || e.Name.Pseudo == nil || *e.Name.Pseudo != "runner" || e.Name.FirstName == nil || *e.Name.FirstName != "Test" {
			t.Fatalf("%s entry = %+v, want the runner first with %d", w.typ, e, w.value)
		}
	}
	// 6 km so far in week 2, 1 km short of the 7 km the week asks for.
	p := got.Categories[2].Entries[0].Progress
	if p == nil || p.Status != scoring.StatusInProgress || p.MinimumMeters == nil || *p.MinimumMeters != 7000 || p.DistanceMeters != 6000 {
		t.Fatalf("progress = %+v, want in progress, 6000 of 7000 m", p)
	}
}

func TestLeaderboardOfAPrivateChallengeIsHiddenFromAStranger(t *testing.T) {
	f := newLeaderboardFixture(t)

	for name, tt := range map[string]struct{ actor, challenge string }{
		"private challenge, not a member":     {f.stranger, f.private},
		"missing challenge":                   {f.runner, "0b1c2d3e-4f50-4a61-8b72-93a4b5c6d7e8"},
		"deleted challenge, even its creator": {f.runner, f.deleted},
	} {
		_, err := f.svc.Get(t.Context(), auth.Actor{ID: tt.actor}, tt.challenge)
		var appErr *apperr.Error
		if !errors.As(err, &appErr) || appErr.Code != apperr.CodeChallengeNotFound {
			t.Fatalf("%s: error = %v, want challenge_not_found", name, err)
		}
	}
	// Its creator reads it, so does a participant who abandoned, and so does
	// an admin who is not in it (README §2.12); the deleted one stays hidden
	// from the admin too.
	if _, err := f.svc.Get(t.Context(), auth.Actor{ID: f.stranger, Admin: true}, f.deleted); !errors.Is(err, apperr.New(apperr.CodeChallengeNotFound, nil)) {
		t.Fatalf("admin, deleted challenge: error = %v, want challenge_not_found", err)
	}
	for name, actor := range map[string]auth.Actor{"creator": {ID: f.runner}, "participant who abandoned": {ID: f.quitter}, "admin not in it": {ID: f.stranger, Admin: true}} {
		got, err := f.svc.Get(t.Context(), actor, f.private)
		if err != nil {
			t.Fatalf("%s of the private challenge: %v", name, err)
		}
		// The quitter is listed, unranked, in every category.
		if entries := got.Categories[0].Entries; len(entries) != 2 || !entries[1].Abandoned || entries[1].UserID != f.quitter {
			t.Fatalf("%s: entries = %+v, want the runner then the quitter, who abandoned", name, entries)
		}
	}
}

// TestMyWeekIsTheLeaderboard checks that the standing of the runner in their
// list is their line in the leaderboard of each ongoing challenge, read at
// the same instant, and that the one who abandoned has none.
func TestMyWeekIsTheLeaderboard(t *testing.T) {
	f := newLeaderboardFixture(t)

	page, err := f.challenges.List(t.Context(), f.runner, challenge.ScopeMine, "", 20, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 2 {
		t.Fatalf("%d challenges, want the public and the private ones", len(page.Items))
	}
	for _, it := range page.Items {
		board, err := f.svc.Get(t.Context(), auth.Actor{ID: f.runner}, it.ID)
		if err != nil {
			t.Fatal(err)
		}
		if it.MyWeek == nil || it.MyWeek.Week != 2 || len(it.MyWeek.Rankings) != len(board.Categories) {
			t.Fatalf("%s: my week %+v, want week 2 in the %d categories", it.ID, it.MyWeek, len(board.Categories))
		}
		for i, c := range board.Categories {
			var ranked int
			var mine leaderboard.Ranked
			for _, e := range c.Entries {
				if e.Rank > 0 {
					ranked++
				}
				if e.UserID == f.runner {
					mine = e
				}
			}
			r := it.MyWeek.Rankings[i]
			if c.RankedCount != ranked {
				t.Fatalf("%s %s: leaderboard ranked count %d, want the %d ranked lines", it.ID, c.Type, c.RankedCount, ranked)
			}
			if r.Type != c.Type || r.Rank != mine.Rank || r.RankedCount != c.RankedCount || !reflect.DeepEqual(r.Progress, mine.Progress) {
				t.Fatalf("%s %s: %+v, want rank %d of %d with %+v", it.ID, c.Type, r, mine.Rank, ranked, mine.Progress)
			}
		}
		if p := it.MyWeek.Rankings[2].Progress; p == nil || !it.MyWeek.WeekEndsAt.Equal(p.WeekEndsAt) {
			t.Fatalf("%s: week ends at %s, want the end of the elimination week %+v", it.ID, it.MyWeek.WeekEndsAt, p)
		}
		if it.CurrentWeek != it.MyWeek.Week || !it.WeekEndsAt.Equal(it.MyWeek.WeekEndsAt) {
			t.Fatalf("%s: current week %d ending %s, want my week %d ending %s", it.ID, it.CurrentWeek, it.WeekEndsAt, it.MyWeek.Week, it.MyWeek.WeekEndsAt)
		}
	}

	quitter, err := f.challenges.List(t.Context(), f.quitter, challenge.ScopeMine, "", 20, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(quitter.Items) != 1 || quitter.Items[0].MyWeek != nil {
		t.Fatalf("quitter's list %+v, want the private challenge without a standing", quitter.Items)
	}
	// The current week is still given to the one who abandoned.
	if it := quitter.Items[0]; it.CurrentWeek != 2 || it.WeekEndsAt.IsZero() {
		t.Fatalf("quitter's challenge: week %d ending %s, want week 2", it.CurrentWeek, it.WeekEndsAt)
	}
}

// TestMyWeekFollowsTheReferenceSport: the rider's list and the leaderboard
// agree in a challenge of each reference sport: ride distances are real in the
// ride one only (README §2.4), walk times in the walk one only (§2.4 bis).
func TestMyWeekFollowsTheReferenceSport(t *testing.T) {
	f := newLeaderboardFixture(t)
	pseudoProfile := userProfile{pseudo: true}
	rider, rival := insertUser(t, f.pool, "rider", pseudoProfile), insertUser(t, f.pool, "rival", pseudoProfile)
	// The rider: 47 real km, 16.9 with the ride ratio; 5 h, 2 h with the walk
	// cap. The rival: 20 km in 3 h.
	for _, activity := range []struct {
		user, sport          string
		day, minutes, meters int
	}{{rider, "ride", 2, 30, 20000}, {rider, "ride", 9, 30, 23000}, {rider, "walk", 10, 240, 4000}, {rival, "run", 9, 180, 20000}} {
		exec(t, f.pool, `INSERT INTO activities (user_id, sport_code, started_at, duration_seconds, distance_meters)
			VALUES ($1, $2, $3, $4, $5)`, activity.user, activity.sport, toronto(t, 2026, 6, activity.day, 7), activity.minutes*60, activity.meters)
	}

	start := toronto(t, 2026, 6, 1, 0)
	for _, tt := range []struct {
		reference                  string
		wantTimeRank, wantDistRank int
	}{{"ride", 2, 1}, {"walk", 1, 2}, {"run", 2, 2}} {
		t.Run(tt.reference, func(t *testing.T) {
			var id string
			if err := f.pool.QueryRow(t.Context(), `INSERT INTO challenges (title, visibility, timezone, reference_sport, starts_at, ends_at, created_by)
				VALUES ('Reference', 'public', 'America/Toronto', $1, $2, $3, $4) RETURNING id`, tt.reference, start, weeksAfter(t, start, 3), f.runner).Scan(&id); err != nil {
				t.Fatal(err)
			}
			for position, category := range []struct{ typ, params string }{
				{challenge.CategoryCumulativeTime, `{}`},
				{challenge.CategoryCumulativeDistance, `{}`},
				{challenge.CategoryElimination, fmt.Sprintf(`{"sport": %q, "step_meters": 2000}`, tt.reference)},
			} {
				exec(t, f.pool, "INSERT INTO categories (challenge_id, type, position, params) VALUES ($1, $2, $3, $4::jsonb)", id, category.typ, position+1, category.params)
			}
			for _, user := range []string{rider, rival} {
				exec(t, f.pool, "INSERT INTO participants (challenge_id, user_id, joined_at) VALUES ($1, $2, $3)", id, user, start)
			}

			board, err := f.svc.Get(t.Context(), auth.Actor{ID: rider}, id)
			if err != nil {
				t.Fatal(err)
			}
			page, err := f.challenges.List(t.Context(), rider, challenge.ScopeMine, "", 20, nil)
			if err != nil {
				t.Fatal(err)
			}
			var mine *challenge.Standing
			for _, item := range page.Items {
				if item.ID == id {
					mine = item.MyWeek
				}
			}
			if mine == nil || len(mine.Rankings) != len(board.Categories) {
				t.Fatalf("my week %+v, want the %d categories", mine, len(board.Categories))
			}
			for index, category := range board.Categories {
				for _, entry := range category.Entries {
					ranking := mine.Rankings[index]
					if entry.UserID == rider && (ranking.Rank != entry.Rank || !reflect.DeepEqual(ranking.Progress, entry.Progress)) {
						t.Errorf("%s: my week %+v, leaderboard rank %d with %+v", category.Type, ranking, entry.Rank, entry.Progress)
					}
				}
			}
			if timeRank, distanceRank := mine.Rankings[0].Rank, mine.Rankings[1].Rank; timeRank != tt.wantTimeRank || distanceRank != tt.wantDistRank {
				t.Errorf("ranks: time %d, distance %d, want %d, %d", timeRank, distanceRank, tt.wantTimeRank, tt.wantDistRank)
			}
			if progress := mine.Rankings[2].Progress; tt.reference == "ride" && (progress == nil || progress.Status != scoring.StatusReached) {
				t.Errorf("elimination %+v, want reached, 23 km for a minimum of 22 (20 in week 1, plus 2)", progress)
			}
		})
	}
}

// TestRankedCountIsMyRankingCount: in week 3 of a challenge, the leaderboard
// and the runner's list count the same participants as ranked in each
// category: the one eliminated in week 2 is, the one who abandoned and the
// deleted account are not.
func TestRankedCountIsMyRankingCount(t *testing.T) {
	f := newLeaderboardFixture(t)
	pseudoProfile := userProfile{pseudo: true}
	dropped, gone := insertUser(t, f.pool, "dropped", pseudoProfile), insertUser(t, f.pool, "gone", pseudoProfile)

	// Four weeks from 2026-05-25: recordNow is in week 3, week 2 locked.
	start := toronto(t, 2026, 5, 25, 0)
	var id string
	if err := f.pool.QueryRow(t.Context(), `INSERT INTO challenges (title, visibility, timezone, starts_at, ends_at, created_by)
		VALUES ('Summer', 'public', 'America/Toronto', $1, $2, $3) RETURNING id`, start, weeksAfter(t, start, 4), f.runner).Scan(&id); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ typ, params string }{
		{challenge.CategoryCumulativeTime, `{}`},
		{challenge.CategoryCumulativeDistance, `{}`},
		{challenge.CategoryElimination, `{"sport": "run", "step_meters": 2000}`},
	} {
		exec(t, f.pool, `INSERT INTO categories (challenge_id, type, position, params)
			VALUES ($1, $2, (SELECT count(*) + 1 FROM categories WHERE challenge_id = $1), $3::jsonb)`, id, c.typ, c.params)
	}
	exec(t, f.pool, "INSERT INTO challenge_creators (challenge_id, user_id) VALUES ($1, $2)", id, f.runner)
	for _, u := range []string{f.runner, dropped, gone} {
		exec(t, f.pool, "INSERT INTO participants (challenge_id, user_id, joined_at) VALUES ($1, $2, $3)", id, u, start)
	}
	exec(t, f.pool, `INSERT INTO participants (challenge_id, user_id, status, joined_at, abandoned_at)
		VALUES ($1, $2, 'abandoned', $3, $4)`, id, f.quitter, start, start.Add(time.Hour))
	// runner: 5 then 8 km; dropped: nothing in week 1, under its 1 km, then
	// 1 km, under its double of 2 km: eliminated in week 2.
	for _, run := range []struct {
		user    string
		day, km int
	}{{f.runner, 26, 5}, {f.runner, 2, 8}, {dropped, 2, 1}, {gone, 26, 20}} {
		month := 5
		if run.day < 25 {
			month = 6
		}
		exec(t, f.pool, `INSERT INTO activities (user_id, sport_code, started_at, duration_seconds, distance_meters)
			VALUES ($1, 'run', $2, 1800, $3)`, run.user, toronto(t, 2026, month, run.day, 7), run.km*1000)
	}
	exec(t, f.pool, "UPDATE users SET anonymized_at = $1, pseudo = NULL WHERE id = $2", recordNow, gone)

	board, err := f.svc.Get(t.Context(), auth.Actor{ID: f.runner}, id)
	if err != nil {
		t.Fatal(err)
	}
	page, err := f.challenges.List(t.Context(), f.runner, challenge.ScopeMine, "", 20, nil)
	if err != nil {
		t.Fatal(err)
	}
	var mine *challenge.Standing
	for _, it := range page.Items {
		if it.ID == id {
			mine = it.MyWeek
		}
	}
	if mine == nil || mine.Week != 3 || len(mine.Rankings) != len(board.Categories) {
		t.Fatalf("my week %+v, want week 3 in the %d categories", mine, len(board.Categories))
	}
	for i, c := range board.Categories {
		if c.RankedCount != 2 || mine.Rankings[i].RankedCount != c.RankedCount {
			t.Fatalf("%s: leaderboard counts %d, my week %d, want the runner and dropped", c.Type, c.RankedCount, mine.Rankings[i].RankedCount)
		}
	}
	if p := board.Categories[2].Entries[1].Progress; board.Categories[2].Entries[1].UserID != dropped || p == nil || p.Status != scoring.StatusEliminated {
		t.Fatalf("second in the elimination: %+v, want dropped, eliminated", board.Categories[2].Entries[1])
	}
}

// TestBestResultIsTheFrozenLeaderboard: in the list, the best result of a
// finished challenge is the runner's best line of its frozen leaderboard: the
// deleted account ahead left out, the runner moves up to share the first
// rank in two categories, and the first of them is kept. The participant who
// abandoned gets none.
func TestBestResultIsTheFrozenLeaderboard(t *testing.T) {
	f := newLeaderboardFixture(t)
	pseudoProfile := userProfile{pseudo: true}
	other, gone := insertUser(t, f.pool, "other", pseudoProfile), insertUser(t, f.pool, "gone", pseudoProfile)

	// Three weeks from 2026-04-06, locked long before recordNow.
	start := toronto(t, 2026, 4, 6, 0)
	end := weeksAfter(t, start, 3)
	var id string
	if err := f.pool.QueryRow(t.Context(), `INSERT INTO challenges (title, visibility, timezone, starts_at, ends_at, created_by)
		VALUES ('April', 'public', 'America/Toronto', $1, $2, $3) RETURNING id`, start, end, f.runner).Scan(&id); err != nil {
		t.Fatal(err)
	}
	exec(t, f.pool, "INSERT INTO challenge_creators (challenge_id, user_id) VALUES ($1, $2)", id, f.runner)
	for _, u := range []string{f.runner, other, gone} {
		exec(t, f.pool, "INSERT INTO participants (challenge_id, user_id, joined_at) VALUES ($1, $2, $3)", id, u, start)
	}
	exec(t, f.pool, `INSERT INTO participants (challenge_id, user_id, status, joined_at, abandoned_at)
		VALUES ($1, $2, 'abandoned', $3, $4)`, id, f.quitter, start, start.Add(time.Hour))
	entry := func(user string, rank, value int) string {
		return fmt.Sprintf(`{"user_id":%q,"rank":%d,"value":%d,"abandoned":false}`, user, rank, value)
	}
	quit := fmt.Sprintf(`{"user_id":%q,"rank":0,"value":0,"abandoned":true}`, f.quitter)
	for _, c := range []struct {
		typ, params string
		entries     []string
	}{
		{challenge.CategoryCumulativeTime, `{}`, []string{entry(gone, 1, 9000), entry(f.runner, 2, 5000), entry(other, 3, 4000), quit}},
		{challenge.CategoryCumulativeDistance, `{}`, []string{entry(f.runner, 1, 20000), entry(other, 1, 20000), entry(gone, 3, 1000), quit}},
		{challenge.CategoryElimination, `{"sport": "run", "step_meters": 2000}`, []string{entry(other, 1, 20000), entry(f.runner, 2, 18000), entry(gone, 3, 1000), quit}},
	} {
		var category string
		if err := f.pool.QueryRow(t.Context(), `INSERT INTO categories (challenge_id, type, position, params)
			VALUES ($1, $2, (SELECT count(*) + 1 FROM categories WHERE challenge_id = $1), $3::jsonb) RETURNING id`, id, c.typ, c.params).Scan(&category); err != nil {
			t.Fatal(err)
		}
		exec(t, f.pool, `INSERT INTO result_snapshot (category_id, challenge_id, category_type, payload, created_at) VALUES ($1, $2, $3, $4, $5)`,
			category, id, c.typ, `{"entries":[`+strings.Join(c.entries, ",")+`]}`, end.Add(7*time.Hour))
	}
	exec(t, f.pool, "UPDATE users SET anonymized_at = $1, pseudo = NULL WHERE id = $2", recordNow, gone)

	bestOf := func(userID string) *challenge.Ranking {
		t.Helper()
		page, err := f.challenges.List(t.Context(), userID, challenge.ScopeMine, challenge.StatusFinished, 20, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Items) != 1 || page.Items[0].ID != id {
			t.Fatalf("finished challenges %+v, want April alone", page.Items)
		}
		return page.Items[0].BestResult
	}
	board, err := f.svc.Get(t.Context(), auth.Actor{ID: f.runner}, id)
	if err != nil {
		t.Fatal(err)
	}
	first := board.Categories[0]
	if first.RankedCount != 2 || first.Entries[0].UserID != f.runner || first.Entries[0].Rank != 1 {
		t.Fatalf("frozen time ranking %+v, want the runner first of 2", first)
	}
	want := &challenge.Ranking{Type: challenge.CategoryCumulativeTime, Rank: 1, RankedCount: first.RankedCount}
	if got := bestOf(f.runner); !reflect.DeepEqual(got, want) {
		t.Fatalf("runner's best result %+v, want %+v", got, want)
	}
	if got := bestOf(f.quitter); got != nil {
		t.Fatalf("quitter's best result %+v, want none", got)
	}
}

// TestElevationGainLeavesTheLeaderboard: the elevation gain is shown only
// (SC-API-149); entered on every activity, it changes no category.
func TestElevationGainLeavesTheLeaderboard(t *testing.T) {
	f := newLeaderboardFixture(t)
	before, err := f.svc.Get(t.Context(), auth.Actor{ID: f.runner}, f.public)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(t.Context(), "UPDATE activities SET elevation_gain_meters = 1500 WHERE user_id = $1", f.runner); err != nil {
		t.Fatal(err)
	}
	after, err := f.svc.Get(t.Context(), auth.Actor{ID: f.runner}, f.public)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("Get() with elevation gain = %+v, want %+v", after, before)
	}
}

// TestCrossFitChallengeFromCreationToItsEmptyLeaderboard: a CrossFit
// challenge has the WOD alone (README §2.1, SC-API-274, Q-U),
// in its detail, in the list and in its leaderboard, empty yet.
func TestCrossFitChallengeFromCreationToItsEmptyLeaderboard(t *testing.T) {
	f := newLeaderboardFixture(t)
	if _, err := f.pool.Exec(t.Context(), "UPDATE users SET division = 'women' WHERE id = $1", f.runner); err != nil {
		t.Fatal(err)
	}
	crossfit := scoring.CrossFitSport
	created, err := f.challenges.Create(t.Context(), f.runner, challenge.Draft{
		Title: "WOD spring", Visibility: challenge.VisibilityPublic, Timezone: "America/Toronto",
		StartDate: "2026-06-11", Weeks: 2, ReferenceSport: &crossfit,
	})
	if err != nil {
		t.Fatal(err)
	}
	detail, err := f.challenges.Get(t.Context(), auth.Actor{ID: f.stranger}, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	page, err := f.challenges.List(t.Context(), f.runner, challenge.ScopeMine, "", 20, nil)
	if err != nil {
		t.Fatal(err)
	}
	board, err := f.svc.Get(t.Context(), auth.Actor{ID: f.stranger}, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range detail.Categories {
		got = append(got, fmt.Sprintf("%s@%d", c.Type, c.Position))
	}
	for _, it := range page.Items {
		if it.ID == created.ID && it.MyWeek != nil {
			for _, r := range it.MyWeek.Rankings {
				got = append(got, "mine:"+r.Type)
			}
		}
	}
	for _, c := range board.Categories {
		got = append(got, c.Type+"/"+c.Division)
		for _, e := range c.Entries {
			if e.Value != 0 {
				t.Fatalf("%s %s: %+v, want nothing scored yet", c.Type, c.Division, e)
			}
		}
	}
	// The list gives the WOD in the runner's division, then at scratch.
	want := []string{"wod@7", "mine:wod", "mine:wod", "wod/men", "wod/women", "wod/scratch"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("categories %v, want %v", got, want)
	}
}

// TestMyWeekOfACrossFitChallenge: with a CrossFit challenge and a running one
// in the same list, the CrossFit lines are those of its leaderboard at the
// same instant: the WOD in the participant's division and at the scratch, or at the scratch alone without a division.
func TestMyWeekOfACrossFitChallenge(t *testing.T) {
	r := newRecording(t)
	services := wire(r.gdb, r.clock, slog.New(slog.NewJSONHandler(io.Discard, nil)), deletedAtAuth0{}, 24*time.Hour, buildinfo.Get(), testSubjectKey)
	crossFit, wodID := r.crossFit([3]int{2026, 6, 1}, 3, "active", "2026-06-02")
	running := r.challenge([3]int{2026, 6, 1}, 3, "active", false)
	r.distanceCategory(running, "Running", `{"run": 1}`)
	man, undivided := r.newUser("man"), r.newUser("undivided")
	divisions := map[string]string{r.user: "women", man: "men", undivided: ""}
	for _, userID := range []string{man, undivided} {
		r.join(crossFit, userID, "active")
		r.join(running, userID, "active")
	}
	exec(t, r.pool, "INSERT INTO categories (challenge_id, type, position) VALUES ($1, 'wod', 7)", crossFit)
	// The WOD of week 1 is for time; a Tabata of week 2, not locked yet:
	// provisional points.
	exec(t, r.pool, `INSERT INTO wods (challenge_id, day, created_by, format, variant, parts) VALUES ($1, '2026-06-09', $2, 'tabata', 'total', '[]')`, crossFit, r.user)
	// The fastest of week 1, locked, is first at the scratch.
	scores := map[string]int{r.user: 300, man: 200, undivided: 250} // seconds in week 1, reps in week 2
	scratchRanks := map[string]int{man: 1, undivided: 2, r.user: 3}
	for userID, division := range divisions {
		exec(t, r.pool, "UPDATE participants SET division = NULLIF($3, '') WHERE challenge_id = $1 AND user_id = $2", crossFit, userID, division)
		exec(t, r.pool, `WITH a AS (INSERT INTO activities (user_id, sport_code, started_at, duration_seconds) VALUES ($1, 'crossfit', '2026-06-02 22:00Z', 3600) RETURNING id)
			INSERT INTO wod_results (activity_id, user_id, wod_id, time_seconds, rx) SELECT id, $1, $2, $3, true FROM a`, userID, wodID, scores[userID])
		exec(t, r.pool, `WITH a AS (INSERT INTO activities (user_id, sport_code, started_at, duration_seconds) VALUES ($1, 'crossfit', '2026-06-09 22:00Z', 3600) RETURNING id)
			INSERT INTO wod_results (activity_id, user_id, wod_id, reps, rx)
			SELECT a.id, $1, d.id, $2, true FROM a, wods d WHERE d.challenge_id = $3 AND d.day = '2026-06-09'`, userID, scores[userID], crossFit)
	}

	for userID, division := range divisions {
		page, err := services.challenges.List(t.Context(), userID, challenge.ScopeMine, "", 20, nil)
		if err != nil || len(page.Items) != 2 {
			t.Fatalf("List() = %+v, %v, want both challenges", page.Items, err)
		}
		for _, item := range page.Items {
			board, err := services.leaderboards.Get(t.Context(), auth.Actor{ID: userID}, item.ID)
			if err != nil {
				t.Fatal(err)
			}
			var want []challenge.Ranking
			for _, category := range board.Categories {
				if category.Division != "" && category.Division != division && category.Division != scoring.RankingScratch {
					continue
				}
				for _, entry := range category.Entries {
					if entry.UserID == userID {
						want = append(want, challenge.Ranking{
							Type: category.Type, Division: category.Division, Rank: entry.Rank, RankedCount: category.RankedCount,
							Progress: entry.Progress, Provisional: entry.Provisional,
						})
					}
				}
			}
			lines := 1 // the running challenge: its distance
			if item.ID == crossFit {
				lines = 2
				if division == "" {
					lines = 1
				}
			}
			if item.MyWeek == nil || len(want) != lines || !reflect.DeepEqual(item.MyWeek.Rankings, want) {
				t.Fatalf("%q, %s: my week %+v, want the %d lines %+v", division, item.Title, item.MyWeek, lines, want)
			}
			if scratch := want[lines-1]; item.ID == crossFit && (scratch.Rank != scratchRanks[userID] || scratch.RankedCount != 3 || scratch.Provisional == nil || *scratch.Provisional == 0) {
				t.Errorf("%q: scratch line %+v, want rank %d of 3 with provisional points", division, scratch, scratchRanks[userID])
			}
		}
	}
}

// TestEliminationRankingRuleOfTheChallenge: in week 2, the survivors of the
// elimination are ranked by total progress in a challenge with the rule
// (README §2.3), by cumulative distance in one set as finished before it, in
// the leaderboard and in the runner's list alike. The runner runs 5 then 6 km
// (+1 km, 11 km), the climber 1 then 3 km (+2 km, 4 km).
func TestEliminationRankingRuleOfTheChallenge(t *testing.T) {
	f := newLeaderboardFixture(t)
	var climber string
	if err := f.pool.QueryRow(t.Context(), "INSERT INTO users (auth_subject, pseudo) VALUES ('climber', 'climber') RETURNING id").Scan(&climber); err != nil {
		t.Fatal(err)
	}
	exec(t, f.pool, `INSERT INTO participants (challenge_id, user_id, joined_at) SELECT id, $1, starts_at FROM challenges WHERE id IN ($2, $3)`, climber, f.public, f.private)
	exec(t, f.pool, `INSERT INTO activities (user_id, sport_code, started_at, duration_seconds, distance_meters)
		VALUES ($1, 'run', $2, 1800, 1000), ($1, 'run', $3, 1800, 3000)`, climber, toronto(t, 2026, 6, 2, 7), toronto(t, 2026, 6, 10, 7))
	exec(t, f.pool, `UPDATE challenges SET elimination_progress_ranking = false WHERE id = $1`, f.private)

	page, err := f.challenges.List(t.Context(), f.runner, challenge.ScopeMine, "", 20, nil)
	if err != nil || len(page.Items) != 2 {
		t.Fatalf("List() = %d challenges, err = %v, want the public and the private ones", len(page.Items), err)
	}
	for _, it := range page.Items {
		board, err := f.svc.Get(t.Context(), auth.Actor{ID: f.runner}, it.ID)
		if err != nil {
			t.Fatal(err)
		}
		want := map[string]string{f.public: climber, f.private: f.runner}[it.ID]
		if first := board.Categories[2].Entries[0]; first.UserID != want || first.Rank != 1 {
			t.Fatalf("%s: elimination led by %+v, want %s", it.ID, first, want)
		}
		wantMine := map[bool]int{true: 1, false: 2}[want == f.runner]
		if it.MyWeek == nil || it.MyWeek.Rankings[2].Rank != wantMine {
			t.Fatalf("%s: my week %+v, want rank %d in the elimination", it.ID, it.MyWeek, wantMine)
		}
	}
}
