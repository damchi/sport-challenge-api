//go:build integration

package main

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/damchi/sport-challenge-api/internal/activity"
	"github.com/damchi/sport-challenge-api/internal/challenge"
	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/platform/auth"
	"github.com/damchi/sport-challenge-api/internal/platform/buildinfo"
	"github.com/damchi/sport-challenge-api/internal/platform/clock"
	"github.com/damchi/sport-challenge-api/internal/platform/db"
	"github.com/damchi/sport-challenge-api/internal/platform/db/testdb"
	"github.com/damchi/sport-challenge-api/internal/user"
)

// TestNewAccountNeedsADivision: a new account without a division neither
// creates nor joins a challenge, nor records an activity (profile_incomplete),
// until it chooses one; an account from before SC-API-285 is exempt
// (README §2.8).
func TestNewAccountNeedsADivision(t *testing.T) {
	pool := testdb.New(t)
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	gdb, err := db.NewGorm(pool, logger)
	if err != nil {
		t.Fatal(err)
	}
	svc := wire(gdb, clock.NewFake(recordNow), logger, deletedAtAuth0{}, 24*time.Hour, buildinfo.Get(), testSubjectKey)
	users, challenges, activities := svc.users, svc.challenges, svc.activities

	// An existing account: names, no division, exempt.
	var existing string
	if err := pool.QueryRow(t.Context(), `INSERT INTO users (auth_subject, first_name, last_name, division_required)
		VALUES ('email|existing', 'Ana', 'Lee', false) RETURNING id`).Scan(&existing); err != nil {
		t.Fatal(err)
	}
	newcomer, err := users.GetOrCreateBySubject(t.Context(), "email|newcomer", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := users.UpdateProfile(t.Context(), newcomer.ID, user.ProfileChanges{FirstName: new("Bo"), LastName: new("Ng")}); err != nil {
		t.Fatal(err)
	}

	// recordNow is Thursday 2026-06-11 in Toronto: the challenge starts today.
	draft := challenge.Draft{Title: "Division", Visibility: "public", Timezone: "America/Toronto", StartDate: "2026-06-11", Weeks: 2}
	distance := 5000
	run := activity.Draft{SportCode: "run", StartedAt: toronto(t, 2026, 6, 11, 7), DurationSeconds: 1500, DistanceMeters: &distance}

	c, err := challenges.Create(t.Context(), existing, draft)
	if err != nil {
		t.Fatalf("Create() by an exempt account without a division: %v", err)
	}
	if _, err := activities.Record(t.Context(), existing, nil, run); err != nil {
		t.Fatalf("Record() by an exempt account without a division: %v", err)
	}

	for id, want := range map[string]bool{existing: true, newcomer.ID: false} {
		if me, err := users.Profile(t.Context(), id); err != nil || me.ProfileComplete() != want {
			t.Fatalf("Profile(%s) = %+v, %v, want profile_complete %v", id, me, err, want)
		}
	}
	incomplete := apperr.New(apperr.CodeProfileIncomplete, nil)
	if _, err := challenges.Create(t.Context(), newcomer.ID, draft); !errors.Is(err, incomplete) {
		t.Fatalf("Create() without a division: %v, want profile_incomplete", err)
	}
	if _, err := challenges.Join(t.Context(), newcomer.ID, c.ID); !errors.Is(err, incomplete) {
		t.Fatalf("Join() without a division: %v, want profile_incomplete", err)
	}
	if _, err := activities.Record(t.Context(), newcomer.ID, nil, run); !errors.Is(err, incomplete) {
		t.Fatalf("Record() without a division: %v, want profile_incomplete", err)
	}

	if _, err := users.UpdateProfile(t.Context(), newcomer.ID, user.ProfileChanges{Division: new("men")}); err != nil {
		t.Fatal(err)
	}
	if _, err := challenges.Create(t.Context(), newcomer.ID, draft); err != nil {
		t.Fatalf("Create() with a division: %v", err)
	}
	if _, err := challenges.Join(t.Context(), newcomer.ID, c.ID); err != nil {
		t.Fatalf("Join() with a division: %v", err)
	}
	other, err := challenges.Create(t.Context(), newcomer.ID, draft)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := challenges.Join(t.Context(), existing, other.ID); err != nil {
		t.Fatalf("Join() by an exempt account without a division: %v", err)
	}
	if _, err := activities.Record(t.Context(), newcomer.ID, nil, run); err != nil {
		t.Fatalf("Record() with a division: %v", err)
	}
}

// TestAdminSetsTheDivisionOfAParticipation: the points of both divisions are
// computed again, the scratch unchanged, the challenge ongoing, then
// finished and frozen, the profile kept (README §2.12, Q16, Q19).
func TestAdminSetsTheDivisionOfAParticipation(t *testing.T) {
	r := newRecording(t)
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	svc := wire(r.gdb, r.clock, logger, deletedAtAuth0{}, 24*time.Hour, buildinfo.Get(), testSubjectKey)
	r.crossFit([3]int{2026, 6, 1}, 3, "active", "2026-06-02")
	var id string
	if err := r.pool.QueryRow(t.Context(), "SELECT challenge_id FROM wods").Scan(&id); err != nil {
		t.Fatal(err)
	}
	// Second behind the user, who has no division yet.
	second := r.newUser("second")
	r.join(id, second, "active")
	for _, sql := range []string{
		`INSERT INTO categories (challenge_id, type, position) VALUES ($1, 'wod', 7)`,
		`UPDATE participants SET division = 'women' WHERE challenge_id = $1 AND user_id <> (SELECT created_by FROM challenges WHERE id = $1)`,
		`UPDATE wods SET format = 'for_time' WHERE challenge_id = $1`,
		`WITH a AS (INSERT INTO activities (user_id, sport_code, started_at, duration_seconds)
			SELECT user_id, 'crossfit', '2026-06-02 22:00Z', 3600 FROM participants WHERE challenge_id = $1 RETURNING id, user_id)
			INSERT INTO wod_results (activity_id, user_id, wod_id, time_seconds, rx)
			SELECT a.id, a.user_id, w.id, CASE WHEN a.user_id = c.created_by THEN 300 ELSE 400 END, true
			FROM a, wods w JOIN challenges c ON c.id = w.challenge_id WHERE w.challenge_id = $1`,
	} {
		if _, err := r.pool.Exec(t.Context(), sql, id); err != nil {
			t.Fatal(err)
		}
	}
	actor, finished := auth.Actor{ID: r.newUser("admin"), Admin: true}, toronto(t, 2026, 6, 23, 12)
	for _, tt := range []struct {
		name, user, division string
		dryRun               bool
		at                   time.Time
		want                 apperr.Code
		points               []string // user, division, before, after
		stored               string   // division, journal lines, women frozen in the WOD, values of the last line
	}{
		{name: "someone who never joined", user: actor.ID, division: "men", at: recordNow, want: apperr.CodeNotFound, stored: "none 0 0"},
		{name: "an unknown division", user: r.user, division: "scratch", at: recordNow, want: apperr.CodeValidationFailed, stored: "none 0 0"},
		{name: "a preview", user: r.user, division: "women", dryRun: true, at: recordNow, points: []string{"first women 0 25", "second women 25 18"}, stored: "none 0 0"},
		{name: "a first division", user: r.user, division: "women", at: recordNow, points: []string{"first women 0 25", "second women 25 18"}, stored: `women 1 0 {"division": null} {"division": "women"}`},
		{name: "unchanged", user: r.user, division: "women", at: recordNow.Add(time.Minute), stored: "women 2 0 {} {}"},
		{name: "changed once finished", user: r.user, division: "men", at: finished, points: []string{"first men 0 25", "first women 25 0", "second women 18 25"}, stored: `men 3 1 {"division": "women"} {"division": "men"}`},
		{name: "changed once frozen", user: r.user, division: "women", at: finished.Add(time.Minute), points: []string{"first men 25 0", "first women 0 25", "second women 25 18"}, stored: `women 4 2 {"division": "men"} {"division": "women"}`},
	} {
		r.clock.Set(tt.at)
		previews, err := svc.memberCorrections.SetDivision(t.Context(), actor, id, tt.user, tt.division, "Division mal choisie", tt.dryRun)
		refusal, _ := errors.AsType[*apperr.Error](err)
		if tt.want == "" && (err != nil || len(previews) != 1) || tt.want != "" && (refusal == nil || refusal.Code != tt.want) {
			t.Fatalf("%s: SetDivision() = %+v, %v, want %q", tt.name, previews, err, tt.want)
		}
		var points []string
		for _, preview := range previews {
			for _, change := range preview.Points {
				name := map[string]string{r.user: "first", second: "second"}[change.User.ID]
				points = append(points, fmt.Sprint(name, " ", change.Division, " ", change.Before, " ", change.After))
			}
		}
		slices.Sort(points)
		if !slices.Equal(points, tt.points) {
			t.Errorf("%s: points %q, want %q", tt.name, points, tt.points)
		}
		var stored string
		if err := r.pool.QueryRow(t.Context(), `SELECT concat_ws(' ', coalesce(division, 'none'), (SELECT count(*) FROM admin_actions), coalesce((SELECT jsonb_path_query_first(payload, '$.rankings[*] ? (@.division == "women").entries.size()') FROM result_snapshot WHERE category_type = 'wod'), '0'),
			(SELECT concat_ws(' ', old_value, new_value) FROM admin_actions WHERE action = 'participant.division' AND target_type = 'participant'
				AND target_id = $2 AND challenge_ids = ARRAY[$1::uuid] ORDER BY created_at DESC, id DESC LIMIT 1))
			FROM participants WHERE challenge_id = $1 AND user_id = $2 AND (SELECT division FROM users WHERE id = $2) = 'women'`, id, r.user).Scan(&stored); err != nil || stored != tt.stored {
			t.Errorf("%s: stored %s, %v, want %s", tt.name, stored, err, tt.stored)
		}
	}
}
