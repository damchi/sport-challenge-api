//go:build integration

package main

import (
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/damchi/sport-challenge-api/internal/admin"
	"github.com/damchi/sport-challenge-api/internal/challenge"
	"github.com/damchi/sport-challenge-api/internal/closure"
	"github.com/damchi/sport-challenge-api/internal/leaderboard"
	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/platform/auth"
	"github.com/damchi/sport-challenge-api/internal/platform/buildinfo"
)

// TestAdminDeletesAScoredWOD: in a finished and frozen challenge (README
// §2.12, Q11), its scores go, the activities stay and count, the journal
// keeps no score, and a preview or a refusal writes nothing.
func TestAdminDeletesAScoredWOD(t *testing.T) {
	r := newRecording(t)
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	svc := wire(r.gdb, r.clock, logger, deletedAtAuth0{}, 24*time.Hour, buildinfo.Get())
	parts := r.crossFit([3]int{2026, 6, 1}, 3, "active", "2026-06-02")
	other := r.challenge([3]int{2026, 6, 1}, 3, "active", false)
	var id, wodID string
	if err := r.pool.QueryRow(t.Context(), `SELECT w.challenge_id, w.id FROM wods w JOIN wod_parts p ON p.wod_id = w.id WHERE p.id = $1`, parts[0]).Scan(&id, &wodID); err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{
		`INSERT INTO categories (challenge_id, type, position) VALUES ($1, 'attendance', 6), ($1, 'wod', 7)`,
		`UPDATE challenges SET reference_sport = 'crossfit' WHERE id <> $1`,
		`WITH a AS (INSERT INTO activities (user_id, sport_code, started_at, duration_seconds)
			SELECT user_id, 'crossfit', '2026-06-02 22:00Z', 3600 FROM participants WHERE challenge_id = $1 RETURNING id, user_id)
			INSERT INTO wod_scores (activity_id, user_id, wod_part_id, score_type, time_seconds, rx) SELECT a.id, a.user_id, p.id, 'time', 300, true FROM a, wod_parts p WHERE p.position = 1`,
	} {
		if _, err := r.pool.Exec(t.Context(), sql, id); err != nil {
			t.Fatal(err)
		}
	}
	r.clock.Set(toronto(t, 2026, 6, 23, 12))
	if _, err := closure.NewService(closure.NewRepository(r.gdb), leaderboard.NewRepository(r.gdb), r.clock, logger).FinalizeChallenges(t.Context()); err != nil {
		t.Fatal(err)
	}
	actor := auth.Actor{ID: r.newUser("admin"), Admin: true}
	_, err := svc.wods.AdminDelete(t.Context(), auth.Actor{ID: r.user}, id, wodID)
	if e, _ := errors.AsType[*apperr.Error](err); e == nil || e.Code != apperr.CodeNotFound {
		t.Errorf("AdminDelete() by its creator, not an admin = %v, want 404 not_found", err)
	}
	for _, tt := range []struct {
		name, challenge string
		dryRun          bool
		want            apperr.Code
		stored          string // WODs, scores, activities, journal lines
	}{
		{"not a CrossFit challenge", r.challenge([3]int{2026, 6, 1}, 3, "active", false), false, apperr.CodeNotCrossFitChallenge, "1 1 1 0"},
		{"a wod of another challenge", other, false, apperr.CodeWODNotFound, "1 1 1 0"},
		{"a preview", id, true, "", "1 1 1 0"},
		{"the deletion", id, false, "", "0 0 1 1"},
		{"deleted before", id, false, apperr.CodeWODNotFound, "0 0 1 1"},
	} {
		previews, err := svc.wodCorrections.Delete(t.Context(), actor, tt.challenge, wodID, "WOD en double", tt.dryRun)
		e, _ := errors.AsType[*apperr.Error](err)
		if tt.want == "" && (err != nil || len(previews) != 1) || tt.want != "" && (e == nil || e.Code != tt.want) {
			t.Fatalf("%s: Delete() = %+v, %v, want %q", tt.name, previews, err, tt.want)
		}
		var stored string
		if err := r.pool.QueryRow(t.Context(), `SELECT concat_ws(' ', (SELECT count(*) FROM wods WHERE challenge_id = $1), (SELECT count(*) FROM wod_scores),
			(SELECT count(*) FROM activities), (SELECT count(*) FROM admin_actions WHERE action = 'wod.delete' AND target_type = 'wod' AND target_id = $2
				AND challenge_ids = ARRAY[$1::uuid] AND new_value IS NULL AND old_value = $3))`, id, wodID, `{"day": "2026-06-02", "title": null, "description": "Fran", "parts": [
			{"description": "21-15-9", "score_type": "time", "time_cap_seconds": 600, "load_unit": null},
			{"description": "Squat", "score_type": "load", "time_cap_seconds": null, "load_unit": "kg"}]}`).Scan(&stored); err != nil || stored != tt.stored {
			t.Errorf("%s: stored %s, %v, want %s", tt.name, stored, err, tt.stored)
		}
		// Alone, without a division: they lose the 25 points of the scratch.
		for _, p := range previews {
			if len(p.Points) != 1 || p.Points[0].Before != 25 || p.Points[0].After != 0 || len(p.Weeks) != 1 || !p.Weeks[0].Locked || p.Results != admin.ResultsRefrozen || p.After.Categories[0].Entries[0].Value != 1 {
				t.Errorf("%s: %+v, want 25 points lost, week 1 judged again, refrozen, the attendance kept", tt.name, p)
			}
		}
	}
}

// TestAdminSettingsKeepWODs: wired as in production, a challenge is not cut
// before one of its WODs, preview included, until that WOD is deleted.
func TestAdminSettingsKeepWODs(t *testing.T) {
	r := newRecording(t)
	svc := wire(r.gdb, r.clock, slog.New(slog.NewJSONHandler(io.Discard, nil)), deletedAtAuth0{}, 24*time.Hour, buildinfo.Get())
	parts := r.crossFit([3]int{2026, 6, 1}, 3, "active", "2026-06-16")
	var id, wodID string
	if err := r.pool.QueryRow(t.Context(), `SELECT w.challenge_id, w.id FROM wods w JOIN wod_parts p ON p.wod_id = w.id WHERE p.id = $1`, parts[0]).Scan(&id, &wodID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.pool.Exec(t.Context(), `INSERT INTO categories (challenge_id, type, position) VALUES ($1, 'attendance', 6), ($1, 'wod', 7)`, id); err != nil {
		t.Fatal(err)
	}
	actor, two := auth.Actor{ID: r.newUser("admin"), Admin: true}, 2
	shorten := func(dryRun bool) error {
		_, err := svc.challengeCorrections.UpdateSettings(t.Context(), actor, id, challenge.SettingsChanges{Weeks: &two}, "Trop long", dryRun)
		return err
	}
	for _, dryRun := range []bool{true, false} {
		if e, _ := errors.AsType[*apperr.Error](shorten(dryRun)); e == nil || e.Code != apperr.CodeWODOutsideChallenge {
			t.Errorf("UpdateSettings(dry run %v) = %v, want wod_outside_challenge", dryRun, e)
		}
	}
	if _, err := svc.wodCorrections.Delete(t.Context(), actor, id, wodID, "Trop long", false); err != nil {
		t.Fatal(err)
	}
	if err := shorten(false); err != nil {
		t.Errorf("UpdateSettings() without the WOD = %v", err)
	}
}
