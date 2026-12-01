//go:build integration

package wod

import (
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/damchi/sport-challenge-api/internal/challenge"
	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/platform/auth"
	"github.com/damchi/sport-challenge-api/internal/platform/clock"
	"github.com/damchi/sport-challenge-api/internal/platform/db"
	"github.com/damchi/sport-challenge-api/internal/platform/db/testdb"
)

// setup gives a service at 2026-03-03, during week 1, its pool, a creator, a
// participant and an outsider, and private challenges of 3 weeks from Monday
// 2026-03-02 in Toronto, of the reference sports given, the last one deleted.
func setup(t *testing.T, sports ...string) (*Service, *pgxpool.Pool, map[string]string, []string) {
	t.Helper()
	pool := testdb.New(t)
	gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	exec := func(sql string, args ...any) {
		if _, err := pool.Exec(t.Context(), sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	users, ids := map[string]string{}, make([]string, len(sports))
	for _, name := range []string{"creator", "participant", "outsider"} {
		var id string
		if err := pool.QueryRow(t.Context(), "INSERT INTO users (auth_subject) VALUES ($1) RETURNING id", "email|"+name).Scan(&id); err != nil {
			t.Fatal(err)
		}
		users[name] = id
	}
	for i, sport := range sports {
		if err := pool.QueryRow(t.Context(), `INSERT INTO challenges (title, visibility, timezone, reference_sport, starts_at, ends_at, created_by)
			VALUES ('Spring', 'private', 'America/Toronto', $1, '2026-03-02 05:00Z', '2026-03-23 04:00Z', $2) RETURNING id`, sport, users["creator"]).Scan(&ids[i]); err != nil {
			t.Fatal(err)
		}
		exec("INSERT INTO challenge_creators (challenge_id, user_id) VALUES ($1, $2)", ids[i], users["creator"])
		exec("INSERT INTO participants (challenge_id, user_id, status, joined_at) VALUES ($1, $2, 'active', '2026-03-01Z'), ($1, $3, 'active', '2026-03-01Z')",
			ids[i], users["creator"], users["participant"])
	}
	exec("UPDATE challenges SET deleted_at = '2026-03-03Z' WHERE id = $1", ids[len(ids)-1])
	clk := clock.NewFake(time.Date(2026, 3, 3, 12, 0, 0, 0, time.UTC))
	challenges := challenge.NewService(challenge.NewRepository(gdb), nil, nil, nil, clk)
	return NewService(challenges, NewRepository(gdb), clk), pool, users, ids
}

// counts are the WODs and the parts stored.
func counts(t *testing.T, pool *pgxpool.Pool) (wods, parts int) {
	t.Helper()
	if err := pool.QueryRow(t.Context(), "SELECT (SELECT count(*) FROM wods), (SELECT count(*) FROM wod_parts)").Scan(&wods, &parts); err != nil {
		t.Fatal(err)
	}
	return wods, parts
}

func TestCreate(t *testing.T) {
	svc, pool, users, ids := setup(t, "crossfit", "crossfit")
	draft := valid()
	draft.Title = ptr(" Fran ")
	w, err := svc.Create(t.Context(), users["creator"], ids[0], draft)
	if err != nil || w.ID == "" || len(w.Parts) != 2 || w.Parts[0].ID == "" || w.Parts[1].WODID != w.ID || *w.Title != "Fran" {
		t.Fatalf("Create() = %+v, %v", w, err)
	}
	var stored string
	if err := pool.QueryRow(t.Context(), `SELECT w.day || ' ' || w.title || ' ' || string_agg(p.position || ':' || p.score_type || ':' ||
		coalesce(p.time_cap_seconds::text, p.load_unit), ',' ORDER BY p.position)
		FROM wods w JOIN wod_parts p ON p.wod_id = w.id WHERE w.id = $1 AND w.created_by = $2 GROUP BY w.id`, w.ID, users["creator"]).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if want := "2026-03-10 Fran 1:time:600,2:load:kg"; stored != want {
		t.Errorf("stored %q, want %q", stored, want)
	}
	// The same day again, even with other parts: refused, nothing written.
	draft.Parts = draft.Parts[:1]
	if _, err := svc.Create(t.Context(), users["creator"], ids[0], draft); code(err) != apperr.CodeWODDayTaken {
		t.Errorf("Create() the same day = %v, want wod_day_taken", err)
	}
	if wods, parts := counts(t, pool); wods != 1 || parts != 2 {
		t.Errorf("stored %d wods, %d parts, want 1 and 2", wods, parts)
	}
}

func TestCreateRefused(t *testing.T) {
	svc, pool, users, ids := setup(t, "crossfit", "run", "crossfit")
	for _, tt := range []struct {
		name, actor, challenge, day string
		want                        apperr.Code
	}{
		{"a participant", "participant", ids[0], "", apperr.CodeForbidden},
		{"an outsider of a private challenge", "outsider", ids[0], "", apperr.CodeChallengeNotFound},
		{"a deleted challenge", "creator", ids[2], "", apperr.CodeChallengeNotFound},
		{"a missing challenge", "creator", "00000000-0000-0000-0000-000000000000", "", apperr.CodeChallengeNotFound},
		{"a challenge not CrossFit", "creator", ids[1], "", apperr.CodeNotCrossFitChallenge},
		// Midnight in Toronto ends it, 4 am UTC: the window is the challenge's.
		{"the day after the challenge", "creator", ids[0], "2026-03-23", apperr.CodeValidationFailed},
	} {
		draft := valid()
		if tt.day != "" {
			draft.Day = tt.day
		}
		if _, err := svc.Create(t.Context(), users[tt.actor], tt.challenge, draft); code(err) != tt.want {
			t.Errorf("%s: Create() = %v, want %s", tt.name, err, tt.want)
		}
	}
	if wods, parts := counts(t, pool); wods != 0 || parts != 0 {
		t.Errorf("stored %d wods, %d parts, want none", wods, parts)
	}
}

// Two creations of the same day at once: the constraint keeps one (Q3).
func TestCreateRace(t *testing.T) {
	svc, pool, users, ids := setup(t, "crossfit", "crossfit")
	errs := make([]error, 4)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Go(func() { _, errs[i] = svc.Create(t.Context(), users["creator"], ids[0], valid()) })
	}
	wg.Wait()
	taken := 0
	for _, err := range errs {
		if code(err) == apperr.CodeWODDayTaken {
			taken++
		} else if err != nil {
			t.Errorf("Create() = %v", err)
		}
	}
	if wods, parts := counts(t, pool); taken != len(errs)-1 || wods != 1 || parts != 2 {
		t.Errorf("%d wod_day_taken, %d wods, %d parts stored, want %d, 1 and 2", taken, wods, parts, len(errs)-1)
	}
}

// The WODs of a challenge, by day, the next weeks shown to its creators only,
// a scored part no longer editable (Q8, Q9).
func TestList(t *testing.T) {
	svc, pool, users, ids := setup(t, "crossfit", "crossfit", "crossfit")
	for _, w := range []struct{ challenge, day string }{{ids[0], "2026-03-04"}, {ids[0], "2026-03-10"}, {ids[0], "2026-03-02"}, {ids[1], "2026-03-03"}} {
		draft := valid()
		draft.Day = w.day
		if _, err := svc.Create(t.Context(), users["creator"], w.challenge, draft); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(t.Context(), `WITH a AS (INSERT INTO activities (user_id, sport_code, started_at, duration_seconds)
		VALUES ($1, 'crossfit', '2026-03-03 12:00Z', 1800) RETURNING id, user_id)
		INSERT INTO wod_scores (activity_id, user_id, wod_part_id, score_type, time_seconds, rx)
		SELECT a.id, a.user_id, p.id, 'time', 300, true FROM a, wods w JOIN wod_parts p ON p.wod_id = w.id
		WHERE w.challenge_id = $2 AND w.day = '2026-03-04' AND p.position = 1`, users["participant"], ids[0]); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		actor auth.Actor
		want  string
	}{
		{auth.Actor{ID: users["creator"]}, "2026-03-02:true,true 2026-03-04:false,true 2026-03-10:true,true"},
		{auth.Actor{ID: users["outsider"], Admin: true}, "2026-03-02:true,true 2026-03-04:false,true 2026-03-10:true,true"},
		{auth.Actor{ID: users["participant"]}, "2026-03-02:true,true 2026-03-04:false,true"},
	} {
		wods, err := svc.List(t.Context(), tt.actor, ids[0])
		var got []string
		for _, w := range wods {
			var parts []string
			for i, p := range w.Parts {
				if p.Position != i+1 || p.WODID != w.ID {
					t.Errorf("part %+v of wod %s out of order", p, w.ID)
				}
				parts = append(parts, fmt.Sprint(p.Editable))
			}
			got = append(got, w.Day+":"+strings.Join(parts, ","))
		}
		if err != nil || strings.Join(got, " ") != tt.want {
			t.Errorf("List(%+v) = %q, %v, want %q", tt.actor, strings.Join(got, " "), err, tt.want)
		}
	}
	for _, tt := range []struct {
		name, actor, challenge string
		want                   apperr.Code
	}{
		{"an outsider of a private challenge", "outsider", ids[0], apperr.CodeChallengeNotFound},
		{"a deleted challenge", "creator", ids[2], apperr.CodeChallengeNotFound},
	} {
		if _, err := svc.List(t.Context(), auth.Actor{ID: users[tt.actor]}, tt.challenge); code(err) != tt.want {
			t.Errorf("%s: List() = %v, want %s", tt.name, err, tt.want)
		}
	}
}
