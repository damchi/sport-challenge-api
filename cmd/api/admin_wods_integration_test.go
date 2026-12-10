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
	"github.com/damchi/sport-challenge-api/internal/wod"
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
		`UPDATE wods SET format = 'for_time' WHERE challenge_id = $1`,
		`WITH a AS (INSERT INTO activities (user_id, sport_code, started_at, duration_seconds)
			SELECT user_id, 'crossfit', '2026-06-02 22:00Z', 3600 FROM participants WHERE challenge_id = $1 RETURNING id, user_id)
			INSERT INTO wod_results (activity_id, user_id, wod_id, time_seconds, rx) SELECT a.id, a.user_id, w.id, 300, true FROM a, wods w WHERE w.challenge_id = $1`,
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
		stored          string // WODs, results, activities, journal lines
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
		if err := r.pool.QueryRow(t.Context(), `SELECT concat_ws(' ', (SELECT count(*) FROM wods WHERE challenge_id = $1), (SELECT count(*) FROM wod_results),
			(SELECT count(*) FROM activities), (SELECT count(*) FROM admin_actions WHERE action = 'wod.delete' AND target_type = 'wod' AND target_id = $2
				AND challenge_ids = ARRAY[$1::uuid] AND new_value IS NULL AND old_value = $3))`, id, wodID, `{"day": "2026-06-02", "title": null, "description": "Fran",
			"format": "for_time", "variant": null, "duration_seconds": null, "time_cap_seconds": null, "parts": [{"description": "21-15-9", "name": null, "kind": null, "coach_note": null},
			{"description": "Squat", "name": null, "kind": null, "coach_note": null}]}`).Scan(&stored); err != nil || stored != tt.stored {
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

// TestAdminAddsAWOD: in a finished and frozen challenge, an admin adds a WOD
// on a day whose week is locked (README §2.12, Q11), with the checks of a
// creator but the locks: judged again, refrozen, no point changed, and in
// the journal; a preview and a refusal write nothing.
func TestAdminAddsAWOD(t *testing.T) {
	fixture := newRecording(t)
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	svc := wire(fixture.gdb, fixture.clock, logger, deletedAtAuth0{}, 24*time.Hour, buildinfo.Get())
	parts := fixture.crossFit([3]int{2026, 6, 1}, 3, "active", "2026-06-02")
	var id string
	if err := fixture.pool.QueryRow(t.Context(), `SELECT w.challenge_id FROM wods w JOIN wod_parts p ON p.wod_id = w.id WHERE p.id = $1`, parts[0]).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.pool.Exec(t.Context(), `INSERT INTO categories (challenge_id, type, position) VALUES ($1, 'attendance', 6), ($1, 'wod', 7)`, id); err != nil {
		t.Fatal(err)
	}
	fixture.clock.Set(toronto(t, 2026, 6, 23, 12))
	if _, err := closure.NewService(closure.NewRepository(fixture.gdb), leaderboard.NewRepository(fixture.gdb), fixture.clock, logger).FinalizeChallenges(t.Context()); err != nil {
		t.Fatal(err)
	}
	adminActor := auth.Actor{ID: fixture.newUser("admin"), Admin: true}
	_, _, err := svc.wods.AdminCreate(t.Context(), auth.Actor{ID: fixture.user}, id, wod.Draft{})
	if refusal, _ := errors.AsType[*apperr.Error](err); refusal == nil || refusal.Code != apperr.CodeNotFound {
		t.Errorf("AdminCreate() by its creator, not an admin = %v, want 404 not_found", err)
	}
	for _, tt := range []struct {
		name, challenge, day, reason string
		dryRun                       bool
		want                         apperr.Code
		stored                       string // WODs, journal lines
	}{
		{"without a reason", id, "2026-06-04", "", false, apperr.CodeValidationFailed, "1 0"},
		{"a deleted challenge", fixture.challenge([3]int{2026, 6, 1}, 3, "active", true), "2026-06-04", "WOD oublié", false, apperr.CodeChallengeNotFound, "1 0"},
		{"not a CrossFit challenge", fixture.challenge([3]int{2026, 6, 1}, 3, "active", false), "2026-06-04", "WOD oublié", false, apperr.CodeNotCrossFitChallenge, "1 0"},
		{"a day outside the challenge", id, "2026-06-22", "WOD oublié", false, apperr.CodeValidationFailed, "1 0"},
		{"a day already taken", id, "2026-06-02", "WOD oublié", false, apperr.CodeWODDayTaken, "1 0"},
		{"a preview without a reason", id, "2026-06-04", "", true, "", "1 0"},
		{"the addition, in a locked week", id, "2026-06-04", "WOD oublié", false, "", "2 1"},
	} {
		draft := wod.Draft{Day: tt.day, Description: new("Cindy"), Format: new(wod.FormatAMRAP), DurationSeconds: new(1200), Parts: []wod.PartDraft{{Description: "AMRAP"}}}
		previews, err := svc.wodCorrections.Create(t.Context(), adminActor, tt.challenge, draft, tt.reason, tt.dryRun)
		refusal, _ := errors.AsType[*apperr.Error](err)
		if tt.want == "" && (err != nil || len(previews) != 1 || previews[0].Results != admin.ResultsRefrozen || len(previews[0].Points) != 0) || tt.want != "" && (refusal == nil || refusal.Code != tt.want) {
			t.Fatalf("%s: Create() = %+v, %v, want %q", tt.name, previews, err, tt.want)
		}
		var stored string
		if err := fixture.pool.QueryRow(t.Context(), `SELECT concat_ws(' ', (SELECT count(*) FROM wods WHERE challenge_id = $1),
			(SELECT count(*) FROM admin_actions a JOIN wods w ON w.id = a.target_id WHERE a.action = 'wod.create' AND a.target_type = 'wod'
				AND a.challenge_ids = ARRAY[$1::uuid] AND a.old_value IS NULL AND a.new_value = $2))`, id, `{"day": "2026-06-04", "title": null, "description": "Cindy",
			"format": "amrap", "variant": null, "duration_seconds": 1200, "time_cap_seconds": null, "parts": [{"description": "AMRAP", "name": null, "kind": null, "coach_note": null}]}`).Scan(&stored); err != nil || stored != tt.stored {
			t.Errorf("%s: stored %s, %v, want %s", tt.name, stored, err, tt.stored)
		}
	}
}

// TestAdminTypesAScoredWOD: in a finished and frozen challenge (README
// §2.12, Q11) without a WOD category, which could not rank it, an admin gives
// its format to a WOD of the model before typed WODs: its scores by part go,
// no points change; judged again, refrozen, in the journal; a preview and a
// refusal write nothing.
func TestAdminTypesAScoredWOD(t *testing.T) {
	fixture := newRecording(t)
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	svc := wire(fixture.gdb, fixture.clock, logger, deletedAtAuth0{}, 24*time.Hour, buildinfo.Get())
	parts := fixture.crossFit([3]int{2026, 6, 1}, 3, "active", "2026-06-02")
	var id, wodID string
	if err := fixture.pool.QueryRow(t.Context(), `SELECT w.challenge_id, w.id FROM wods w JOIN wod_parts p ON p.wod_id = w.id WHERE p.id = $1`, parts[0]).Scan(&id, &wodID); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.pool.Exec(t.Context(), `WITH c AS (INSERT INTO categories (challenge_id, type, position) VALUES ($1, 'attendance', 6)),
		w AS (UPDATE wods SET format = NULL WHERE challenge_id = $1),
		a AS (INSERT INTO activities (user_id, sport_code, started_at, duration_seconds)
			SELECT user_id, 'crossfit', '2026-06-02 22:00Z', 3600 FROM participants WHERE challenge_id = $1 RETURNING id, user_id)
		INSERT INTO wod_scores (activity_id, user_id, wod_part_id, score_type, time_seconds, load_grams, rx)
		SELECT a.id, a.user_id, p.id, p.score_type, CASE p.position WHEN 1 THEN 300 END, CASE p.position WHEN 2 THEN 100000 END, true FROM a, wod_parts p`, id); err != nil {
		t.Fatal(err)
	}
	fixture.clock.Set(toronto(t, 2026, 6, 23, 12))
	if _, err := closure.NewService(closure.NewRepository(fixture.gdb), leaderboard.NewRepository(fixture.gdb), fixture.clock, logger).FinalizeChallenges(t.Context()); err != nil {
		t.Fatal(err)
	}
	adminActor := auth.Actor{ID: fixture.newUser("admin"), Admin: true}
	draft := wod.Draft{Day: "2026-06-02", Description: new("Fran"), Format: new(wod.FormatForTime), TimeCapSeconds: new(900), Parts: []wod.PartDraft{
		{ID: parts[0], Description: "21-15-9"}, {ID: parts[1], Description: "Squat"},
	}}
	for _, tt := range []struct {
		name, reason string
		actor        auth.Actor
		dryRun       bool
		want         apperr.Code
		stored       string // format, scores, journal lines: all, the change, those without effect
	}{
		{"its creator, not an admin", "Format oublié", auth.Actor{ID: fixture.user}, false, apperr.CodeNotFound, "none 2 0 0 0"},
		{"without a reason", "", adminActor, false, apperr.CodeValidationFailed, "none 2 0 0 0"},
		{"a preview without a reason", "", adminActor, true, "", "none 2 0 0 0"},
		{"the change", "Format oublié", adminActor, false, "", "for_time 0 1 1 0"},
		{"the same again, without effect", "Format oublié", adminActor, false, "", "for_time 0 2 1 1"},
	} {
		previews, err := svc.wodCorrections.Update(t.Context(), tt.actor, id, wodID, draft, tt.reason, tt.dryRun)
		refusal, _ := errors.AsType[*apperr.Error](err)
		if tt.want == "" && (err != nil || len(previews) != 1 || previews[0].Results != admin.ResultsRefrozen) || tt.want != "" && (refusal == nil || refusal.Code != tt.want) {
			t.Fatalf("%s: Update() = %+v, %v, want %q", tt.name, previews, err, tt.want)
		}
		if tt.want == "" && (len(previews[0].Points) != 0 || previews[0].After.Categories[0].Entries[0].Value != 1) {
			t.Errorf("%s: points %+v, attendance %+v; want no points changed, the attendance kept", tt.name, previews[0].Points, previews[0].After.Categories[0])
		}
		var stored string
		if err := fixture.pool.QueryRow(t.Context(), `SELECT concat_ws(' ', (SELECT coalesce(format, 'none') FROM wods WHERE id = $1), (SELECT count(*) FROM wod_scores),
			(SELECT count(*) FROM admin_actions), (SELECT count(*) FROM admin_actions WHERE action = 'wod.update' AND target_type = 'wod' AND target_id = $1
				AND challenge_ids = ARRAY[$2::uuid] AND old_value = $3 AND new_value = $4),
			(SELECT count(*) FROM admin_actions WHERE action = 'wod.update' AND old_value = '{}' AND new_value = '{}'))`, wodID, id,
			`{"format": null, "time_cap_seconds": null}`, `{"format": "for_time", "time_cap_seconds": 900}`).Scan(&stored); err != nil || stored != tt.stored {
			t.Errorf("%s: stored %s, %v, want %s", tt.name, stored, err, tt.stored)
		}
	}
}

// TestAdminChangesACountedWOD: in a finished and frozen challenge, an admin
// keeps valid the results that count, those of an author who left after the
// lock of the week included (README §2.12): a change that breaks one, or
// another type or variant, answers 422 wod_scored, and a move to another
// week 422 wod_session_separated, preview included, writing nothing; one that
// breaks only results that do not count deletes them, as a move to another
// week does.
func TestAdminChangesACountedWOD(t *testing.T) {
	fixture := newRecording(t)
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	svc := wire(fixture.gdb, fixture.clock, logger, deletedAtAuth0{}, 24*time.Hour, buildinfo.Get())
	parts := fixture.crossFit([3]int{2026, 6, 1}, 3, "active", "2026-06-02")
	var id, wodID string
	if err := fixture.pool.QueryRow(t.Context(), `SELECT w.challenge_id, w.id FROM wods w JOIN wod_parts p ON p.wod_id = w.id WHERE p.id = $1`, parts[0]).Scan(&id, &wodID); err != nil {
		t.Fatal(err)
	}
	// The quitter left before the lock of week 1: their result does not count.
	fixture.join(id, fixture.newUser("quitter"), string(challenge.ParticipantAbandoned))
	if _, err := fixture.pool.Exec(t.Context(), `WITH c AS (INSERT INTO categories (challenge_id, type, position) VALUES ($1, 'attendance', 6), ($1, 'wod', 7)),
		w AS (UPDATE wods SET time_cap_seconds = 600 WHERE challenge_id = $1),
		q AS (UPDATE participants SET joined_at = '2026-06-01 12:00Z', abandoned_at = CASE status WHEN 'abandoned' THEN timestamptz '2026-06-03 12:00Z' END WHERE challenge_id = $1),
		a AS (INSERT INTO activities (user_id, sport_code, started_at, duration_seconds)
			SELECT user_id, 'crossfit', '2026-06-02 22:00Z', 3600 FROM participants WHERE challenge_id = $1 RETURNING id, user_id)
		INSERT INTO wod_results (activity_id, user_id, wod_id, time_seconds, rx)
		SELECT a.id, a.user_id, $2, CASE WHEN a.user_id = $3 THEN 300 ELSE 500 END, true FROM a`, id, wodID, fixture.user); err != nil {
		t.Fatal(err)
	}
	fixture.clock.Set(toronto(t, 2026, 6, 23, 12))
	if _, err := closure.NewService(closure.NewRepository(fixture.gdb), leaderboard.NewRepository(fixture.gdb), fixture.clock, logger).FinalizeChallenges(t.Context()); err != nil {
		t.Fatal(err)
	}
	adminActor := auth.Actor{ID: fixture.newUser("admin"), Admin: true}
	// In order: each case starts from what the one before left.
	for _, tt := range []struct {
		name, sql, day, format string
		timeCap                int
		dryRun                 bool
		want                   apperr.Code
		stored                 string // results, journal lines
	}{
		{"a time cap under a counted time", "SELECT 1", "2026-06-02", wod.FormatForTime, 299, false, apperr.CodeWODScored, "2 0"},
		{"another type", "SELECT 1", "2026-06-02", wod.FormatAMRAP, 0, false, apperr.CodeWODScored, "2 0"},
		{"a preview", "SELECT 1", "2026-06-02", wod.FormatForTime, 400, true, "", "2 0"},
		{"a time cap under the time of the quitter only", "SELECT 1", "2026-06-02", wod.FormatForTime, 400, false, "", "1 1"},
		{"its author left after the lock: still counted", "UPDATE participants SET status = 'abandoned', abandoned_at = '2026-06-10 12:00Z'", "2026-06-02", wod.FormatForTime, 299, false, apperr.CodeWODScored, "1 1"},
		{"its author left after the lock: a preview of another week", "SELECT 1", "2026-06-09", wod.FormatForTime, 400, true, apperr.CodeWODSessionSeparated, "1 1"},
		{"its author left after the lock: another week", "SELECT 1", "2026-06-09", wod.FormatForTime, 400, false, apperr.CodeWODSessionSeparated, "1 1"},
		{"its author left after the lock: another day of its week", "SELECT 1", "2026-06-04", wod.FormatForTime, 400, false, "", "1 2"},
		{"its author left before the lock: a preview of the move", "UPDATE participants SET abandoned_at = '2026-06-03 12:00Z'", "2026-06-09", wod.FormatForTime, 400, true, "", "1 2"},
		{"its author left before the lock: moved", "SELECT 1", "2026-06-09", wod.FormatForTime, 400, false, "", "0 3"},
		{"no result: another type", "SELECT 1", "2026-06-09", wod.FormatAMRAP, 0, false, "", "0 4"},
	} {
		if _, err := fixture.pool.Exec(t.Context(), tt.sql); err != nil {
			t.Fatal(err)
		}
		draft := wod.Draft{Day: tt.day, Description: new("Fran"), Format: new(tt.format), Parts: []wod.PartDraft{{ID: parts[0], Description: "21-15-9"}}}
		if tt.format == wod.FormatAMRAP {
			draft.DurationSeconds = new(1200)
		} else {
			draft.TimeCapSeconds = new(tt.timeCap)
		}
		previews, err := svc.wodCorrections.Update(t.Context(), adminActor, id, wodID, draft, "Time cap corrigé", tt.dryRun)
		refusal, _ := errors.AsType[*apperr.Error](err)
		if tt.want == "" && (err != nil || len(previews) != 1 || previews[0].Results != admin.ResultsRefrozen) || tt.want != "" && (refusal == nil || refusal.Code != tt.want) {
			t.Fatalf("%s: Update() = %+v, %v, want %q", tt.name, previews, err, tt.want)
		}
		var stored string
		if err := fixture.pool.QueryRow(t.Context(), `SELECT concat_ws(' ', (SELECT count(*) FROM wod_results),
			(SELECT count(*) FROM admin_actions WHERE action = 'wod.update' AND target_id = $1))`, wodID).Scan(&stored); err != nil || stored != tt.stored {
			t.Errorf("%s: stored %s, %v, want %s", tt.name, stored, err, tt.stored)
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

// TestAdminSettingsKeepSessions: wired as in production, a first day that puts
// a scored WOD of June 9 and its session of June 12 in two weeks is refused,
// preview included, as is one that leaves the session outside; not a deleted
// session, a shift of 7 days nor the same day. That session also carries a result
// of a second challenge, which only looks at its own WOD.
func TestAdminSettingsKeepSessions(t *testing.T) {
	fixture := newRecording(t)
	svc := wire(fixture.gdb, fixture.clock, slog.New(slog.NewJSONHandler(io.Discard, nil)), deletedAtAuth0{}, 24*time.Hour, buildinfo.Get())
	parts := fixture.crossFit([3]int{2026, 6, 1}, 3, "active", "2026-06-09")
	secondParts := fixture.crossFit([3]int{2026, 6, 8}, 2, "active", "2026-06-12")
	var id, secondID string
	if err := fixture.pool.QueryRow(t.Context(), `SELECT (SELECT w.challenge_id FROM wods w JOIN wod_parts p ON p.wod_id = w.id WHERE p.id = $1),
		(SELECT w.challenge_id FROM wods w JOIN wod_parts p ON p.wod_id = w.id WHERE p.id = $2)`, parts[0], secondParts[0]).Scan(&id, &secondID); err != nil {
		t.Fatal(err)
	}
	// The activity carries a result of both WODs.
	if _, err := fixture.pool.Exec(t.Context(), `WITH c AS (INSERT INTO categories (challenge_id, type, position)
			SELECT id, 'attendance', 6 FROM challenges UNION ALL SELECT id, 'wod', 7 FROM challenges),
		a AS (INSERT INTO activities (user_id, sport_code, started_at, duration_seconds)
			SELECT user_id, 'crossfit', '2026-06-12 22:00Z', 3600 FROM participants WHERE challenge_id = $1 RETURNING id, user_id)
		INSERT INTO wod_results (activity_id, user_id, wod_id, time_seconds, rx) SELECT a.id, a.user_id, w.id, 300, true FROM a, wods w`, id); err != nil {
		t.Fatal(err)
	}
	adminActor := auth.Actor{ID: fixture.newUser("admin"), Admin: true}
	move := func(challengeID, startDate string, dryRun bool) error {
		_, err := svc.challengeCorrections.UpdateSettings(t.Context(), adminActor, challengeID, challenge.SettingsChanges{StartDate: &startDate}, "Mauvais jour", dryRun)
		return err
	}
	separated := apperr.New(apperr.CodeWODSessionSeparated, nil)
	for _, dryRun := range []bool{true, false} {
		if err := move(id, "2026-06-04", dryRun); !errors.Is(err, separated) {
			t.Errorf("3 days later (dry run %v) = %v, want wod_session_separated", dryRun, err)
		}
	}
	// Its own WOD, of June 12, stays with the session: the one of the first
	// challenge, of June 9 and so before this first day, is left aside.
	if err := move(secondID, "2026-06-11", true); err != nil {
		t.Errorf("the second challenge 3 days later = %v, want it accepted", err)
	}
	// In order: each case starts from the sessions the one before left.
	for _, tt := range []struct {
		name, sql, startDate string
		want                 error
	}{
		{"7 days later", "SELECT 1", "2026-06-08", nil},
		{"12 days earlier, over on June 9", "SELECT 1", "2026-05-20", separated},
		{"3 days later, a deleted session of the day of the WOD too", `WITH a AS (INSERT INTO activities (user_id, sport_code, started_at, duration_seconds, deleted_at)
				SELECT id, 'crossfit', '2026-06-09 22:00Z', 3600, now() FROM users WHERE id NOT IN (SELECT user_id FROM wod_results) LIMIT 1 RETURNING id, user_id)
			INSERT INTO wod_results (activity_id, user_id, wod_id, time_seconds, rx)
			SELECT a.id, a.user_id, w.id, 300, true FROM a, wods w WHERE w.day = '2026-06-09'`, "2026-06-04", separated},
		{"3 days later, the session of June 12 deleted instead", "UPDATE activities SET deleted_at = CASE WHEN started_at = '2026-06-12 22:00Z' THEN now() END", "2026-06-04", nil},
		{"already separated, the same first day", "UPDATE activities SET started_at = '2026-06-16 22:00Z'", "2026-06-01", nil},
		{"every session deleted, 3 days later", "UPDATE activities SET deleted_at = now()", "2026-06-04", nil},
	} {
		if _, err := fixture.pool.Exec(t.Context(), tt.sql); err != nil {
			t.Fatal(err)
		}
		if err := move(id, tt.startDate, true); !errors.Is(err, tt.want) {
			t.Errorf("%s = %v, want %v", tt.name, err, tt.want)
		}
	}
}
