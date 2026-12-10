//go:build integration

package wod

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"gorm.io/gorm"

	"github.com/damchi/sport-challenge-api/internal/challenge"
	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/platform/auth"
	"github.com/damchi/sport-challenge-api/internal/platform/clock"
	"github.com/damchi/sport-challenge-api/internal/platform/db"
	"github.com/damchi/sport-challenge-api/internal/platform/db/testdb"
	"github.com/damchi/sport-challenge-api/internal/sport"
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

// keeping is draft with the ids of the parts of stored, by position: the
// parts a creator keeps.
func keeping(draft Draft, stored WOD) Draft {
	for index := range min(len(draft.Parts), len(stored.Parts)) {
		draft.Parts[index].ID = stored.Parts[index].ID
	}
	return draft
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

// withoutScoreType is a For Time on day of two parts that only describe its
// exercises (Q-A): a WOD without a format has parts with a score type.
func withoutScoreType(day string) Draft {
	return Draft{Day: day, Description: ptr("Squats, then an AMRAP"), Format: ptr(FormatForTime), Parts: []PartDraft{
		{Description: "100 back squats"},
		{Description: "AMRAP: pull-ups, DB bench"},
	}}
}

// A WOD is published with its format, read back by List, changed by its
// creator, and kept with it in the journal of an admin change (README §2.5).
func TestPublishWithFormat(t *testing.T) {
	svc, _, users, ids := setup(t, "crossfit", "crossfit")
	draft := withoutScoreType("2026-03-10")
	draft.Format = ptr(FormatTabata) // without a variant: total
	created, err := svc.Create(t.Context(), users["creator"], ids[0], draft)
	if err != nil {
		t.Fatal(err)
	}
	read := func() WOD {
		t.Helper()
		listed, err := svc.List(t.Context(), auth.Actor{ID: users["creator"]}, ids[0])
		if err != nil || len(listed) != 1 {
			t.Fatalf("List() = %+v, %v, want the WOD", listed, err)
		}
		return listed[0]
	}
	if got := read(); valueOf(got.Format) != FormatTabata || valueOf(got.Variant) != VariantTotal || got.DurationSeconds != nil || got.TimeCapSeconds != nil {
		t.Errorf("List() = %+v, want a Tabata total", got)
	}
	change := keeping(withoutScoreType("2026-03-10"), created)
	change.Format, change.DurationSeconds = ptr(FormatAMRAP), ptr(1200)
	if _, err := svc.Update(t.Context(), users["creator"], ids[0], created.ID, change); err != nil {
		t.Fatal(err)
	}
	if got := read(); valueOf(got.Format) != FormatAMRAP || got.Variant != nil || valueOf(got.DurationSeconds) != 1200 {
		t.Errorf("List() after Update() = %+v, want an AMRAP of 20 min", got)
	}
	// The journal keeps the fields changed only: the variant, nil before and
	// after, is not there.
	journaled := func(fields map[string]any, key string) any {
		switch value := fields[key].(type) {
		case *string:
			return valueOf(value)
		case *int:
			return valueOf(value)
		}
		return fields[key]
	}
	admin := auth.Actor{ID: users["outsider"], Admin: true}
	change.Format, change.DurationSeconds, change.TimeCapSeconds = ptr(FormatForTime), nil, ptr(900)
	former, updated, err := svc.AdminUpdate(t.Context(), admin, ids[0], created.ID, change)
	_, variantJournaled := updated["variant"]
	if err != nil || journaled(former, "format") != FormatAMRAP || journaled(updated, "format") != FormatForTime ||
		journaled(former, "duration_seconds") != 1200 || updated["duration_seconds"] != any((*int)(nil)) || journaled(updated, "time_cap_seconds") != 900 || variantJournaled {
		t.Errorf("AdminUpdate() journal %+v, %+v, %v, want the format, the duration and the time cap changed", former, updated, err)
	}
	if got := read(); valueOf(got.Format) != FormatForTime || got.DurationSeconds != nil || valueOf(got.TimeCapSeconds) != 900 {
		t.Errorf("List() after AdminUpdate() = %+v, want a For Time capped at 15 min", got)
	}
	// An admin adds a typed WOD, kept in the journal of its creation.
	added := withoutScoreType("2026-03-11")
	added.Format, added.Variant, added.DurationSeconds = ptr(FormatEMOM), ptr(VariantDeathBy), ptr(720)
	_, creation, err := svc.AdminCreate(t.Context(), admin, ids[0], added)
	if err != nil || journaled(creation, "format") != FormatEMOM || journaled(creation, "variant") != VariantDeathBy || journaled(creation, "duration_seconds") != 720 {
		t.Errorf("AdminCreate() journal %+v, %v, want an EMOM death by of 12 min", creation, err)
	}
	listed, err := svc.List(t.Context(), auth.Actor{ID: users["creator"]}, ids[0])
	if err != nil || len(listed) != 2 || valueOf(listed[1].Variant) != VariantDeathBy || valueOf(listed[1].DurationSeconds) != 720 {
		t.Errorf("List() after AdminCreate() = %+v, %v, want the EMOM death by", listed, err)
	}
}

// Parts without a score type are written as such, read back by List, changed
// by their creator and kept in the journal of an admin change.
func TestPartsWithoutScoreType(t *testing.T) {
	svc, pool, users, ids := setup(t, "crossfit", "crossfit")
	created, err := svc.Create(t.Context(), users["creator"], ids[0], withoutScoreType("2026-03-10"))
	if err != nil {
		t.Fatal(err)
	}
	stored := func() string {
		t.Helper()
		var parts string
		err := pool.QueryRow(t.Context(), `SELECT string_agg(concat_ws(':', position, coalesce(score_type, 'none'), description), ','
			ORDER BY position) FROM wod_parts WHERE wod_id = $1`, created.ID).Scan(&parts)
		if err != nil {
			t.Fatal(err)
		}
		return parts
	}
	if got, want := stored(), "1:none:100 back squats,2:none:AMRAP: pull-ups, DB bench"; got != want {
		t.Errorf("stored %q, want %q", got, want)
	}
	listed, err := svc.List(t.Context(), auth.Actor{ID: users["creator"]}, ids[0])
	if err != nil || len(listed) != 1 || !reflect.DeepEqual(listed[0].Parts, created.Parts) {
		t.Fatalf("List() = %+v, %v, want the parts %+v", listed, err, created.Parts)
	}
	change := keeping(withoutScoreType("2026-03-10"), created)
	change.Parts[1].Description = "AMRAP 15 min"
	if _, err := svc.Update(t.Context(), users["creator"], ids[0], created.ID, change); err != nil {
		t.Fatal(err)
	}
	if got, want := stored(), "1:none:100 back squats,2:none:AMRAP 15 min"; got != want {
		t.Errorf("stored after Update() %q, want %q", got, want)
	}
	change.Parts[0].Description = "80 back squats"
	_, updated, err := svc.AdminUpdate(t.Context(), auth.Actor{ID: users["outsider"], Admin: true}, ids[0], created.ID, change)
	parts, _ := updated["parts"].([]map[string]any)
	if err != nil || len(parts) != 2 || parts[0]["score_type"] != nil || parts[0]["description"] != "80 back squats" {
		t.Errorf("AdminUpdate() journal %+v, %v", updated, err)
	}
	// Sent back without its format, the WOD would be of the model before
	// typed WODs with parts without a score type: refused, admin included
	// (README §5.4), the WOD kept typed.
	change.Format = nil
	if _, _, err := svc.AdminUpdate(t.Context(), auth.Actor{ID: users["outsider"], Admin: true}, ids[0], created.ID, change); outcome(err) != "parts.0.score_type,parts.1.score_type" {
		t.Errorf("AdminUpdate() without a format = %v, want validation_failed on the score types", err)
	}
	if listed, err := svc.List(t.Context(), auth.Actor{ID: users["creator"]}, ids[0]); err != nil || len(listed) != 1 || listed[0].Format == nil {
		t.Errorf("List() after the refusal = %+v, %v, want the WOD still typed", listed, err)
	}
}

// A typed WOD stays typed, for its creator and the admin, even with a score
// type on each part; one of the model before typed WODs gets a format
// (README §5.4).
func TestTypedWODStaysTyped(t *testing.T) {
	svc, _, users, ids := setup(t, "crossfit", "crossfit")
	typed, err := svc.Create(t.Context(), users["creator"], ids[0], withoutScoreType("2026-03-10"))
	if err != nil {
		t.Fatal(err)
	}
	untyped := keeping(valid(), typed)
	if _, err := svc.Update(t.Context(), users["creator"], ids[0], typed.ID, untyped); outcome(err) != "format" {
		t.Errorf("Update() without a format = %v, want validation_failed on format", err)
	}
	admin := auth.Actor{ID: users["outsider"], Admin: true}
	if _, _, err := svc.AdminUpdate(t.Context(), admin, ids[0], typed.ID, untyped); outcome(err) != "format" {
		t.Errorf("AdminUpdate() without a format = %v, want validation_failed on format", err)
	}
	// The format is judged before the parts' ids.
	unknownPart := keeping(valid(), typed)
	unknownPart.Parts[0].ID = "00000000-0000-0000-0000-000000000000"
	if _, err := svc.Update(t.Context(), users["creator"], ids[0], typed.ID, unknownPart); outcome(err) != "format" {
		t.Errorf("Update() without a format and with an unknown part = %v, want validation_failed on format", err)
	}
	former := valid()
	former.Day = "2026-03-11"
	created, err := svc.Create(t.Context(), users["creator"], ids[0], former)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Update(t.Context(), users["creator"], ids[0], created.ID, keeping(withoutScoreType("2026-03-11"), created)); err != nil {
		t.Errorf("Update() of a WOD of the former model with a format = %v, want nil", err)
	}
	former.Day = "2026-03-12"
	adminTyped, err := svc.Create(t.Context(), users["creator"], ids[0], former)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.AdminUpdate(t.Context(), admin, ids[0], adminTyped.ID, keeping(withoutScoreType("2026-03-12"), adminTyped)); err != nil {
		t.Errorf("AdminUpdate() of a WOD of the former model with a format = %v, want nil", err)
	}
	listed, err := svc.List(t.Context(), auth.Actor{ID: users["creator"]}, ids[0])
	if err != nil || len(listed) != 3 || slices.ContainsFunc(listed, func(listedWOD WOD) bool { return valueOf(listedWOD.Format) != FormatForTime }) {
		t.Errorf("List() = %+v, %v, want every WOD typed", listed, err)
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
		{"yesterday", "creator", ids[0], "2026-03-02", apperr.CodeValidationFailed},
	} {
		draft := valid()
		if tt.day != "" {
			draft.Day = tt.day
		}
		if _, err := svc.Create(t.Context(), users[tt.actor], tt.challenge, draft); code(err) != tt.want {
			t.Errorf("%s: Create() = %v, want %s", tt.name, err, tt.want)
		}
	}
	// Judged at the clock read under the week lock: week 1 locked, nothing written.
	svc.clock.(*clock.FakeClock).Set(time.Date(2026, 3, 9, 12, 0, 0, 0, time.UTC))
	locked := valid()
	locked.Day = "2026-03-04"
	if _, err := svc.Create(t.Context(), users["creator"], ids[0], locked); code(err) != apperr.CodeWeekLocked {
		t.Errorf("Create() in a locked week = %v, want week_locked", err)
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
		create(t, svc, users["creator"], w.challenge, w.day)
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

// execer runs a statement: the pool, or a transaction.
type execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// scoreSQL gives part $2, scored for time, a score of user $1, carried by an
// activity of its own.
const scoreSQL = `WITH a AS (INSERT INTO activities (user_id, sport_code, started_at, duration_seconds)
		VALUES ($1, 'crossfit', '2026-03-03 12:00Z', 1800) RETURNING id, user_id)
	INSERT INTO wod_scores (activity_id, user_id, wod_part_id, score_type, time_seconds, rx)
	SELECT a.id, a.user_id, $2, 'time', 300, true FROM a`

// score runs scoreSQL on q.
func score(t *testing.T, q execer, user, partID string) {
	t.Helper()
	if _, err := q.Exec(t.Context(), scoreSQL, user, partID); err != nil {
		t.Fatal(err)
	}
}

// create stores the WOD of valid() on day in challenge c, by the creator,
// before the challenge starts: any of its days, past now or not.
func create(t *testing.T, svc *Service, creator, c, day string) WOD {
	t.Helper()
	draft := valid()
	draft.Day = day
	return createDraft(t, svc, creator, c, draft)
}

// createDraft stores draft in challenge challengeID as create does.
func createDraft(t *testing.T, svc *Service, creator, challengeID string, draft Draft) WOD {
	t.Helper()
	fake := svc.clock.(*clock.FakeClock)
	defer fake.Set(fake.Now())
	fake.Set(time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC))
	w, err := svc.Create(t.Context(), creator, challengeID, draft)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func TestDelete(t *testing.T) {
	svc, pool, users, ids := setup(t, "crossfit", "crossfit", "crossfit")
	kept, other := create(t, svc, users["creator"], ids[0], "2026-03-04"), create(t, svc, users["creator"], ids[1], "2026-03-04")
	scored := create(t, svc, users["creator"], ids[0], "2026-03-05")
	score(t, pool, users["participant"], scored.Parts[0].ID)
	for _, tt := range []struct {
		name, actor, challenge, wod string
		want                        apperr.Code
	}{
		{"a participant", "participant", ids[0], kept.ID, apperr.CodeForbidden},
		{"an outsider of a private challenge", "outsider", ids[0], kept.ID, apperr.CodeChallengeNotFound},
		{"a deleted challenge", "creator", ids[2], kept.ID, apperr.CodeChallengeNotFound},
		{"a wod of another challenge of the creator", "creator", ids[0], other.ID, apperr.CodeWODNotFound},
		{"a missing wod", "creator", ids[0], "00000000-0000-0000-0000-000000000000", apperr.CodeWODNotFound},
		{"a part scored", "creator", ids[0], scored.ID, apperr.CodeWODScored},
	} {
		if err := svc.Delete(t.Context(), users[tt.actor], tt.challenge, tt.wod); code(err) != tt.want {
			t.Errorf("%s: Delete() = %v, want %s", tt.name, err, tt.want)
		}
	}
	if wods, parts := counts(t, pool); wods != 3 || parts != 6 {
		t.Fatalf("stored %d wods, %d parts after the refusals, want 3 and 6", wods, parts)
	}
	// Its score gone, a WOD is deleted again (Q10), its parts with it.
	if _, err := pool.Exec(t.Context(), "DELETE FROM wod_scores"); err != nil {
		t.Fatal(err)
	}
	for _, w := range []WOD{kept, scored} {
		if err := svc.Delete(t.Context(), users["creator"], ids[0], w.ID); err != nil {
			t.Errorf("Delete(%s) = %v", w.Day, err)
		}
	}
	if wods, parts := counts(t, pool); wods != 1 || parts != 2 {
		t.Errorf("stored %d wods, %d parts, want only the other challenge's: 1 and 2", wods, parts)
	}
}

// A score written while the deletion runs, its WOD locked first as a score
// write does: the deletion waits for it, then sees it.
func TestDeleteRace(t *testing.T) {
	svc, pool, users, ids := setup(t, "crossfit", "crossfit")
	w := create(t, svc, users["creator"], ids[0], "2026-03-04")
	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(t.Context())) }()
	var pid int
	if err := tx.QueryRow(t.Context(), "SELECT pg_backend_pid() FROM wods WHERE id = $1 FOR SHARE", w.ID).Scan(&pid); err != nil {
		t.Fatal(err)
	}
	score(t, tx, users["participant"], w.Parts[0].ID)
	done := make(chan error, 1)
	go func() { done <- svc.Delete(t.Context(), users["creator"], ids[0], w.ID) }()
	awaitWaiting(t, pool, done, "$1 = ANY(pg_blocking_pids(pid))", pid)
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := <-done; code(err) != apperr.CodeWODScored {
		t.Errorf("Delete() = %v, want wod_scored", err)
	}
	if wods, parts := counts(t, pool); wods != 1 || parts != 2 {
		t.Errorf("stored %d wods, %d parts, want 1 and 2", wods, parts)
	}
}

func TestUpdate(t *testing.T) {
	svc, pool, users, ids := setup(t, "crossfit", "crossfit", "crossfit")
	free, other := create(t, svc, users["creator"], ids[0], "2026-03-04"), create(t, svc, users["creator"], ids[1], "2026-03-04")
	scored := create(t, svc, users["creator"], ids[0], "2026-03-05")
	score(t, pool, users["participant"], scored.Parts[0].ID)
	draft := func(stored WOD, day string, edit func(*Draft)) Draft {
		changed := keeping(valid(), stored)
		changed.Day = day
		edit(&changed)
		return changed
	}
	same := func(*Draft) {}
	for _, tt := range []struct {
		name, actor, wod string
		draft            Draft
		want             apperr.Code
	}{
		{"a participant", "participant", free.ID, draft(free, "2026-03-04", same), apperr.CodeForbidden},
		{"an outsider of a private challenge", "outsider", free.ID, draft(free, "2026-03-04", same), apperr.CodeChallengeNotFound},
		{"a wod of another challenge", "creator", other.ID, draft(other, "2026-03-04", same), apperr.CodeWODNotFound},
		{"a missing wod", "creator", "00000000-0000-0000-0000-000000000000", draft(WOD{}, "2026-03-04", same), apperr.CodeWODNotFound},
		{"a participant, a missing wod", "participant", "00000000-0000-0000-0000-000000000000", draft(WOD{}, "2026-03-04", same), apperr.CodeForbidden},
		{"an outsider, a missing wod", "outsider", "00000000-0000-0000-0000-000000000000", draft(WOD{}, "2026-03-04", same), apperr.CodeChallengeNotFound},
		{"a missing wod, its draft invalid", "creator", "00000000-0000-0000-0000-000000000000", draft(WOD{}, "2026-03-04", func(changed *Draft) { changed.Description = ptr("") }), apperr.CodeWODNotFound},
		{"an invalid draft", "creator", free.ID, draft(free, "2026-03-04", func(changed *Draft) { changed.Description = ptr("") }), apperr.CodeValidationFailed},
		{"a day taken", "creator", free.ID, draft(free, "2026-03-05", same), apperr.CodeWODDayTaken},
		{"moved to yesterday", "creator", free.ID, draft(free, "2026-03-02", same), apperr.CodeValidationFailed},
		{"a part of a wod of another challenge", "creator", free.ID, draft(free, "2026-03-04", func(changed *Draft) { changed.Parts[1].ID = other.Parts[1].ID }), apperr.CodeValidationFailed},
		{"a scored wod moved to a past day of its week", "creator", scored.ID, draft(scored, "2026-03-02", same), apperr.CodeValidationFailed},
		{"a scored wod moved to another week", "creator", scored.ID, draft(scored, "2026-03-11", same), apperr.CodeWODScored},
		{"a part added to a scored wod", "creator", scored.ID, draft(scored, "2026-03-05", func(changed *Draft) { changed.Parts = append(changed.Parts, valid().Parts[1]) }), apperr.CodeWODScored},
		{"a part removed from a scored wod", "creator", scored.ID, draft(scored, "2026-03-05", func(changed *Draft) { changed.Parts = changed.Parts[:1] }), apperr.CodeWODScored},
		{"a scored part capped otherwise", "creator", scored.ID, draft(scored, "2026-03-05", func(changed *Draft) { changed.Parts[0].TimeCapSeconds = nil }), apperr.CodeWODPartScored},
		{"a scored part of another type", "creator", scored.ID, draft(scored, "2026-03-05", func(changed *Draft) { changed.Parts[0].ScoreType, changed.Parts[0].TimeCapSeconds = "reps", nil }), apperr.CodeWODPartScored},
	} {
		if _, err := svc.Update(t.Context(), users[tt.actor], ids[0], tt.wod, tt.draft); code(err) != tt.want {
			t.Errorf("%s: Update() = %v, want %s", tt.name, err, tt.want)
		}
	}
	if _, err := svc.Update(t.Context(), users["creator"], ids[2], free.ID, draft(free, "2026-03-04", same)); code(err) != apperr.CodeChallengeNotFound {
		t.Errorf("Update() in a deleted challenge = %v, want challenge_not_found", err)
	}
	// A scored part changes its description only, a part without a score
	// anything (Q9, Q10); a WOD without a score changes entirely.
	got, err := svc.Update(t.Context(), users["creator"], ids[0], scored.ID, draft(scored, "2026-03-05", func(changed *Draft) {
		changed.Parts[0].Description, changed.Parts[1].Description, changed.Parts[1].ScoreType, changed.Parts[1].LoadUnit = "Fran", "Max reps", "reps", nil
	}))
	if err != nil || got.Parts[0].ID != scored.Parts[0].ID || got.Parts[0].Editable || !got.Parts[1].Editable {
		t.Errorf("Update(scored) = %+v, %v, want its parts kept, the scored one not editable", got, err)
	}
	var scores int
	if err := pool.QueryRow(t.Context(), "SELECT count(*) FROM wod_scores WHERE wod_part_id = $1", scored.Parts[0].ID).Scan(&scores); err != nil || scores != 1 {
		t.Errorf("%d scores of the part corrected, %v, want 1", scores, err)
	}
	if free, err = svc.Update(t.Context(), users["creator"], ids[0], free.ID, draft(free, "2026-03-06", func(changed *Draft) { changed.Parts = changed.Parts[:1] })); err != nil {
		t.Errorf("Update(free) = %v", err)
	}
	if l, err := svc.List(t.Context(), auth.Actor{ID: users["creator"]}, ids[0]); err != nil || len(l) != 2 || l[1].Day != "2026-03-06" || len(l[1].Parts) != 1 || l[0].Parts[1].ScoreType != "reps" {
		t.Errorf("List() = %+v, %v, want the changes stored", l, err)
	}
	// A scored WOD moves within its week, to a free day, keeping its scores (Q-H).
	if _, err := svc.Update(t.Context(), users["creator"], ids[0], scored.ID, draft(scored, "2026-03-06", same)); code(err) != apperr.CodeWODDayTaken {
		t.Errorf("Update(scored, to a day taken) = %v, want wod_day_taken", err)
	}
	if got, err := svc.Update(t.Context(), users["creator"], ids[0], scored.ID, draft(scored, "2026-03-07", same)); err != nil || got.Day != "2026-03-07" {
		t.Errorf("Update(scored, within its week) = %+v, %v, want it moved", got, err)
	}
	if err := pool.QueryRow(t.Context(), "SELECT count(*) FROM wod_scores WHERE wod_part_id = $1", scored.Parts[0].ID).Scan(&scores); err != nil || scores != 1 {
		t.Errorf("%d scores of the WOD moved within its week, %v, want 1", scores, err)
	}
	// Its week locked, a WOD no longer changes, even to a week not locked.
	svc.clock.(*clock.FakeClock).Set(time.Date(2026, 3, 9, 12, 0, 0, 0, time.UTC))
	if _, err := svc.Update(t.Context(), users["creator"], ids[0], free.ID, draft(free, "2026-03-10", same)); code(err) != apperr.CodeWeekLocked {
		t.Errorf("Update() in a locked week = %v, want week_locked", err)
	}
	// The WOD is found before its change is judged, as Delete does.
	if _, err := svc.Update(t.Context(), users["creator"], ids[0], "00000000-0000-0000-0000-000000000000", draft(WOD{}, "2026-03-04", same)); code(err) != apperr.CodeWODNotFound {
		t.Errorf("Update() of a missing wod into a locked week = %v, want wod_not_found", err)
	}
}

// A WOD without description (Q-K) is stored with NULL, gets one, then
// loses it again, and List reads each back.
func TestOptionalDescription(t *testing.T) {
	svc, pool, users, ids := setup(t, "crossfit", "crossfit")
	draft := withoutScoreType("2026-03-04")
	draft.Description = nil
	stored, err := svc.Create(t.Context(), users["creator"], ids[0], draft)
	if err != nil {
		t.Fatal(err)
	}
	for _, description := range []*string{nil, ptr("Squats, then an AMRAP"), nil} {
		changed := keeping(draft, stored)
		changed.Description = description
		if _, err := svc.Update(t.Context(), users["creator"], ids[0], stored.ID, changed); err != nil {
			t.Fatalf("Update(description %v) = %v", description, err)
		}
		var kept *string
		if err := pool.QueryRow(t.Context(), `SELECT description FROM wods WHERE id = $1`, stored.ID).Scan(&kept); err != nil || !reflect.DeepEqual(kept, description) {
			t.Fatalf("stored description %v, %v, want %v", kept, err, description)
		}
		listed, err := svc.List(t.Context(), auth.Actor{ID: users["creator"]}, ids[0])
		if err != nil || len(listed) != 1 || !reflect.DeepEqual(listed[0].Description, description) {
			t.Fatalf("List() = %+v, %v, want the description %v", listed, err, description)
		}
	}
}

// A creator's change finds the parts by their ids (README §2.5): Fran then
// Helen, both scored, sent as Helen then Fran, each keeps its scores.
func TestUpdateReorderedParts(t *testing.T) {
	svc, pool, users, ids := setup(t, "crossfit", "crossfit")
	fake := svc.clock.(*clock.FakeClock)
	now := fake.Now()
	fake.Set(time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC))
	draft := Draft{Day: "2026-03-04", Description: ptr("Two girls"), Parts: []PartDraft{{Description: "Fran", ScoreType: "time"}, {Description: "Helen", ScoreType: "time"}}}
	stored, err := svc.Create(t.Context(), users["creator"], ids[0], draft)
	fake.Set(now)
	if err != nil {
		t.Fatal(err)
	}
	score(t, pool, users["participant"], stored.Parts[0].ID)
	score(t, pool, users["creator"], stored.Parts[1].ID)
	draft = keeping(draft, stored)
	draft.Parts[0], draft.Parts[1] = draft.Parts[1], draft.Parts[0]
	got, err := svc.Update(t.Context(), users["creator"], ids[0], stored.ID, draft)
	if err != nil || got.Parts[0].ID != stored.Parts[1].ID || got.Parts[1].ID != stored.Parts[0].ID || got.Parts[0].Editable || got.Parts[1].Editable {
		t.Fatalf("Update(reordered) = %+v, %v, want Helen then Fran, both scored", got, err)
	}
	var scores string
	err = pool.QueryRow(t.Context(), `SELECT string_agg(p.position || ' ' || p.description || ' ' || s.user_id, ', ' ORDER BY p.position)
		FROM wod_scores s JOIN wod_parts p ON p.id = s.wod_part_id`).Scan(&scores)
	if want := "1 Helen " + users["creator"] + ", 2 Fran " + users["participant"]; err != nil || scores != want {
		t.Errorf("scores %q, %v, want %q", scores, err, want)
	}
}

// The scores of a participant who left before the lock of their week no
// longer count (README §2.5): they lock nothing, go with a new type or a time
// cap they do not fit, stay with a new unit (those that count: TestUpdate).
func TestScoresThatNoLongerCount(t *testing.T) {
	svc, pool, users, ids := setup(t, "crossfit", "crossfit")
	wod := create(t, svc, users["creator"], ids[0], "2026-03-04")
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(t.Context(), sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	score(t, pool, users["participant"], wod.Parts[0].ID)
	exec(`INSERT INTO wod_scores (activity_id, user_id, wod_part_id, score_type, load_grams, rx)
		SELECT activity_id, user_id, $2, 'load', 100000, true FROM wod_scores WHERE wod_part_id = $1`, wod.Parts[0].ID, wod.Parts[1].ID)
	scores := func(part string) (count int) {
		t.Helper()
		if err := pool.QueryRow(t.Context(), "SELECT count(*) FROM wod_scores WHERE wod_part_id = $1", part).Scan(&count); err != nil {
			t.Fatal(err)
		}
		return count
	}
	change := func(edit func(*Draft)) (WOD, error) {
		draft := keeping(valid(), wod)
		draft.Day = "2026-03-04"
		edit(&draft)
		return svc.Update(t.Context(), users["creator"], ids[0], wod.ID, draft)
	}
	exec("UPDATE participants SET status = 'abandoned', abandoned_at = '2026-03-03 13:00Z' WHERE user_id = $1", users["participant"])
	if list, err := svc.List(t.Context(), auth.Actor{ID: users["creator"]}, ids[0]); err != nil || len(list) != 1 || !list[0].Parts[0].Editable || !list[0].Parts[1].Editable {
		t.Errorf("List() = %+v, %v, want its parts editable", list, err)
	}
	got, err := change(func(draft *Draft) { draft.Parts[0].TimeCapSeconds, draft.Parts[1].LoadUnit = ptr(200), ptr("lbs") })
	if err != nil || !got.Parts[0].Editable || scores(wod.Parts[0].ID) != 0 || scores(wod.Parts[1].ID) != 1 {
		t.Errorf("Update(a lower cap, another unit) = %+v, %v, want the time over the cap deleted, the load kept", got, err)
	}
	exec("INSERT INTO wod_scores (activity_id, user_id, wod_part_id, score_type, reps, rx) SELECT activity_id, user_id, $1, 'time', 40, true FROM wod_scores", wod.Parts[0].ID)
	if _, err := change(func(draft *Draft) {
		draft.Day, draft.Parts[0].TimeCapSeconds, draft.Parts[1].ScoreType, draft.Parts[1].LoadUnit = "2026-03-05", nil, "reps", nil
	}); err != nil || scores(wod.Parts[0].ID) != 0 || scores(wod.Parts[1].ID) != 0 {
		t.Errorf("Update(moved, no cap, another type) = %v, want the reps at the cap and the load deleted", err)
	}
	score(t, pool, users["participant"], wod.Parts[0].ID)
	if err := svc.Delete(t.Context(), users["creator"], ids[0], wod.ID); err != nil || scores(wod.Parts[0].ID) != 0 {
		t.Errorf("Delete() = %v, want the WOD deleted with its score", err)
	}
}

// Once a result counts, its creator no longer changes the format, variant,
// duration or time cap of the WOD, nor its list of parts; its texts still
// change, and a result that no longer counts locks nothing (Q-H, README §2.5).
func TestResultLocksFormat(t *testing.T) {
	svc, pool, users, ids := setup(t, "crossfit", "crossfit")
	draft := withoutScoreType("2026-03-04")
	draft.TimeCapSeconds = ptr(600)
	wod := createDraft(t, svc, users["creator"], ids[0], draft)
	if _, err := pool.Exec(t.Context(), `WITH a AS (INSERT INTO activities (user_id, sport_code, started_at, duration_seconds)
			VALUES ($1, 'crossfit', '2026-03-04 12:00Z', 1800) RETURNING id, user_id)
		INSERT INTO wod_results (activity_id, user_id, wod_id, time_seconds, rx) SELECT a.id, a.user_id, $2, 300, true FROM a`, users["participant"], wod.ID); err != nil {
		t.Fatal(err)
	}
	change := func(edit func(*Draft)) error {
		changed := keeping(draft, wod)
		edit(&changed)
		_, err := svc.Update(t.Context(), users["creator"], ids[0], wod.ID, changed)
		return err
	}
	for name, edit := range map[string]func(*Draft){
		"another format": func(changed *Draft) {
			changed.Format, changed.TimeCapSeconds, changed.DurationSeconds = ptr(FormatAMRAP), nil, ptr(600)
		},
		"no time cap":    func(changed *Draft) { changed.TimeCapSeconds = nil },
		"a part removed": func(changed *Draft) { changed.Parts = changed.Parts[:1] },
	} {
		if got := code(change(edit)); got != apperr.CodeWODScored {
			t.Errorf("a result counting, %s: Update() = %q, want wod_scored", name, got)
		}
	}
	if err := change(func(changed *Draft) { changed.Title, changed.Description = ptr("Fran"), nil }); err != nil {
		t.Errorf("a result counting, the texts: Update() = %v, want accepted", err)
	}
	if _, err := pool.Exec(t.Context(), "UPDATE participants SET status = 'abandoned', abandoned_at = '2026-03-03 13:00Z' WHERE user_id = $1", users["participant"]); err != nil {
		t.Fatal(err)
	}
	if err := change(func(changed *Draft) { changed.TimeCapSeconds = ptr(900) }); err != nil {
		t.Errorf("a result that no longer counts, another time cap: Update() = %v, want accepted", err)
	}
}

// Once a result counts, its creator no longer deletes the WOD; its week
// locked refuses first, and a result that no longer counts goes with the WOD
// deleted (Q-H, README §2.5).
func TestResultLocksDeletion(t *testing.T) {
	svc, pool, users, ids := setup(t, "crossfit", "crossfit")
	draft := withoutScoreType("2026-03-04")
	draft.TimeCapSeconds = ptr(600)
	wod := createDraft(t, svc, users["creator"], ids[0], draft)
	if _, err := pool.Exec(t.Context(), `WITH a AS (INSERT INTO activities (user_id, sport_code, started_at, duration_seconds)
			VALUES ($1, 'crossfit', '2026-03-04 12:00Z', 1800) RETURNING id, user_id)
		INSERT INTO wod_results (activity_id, user_id, wod_id, time_seconds, rx) SELECT a.id, a.user_id, $2, 300, true FROM a`, users["participant"], wod.ID); err != nil {
		t.Fatal(err)
	}
	if err := svc.Delete(t.Context(), users["creator"], ids[0], wod.ID); code(err) != apperr.CodeWODScored {
		t.Errorf("a result counting: Delete() = %v, want wod_scored", err)
	}
	fake := svc.clock.(*clock.FakeClock)
	fake.Set(time.Date(2026, 3, 9, 11, 0, 0, 0, time.UTC))
	if err := svc.Delete(t.Context(), users["creator"], ids[0], wod.ID); code(err) != apperr.CodeWeekLocked {
		t.Errorf("a result counting, its week locked: Delete() = %v, want week_locked", err)
	}
	fake.Set(time.Date(2026, 3, 3, 12, 0, 0, 0, time.UTC))
	if _, err := pool.Exec(t.Context(), "UPDATE participants SET status = 'abandoned', abandoned_at = '2026-03-03 11:00Z' WHERE user_id = $1", users["participant"]); err != nil {
		t.Fatal(err)
	}
	if err := svc.Delete(t.Context(), users["creator"], ids[0], wod.ID); err != nil {
		t.Errorf("a result that no longer counts: Delete() = %v, want accepted", err)
	}
	var results int
	if err := pool.QueryRow(t.Context(), "SELECT count(*) FROM wod_results").Scan(&results); err != nil || results != 0 {
		t.Errorf("wod_results = %d, %v, want the result deleted with its WOD", results, err)
	}
}

// A result that no longer counts goes when its creator moves the WOD to another
// week or makes it invalid for the WOD changed, and stays otherwise; a
// reinstatement does not bring it back (README §2.5).
func TestResultsThatNoLongerCount(t *testing.T) {
	for _, test := range []struct {
		name string
		edit func(*Draft)
		kept bool
		reps bool // the result is 50 reps at the cap instead of 300 s
		emom bool // the WOD is an EMOM Death by of 10 min, the result 8 rounds
	}{
		{"a duration above its rounds", func(changed *Draft) { changed.DurationSeconds = ptr(480) }, true, false, true},
		{"a duration below its rounds", func(changed *Draft) { changed.DurationSeconds = ptr(420) }, false, false, true},
		{"another variant", func(changed *Draft) { changed.Variant = ptr(VariantMaxReps) }, false, false, true},
		{"a time cap exactly its time", func(changed *Draft) { changed.TimeCapSeconds = ptr(300) }, true, false, false},
		{"a time cap one second below its time", func(changed *Draft) { changed.TimeCapSeconds = ptr(299) }, false, false, false},
		{"reps at the cap, cap kept", func(changed *Draft) { changed.TimeCapSeconds = ptr(900) }, true, true, false},
		{"reps at the cap, cap removed", func(changed *Draft) { changed.TimeCapSeconds = nil }, false, true, false},
		{"moved within its week", func(changed *Draft) { changed.Day = "2026-03-05" }, true, false, false},
		{"moved to another week", func(changed *Draft) { changed.Day = "2026-03-10" }, false, false, false},
		{"another type", func(changed *Draft) {
			changed.Format, changed.TimeCapSeconds, changed.DurationSeconds = ptr(FormatAMRAP), nil, ptr(600)
		}, false, false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			svc, pool, users, ids := setup(t, "crossfit", "crossfit")
			draft := withoutScoreType("2026-03-04")
			draft.TimeCapSeconds = ptr(600)
			if test.emom {
				draft.Format, draft.Variant, draft.DurationSeconds, draft.TimeCapSeconds = ptr(FormatEMOM), ptr(VariantDeathBy), ptr(600), nil
			}
			wod := createDraft(t, svc, users["creator"], ids[0], draft)
			exec := func(sql string, args ...any) {
				t.Helper()
				if _, err := pool.Exec(t.Context(), sql, args...); err != nil {
					t.Fatal(err)
				}
			}
			var seconds, rounds, reps *int
			switch {
			case test.emom:
				rounds, reps = ptr(8), ptr(0)
			case test.reps:
				reps = ptr(50)
			default:
				seconds = ptr(300)
			}
			exec(`WITH a AS (INSERT INTO activities (user_id, sport_code, started_at, duration_seconds)
					VALUES ($1, 'crossfit', '2026-03-04 12:00Z', 1800) RETURNING id, user_id)
				INSERT INTO wod_results (activity_id, user_id, wod_id, time_seconds, rounds, reps, rx) SELECT a.id, a.user_id, $2, $3, $4, $5, true FROM a`, users["participant"], wod.ID, seconds, rounds, reps)
			exec("UPDATE participants SET status = 'abandoned', abandoned_at = '2026-03-03 11:00Z' WHERE user_id = $1", users["participant"])
			changed := keeping(draft, wod)
			test.edit(&changed)
			if _, err := svc.Update(t.Context(), users["creator"], ids[0], wod.ID, changed); err != nil {
				t.Fatalf("Update() = %v, want accepted", err)
			}
			exec("UPDATE participants SET status = 'active', abandoned_at = NULL WHERE user_id = $1", users["participant"])
			var results int
			if err := pool.QueryRow(t.Context(), "SELECT count(*) FROM wod_results WHERE wod_id = $1 AND user_id = $2", wod.ID, users["participant"]).Scan(&results); err != nil || (results == 1) != test.kept {
				t.Errorf("wod_results = %d, %v, want the result kept: %t, even reinstated", results, err, test.kept)
			}
		})
	}
}

// countFixture is the WOD of valid() on Wednesday 2026-03-04, in week 1 of
// the challenge of setup, changed by its creator.
type countFixture struct {
	t         *testing.T
	svc       *Service
	pool      *pgxpool.Pool
	users     map[string]string
	challenge string
	wod       WOD
}

func newCountFixture(t *testing.T) countFixture {
	svc, pool, users, ids := setup(t, "crossfit", "crossfit")
	return countFixture{t: t, svc: svc, pool: pool, users: users, challenge: ids[0], wod: create(t, svc, users["creator"], ids[0], "2026-03-04")}
}

func (f countFixture) exec(sql string, args ...any) {
	f.t.Helper()
	if _, err := f.pool.Exec(f.t.Context(), sql, args...); err != nil {
		f.t.Fatal(err)
	}
}

// leave makes user leave the challenge before the lock of week 1: their
// scores no longer count.
func (f countFixture) leave(user string) {
	f.t.Helper()
	f.exec("UPDATE participants SET status = 'abandoned', abandoned_at = '2026-03-03 11:00Z' WHERE challenge_id = $1 AND user_id = $2", f.challenge, f.users[user])
}

// scores counts the scores of part.
func (f countFixture) scores(part int) (count int) {
	f.t.Helper()
	if err := f.pool.QueryRow(f.t.Context(), "SELECT count(*) FROM wod_scores WHERE wod_part_id = $1", f.wod.Parts[part].ID).Scan(&count); err != nil {
		f.t.Fatal(err)
	}
	return count
}

// change sends valid() on 2026-03-04, edited, as the change of the WOD.
func (f countFixture) change(edit func(*Draft)) (WOD, error) {
	draft := keeping(valid(), f.wod)
	draft.Day = f.wod.Day
	edit(&draft)
	return f.svc.Update(f.t.Context(), f.users["creator"], f.challenge, f.wod.ID, draft)
}

// editable tells, by part, whether the creator may still change it (List).
func (f countFixture) editable() []bool {
	f.t.Helper()
	list, err := f.svc.List(f.t.Context(), auth.Actor{ID: f.users["creator"]}, f.challenge)
	if err != nil || len(list) != 1 {
		f.t.Fatalf("List() = %+v, %v, want the WOD", list, err)
	}
	editable := make([]bool, len(list[0].Parts))
	for index, part := range list[0].Parts {
		editable[index] = part.Editable
	}
	return editable
}

// The parts whose scores no longer count beside those that do, a participant
// reinstated, a move to another week or within it, and the bounds of a new
// time cap (README §2.5; those that count: TestUpdate).
func TestPartsOfScoresThatNoLongerCount(t *testing.T) {
	t.Run("a part scored by an active and a gone participant stays locked", func(t *testing.T) {
		f := newCountFixture(t)
		score(t, f.pool, f.users["creator"], f.wod.Parts[0].ID)
		score(t, f.pool, f.users["participant"], f.wod.Parts[0].ID)
		f.leave("participant")
		if _, err := f.change(func(draft *Draft) { draft.Parts[0].TimeCapSeconds = ptr(200) }); code(err) != apperr.CodeWODPartScored {
			t.Errorf("Update(a lower cap) = %v, want %s", err, apperr.CodeWODPartScored)
		}
		if editable := f.editable(); editable[0] || !editable[1] || f.scores(0) != 2 {
			t.Errorf("editable %v, %d scores, want the part not editable, both scores kept", editable, f.scores(0))
		}
	})
	t.Run("a locked part leaves another one free", func(t *testing.T) {
		f := newCountFixture(t)
		timed := func(timeCap *int) func(*Draft) {
			return func(draft *Draft) {
				draft.Parts[1].ScoreType, draft.Parts[1].TimeCapSeconds, draft.Parts[1].LoadUnit = "time", timeCap, nil
			}
		}
		score(t, f.pool, f.users["creator"], f.wod.Parts[0].ID)
		if _, err := f.change(timed(ptr(600))); err != nil {
			t.Fatalf("Update(the second part timed) = %v", err)
		}
		score(t, f.pool, f.users["participant"], f.wod.Parts[1].ID) // 300 s
		f.leave("participant")
		if _, err := f.change(timed(ptr(200))); err != nil || f.scores(0) != 1 || f.scores(1) != 0 {
			t.Errorf("Update(the second part capped lower) = %v, %d and %d scores, want 1 and 0", err, f.scores(0), f.scores(1))
		}
		score(t, f.pool, f.users["participant"], f.wod.Parts[1].ID)
		reps := func(draft *Draft) {
			draft.Parts[1].ScoreType, draft.Parts[1].TimeCapSeconds, draft.Parts[1].LoadUnit = "reps", nil, nil
		}
		if _, err := f.change(reps); err != nil || f.scores(0) != 1 || f.scores(1) != 0 {
			t.Errorf("Update(the second part retyped) = %v, %d and %d scores, want 1 and 0", err, f.scores(0), f.scores(1))
		}
		for _, refused := range []struct {
			name string
			edit func(*Draft)
		}{
			{"moved to another week", func(draft *Draft) { reps(draft); draft.Day = "2026-03-11" }},
			{"a part removed", func(draft *Draft) { draft.Parts = draft.Parts[:1] }},
			{"a part added", func(draft *Draft) { reps(draft); draft.Parts = append(draft.Parts, valid().Parts[1]) }},
		} {
			if _, err := f.change(refused.edit); code(err) != apperr.CodeWODScored {
				t.Errorf("Update(%s) = %v, want %s", refused.name, err, apperr.CodeWODScored)
			}
		}
		if editable := f.editable(); len(editable) != 2 || f.scores(0) != 1 {
			t.Errorf("editable %v, %d scores, want the refusals to write nothing", editable, f.scores(0))
		}
	})
	t.Run("the scores of a participant reinstated lock again", func(t *testing.T) {
		f := newCountFixture(t)
		score(t, f.pool, f.users["participant"], f.wod.Parts[0].ID)
		f.leave("participant")
		if editable := f.editable(); !editable[0] {
			t.Errorf("editable %v once left, want the part editable", editable)
		}
		f.exec("UPDATE participants SET status = 'active', abandoned_at = NULL WHERE challenge_id = $1 AND user_id = $2", f.challenge, f.users["participant"])
		if _, err := f.change(func(draft *Draft) { draft.Day = "2026-03-11" }); code(err) != apperr.CodeWODScored {
			t.Errorf("Update(moved to another week) = %v, want %s", err, apperr.CodeWODScored)
		}
		if editable := f.editable(); editable[0] {
			t.Errorf("editable %v, want the scored part not editable", editable)
		}
	})
	t.Run("a WOD moved to another week loses its scores, a reinstatement brings none back", func(t *testing.T) {
		f := newCountFixture(t)
		score(t, f.pool, f.users["participant"], f.wod.Parts[0].ID)
		f.leave("participant")
		got, err := f.change(func(draft *Draft) { draft.Day = "2026-03-11" })
		var activities int
		if err := f.pool.QueryRow(t.Context(), "SELECT count(*) FROM activities").Scan(&activities); err != nil {
			t.Fatal(err)
		}
		if err != nil || got.Day != "2026-03-11" || f.scores(0) != 0 || activities != 1 {
			t.Errorf("Update(moved to week 2) = %+v, %v, %d scores, %d activities, want moved, its score deleted, the activity kept", got, err, f.scores(0), activities)
		}
		f.exec("UPDATE participants SET status = 'active', abandoned_at = NULL WHERE challenge_id = $1 AND user_id = $2", f.challenge, f.users["participant"])
		if editable := f.editable(); !editable[0] || f.scores(0) != 0 {
			t.Errorf("editable %v, %d scores once reinstated, want the part editable, no score", editable, f.scores(0))
		}
	})
	t.Run("a WOD moved to another week loses the score of an author without participation", func(t *testing.T) {
		f := newCountFixture(t)
		score(t, f.pool, f.users["participant"], f.wod.Parts[0].ID)
		f.exec("DELETE FROM participants WHERE challenge_id = $1 AND user_id = $2", f.challenge, f.users["participant"])
		if _, err := f.change(func(draft *Draft) { draft.Day = "2026-03-11" }); err != nil || f.scores(0) != 0 {
			t.Errorf("Update(moved to week 2) = %v, %d scores, want the score deleted", err, f.scores(0))
		}
	})
	t.Run("a WOD moved within its week keeps its scores", func(t *testing.T) {
		f := newCountFixture(t)
		score(t, f.pool, f.users["participant"], f.wod.Parts[0].ID)
		f.leave("participant")
		got, err := f.change(func(draft *Draft) { draft.Day = "2026-03-05" })
		if err != nil || got.Day != "2026-03-05" || f.scores(0) != 1 {
			t.Errorf("Update(moved within week 1) = %+v, %v, %d scores, want moved, its score kept", got, err, f.scores(0))
		}
	})
	t.Run("a new time cap keeps the scores at its bounds", func(t *testing.T) {
		f := newCountFixture(t)
		f.exec("INSERT INTO participants (challenge_id, user_id, status, joined_at, abandoned_at) VALUES ($1, $2, 'abandoned', '2026-03-01Z', '2026-03-03 11:00Z')",
			f.challenge, f.users["outsider"])
		score(t, f.pool, f.users["participant"], f.wod.Parts[0].ID) // 300 s
		score(t, f.pool, f.users["outsider"], f.wod.Parts[0].ID)
		f.exec("UPDATE wod_scores SET time_seconds = 301 WHERE user_id = $1", f.users["outsider"])
		f.leave("participant")
		if _, err := f.change(func(draft *Draft) { draft.Parts[0].TimeCapSeconds = ptr(300) }); err != nil {
			t.Fatalf("Update(a cap of 300 s) = %v", err)
		}
		var kept string
		err := f.pool.QueryRow(t.Context(), "SELECT COALESCE(string_agg(user_id::text, ','), '') FROM wod_scores WHERE wod_part_id = $1", f.wod.Parts[0].ID).Scan(&kept)
		if err != nil || kept != f.users["participant"] {
			t.Errorf("scores of %q kept, %v, want the 300 s only", kept, err)
		}
		f.exec("UPDATE wod_scores SET time_seconds = NULL, reps = 40 WHERE wod_part_id = $1", f.wod.Parts[0].ID)
		if _, err := f.change(func(draft *Draft) { draft.Parts[0].TimeCapSeconds = ptr(400) }); err != nil || f.scores(0) != 1 {
			t.Errorf("Update(another cap) = %v, %d scores, want the reps at the cap kept", err, f.scores(0))
		}
		if _, err := f.change(func(draft *Draft) { draft.Parts[0].TimeCapSeconds = nil }); err != nil || f.scores(0) != 0 {
			t.Errorf("Update(no cap) = %v, %d scores, want the reps at the cap deleted", err, f.scores(0))
		}
	})
}

// A score written while the change runs: as in TestDeleteRace, it is seen.
func TestUpdateRace(t *testing.T) {
	svc, pool, users, ids := setup(t, "crossfit", "crossfit")
	w := create(t, svc, users["creator"], ids[0], "2026-03-04")
	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(t.Context())) }()
	var pid int
	if err := tx.QueryRow(t.Context(), "SELECT pg_backend_pid() FROM wods WHERE id = $1 FOR SHARE", w.ID).Scan(&pid); err != nil {
		t.Fatal(err)
	}
	score(t, tx, users["participant"], w.Parts[0].ID)
	draft := keeping(valid(), w)
	draft.Day, draft.Parts[0].TimeCapSeconds = w.Day, nil
	done := make(chan error, 1)
	go func() { _, err := svc.Update(t.Context(), users["creator"], ids[0], w.ID, draft); done <- err }()
	awaitWaiting(t, pool, done, "$1 = ANY(pg_blocking_pids(pid))", pid)
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := <-done; code(err) != apperr.CodeWODPartScored {
		t.Errorf("Update() = %v, want wod_part_scored", err)
	}
}

// The days of the challenge change, its creator is removed or it is deleted
// while that creator adds, moves or deletes a WOD: the write, on a pool of one
// connection, waits for the lock of that change (the week lock of an admin, or
// the row of the challenge), then is judged on the challenge as changed.
func TestWriteRacesAdminChange(t *testing.T) {
	for _, change := range []struct {
		name, sql string
		actions   []string
		want      apperr.Code
	}{
		{"shorter challenge", "UPDATE challenges SET ends_at = '2026-03-16 04:00Z' WHERE id = ?", []string{"create", "update"}, apperr.CodeValidationFailed},
		// Week 1 then ends with 2026-03-02 and locks at the clock's now.
		{"earlier first day", "UPDATE challenges SET starts_at = '2026-02-24 05:00Z' WHERE id = ?", []string{"delete"}, apperr.CodeWeekLocked},
		{"creator removed", "DELETE FROM challenge_creators WHERE challenge_id = ?", []string{"create", "update", "delete"}, apperr.CodeForbidden},
		{"creator and participant removed", "WITH gone AS (DELETE FROM challenge_creators WHERE challenge_id = ? RETURNING challenge_id) DELETE FROM participants WHERE challenge_id IN (SELECT challenge_id FROM gone)", []string{"create", "update", "delete"}, apperr.CodeChallengeNotFound},
		{"account deleted", "UPDATE users SET anonymized_at = now() WHERE id = (SELECT created_by FROM challenges WHERE id = ?)", []string{"create", "update", "delete"}, apperr.CodeAccountDeleted},
		{"challenge deleted", "UPDATE challenges SET deleted_at = now() WHERE id = ?", []string{"create", "update", "delete"}, apperr.CodeChallengeNotFound},
	} {
		for _, action := range change.actions {
			t.Run(change.name+", "+action, func(t *testing.T) {
				svc, pool, users, ids := setup(t, "crossfit", "crossfit")
				stored := create(t, svc, users["creator"], ids[0], "2026-03-02")
				logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
				admin, err := db.NewGorm(pool, logger)
				if err != nil {
					t.Fatal(err)
				}
				config := pool.Config()
				config.MaxConns = 1
				single, err := pgxpool.NewWithConfig(t.Context(), config)
				if err != nil {
					t.Fatal(err)
				}
				defer single.Close()
				gdb, err := db.NewGorm(single, logger)
				if err != nil {
					t.Fatal(err)
				}
				challenges := challenge.NewService(challenge.NewRepository(gdb), nil, nil, nil, svc.clock)
				svc = NewService(challenges, NewRepository(gdb), svc.clock)
				ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
				defer cancel()
				draft := valid()
				draft.Day = "2026-03-17" // week 3
				done := make(chan error, 1)
				err = db.WithTx(ctx, admin, func(tx *gorm.DB) error {
					lock := db.LockWeeks
					if change.name == "challenge deleted" { // by a creator: without the week lock
						lock = func(tx *gorm.DB) error {
							return tx.Exec("SELECT 1 FROM challenges WHERE id = ? FOR UPDATE", ids[0]).Error
						}
					}
					var pid int
					if err := errors.Join(lock(tx), tx.Raw("SELECT pg_backend_pid()").Scan(&pid).Error); err != nil {
						return err
					}
					go func() {
						var err error
						switch action {
						case "create":
							_, err = svc.Create(ctx, users["creator"], ids[0], draft)
						case "update":
							_, err = svc.Update(ctx, users["creator"], ids[0], stored.ID, draft)
						case "delete":
							err = svc.Delete(ctx, users["creator"], ids[0], stored.ID)
						}
						done <- err
					}()
					awaitWaiting(t, pool, done, "$1 = ANY(pg_blocking_pids(pid))", pid)
					return tx.Exec(change.sql, ids[0]).Error
				})
				if err != nil {
					t.Fatal(err)
				}
				err = <-done
				if code(err) != change.want || (change.want == apperr.CodeValidationFailed && outcome(err) != "day") {
					t.Errorf("%s = %v, want %s", action, err, change.want)
				}
				if days, err := svc.Days(ctx, ids[0]); err != nil || !slices.Equal(days, []string{stored.Day}) {
					t.Errorf("days = %v (%v), want the stored WOD alone, neither moved nor deleted", days, err)
				}
			})
		}
	}
}

// A creator deletes the challenge while a change or a deletion of a WOD,
// already authorized, waits for the row of the WOD: the challenge stays locked
// until that write commits, then is deleted.
func TestChallengeDeletionAwaitsWrite(t *testing.T) {
	for name, write := range map[string]func(ctx context.Context, svc *Service, creator string, stored WOD) error{
		"update": func(ctx context.Context, svc *Service, creator string, stored WOD) error {
			_, err := svc.Update(ctx, creator, stored.ChallengeID, stored.ID, valid())
			return err
		},
		"delete": func(ctx context.Context, svc *Service, creator string, stored WOD) error {
			return svc.Delete(ctx, creator, stored.ChallengeID, stored.ID)
		},
	} {
		t.Run(name, func(t *testing.T) {
			svc, pool, users, ids := setup(t, "crossfit", "crossfit")
			stored := create(t, svc, users["creator"], ids[0], "2026-03-04")
			tx, err := pool.Begin(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(context.WithoutCancel(t.Context())) }()
			var pid int
			if err := tx.QueryRow(t.Context(), "SELECT pg_backend_pid() FROM wods WHERE id = $1 FOR SHARE", stored.ID).Scan(&pid); err != nil {
				t.Fatal(err)
			}
			written, deleted := make(chan error, 1), make(chan error, 1)
			go func() { written <- write(t.Context(), svc, users["creator"], stored) }()
			awaitWaiting(t, pool, written, "$1 = ANY(pg_blocking_pids(pid))", pid)
			go func() { deleted <- svc.challenges.(*challenge.Service).Delete(t.Context(), users["creator"], ids[0]) }()
			awaitWaiting(t, pool, deleted, "pg_blocking_pids(pid) && ARRAY(SELECT writer.pid FROM pg_stat_activity writer WHERE $1 = ANY(pg_blocking_pids(writer.pid)))", pid)
			if err := tx.Commit(t.Context()); err != nil {
				t.Fatal(err)
			}
			if err := <-written; err != nil {
				t.Errorf("%s = %v, want it done before the deletion of the challenge", name, err)
			}
			if err := <-deleted; err != nil {
				t.Errorf("deletion of the challenge = %v", err)
			}
		})
	}
}

// An admin changes a scored WOD once every week is locked (README §2.12, Q11):
// its scores stay, and a refusal writes nothing.
func TestAdminUpdate(t *testing.T) {
	svc, pool, users, ids := setup(t, "crossfit", "crossfit", "crossfit")
	scored := create(t, svc, users["creator"], ids[0], "2026-03-04")
	create(t, svc, users["creator"], ids[0], "2026-03-06")
	score(t, pool, users["participant"], scored.Parts[0].ID) // 300 s
	svc.clock.(*clock.FakeClock).Set(time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC))
	admin := auth.Actor{ID: users["outsider"], Admin: true}
	for _, tt := range []struct {
		name, sql, challenge, day string
		actor                     auth.Actor
		timeCap                   *int
		want                      apperr.Code
	}{
		{"not an admin", "", ids[0], "2026-03-04", auth.Actor{ID: users["creator"]}, ptr(600), apperr.CodeNotFound},
		{"another challenge", "", ids[1], "2026-03-04", admin, ptr(600), apperr.CodeWODNotFound},
		{"a day taken", "", ids[0], "2026-03-06", admin, ptr(600), apperr.CodeWODDayTaken},
		{"another week", "", ids[0], "2026-03-10", admin, ptr(600), apperr.CodeWODSessionSeparated},
		{"a time above the cap", "", ids[0], "2026-03-04", admin, ptr(299), apperr.CodeWODPartScored},
		{"the cap, the day and the unit", "", ids[0], "2026-03-05", admin, ptr(300), ""},
		{"no cap, reps done at it", "UPDATE wod_scores SET time_seconds = NULL, reps = 50", ids[0], "2026-03-05", admin, nil, apperr.CodeWODPartScored},
	} {
		if _, err := pool.Exec(t.Context(), tt.sql); err != nil {
			t.Fatal(err)
		}
		draft := valid()
		draft.Day, draft.Parts[0].ID, draft.Parts[1].ID = tt.day, scored.Parts[0].ID, scored.Parts[1].ID
		draft.Parts[0].TimeCapSeconds, draft.Parts[1].LoadUnit = tt.timeCap, ptr("lbs")
		if _, _, err := svc.AdminUpdate(t.Context(), tt.actor, tt.challenge, scored.ID, draft); code(err) != tt.want {
			t.Errorf("%s: AdminUpdate() = %v, want %q", tt.name, err, tt.want)
		}
	}
	stored, err := svc.stored(t.Context(), ids[0], scored.ID)
	if err != nil || stored.Day != "2026-03-05" || *stored.Parts[0].TimeCapSeconds != 300 || *stored.Parts[1].LoadUnit != "lbs" || !stored.Parts[0].Counted {
		t.Errorf("stored %+v, %v, want the change accepted, its score kept", stored, err)
	}
	// A move is judged on the scores that remain and count in the week of the
	// WOD, locked at 2026-03-09 11:00Z (README §2.5, §2.12): its scorer leaves
	// at that lock, then before it, then is back while their part is retyped.
	for _, tt := range []struct {
		name, sql, day string
		retyped        bool
		want           apperr.Code
	}{
		{"left at the lock", "UPDATE participants SET status = 'abandoned', abandoned_at = '2026-03-09 11:00Z' WHERE user_id = $1", "2026-03-10", false, apperr.CodeWODSessionSeparated},
		{"left before it", "UPDATE participants SET abandoned_at = '2026-03-09 10:59Z' WHERE user_id = $1", "2026-03-10", false, ""},
		{"back, the part retyped", "UPDATE participants SET status = 'active', abandoned_at = NULL WHERE user_id = $1", "2026-03-04", true, ""},
	} {
		if _, err := pool.Exec(t.Context(), tt.sql, users["participant"]); err != nil {
			t.Fatal(err)
		}
		draft := valid()
		draft.Day, draft.Parts[0].ID, draft.Parts[1].ID = tt.day, scored.Parts[0].ID, scored.Parts[1].ID
		if tt.retyped {
			// The move to week 2 deleted the score, which no longer counted.
			score(t, pool, users["participant"], scored.Parts[0].ID)
			draft.Parts[0].ScoreType, draft.Parts[0].TimeCapSeconds = "reps", nil
		}
		if _, _, err := svc.AdminUpdate(t.Context(), admin, ids[0], scored.ID, draft); code(err) != tt.want {
			t.Errorf("%s: AdminUpdate() = %v, want %q", tt.name, err, tt.want)
		}
	}
	var scores int
	if err := pool.QueryRow(t.Context(), "SELECT count(*) FROM wod_scores").Scan(&scores); err != nil || scores != 0 {
		t.Errorf("%d scores, %v, want those of the retyped part deleted", scores, err)
	}
}

// An admin lowers the time cap of a scored part to 8:00 once every week is
// locked (README §2.12): refused while the 9:00 of the participant counts,
// active or gone at the lock of the week of the WOD (2026-03-09 11:00Z), then
// accepted once they left before it, their score deleted and the 5:00 of the
// creator, who counts, kept. A refusal deletes nothing, not even the 9:00 of
// the outsider, who left before the lock.
func TestAdminCapJudgesScoresThatCount(t *testing.T) {
	svc, pool, users, ids := setup(t, "crossfit", "crossfit")
	scored := create(t, svc, users["creator"], ids[0], "2026-03-04")
	if _, err := pool.Exec(t.Context(), `INSERT INTO participants (challenge_id, user_id, status, joined_at, abandoned_at)
		VALUES ($1, $2, 'abandoned', '2026-03-01Z', '2026-03-05Z')`, ids[0], users["outsider"]); err != nil {
		t.Fatal(err)
	}
	score(t, pool, users["creator"], scored.Parts[0].ID) // 300 s
	score(t, pool, users["participant"], scored.Parts[0].ID)
	score(t, pool, users["outsider"], scored.Parts[0].ID)
	svc.clock.(*clock.FakeClock).Set(time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC))
	admin := auth.Actor{ID: users["outsider"], Admin: true}
	for _, tt := range []struct {
		name, sql string
		want      apperr.Code
		scores    int
	}{
		{"active", "UPDATE wod_scores SET time_seconds = 540 WHERE user_id = $1 OR user_id IN (SELECT user_id FROM participants WHERE status = 'abandoned')", apperr.CodeWODPartScored, 3},
		{"left at the lock", "UPDATE participants SET status = 'abandoned', abandoned_at = '2026-03-09 11:00Z' WHERE user_id = $1", apperr.CodeWODPartScored, 3},
		{"left before it", "UPDATE participants SET abandoned_at = '2026-03-09 10:59Z' WHERE user_id = $1", "", 1},
	} {
		if _, err := pool.Exec(t.Context(), tt.sql, users["participant"]); err != nil {
			t.Fatal(err)
		}
		draft := valid()
		draft.Day, draft.Parts[0].ID, draft.Parts[1].ID, draft.Parts[0].TimeCapSeconds = "2026-03-04", scored.Parts[0].ID, scored.Parts[1].ID, ptr(480)
		if _, _, err := svc.AdminUpdate(t.Context(), admin, ids[0], scored.ID, draft); code(err) != tt.want {
			t.Errorf("%s: AdminUpdate() = %v, want %q", tt.name, err, tt.want)
		}
		var scores int
		var kept bool
		err := pool.QueryRow(t.Context(), "SELECT count(*), bool_or(user_id = $1) FROM wod_scores", users["creator"]).Scan(&scores, &kept)
		if err != nil || scores != tt.scores || !kept {
			t.Errorf("%s: %d scores, that of the creator kept %t, %v, want %d, kept", tt.name, scores, kept, err, tt.scores)
		}
	}
}

// An admin moves a WOD scored by the participant and by the outsider, who
// left before the lock of week 1 (2026-03-09 11:00Z), once every week is
// locked (README §2.12): to week 2, refused while the score of the participant
// counts, nothing deleted; once they left before the lock too, within the week
// with both scores kept, then, previewed, to week 2 with nothing deleted, and
// to week 2 with both scores deleted, never their activities.
func TestAdminMoveDeletesScoresThatNoLongerCount(t *testing.T) {
	svc, pool, users, ids := setup(t, "crossfit", "crossfit")
	scored := create(t, svc, users["creator"], ids[0], "2026-03-04")
	if _, err := pool.Exec(t.Context(), `INSERT INTO participants (challenge_id, user_id, status, joined_at, abandoned_at)
		VALUES ($1, $2, 'abandoned', '2026-03-01Z', '2026-03-05Z')`, ids[0], users["outsider"]); err != nil {
		t.Fatal(err)
	}
	score(t, pool, users["participant"], scored.Parts[0].ID)
	score(t, pool, users["outsider"], scored.Parts[0].ID)
	svc.clock.(*clock.FakeClock).Set(time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC))
	admin := auth.Actor{ID: users["outsider"], Admin: true}
	errPreview := errors.New("preview")
	move := func(day string, preview bool) error {
		draft := valid()
		draft.Day, draft.Parts[0].ID, draft.Parts[1].ID = day, scored.Parts[0].ID, scored.Parts[1].ID
		if !preview {
			_, _, err := svc.AdminUpdate(t.Context(), admin, ids[0], scored.ID, draft)
			return err
		}
		// As admin.Corrections previews it: done, then rolled back.
		err := db.InTx(t.Context(), svc.repo.(*Repository).db, func(ctx context.Context) error {
			if _, _, err := svc.AdminUpdate(ctx, admin, ids[0], scored.ID, draft); err != nil {
				return err
			}
			return errPreview
		})
		if errors.Is(err, errPreview) {
			return nil
		}
		return err
	}
	for _, tt := range []struct {
		name, sql, day string
		preview        bool
		refusal        apperr.Code
		stored         string // the day of the WOD after it
		scores         int
	}{
		{"to week 2, a score counting", "", "2026-03-11", false, apperr.CodeWODSessionSeparated, "2026-03-04", 2},
		{"within week 1", "UPDATE participants SET status = 'abandoned', abandoned_at = '2026-03-09 10:59Z' WHERE user_id = $1", "2026-03-05", false, "", "2026-03-05", 2},
		{"to week 2, previewed", "", "2026-03-11", true, "", "2026-03-05", 2},
		{"to week 2", "", "2026-03-11", false, "", "2026-03-11", 0},
	} {
		if tt.sql != "" {
			if _, err := pool.Exec(t.Context(), tt.sql, users["participant"]); err != nil {
				t.Fatal(err)
			}
		}
		if err := move(tt.day, tt.preview); code(err) != tt.refusal {
			t.Errorf("%s: AdminUpdate() = %v, want %q", tt.name, err, tt.refusal)
		}
		var day string
		var scores, activities int
		err := pool.QueryRow(t.Context(), `SELECT to_char(day, 'YYYY-MM-DD'), (SELECT count(*) FROM wod_scores), (SELECT count(*) FROM activities)
			FROM wods WHERE id = $1`, scored.ID).Scan(&day, &scores, &activities)
		if err != nil || day != tt.stored || scores != tt.scores || activities != 2 {
			t.Errorf("%s: on %s, %d scores, %d activities, %v; want on %s, %d scores, 2 activities", tt.name, day, scores, activities, err, tt.stored, tt.scores)
		}
	}
}

// The admin deletes a result that does not count in the week of the WOD, its
// author gone before that week locked, as its creator does (README §2.12).
func TestAdminDeletesResultsThatNoLongerCount(t *testing.T) {
	for _, test := range []struct {
		name string
		edit func(*Draft)
		kept bool
	}{
		{"moved within its week", func(changed *Draft) { changed.Day = "2026-03-05" }, true},
		{"moved to another week", func(changed *Draft) { changed.Day = "2026-03-11" }, false},
		{"a time cap below its time", func(changed *Draft) { changed.TimeCapSeconds = ptr(200) }, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			svc, pool, users, ids := setup(t, "crossfit", "crossfit")
			draft := withoutScoreType("2026-03-04")
			draft.TimeCapSeconds = ptr(600)
			wod := createDraft(t, svc, users["creator"], ids[0], draft)
			if _, err := pool.Exec(t.Context(), `WITH p AS (INSERT INTO participants (challenge_id, user_id, status, joined_at, abandoned_at)
					VALUES ($1, $2, 'abandoned', '2026-03-01Z', '2026-03-09 10:59Z')),
				a AS (INSERT INTO activities (user_id, sport_code, started_at, duration_seconds)
					VALUES ($2, 'crossfit', '2026-03-04 12:00Z', 1800) RETURNING id, user_id)
				INSERT INTO wod_results (activity_id, user_id, wod_id, time_seconds, rx) SELECT a.id, a.user_id, $3, 300, true FROM a`, ids[0], users["outsider"], wod.ID); err != nil {
				t.Fatal(err)
			}
			svc.clock.(*clock.FakeClock).Set(time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC))
			changed := keeping(draft, wod)
			test.edit(&changed)
			if _, _, err := svc.AdminUpdate(t.Context(), auth.Actor{ID: users["outsider"], Admin: true}, ids[0], wod.ID, changed); err != nil {
				t.Fatalf("AdminUpdate() = %v, want accepted", err)
			}
			var results int
			if err := pool.QueryRow(t.Context(), "SELECT count(*) FROM wod_results WHERE wod_id = $1", wod.ID).Scan(&results); err != nil || (results == 1) != test.kept {
				t.Errorf("wod_results = %d, %v, want the result kept: %t", results, err, test.kept)
			}
		})
	}
}

// TestAdminFirstDayJudgesSessionsThatCount: a first day moved to Tuesday
// 2026-03-03 is refused while it separates the WOD of Wednesday 2026-03-04
// from a session of Monday 2026-03-02 that counts, its author active or gone
// at the lock of week 1 (7 am EDT on 2026-03-09), then accepted once they left
// before it. A session moved to week 2 while the challenge was deleted never
// blocks it.
func TestAdminFirstDayJudgesSessionsThatCount(t *testing.T) {
	svc, pool, users, ids := setup(t, "crossfit", "crossfit")
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(t.Context(), sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO categories (challenge_id, type, position) VALUES ($1, 'attendance', 6), ($1, 'wod', 7)", ids[0])
	wod := create(t, svc, users["creator"], ids[0], "2026-03-04")
	score(t, pool, users["creator"], wod.Parts[0].ID)
	score(t, pool, users["participant"], wod.Parts[0].ID)
	exec("UPDATE activities SET started_at = '2026-03-02 17:00Z' WHERE user_id = $1", users["participant"])
	exec("UPDATE challenges SET deleted_at = '2026-03-03 12:00Z' WHERE id = $1", ids[0])
	exec("UPDATE activities SET started_at = '2026-03-10 17:00Z' WHERE user_id = $1", users["creator"])
	exec("UPDATE challenges SET deleted_at = NULL WHERE id = $1", ids[0])
	gdb := svc.repo.(*Repository).db
	challenges := challenge.NewService(challenge.NewRepository(gdb), nil, sport.NewService(sport.NewRepository(gdb)), nil, svc.clock).WithWODs(svc)
	admin := auth.Actor{ID: users["outsider"], Admin: true}
	tuesday := "2026-03-03"
	if _, err := challenges.AdminUpdate(t.Context(), admin, ids[0], challenge.SettingsChanges{StartDate: &tuesday}); code(err) != apperr.CodeWODSessionSeparated {
		t.Fatalf("AdminUpdate(Tuesday) = %v, want %s", err, apperr.CodeWODSessionSeparated)
	}
	exec("UPDATE participants SET status = 'abandoned', abandoned_at = '2026-03-09 11:00Z' WHERE user_id = $1", users["participant"])
	if _, err := challenges.AdminUpdate(t.Context(), admin, ids[0], challenge.SettingsChanges{StartDate: &tuesday}); code(err) != apperr.CodeWODSessionSeparated {
		t.Fatalf("AdminUpdate(Tuesday), the author gone at the lock = %v, want %s", err, apperr.CodeWODSessionSeparated)
	}
	exec("UPDATE participants SET abandoned_at = '2026-03-09 10:59:59Z' WHERE user_id = $1", users["participant"])
	if _, err := challenges.AdminUpdate(t.Context(), admin, ids[0], challenge.SettingsChanges{StartDate: &tuesday}); err != nil {
		t.Fatalf("AdminUpdate(Tuesday), the author gone before the lock = %v, want nil", err)
	}
}

// An admin removes, swaps, adds and retypes the parts of a scored WOD: the
// scores follow their part, those of a part removed or retyped go, never
// their activities.
func TestAdminUpdateParts(t *testing.T) {
	svc, pool, users, ids := setup(t, "crossfit", "crossfit")
	timed := func(id, description string) PartDraft {
		return PartDraft{ID: id, Description: description, ScoreType: "time"}
	}
	draft := valid()
	draft.Day, draft.Parts = "2026-03-04", []PartDraft{timed("", "A"), timed("", "B"), timed("", "C")}
	stored, err := svc.Create(t.Context(), users["creator"], ids[0], draft)
	if err != nil {
		t.Fatal(err)
	}
	first, third := stored.Parts[0].ID, stored.Parts[2].ID
	for _, part := range stored.Parts {
		score(t, pool, users["participant"], part.ID)
	}
	retyped := timed(first, "A")
	retyped.ScoreType = "reps"
	for _, tt := range []struct {
		name  string
		parts []PartDraft
		want  string // the descriptions in order, with their scores, then the activities
	}{
		{"B removed, A and C swapped, D added", []PartDraft{timed(third, "C"), timed(first, "A"), timed("", "D")}, "C1 A1 D0 3"},
		{"the type of A changed, D removed", []PartDraft{timed(third, "C"), retyped}, "C1 A0 3"},
	} {
		draft.Parts = tt.parts
		if _, _, err := svc.AdminUpdate(t.Context(), auth.Actor{ID: users["outsider"], Admin: true}, ids[0], stored.ID, draft); err != nil {
			t.Fatalf("%s: AdminUpdate() = %v", tt.name, err)
		}
		var got string
		if err := pool.QueryRow(t.Context(), `SELECT string_agg(p.description || (SELECT count(*) FROM wod_scores s WHERE s.wod_part_id = p.id), ' ' ORDER BY p.position)
			|| ' ' || (SELECT count(*) FROM activities) FROM wod_parts p WHERE p.wod_id = $1`, stored.ID).Scan(&got); err != nil || got != tt.want {
			t.Errorf("%s: parts %q, %v, want %q", tt.name, got, err, tt.want)
		}
	}
	other := create(t, svc, users["creator"], ids[0], "2026-03-06")
	draft.Parts = []PartDraft{timed(third, "C"), timed(other.Parts[0].ID, "E")}
	if _, _, err := svc.AdminUpdate(t.Context(), auth.Actor{ID: users["outsider"], Admin: true}, ids[0], stored.ID, draft); outcome(err) != "parts.1.id" {
		t.Errorf("AdminUpdate() with a part of another WOD = %v, want validation_failed on its id", err)
	}
	if kept, err := svc.stored(t.Context(), ids[0], other.ID); err != nil || len(kept.Parts) != 2 || kept.Parts[0].Description != "21-15-9" {
		t.Errorf("the other WOD = %+v, %v, want it unchanged", kept, err)
	}
}

// awaitWaiting returns once a session of the database is waiting for a lock
// and matches where (on pg_stat_activity, with args), and fails if done,
// which that session reports on, ends first.
func awaitWaiting(t *testing.T, pool *pgxpool.Pool, done <-chan error, where string, args ...any) {
	t.Helper()
	for waiting := 0; waiting == 0; {
		select {
		case err := <-done:
			t.Fatalf("ended without waiting: %v", err)
		case <-time.After(10 * time.Millisecond):
		}
		if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock' AND `+where, args...).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
	}
}

// A creation, a deletion and a change hold the week lock shared until they
// end: the worker does not judge a week (db.AwaitWeekWrites) while a write that
// checked its lock is not committed.
func TestWritesHoldWeekLock(t *testing.T) {
	for name, write := range map[string]func(ctx context.Context, r *Repository, w WOD, check func()) error{
		"create": func(ctx context.Context, r *Repository, w WOD, check func()) error {
			_, err := r.Create(ctx, func(context.Context) (WOD, error) {
				check()
				w.Day = "2026-03-05" // 2026-03-04 has the WOD setup created
				return w, nil
			})
			return err
		},
		"delete": func(ctx context.Context, r *Repository, w WOD, check func()) error {
			return r.Delete(ctx, w.ChallengeID, w.ID, func(context.Context) error { return nil }, func(StoredWOD, []StoredPart) error {
				check()
				return nil
			})
		},
		"update": func(ctx context.Context, repo *Repository, stored WOD, check func()) error {
			_, err := repo.Update(ctx, stored.ChallengeID, stored.ID, nil, func(context.Context) error { return nil }, func(StoredWOD, []StoredPart) (WOD, bool, error) {
				check()
				return stored, false, nil
			})
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			svc, pool, users, ids := setup(t, "crossfit", "crossfit")
			w := create(t, svc, users["creator"], ids[0], "2026-03-04")
			gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
			if err != nil {
				t.Fatal(err)
			}
			checked, release, written := make(chan struct{}), make(chan struct{}), make(chan error, 1)
			go func() {
				written <- write(t.Context(), NewRepository(gdb), w, func() {
					close(checked)
					<-release
				})
			}()
			<-checked
			awaited := make(chan error, 1)
			go func() { awaited <- db.AwaitWeekWrites(t.Context(), gdb) }()
			awaitWaiting(t, pool, awaited, "wait_event = 'advisory'")
			close(release)
			if err := <-written; err != nil {
				t.Errorf("%s = %v", name, err)
			}
			if err := <-awaited; err != nil {
				t.Errorf("AwaitWeekWrites() = %v", err)
			}
		})
	}
}

// The parts scores target, with their WODs; those not found left out.
func TestTargets(t *testing.T) {
	svc, pool, users, ids := setup(t, "crossfit", "crossfit", "crossfit", "crossfit", "crossfit")
	gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	a, b := create(t, svc, users["creator"], ids[0], "2026-03-04"), create(t, svc, users["creator"], ids[1], "2026-03-02")
	taken, deleted := create(t, svc, users["creator"], ids[2], "2026-03-04"), create(t, svc, users["creator"], ids[3], "2026-03-04")
	// ids[2] an admin took out of CrossFit, ids[3] deleted since.
	if _, err := pool.Exec(t.Context(), `UPDATE challenges SET reference_sport = CASE id WHEN $1 THEN 'run' ELSE reference_sport END,
		deleted_at = CASE id WHEN $2 THEN '2026-03-03Z'::timestamptz ELSE deleted_at END WHERE id IN ($1, $2)`, ids[2], ids[3]); err != nil {
		t.Fatal(err)
	}
	got, err := NewRepository(gdb).Targets(t.Context(), []string{a.Parts[1].ID, b.Parts[0].ID, taken.Parts[0].ID, deleted.Parts[0].ID, "00000000-0000-0000-0000-000000000000"})
	var keys []string
	for _, p := range got {
		keys = append(keys, fmt.Sprintf("%s %s %d %s", p.ChallengeID, p.Day, p.Position, p.ScoreType))
	}
	slices.Sort(keys)
	want := []string{ids[0] + " 2026-03-04 2 load", ids[1] + " 2026-03-02 1 time"}
	slices.Sort(want)
	if err != nil || !slices.Equal(keys, want) {
		t.Errorf("Targets() = %q, %v, want %q", keys, err, want)
	}
}

// The WODs a result targets, with their format: none of a challenge deleted
// or not a CrossFit one, nor an unknown one.
func TestWODTargets(t *testing.T) {
	svc, pool, users, ids := setup(t, "crossfit", "crossfit", "crossfit", "crossfit")
	gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	typed := createDraft(t, svc, users["creator"], ids[0], withoutScoreType("2026-03-04"))
	untyped := create(t, svc, users["creator"], ids[0], "2026-03-05")
	other, gone := createDraft(t, svc, users["creator"], ids[1], withoutScoreType("2026-03-04")), create(t, svc, users["creator"], ids[2], "2026-03-04")
	// ids[1] not a CrossFit one (a safeguard: a challenge never leaves CrossFit, §2.1), ids[2] deleted since.
	if _, err := pool.Exec(t.Context(), `UPDATE challenges SET reference_sport = CASE id WHEN $1 THEN 'run' ELSE reference_sport END,
		deleted_at = CASE id WHEN $2 THEN now() ELSE deleted_at END WHERE id IN ($1, $2)`, ids[1], ids[2]); err != nil {
		t.Fatal(err)
	}
	repo := NewRepository(gdb)
	for index, read := range []func(context.Context, []string) ([]WOD, error){repo.PeekWODTargets, repo.WODTargets} {
		got, err := read(t.Context(), []string{untyped.ID, typed.ID, other.ID, gone.ID, "00000000-0000-0000-0000-000000000000"})
		var keys []string
		for _, target := range got {
			keys = append(keys, fmt.Sprintf("%s %s %s %s", target.ID, target.ChallengeID, target.Day, valueOf(target.Format)))
		}
		slices.Sort(keys)
		want := []string{typed.ID + " " + ids[0] + " 2026-03-04 for_time", untyped.ID + " " + ids[0] + " 2026-03-05 "}
		slices.Sort(want)
		if err != nil || !slices.Equal(keys, want) {
			t.Errorf("read %d (unlocked, then locked): targets = %q, %v, want %q", index, keys, err, want)
		}
	}
}

// The results of an activity: one per WOD and user; a change removes those
// left out, except those of a deleted challenge, kept until the activity is
// deleted, with its results only.
func TestStoreResults(t *testing.T) {
	svc, pool, users, ids := setup(t, "crossfit", "crossfit", "crossfit")
	gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	repo, participant := NewRepository(gdb), users["participant"]
	typed := createDraft(t, svc, users["creator"], ids[0], withoutScoreType("2026-03-04"))
	kept := createDraft(t, svc, users["creator"], ids[0], withoutScoreType("2026-03-05"))
	live, other := createDraft(t, svc, users["creator"], ids[1], withoutScoreType("2026-03-04")), createDraft(t, svc, users["creator"], ids[1], withoutScoreType("2026-03-05"))
	first, second := newActivity(t.Context(), t, gdb, participant), newActivity(t.Context(), t, gdb, participant)
	results := func() (stored string) {
		t.Helper()
		if err := pool.QueryRow(t.Context(), `SELECT COALESCE(string_agg(concat_ws(' ', time_seconds, rounds, reps, rx), ', ' ORDER BY time_seconds), '')
			FROM wod_results`).Scan(&stored); err != nil {
			t.Fatal(err)
		}
		return stored
	}
	err = repo.InsertResults(t.Context(), []StoredResult{
		{ActivityID: first, UserID: participant, WODID: typed.ID, Rx: true, ResultDraft: ResultDraft{TimeSeconds: ptr(300)}},
		{ActivityID: first, UserID: participant, WODID: kept.ID, ResultDraft: ResultDraft{TimeSeconds: ptr(400)}},
		{ActivityID: first, UserID: participant, WODID: live.ID, ResultDraft: ResultDraft{TimeSeconds: ptr(500)}},
	})
	if err == nil {
		err = repo.InsertResults(t.Context(), []StoredResult{{ActivityID: second, UserID: participant, WODID: other.ID, ResultDraft: ResultDraft{TimeSeconds: ptr(600)}}})
	}
	if err != nil || results() != "300 t, 400 f, 500 f, 600 f" {
		t.Fatalf("InsertResults() = %v, stored %q", err, results())
	}
	err = repo.InsertResults(t.Context(), []StoredResult{{ActivityID: second, UserID: participant, WODID: typed.ID, ResultDraft: ResultDraft{Reps: ptr(5)}}})
	if !errors.Is(err, errResultEntered) {
		t.Errorf("InsertResults() of a WOD entered = %v, want errResultEntered", err)
	}
	if _, err := pool.Exec(t.Context(), "UPDATE challenges SET deleted_at = now() WHERE id = $1", ids[0]); err != nil {
		t.Fatal(err)
	}
	if err := repo.DeleteReplacedResults(t.Context(), first, []string{typed.ID}); err != nil || results() != "400 f, 600 f" {
		t.Errorf("DeleteReplacedResults() = %v, stored %q, want those of a deleted challenge kept but the WOD written again", err, results())
	}
	if err := repo.DeleteScores(t.Context(), first); err != nil || results() != "600 f" {
		t.Errorf("DeleteScores() = %v, stored %q, want those of the other activity only", err, results())
	}
}

// A WOD whose part a score targets stays until the score's transaction
// ends: its deletion waits for it, then sees the score (Delete).
func TestTargetsHoldWOD(t *testing.T) {
	svc, pool, users, ids := setup(t, "crossfit", "crossfit")
	gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	w := create(t, svc, users["creator"], ids[0], "2026-03-04")
	read, release, written := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		written <- db.InTx(t.Context(), gdb, func(ctx context.Context) error {
			if got, err := NewRepository(gdb).Targets(ctx, []string{w.Parts[0].ID}); err != nil || len(got) != 1 {
				return fmt.Errorf("Targets() = %v, %v", got, err)
			}
			close(read)
			<-release
			// The score, written as SC-API-292 will, in the same transaction.
			return db.Conn(ctx, gdb).Exec(scoreSQL, users["participant"], w.Parts[0].ID).Error
		})
	}()
	<-read
	deleted := make(chan error, 1)
	go func() { deleted <- svc.Delete(t.Context(), users["creator"], ids[0], w.ID) }()
	awaitWaiting(t, pool, deleted, "query LIKE '%FOR UPDATE%'")
	close(release)
	if err := <-written; err != nil {
		t.Fatal(err)
	}
	if err := <-deleted; code(err) != apperr.CodeWODScored {
		t.Errorf("Delete() = %v, want wod_scored", err)
	}
}

// The scores of an activity: written once judged and valid, nothing
// written otherwise.
func TestRecordScores(t *testing.T) {
	svc, pool, users, ids := setup(t, "crossfit", "crossfit")
	gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	w, gone := create(t, svc, users["creator"], ids[0], "2026-03-04"), create(t, svc, users["creator"], ids[0], "2026-03-05")
	if err := svc.Delete(t.Context(), users["creator"], ids[0], gone.ID); err != nil {
		t.Fatal(err)
	}
	scored := create(t, svc, users["creator"], ids[0], "2026-03-06")
	score(t, pool, users["participant"], scored.Parts[0].ID)
	score(t, pool, users["creator"], w.Parts[0].ID) // scored by someone else: no conflict
	untyped, err := svc.Create(t.Context(), users["creator"], ids[0], withoutScoreType("2026-03-07"))
	if err != nil {
		t.Fatal(err)
	}
	timed := ScoreEntry{PartID: w.Parts[0].ID, ScoreDraft: ScoreDraft{Rx: true, TimeSeconds: ptr(300)}}
	load := ScoreEntry{PartID: w.Parts[1].ID, ScoreDraft: ScoreDraft{Load: ptr(102.5)}}
	refused := apperr.New(apperr.CodeWODPartUnavailable, nil)
	tests := []struct {
		name   string
		scores []ScoreEntry
		refuse bool
		want   string // the targets judged then the error, or "" when refused before
	}{
		{name: "valid", scores: []ScoreEntry{timed, load}, want: ids[0] + " 2026-03-04 1, " + ids[0] + " 2026-03-04 2: <nil>"},
		{name: "part twice", scores: []ScoreEntry{timed, timed}, want: "validation_failed scores.1.part_id"},
		{
			name: "invalid value", scores: []ScoreEntry{timed, {PartID: w.Parts[1].ID, ScoreDraft: ScoreDraft{Reps: ptr(5)}}},
			want: ids[0] + " 2026-03-04 1, " + ids[0] + " 2026-03-04 2: validation_failed scores.1.load,scores.1.reps",
		},
		{
			name: "a part without a score type", scores: []ScoreEntry{{PartID: untyped.Parts[1].ID, ScoreDraft: ScoreDraft{Reps: ptr(120)}}},
			want: ids[0] + " 2026-03-07 2: validation_failed scores.0.part_id",
		},
		{name: "refused", scores: []ScoreEntry{timed}, refuse: true, want: ids[0] + " 2026-03-04 1: wod_part_unavailable"},
		{name: "wod deleted", scores: []ScoreEntry{{PartID: gone.Parts[0].ID}}, refuse: true, want: "none: wod_part_unavailable"},
		{
			name: "scored before", scores: []ScoreEntry{{PartID: scored.Parts[0].ID, ScoreDraft: ScoreDraft{TimeSeconds: ptr(200)}}},
			want: ids[0] + " 2026-03-06 1: score_already_entered",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var judged []string
			err := db.InTx(t.Context(), gdb, func(ctx context.Context) error {
				return svc.RecordScores(ctx, newActivity(ctx, t, gdb, users["participant"]), users["participant"], tt.scores, func(targets []*Target) error {
					// The last judgment only: an accepted entry is judged twice
					// (unlocked, then locked), a refused one once.
					judged = []string{}
					for _, p := range targets {
						if p == nil {
							judged = append(judged, "none")
							continue
						}
						judged = append(judged, fmt.Sprintf("%s %s %d", p.ChallengeID, p.Day, p.Position))
					}
					if tt.refuse {
						return refused
					}
					return nil
				})
			})
			got := fmt.Sprint(err)
			if e := (*apperr.Error)(nil); errors.As(err, &e) {
				got = strings.TrimSpace(string(e.Code) + " " + e.Params[apperr.FieldsParam])
			}
			if judged != nil {
				got = strings.Join(judged, ", ") + ": " + got
			}
			if got != tt.want {
				t.Errorf("RecordScores() = %q, want %q", got, tt.want)
			}
		})
	}
	// The valid scores only, as stored, beside those scored before.
	var rows string
	if err := pool.QueryRow(t.Context(), `SELECT string_agg(concat_ws(' ', score_type, time_seconds, load_grams, rx), ', ' ORDER BY score_type)
		FROM wod_scores WHERE wod_part_id <> $1`, scored.Parts[0].ID).Scan(&rows); err != nil || rows != "load 102500 f, time 300 t, time 300 t" {
		t.Errorf("wod_scores = %q, %v", rows, err)
	}
}

// The results of an activity: written once judged and valid, a WOD with a
// type only; nothing written otherwise.
func TestRecordResults(t *testing.T) {
	svc, pool, users, ids := setup(t, "crossfit", "crossfit")
	gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	typed, untyped := createDraft(t, svc, users["creator"], ids[0], withoutScoreType("2026-03-04")), create(t, svc, users["creator"], ids[0], "2026-03-05")
	timed := ResultEntry{WODID: typed.ID, Rx: true, ResultDraft: ResultDraft{TimeSeconds: ptr(300)}}
	for _, tt := range []struct {
		name    string
		results []ResultEntry
		refuse  bool
		want    string // the WODs judged last then the error
	}{
		{"valid", []ResultEntry{timed}, false, ids[0] + " 2026-03-04 for_time: <nil>"},
		{"WOD twice", []ResultEntry{timed, timed}, false, "validation_failed wod_results.1.wod_id"},
		{"invalid value", []ResultEntry{{WODID: typed.ID, ResultDraft: ResultDraft{Reps: ptr(5)}}}, false, ids[0] + " 2026-03-04 for_time: validation_failed wod_results.0.reps,wod_results.0.time_seconds"},
		{"a WOD without a type (Q-A)", []ResultEntry{{WODID: untyped.ID, ResultDraft: ResultDraft{Reps: ptr(5)}}}, false, ids[0] + " 2026-03-05 : validation_failed wod_results.0.wod_id"},
		{"refused", []ResultEntry{timed}, true, ids[0] + " 2026-03-04 for_time: wod_part_unavailable"},
		{"wod not found", []ResultEntry{{WODID: "00000000-0000-0000-0000-000000000000"}}, true, "none: wod_part_unavailable"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			judged := ""
			err := db.InTx(t.Context(), gdb, func(ctx context.Context) error {
				return svc.RecordResults(ctx, newActivity(ctx, t, gdb, users["participant"]), users["participant"], tt.results, func(targets []*WOD) error {
					judged = "none: "
					if targets[0] != nil {
						judged = fmt.Sprintf("%s %s %s: ", targets[0].ChallengeID, targets[0].Day, valueOf(targets[0].Format))
					}
					if tt.refuse {
						return apperr.New(apperr.CodeWODPartUnavailable, nil)
					}
					return nil
				})
			})
			got := fmt.Sprint(err)
			if appErr := (*apperr.Error)(nil); errors.As(err, &appErr) {
				got = strings.TrimSpace(string(appErr.Code) + " " + appErr.Params[apperr.FieldsParam])
			}
			if got = judged + got; got != tt.want {
				t.Errorf("RecordResults() = %q, want %q", got, tt.want)
			}
		})
	}
	var rows string
	if err := pool.QueryRow(t.Context(), "SELECT string_agg(concat_ws(' ', time_seconds, rx), ', ') FROM wod_results").Scan(&rows); err != nil || rows != "300 t" {
		t.Errorf("wod_results = %q, %v, want the valid one only", rows, err)
	}
}

// A change of the results of an activity: its WOD held until its transaction
// ends once accepted, not when refused; judged again once read locked, its
// challenge deleted in between; an empty list keeps the result of a deleted
// challenge.
func TestReplaceResults(t *testing.T) {
	svc, pool, users, ids := setup(t, "crossfit", "crossfit")
	gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	typed := createDraft(t, svc, users["creator"], ids[0], withoutScoreType("2026-03-04"))
	activityID := newActivity(t.Context(), t, gdb, users["participant"])
	entry := []ResultEntry{{WODID: typed.ID, ResultDraft: ResultDraft{TimeSeconds: ptr(250)}}}
	refused := apperr.New(apperr.CodeWODPartUnavailable, nil)
	record := func(want string, judge func([]*WOD) error, results []ResultEntry) {
		t.Helper()
		err := db.InTx(t.Context(), gdb, func(ctx context.Context) error {
			err := svc.RecordResults(ctx, activityID, users["participant"], results, judge)
			_, lockErr := pool.Exec(t.Context(), "SELECT 1 FROM wods WHERE id = $1 FOR UPDATE NOWAIT", typed.ID)
			if (err == nil) == (lockErr == nil) && len(results) > 0 {
				t.Errorf("RecordResults() = %v, the WOD locked by a change: %v", err, lockErr)
			}
			return err
		})
		var stored string
		if scanErr := pool.QueryRow(t.Context(), "SELECT COALESCE(string_agg(time_seconds::text, ', '), '') FROM wod_results").Scan(&stored); scanErr != nil || stored != want {
			t.Errorf("RecordResults() = %v, stored %q, %v, want %q", err, stored, scanErr, want)
		}
	}
	record("", func([]*WOD) error { return refused }, entry)
	record("250", func([]*WOD) error { return nil }, entry)
	var found []bool
	record("250", func(targets []*WOD) error {
		if found = append(found, targets[0] != nil); len(found) == 1 {
			_, err := pool.Exec(t.Context(), "UPDATE challenges SET deleted_at = now() WHERE id = $1", ids[0])
			return err
		} else if targets[0] == nil {
			return refused
		}
		return nil
	}, []ResultEntry{{WODID: typed.ID, ResultDraft: ResultDraft{TimeSeconds: ptr(300)}}})
	if !slices.Equal(found, []bool{true, false}) {
		t.Errorf("the WOD found at each judgment: %v, want found then gone", found)
	}
	record("250", nil, nil)
}

// A WOD is entered once per user (Q3): carried by a result on another
// activity, or by scores of its parts there, it is refused; replaced on the
// same activity, it is not.
func TestResultCarriedElsewhere(t *testing.T) {
	svc, pool, users, ids := setup(t, "crossfit", "crossfit")
	gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	typed := createDraft(t, svc, users["creator"], ids[0], withoutScoreType("2026-03-04"))
	scored := create(t, svc, users["creator"], ids[0], "2026-03-05")
	score(t, pool, users["participant"], scored.Parts[0].ID)
	first, second := newActivity(t.Context(), t, gdb, users["participant"]), newActivity(t.Context(), t, gdb, users["participant"])
	record := func(activityID string, timeSeconds int) error {
		return db.InTx(t.Context(), gdb, func(ctx context.Context) error {
			entry := []ResultEntry{{WODID: typed.ID, ResultDraft: ResultDraft{TimeSeconds: ptr(timeSeconds)}}}
			return svc.RecordResults(ctx, activityID, users["participant"], entry, func([]*WOD) error { return nil })
		})
	}
	if err := record(first, 300); err != nil {
		t.Fatal(err)
	}
	if err := record(first, 250); err != nil {
		t.Errorf("RecordResults() replacing on the same activity = %v, want it accepted", err)
	}
	if err := record(second, 200); code(err) != apperr.CodeWODAlreadyEntered {
		t.Errorf("RecordResults() on another activity = %v, want wod_already_entered", err)
	}
	if found, err := NewRepository(gdb).CarriedElsewhere(t.Context(), users["participant"], first, []string{scored.ID}); err != nil || !found {
		t.Errorf("CarriedElsewhere() of a WOD scored by its parts on another activity = %v, %v, want true", found, err)
	}
	// The other way: scores of the parts of a WOD whose result another
	// activity carries, once that WOD has no type left (until SC-API-533).
	if _, err := pool.Exec(t.Context(), "WITH untyped AS (UPDATE wods SET format = NULL WHERE id = $1) UPDATE wod_parts SET score_type = 'time' WHERE wod_id = $1", typed.ID); err != nil {
		t.Fatal(err)
	}
	err = db.InTx(t.Context(), gdb, func(ctx context.Context) error {
		entry := []ScoreEntry{{PartID: typed.Parts[0].ID, ScoreDraft: ScoreDraft{TimeSeconds: ptr(200)}}}
		return svc.RecordScores(ctx, second, users["participant"], entry, func([]*Target) error { return nil })
	})
	if code(err) != apperr.CodeWODAlreadyEntered {
		t.Errorf("RecordScores() of a WOD whose result another activity carries = %v, want wod_already_entered", err)
	}
	var stored string
	if err := pool.QueryRow(t.Context(), "SELECT string_agg(time_seconds::text, ', ') FROM wod_results").Scan(&stored); err != nil || stored != "250" {
		t.Errorf("wod_results = %q, %v, want the replaced result only", stored, err)
	}
}

// The author is judged before any WOD is locked: a refused entry leaves its
// WOD free to change while its transaction goes on, an accepted one holds it
// (Targets); a part changed between the two judgments is judged as it is
// once locked.
func TestRecordScoresJudgesBeforeLocking(t *testing.T) {
	svc, pool, users, ids := setup(t, "crossfit", "crossfit")
	gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	workout := create(t, svc, users["creator"], ids[0], "2026-03-04")
	part := workout.Parts[0]
	entry := []ScoreEntry{{PartID: part.ID, ScoreDraft: ScoreDraft{Rx: true, TimeSeconds: ptr(300)}}}
	// lockable reports whether another transaction may lock the WOD and its
	// part for a change now, without waiting.
	lockable := func() bool {
		t.Helper()
		tx, err := pool.Begin(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(t.Context()) }()
		if _, err := tx.Exec(t.Context(), "SET LOCAL lock_timeout = '50ms'"); err != nil {
			t.Fatal(err)
		}
		_, err = tx.Exec(t.Context(), "SELECT 1 FROM wods w JOIN wod_parts p ON p.wod_id = w.id WHERE p.id = $1 FOR UPDATE OF w, p", part.ID)
		return err == nil
	}
	for _, tt := range []struct {
		name     string
		refusal  error
		lockable bool
	}{
		{"refused", apperr.New(apperr.CodeWODPartUnavailable, nil), true},
		{"accepted", nil, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_ = db.InTx(t.Context(), gdb, func(ctx context.Context) error {
				err := svc.RecordScores(ctx, newActivity(ctx, t, gdb, users["participant"]), users["participant"], entry, func([]*Target) error { return tt.refusal })
				if !errors.Is(err, tt.refusal) {
					t.Fatalf("RecordScores() = %v, want %v", err, tt.refusal)
				}
				if got := lockable(); got != tt.lockable {
					t.Errorf("the WOD lockable by a change during the entry: %v, want %v", got, tt.lockable)
				}
				return errors.New("roll back")
			})
		})
	}

	// The time cap changed once the author is judged, before the lock: judged
	// again as it is then.
	var judged []string
	err = db.InTx(t.Context(), gdb, func(ctx context.Context) error {
		return svc.RecordScores(ctx, newActivity(ctx, t, gdb, users["participant"]), users["participant"], entry, func(targets []*Target) error {
			judged = append(judged, fmt.Sprint(*targets[0].TimeCapSeconds))
			if len(judged) == 1 {
				if _, err := pool.Exec(t.Context(), "UPDATE wod_parts SET time_cap_seconds = $2 WHERE id = $1", part.ID, *part.TimeCapSeconds+300); err != nil {
					t.Fatal(err)
				}
			}
			return nil
		})
	})
	if want := []string{fmt.Sprint(*part.TimeCapSeconds), fmt.Sprint(*part.TimeCapSeconds + 300)}; err != nil || !slices.Equal(judged, want) {
		t.Errorf("RecordScores() = %v, time caps judged %v; want %v, the stored one then the changed one", err, judged, want)
	}

	// The WOD deleted once the author is judged, before the lock: refused
	// then, as the part is no longer found.
	gone := create(t, svc, users["creator"], ids[0], "2026-03-05")
	refused := apperr.New(apperr.CodeWODPartUnavailable, nil)
	judged = nil
	err = db.InTx(t.Context(), gdb, func(ctx context.Context) error {
		goneEntry := []ScoreEntry{{PartID: gone.Parts[0].ID, ScoreDraft: ScoreDraft{Rx: true, TimeSeconds: ptr(300)}}}
		return svc.RecordScores(ctx, newActivity(ctx, t, gdb, users["participant"]), users["participant"], goneEntry, func(targets []*Target) error {
			judged = append(judged, fmt.Sprint(targets[0] != nil))
			if targets[0] == nil {
				return refused
			}
			_, err := pool.Exec(t.Context(), "DELETE FROM wods WHERE id = $1", gone.ID)
			return err
		})
	})
	if !errors.Is(err, refused) || !slices.Equal(judged, []string{"true", "false"}) {
		t.Errorf("RecordScores() = %v, parts found at each judgment %v; want refused, found then gone", err, judged)
	}
}

// newActivity inserts a CrossFit activity of userID in the transaction of
// ctx, for its scores.
func newActivity(ctx context.Context, t *testing.T, gdb *gorm.DB, userID string) string {
	t.Helper()
	var activity string
	if err := db.Conn(ctx, gdb).Raw(`INSERT INTO activities (user_id, sport_code, started_at, duration_seconds)
		VALUES (?, 'crossfit', '2026-03-03 12:00Z', 1800) RETURNING id`, userID).Scan(&activity).Error; err != nil {
		t.Fatal(err)
	}
	return activity
}

// A change of the scores of an activity: one sent replaces that of its part,
// even when its challenge is deleted once the parts are read (Targets); an
// empty list removes them, nothing judged, and their part is editable again
// by its creator (Q10).
func TestReplaceScores(t *testing.T) {
	svc, pool, users, ids := setup(t, "crossfit", "crossfit")
	gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	workout := create(t, svc, users["creator"], ids[0], "2026-03-04")
	score(t, pool, users["participant"], workout.Parts[0].ID)
	setDeleted := func(deleted bool) error {
		_, err := pool.Exec(t.Context(), "UPDATE challenges SET deleted_at = CASE WHEN $2 THEN now() END WHERE id = $1", ids[0], deleted)
		return err
	}
	replace := func(want string, judge func([]*Target) error, scores ...ScoreEntry) {
		t.Helper()
		err := db.InTx(t.Context(), gdb, func(ctx context.Context) error {
			var activityID string
			if err := db.Conn(ctx, gdb).Raw("SELECT id FROM activities").Scan(&activityID).Error; err != nil {
				return err
			}
			return svc.RecordScores(ctx, activityID, users["participant"], scores, judge)
		})
		var stored string
		if scanErr := pool.QueryRow(t.Context(), "SELECT COALESCE(string_agg(time_seconds::text, ', '), '') FROM wod_scores").Scan(&stored); err != nil || scanErr != nil || stored != want {
			t.Errorf("RecordScores() = %v, stored %q, %v, want %q", err, stored, scanErr, want)
		}
	}
	changed := keeping(valid(), workout)
	changed.Day = workout.Day
	changed.Parts[0].Description, changed.Parts[0].ScoreType, changed.Parts[0].TimeCapSeconds = "Row", "calories", nil

	// Deleted at the second judgment, once the parts are read locked (Targets).
	judgments := 0
	deleteOnceLocked := func([]*Target) error {
		if judgments++; judgments == 2 {
			return setDeleted(true)
		}
		return nil
	}
	replace("250", deleteOnceLocked, ScoreEntry{PartID: workout.Parts[0].ID, ScoreDraft: ScoreDraft{TimeSeconds: ptr(250)}})
	if err := setDeleted(false); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Update(t.Context(), users["creator"], ids[0], workout.ID, changed); code(err) != apperr.CodeWODPartScored {
		t.Errorf("Update() of a scored part = %v, want wod_part_scored", err)
	}
	replace("", nil)
	if _, err := svc.Update(t.Context(), users["creator"], ids[0], workout.ID, changed); err != nil {
		t.Errorf("Update() of a part without score left = %v, want it changed", err)
	}
}
