//go:build integration

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/damchi/sport-challenge-api/internal/activity"
	"github.com/damchi/sport-challenge-api/internal/challenge"
	"github.com/damchi/sport-challenge-api/internal/closure"
	"github.com/damchi/sport-challenge-api/internal/leaderboard"
	"github.com/damchi/sport-challenge-api/internal/platform/auth"
	"github.com/damchi/sport-challenge-api/internal/platform/buildinfo"
	"github.com/damchi/sport-challenge-api/internal/wod"
)

// TestDivisionOnlyInTheWODRankings: a member who is not an admin finds the
// division of the others in the rankings of the WOD, and in no other answer
// about the challenge, ongoing then frozen (README §5.7).
func TestDivisionOnlyInTheWODRankings(t *testing.T) {
	fixture := newRecording(t)
	logger := slog.New(slog.DiscardHandler)
	services := wire(fixture.gdb, fixture.clock, logger, deletedAtAuth0{}, 24*time.Hour, buildinfo.Get())
	parts := fixture.crossFit([3]int{2026, 6, 1}, 3, "active", "2026-06-02")
	var crossFit string
	if err := fixture.pool.QueryRow(t.Context(), "SELECT w.challenge_id FROM wods w JOIN wod_parts p ON p.wod_id = w.id WHERE p.id = $1", parts[0]).Scan(&crossFit); err != nil {
		t.Fatal(err)
	}
	// A CrossFit challenge has no points category: its breakdown is read in
	// another challenge of the same members.
	points := fixture.challenge([3]int{2026, 6, 1}, 3, "active", false)
	reader := fixture.newUser("reader")
	fixture.join(crossFit, reader, "active")
	fixture.join(points, reader, "active")
	const setDivisions = `UPDATE participants SET division = CASE WHEN user_id = (SELECT created_by FROM challenges WHERE id = $1) THEN 'women' ELSE 'men' END WHERE challenge_id = $1`
	for _, statement := range []struct{ sql, challengeID string }{
		{`INSERT INTO categories (challenge_id, type, position) VALUES ($1, 'attendance', 6), ($1, 'wod', 7)`, crossFit},
		{`INSERT INTO categories (challenge_id, type, position, params) VALUES ($1, 'points', 4, '{"criteria": ["longest_duration"], "podium": 5, "min_session_seconds": 1200}')`, points},
		{setDivisions, crossFit},
		// Never so in production: it makes a leak from the participation visible.
		{setDivisions, points},
		{`WITH sessions AS (INSERT INTO activities (user_id, sport_code, started_at, duration_seconds)
			SELECT user_id, 'crossfit', '2026-06-02 22:00Z', 3600 FROM participants WHERE challenge_id = $1 RETURNING id, user_id)
			INSERT INTO wod_scores (activity_id, user_id, wod_part_id, score_type, time_seconds, rx)
			SELECT s.id, s.user_id, p.id, 'time', 300, true FROM sessions s, wod_parts p JOIN wods w ON w.id = p.wod_id WHERE p.position = 1 AND w.challenge_id = $1`, crossFit},
	} {
		if _, err := fixture.pool.Exec(t.Context(), statement.sql, statement.challengeID); err != nil {
			t.Fatal(err)
		}
	}

	handlers := testHandlers()
	handlers.challengeHandler = challenge.NewHandler(services.challenges)
	handlers.activityHandler = activity.NewHandler(services.activities)
	handlers.leaderboardHandler = leaderboard.NewHandler(services.leaderboards)
	handlers.wodHandler = wod.NewHandler(services.wods)
	options := routerOptions{allowedOrigins: []string{webOrigin}, ipLimiter: testLimiter(1000), userLimiter: testLimiter(1000)}
	router := newTestRouterWith(t, options, handlers, acceptingVerifier{}, func(context.Context, auth.Claims, string) (string, error) { return reader, nil })
	read := func(path string) []byte {
		t.Helper()
		request := httptest.NewRequest(http.MethodGet, "/api/v1/challenges"+path, nil)
		request.Header.Set("Authorization", "Bearer some.access.token")
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		if response.Code != http.StatusOK {
			t.Fatalf("GET %s: got %d %s, want 200", path, response.Code, response.Body)
		}
		return response.Body.Bytes()
	}
	// Whatever the name of the field, the value gives the division away.
	wantNone := func(state, answer string, body []byte) {
		t.Helper()
		for _, leak := range []string{"division", `"men"`, `"women"`} {
			if strings.Contains(string(body), leak) {
				t.Errorf("%s, %s: found %s in %s", state, answer, leak, body)
			}
		}
	}
	checkAnswers := func(frozen bool) {
		t.Helper()
		state := fmt.Sprintf("frozen %t", frozen)
		for _, answer := range []struct{ path, holds string }{
			{"?scope=public", crossFit},
			{"/" + crossFit, crossFit},
			{"/" + crossFit + "/participants", fixture.user},
			{"/" + crossFit + "/activities", fixture.user},
			{"/" + crossFit + "/participants/" + fixture.user + "/activities", "crossfit"},
			{"/" + crossFit + "/wods", parts[0]},
			{"/" + crossFit + "/leaderboard?category=attendance&limit=1", reader},
			{"/" + points + "/leaderboard", fixture.user},
			{"/" + points + "/participants/" + fixture.user + "/points", fmt.Sprintf(`"frozen":%t`, frozen)},
		} {
			body := read(answer.path)
			if !strings.Contains(string(body), answer.holds) {
				t.Errorf("%s, %s: no %s in %s", state, answer.path, answer.holds, body)
			}
			wantNone(state, answer.path, body)
		}
		// The reader's own standing gives their division, never another one.
		if mine := string(read("?scope=mine")); strings.Contains(mine, `"men"`) == frozen || strings.Contains(mine, `"women"`) {
			t.Errorf("%s, ?scope=mine: got %s, want the division of the reader alone, while ongoing", state, mine)
		}

		var board struct {
			Categories []json.RawMessage `json:"categories"`
		}
		if err := json.Unmarshal(read("/"+crossFit+"/leaderboard"), &board); err != nil {
			t.Fatal(err)
		}
		// The rankings of the WOD do give it: the divisions are there to leak.
		ranked := map[string]int{}
		for _, category := range board.Categories {
			var ranking struct {
				Type        string `json:"type"`
				Division    string `json:"division"`
				RankedCount int    `json:"ranked_count"`
			}
			if err := json.Unmarshal(category, &ranking); err != nil {
				t.Fatal(err)
			}
			if ranking.Type == leaderboard.CategoryWOD {
				ranked[ranking.Division] = ranking.RankedCount
				continue
			}
			ranked[ranking.Type] = ranking.RankedCount
			wantNone(state, "ranking "+ranking.Type, category)
		}
		if want := map[string]int{"attendance": 2, "men": 1, "women": 1, "scratch": 2}; !maps.Equal(ranked, want) {
			t.Errorf("%s: ranked %v, want %v", state, ranked, want)
		}
	}

	checkAnswers(false)
	fixture.clock.Set(toronto(t, 2026, 6, 23, 12))
	worker := closure.NewService(closure.NewRepository(fixture.gdb), leaderboard.NewRepository(fixture.gdb), fixture.clock, logger)
	if frozen, err := worker.FinalizeChallenges(t.Context()); err != nil || frozen.Challenges != 2 {
		t.Fatalf("FinalizeChallenges() = %+v, %v, want both challenges frozen", frozen, err)
	}
	checkAnswers(true)
}
