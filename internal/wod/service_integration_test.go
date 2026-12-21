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
	if err != nil || w.ID == "" || *w.Title != "Fran" {
		t.Fatalf("Create() = %+v, %v", w, err)
	}
	var stored string
	if err := pool.QueryRow(t.Context(), `SELECT w.day || ' ' || w.title || ' ' || w.format || ' ' || (SELECT count(*) FROM wod_parts p WHERE p.wod_id = w.id)
		FROM wods w WHERE w.id = $1 AND w.created_by = $2`, w.ID, users["creator"]).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if want := "2026-03-10 Fran for_time 0"; stored != want { // no part written (Q-N)
		t.Errorf("stored %q, want %q", stored, want)
	}
	// The same day twice more: accepted, listed without parts in creation order (Q-M, Q-N).
	for _, title := range []string{"Grace", "Helen"} {
		draft.Title = ptr(title)
		if _, err := svc.Create(t.Context(), users["creator"], ids[0], draft); err != nil {
			t.Fatalf("Create(%s) the same day = %v", title, err)
		}
	}
	listed, err := svc.List(t.Context(), auth.Actor{ID: users["creator"]}, ids[0])
	if err != nil || len(listed) != 3 || *listed[0].Title != "Fran" || *listed[1].Title != "Grace" || *listed[2].Title != "Helen" {
		t.Errorf("List() = %+v, %v, want Fran, Grace and Helen the same day", listed, err)
	}
}

// withoutScoreType is a For Time on day, without a time cap (Q-A).
func withoutScoreType(day string) Draft {
	return Draft{Day: day, Format: FormatForTime, Parts: thrusters()}
}

// A WOD is published with its format, read back by List, changed by its
// creator, and kept with it in the journal of an admin change (README §2.5).
func TestPublishWithFormat(t *testing.T) {
	svc, _, users, ids := setup(t, "crossfit", "crossfit")
	draft := withoutScoreType("2026-03-10")
	draft.Format = FormatTabata // without a variant: total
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
	if got := read(); got.Format != FormatTabata || valueOf(got.Variant) != VariantTotal || got.DurationSeconds != nil || got.TimeCapSeconds != nil {
		t.Errorf("List() = %+v, want a Tabata total", got)
	}
	change := withoutScoreType("2026-03-10")
	change.Format, change.DurationSeconds = FormatAMRAP, ptr(1200)
	if _, err := svc.Update(t.Context(), users["creator"], ids[0], created.ID, change); err != nil {
		t.Fatal(err)
	}
	if got := read(); got.Format != FormatAMRAP || got.Variant != nil || valueOf(got.DurationSeconds) != 1200 {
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
	change.Format, change.DurationSeconds, change.TimeCapSeconds = FormatForTime, nil, ptr(900)
	former, updated, err := svc.AdminUpdate(t.Context(), admin, ids[0], created.ID, change)
	_, variantJournaled := updated["variant"]
	if err != nil || journaled(former, "format") != FormatAMRAP || journaled(updated, "format") != FormatForTime ||
		journaled(former, "duration_seconds") != 1200 || updated["duration_seconds"] != any((*int)(nil)) || journaled(updated, "time_cap_seconds") != 900 || variantJournaled {
		t.Errorf("AdminUpdate() journal %+v, %+v, %v, want the format, the duration and the time cap changed", former, updated, err)
	}
	if got := read(); got.Format != FormatForTime || got.DurationSeconds != nil || valueOf(got.TimeCapSeconds) != 900 {
		t.Errorf("List() after AdminUpdate() = %+v, want a For Time capped at 15 min", got)
	}
	// An admin adds a typed WOD, kept in the journal of its creation.
	added := withoutScoreType("2026-03-11")
	added.Format, added.Variant, added.DurationSeconds = FormatEMOM, ptr(VariantDeathBy), ptr(720)
	_, creation, err := svc.AdminCreate(t.Context(), admin, ids[0], added)
	if err != nil || journaled(creation, "format") != FormatEMOM || journaled(creation, "variant") != VariantDeathBy || journaled(creation, "duration_seconds") != 720 {
		t.Errorf("AdminCreate() journal %+v, %v, want an EMOM death by of 12 min", creation, err)
	}
	listed, err := svc.List(t.Context(), auth.Actor{ID: users["creator"]}, ids[0])
	if err != nil || len(listed) != 2 || valueOf(listed[1].Variant) != VariantDeathBy || valueOf(listed[1].DurationSeconds) != 720 {
		t.Errorf("List() after AdminCreate() = %+v, %v, want the EMOM death by", listed, err)
	}
}

// A Max is published with its unit and a time given, read back by List, and
// its unit changed by the admin, kept in the journal (README §2.5, Q-O, Q-Y).
func TestPublishMax(t *testing.T) {
	svc, _, users, ids := setup(t, "crossfit", "crossfit")
	draft := withoutScoreType("2026-03-10")
	draft.Format, draft.MaxUnit, draft.DurationSeconds = FormatMax, ptr("kg"), ptr(600)
	created, err := svc.Create(t.Context(), users["creator"], ids[0], draft)
	if err != nil {
		t.Fatal(err)
	}
	draft.MaxUnit = ptr("lbs")
	former, updated, err := svc.AdminUpdate(t.Context(), auth.Actor{ID: users["outsider"], Admin: true}, ids[0], created.ID, draft)
	if err != nil || *former["max_unit"].(*string) != "kg" || *updated["max_unit"].(*string) != "lbs" {
		t.Fatalf("AdminUpdate() journal %+v, %+v, %v, want the unit changed from kg to lbs", former, updated, err)
	}
	listed, err := svc.List(t.Context(), auth.Actor{ID: users["creator"]}, ids[0])
	if err != nil || len(listed) != 1 || listed[0].Format != FormatMax || valueOf(listed[0].MaxUnit) != "lbs" || valueOf(listed[0].DurationSeconds) != 600 {
		t.Errorf("List() = %+v, %v, want a Max in lbs of 10 min", listed, err)
	}
}

// The stored value of a Max result is read back on a change: a result that
// counts locks the unit only, so the admin corrects the title, and a result
// that no longer counts stays valid through a new coach note (README §2.5,
// §2.12, Q-O).
func TestMaxResultsKept(t *testing.T) {
	svc, pool, users, ids := setup(t, "crossfit", "crossfit")
	draft := withoutScoreType("2026-03-04")
	draft.Format, draft.MaxUnit = FormatMax, ptr("kg")
	wod := createDraft(t, svc, users["creator"], ids[0], draft)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(t.Context(), sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`WITH a AS (INSERT INTO activities (user_id, sport_code, started_at, duration_seconds)
			VALUES ($1, 'crossfit', '2026-03-04 12:00Z', 1800) RETURNING id, user_id)
		INSERT INTO wod_results (activity_id, user_id, wod_id, max_value, rx) SELECT a.id, a.user_id, $2, 100, false FROM a`, users["participant"], wod.ID)
	kept := func(when string) {
		t.Helper()
		var results int
		if err := pool.QueryRow(t.Context(), "SELECT count(*) FROM wod_results WHERE wod_id = $1 AND max_value = 100", wod.ID).Scan(&results); err != nil || results != 1 {
			t.Errorf("%s: wod_results = %d, %v, want the Max result kept", when, results, err)
		}
	}
	lbs := draft
	lbs.MaxUnit = ptr("lbs")
	if _, err := svc.Update(t.Context(), users["creator"], ids[0], wod.ID, lbs); code(err) != apperr.CodeWODScored {
		t.Errorf("a result counting, another unit: Update() = %v, want wod_scored", err)
	}
	titled := draft
	titled.Title = ptr("Deadlift 5x3")
	if _, _, err := svc.AdminUpdate(t.Context(), auth.Actor{ID: users["outsider"], Admin: true}, ids[0], wod.ID, titled); err != nil {
		t.Errorf("a result counting, the title: AdminUpdate() = %v, want accepted", err)
	}
	kept("the admin title")
	exec("UPDATE participants SET status = 'abandoned', abandoned_at = '2026-03-03 11:00Z' WHERE user_id = $1", users["participant"])
	described := titled
	described.CoachNote = ptr("Work up to a heavy triple")
	if _, err := svc.Update(t.Context(), users["creator"], ids[0], wod.ID, described); err != nil {
		t.Errorf("a result that no longer counts, the coach note: Update() = %v, want accepted", err)
	}
	kept("the creator coach note")
}

// A typed WOD stays typed, for its creator and the admin (README §5.4): its
// format is required.
func TestTypedWODStaysTyped(t *testing.T) {
	svc, _, users, ids := setup(t, "crossfit", "crossfit")
	typed := create(t, svc, users["creator"], ids[0], "2026-03-10")
	untyped := valid()
	untyped.Format, untyped.TimeCapSeconds = "", nil
	if _, err := svc.Update(t.Context(), users["creator"], ids[0], typed.ID, untyped); outcome(err) != "format" {
		t.Errorf("Update() without a format = %v, want validation_failed on format", err)
	}
	admin := auth.Actor{ID: users["outsider"], Admin: true}
	if _, _, err := svc.AdminUpdate(t.Context(), admin, ids[0], typed.ID, untyped); outcome(err) != "format" {
		t.Errorf("AdminUpdate() without a format = %v, want validation_failed on format", err)
	}
	listed, err := svc.List(t.Context(), auth.Actor{ID: users["creator"]}, ids[0])
	if err != nil || len(listed) != 1 || slices.ContainsFunc(listed, func(listedWOD WOD) bool { return listedWOD.Format != FormatForTime }) {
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

// The WODs of a challenge, by day, the next weeks shown to its creators only
// (Q8).
func TestList(t *testing.T) {
	svc, _, users, ids := setup(t, "crossfit", "crossfit", "crossfit")
	for _, w := range []struct{ challenge, day string }{{ids[0], "2026-03-04"}, {ids[0], "2026-03-10"}, {ids[0], "2026-03-02"}, {ids[1], "2026-03-03"}} {
		create(t, svc, users["creator"], w.challenge, w.day)
	}
	for _, tt := range []struct {
		actor auth.Actor
		want  string
	}{
		{auth.Actor{ID: users["creator"]}, "2026-03-02:true 2026-03-04:true 2026-03-10:true"},
		{auth.Actor{ID: users["outsider"], Admin: true}, "2026-03-02:true 2026-03-04:true 2026-03-10:true"},
		{auth.Actor{ID: users["participant"]}, "2026-03-02:true 2026-03-04:true"},
	} {
		wods, err := svc.List(t.Context(), tt.actor, ids[0])
		var got []string
		for _, w := range wods {
			got = append(got, fmt.Sprintf("%s:%t", w.Day, w.Editable))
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

// Each WOD gives the activity of the result of the reader, not that of
// another participant (SC-API-775).
func TestListMyResult(t *testing.T) {
	svc, pool, users, ids := setup(t, "crossfit", "crossfit")
	first := create(t, svc, users["creator"], ids[0], "2026-03-04")
	second := create(t, svc, users["creator"], ids[0], "2026-03-05")
	result(t, pool, users["participant"], first.ID)
	result(t, pool, users["creator"], second.ID)
	activityOf := func(user, wodID string) string {
		var activityID string
		if err := pool.QueryRow(t.Context(), "SELECT activity_id FROM wod_results WHERE user_id = $1 AND wod_id = $2", user, wodID).Scan(&activityID); err != nil {
			t.Fatal(err)
		}
		return activityID
	}
	for _, tt := range []struct {
		reader auth.Actor
		want   string
	}{
		{auth.Actor{ID: users["participant"]}, "2026-03-04:" + activityOf(users["participant"], first.ID) + " 2026-03-05:<nil>"},
		{auth.Actor{ID: users["creator"]}, "2026-03-04:<nil> 2026-03-05:" + activityOf(users["creator"], second.ID)},
		{auth.Actor{ID: users["outsider"], Admin: true}, "2026-03-04:<nil> 2026-03-05:<nil>"},
	} {
		wods, err := svc.List(t.Context(), tt.reader, ids[0])
		var got []string
		for _, w := range wods {
			mine := "<nil>"
			if w.MyResultActivityID != nil {
				mine = *w.MyResultActivityID
			}
			got = append(got, w.Day+":"+mine)
		}
		if err != nil || strings.Join(got, " ") != tt.want {
			t.Errorf("List(%+v) = %q, %v, want %q", tt.reader, strings.Join(got, " "), err, tt.want)
		}
	}
}

// execer runs a statement: the pool, or a transaction.
type execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// A WOD tells whether one of its results counts: as wod_scored judges it
// before the lock of its week, and as the ranking does after it (README §2.5,
// Q-H).
func TestListCountingResult(t *testing.T) {
	svc, pool, users, ids := setup(t, "crossfit", "crossfit")
	exec := func(sql string, args ...any) {
		if _, err := pool.Exec(t.Context(), sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	// The outsider left before week 1 locked: not ranked in it.
	exec("INSERT INTO participants (challenge_id, user_id, status, joined_at, abandoned_at) VALUES ($1, $2, 'abandoned', '2026-03-01Z', '2026-03-02Z')", ids[0], users["outsider"])
	create(t, svc, users["creator"], ids[0], "2026-03-04")
	scored := create(t, svc, users["creator"], ids[0], "2026-03-05")
	result(t, pool, users["participant"], scored.ID)
	result(t, pool, users["outsider"], scored.ID)
	notCounted := create(t, svc, users["creator"], ids[0], "2026-03-06")
	result(t, pool, users["outsider"], notCounted.ID)
	read := func() string {
		listed, err := svc.List(t.Context(), auth.Actor{ID: users["creator"]}, ids[0])
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, w := range listed {
			got = append(got, fmt.Sprintf("%s:%t", w.Day, w.HasCountingResult))
		}
		return strings.Join(got, " ")
	}
	if got, want := read(), "2026-03-04:false 2026-03-05:true 2026-03-06:false"; got != want {
		t.Errorf("List() = %q, want %q", got, want)
	}
	// The same verdict as wod_scored.
	if err := svc.Delete(t.Context(), users["creator"], ids[0], scored.ID); code(err) != apperr.CodeWODScored {
		t.Errorf("Delete() of the WOD a result of which counts = %v, want wod_scored", err)
	}
	if err := svc.Delete(t.Context(), users["creator"], ids[0], notCounted.ID); err != nil {
		t.Errorf("Delete() of the WOD no result of which counts = %v", err)
	}
	// Week 1 locked on Monday 2026-03-09 at 7 am in Toronto, the participant
	// who leaves at that instant is still ranked in it.
	exec("UPDATE participants SET status = 'abandoned', abandoned_at = '2026-03-09 11:00Z' WHERE challenge_id = $1 AND user_id = $2", ids[0], users["participant"])
	svc.clock.(*clock.FakeClock).Set(time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC))
	if got, want := read(), "2026-03-04:false 2026-03-05:true"; got != want {
		t.Errorf("List() once week 1 is locked = %q, want %q", got, want)
	}
}

// result gives WOD wodID a result of user, a time of 300 s, carried by an
// activity of its own.
func result(t *testing.T, q execer, user, wodID string) {
	t.Helper()
	if _, err := q.Exec(t.Context(), `WITH a AS (INSERT INTO activities (user_id, sport_code, started_at, duration_seconds)
			VALUES ($1, 'crossfit', '2026-03-03 12:00Z', 1800) RETURNING id, user_id)
		INSERT INTO wod_results (activity_id, user_id, wod_id, time_seconds, rx) SELECT a.id, a.user_id, $2, 300, true FROM a`, user, wodID); err != nil {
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
	result(t, pool, users["participant"], scored.ID)
	for _, tt := range []struct {
		name, actor, challenge, wod string
		want                        apperr.Code
	}{
		{"a participant", "participant", ids[0], kept.ID, apperr.CodeForbidden},
		{"an outsider of a private challenge", "outsider", ids[0], kept.ID, apperr.CodeChallengeNotFound},
		{"a deleted challenge", "creator", ids[2], kept.ID, apperr.CodeChallengeNotFound},
		{"a wod of another challenge of the creator", "creator", ids[0], other.ID, apperr.CodeWODNotFound},
		{"a missing wod", "creator", ids[0], "00000000-0000-0000-0000-000000000000", apperr.CodeWODNotFound},
		{"a result counted", "creator", ids[0], scored.ID, apperr.CodeWODScored},
	} {
		if err := svc.Delete(t.Context(), users[tt.actor], tt.challenge, tt.wod); code(err) != tt.want {
			t.Errorf("%s: Delete() = %v, want %s", tt.name, err, tt.want)
		}
	}
	if wods, parts := counts(t, pool); wods != 3 || parts != 0 {
		t.Fatalf("stored %d wods, %d parts after the refusals, want 3 and 0", wods, parts)
	}
	// Its result gone, a WOD is deleted again (the lock by WOD, Q-H), its
	// parts with it.
	if _, err := pool.Exec(t.Context(), "DELETE FROM wod_results"); err != nil {
		t.Fatal(err)
	}
	for _, w := range []WOD{kept, scored} {
		if err := svc.Delete(t.Context(), users["creator"], ids[0], w.ID); err != nil {
			t.Errorf("Delete(%s) = %v", w.Day, err)
		}
	}
	if wods, parts := counts(t, pool); wods != 1 || parts != 0 {
		t.Errorf("stored %d wods, %d parts, want only the other challenge's: 1 and 0", wods, parts)
	}
}

// A result written while the deletion runs, its WOD locked first as a result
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
	result(t, tx, users["participant"], w.ID)
	done := make(chan error, 1)
	go func() { done <- svc.Delete(t.Context(), users["creator"], ids[0], w.ID) }()
	awaitWaiting(t, pool, done, "$1 = ANY(pg_blocking_pids(pid))", pid)
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := <-done; code(err) != apperr.CodeWODScored {
		t.Errorf("Delete() = %v, want wod_scored", err)
	}
	if wods, parts := counts(t, pool); wods != 1 || parts != 0 {
		t.Errorf("stored %d wods, %d parts, want 1 and 0", wods, parts)
	}
}

func TestUpdate(t *testing.T) {
	svc, pool, users, ids := setup(t, "crossfit", "crossfit", "crossfit")
	free, other := create(t, svc, users["creator"], ids[0], "2026-03-04"), create(t, svc, users["creator"], ids[1], "2026-03-04")
	scored := create(t, svc, users["creator"], ids[0], "2026-03-05")
	result(t, pool, users["participant"], scored.ID)
	draft := func(day string, edit func(*Draft)) Draft {
		changed := valid()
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
		{"a participant", "participant", free.ID, draft("2026-03-04", same), apperr.CodeForbidden},
		{"an outsider of a private challenge", "outsider", free.ID, draft("2026-03-04", same), apperr.CodeChallengeNotFound},
		{"a wod of another challenge", "creator", other.ID, draft("2026-03-04", same), apperr.CodeWODNotFound},
		{"a missing wod", "creator", "00000000-0000-0000-0000-000000000000", draft("2026-03-04", same), apperr.CodeWODNotFound},
		{"a participant, a missing wod", "participant", "00000000-0000-0000-0000-000000000000", draft("2026-03-04", same), apperr.CodeForbidden},
		{"an outsider, a missing wod", "outsider", "00000000-0000-0000-0000-000000000000", draft("2026-03-04", same), apperr.CodeChallengeNotFound},
		{"a missing wod, its draft invalid", "creator", "00000000-0000-0000-0000-000000000000", draft("2026-03-04", func(changed *Draft) { changed.Parts = nil }), apperr.CodeWODNotFound},
		{"an invalid draft", "creator", free.ID, draft("2026-03-04", func(changed *Draft) { changed.Parts = nil }), apperr.CodeValidationFailed},
		{"moved to yesterday", "creator", free.ID, draft("2026-03-02", same), apperr.CodeValidationFailed},
		{"a scored wod moved to a past day of its week", "creator", scored.ID, draft("2026-03-02", same), apperr.CodeValidationFailed},
		{"a scored wod moved to another week", "creator", scored.ID, draft("2026-03-11", same), apperr.CodeWODScored},
	} {
		if _, err := svc.Update(t.Context(), users[tt.actor], ids[0], tt.wod, tt.draft); code(err) != tt.want {
			t.Errorf("%s: Update() = %v, want %s", tt.name, err, tt.want)
		}
	}
	if _, err := svc.Update(t.Context(), users["creator"], ids[2], free.ID, draft("2026-03-04", same)); code(err) != apperr.CodeChallengeNotFound {
		t.Errorf("Update() in a deleted challenge = %v, want challenge_not_found", err)
	}
	// A result counting, its title changes (the lock by WOD, Q-H); a WOD
	// without a result changes entirely.
	got, err := svc.Update(t.Context(), users["creator"], ids[0], scored.ID, draft("2026-03-05", func(changed *Draft) {
		changed.Title = ptr("Fran")
	}))
	if err != nil || !got.Editable || valueOf(got.Title) != "Fran" {
		t.Errorf("Update(scored) = %+v, %v, want it changed and editable", got, err)
	}
	var results int
	if err := pool.QueryRow(t.Context(), "SELECT count(*) FROM wod_results WHERE wod_id = $1", scored.ID).Scan(&results); err != nil || results != 1 {
		t.Errorf("%d results of the WOD corrected, %v, want 1", results, err)
	}
	if free, err = svc.Update(t.Context(), users["creator"], ids[0], free.ID, draft("2026-03-06", same)); err != nil {
		t.Errorf("Update(free) = %v", err)
	}
	if l, err := svc.List(t.Context(), auth.Actor{ID: users["creator"]}, ids[0]); err != nil || len(l) != 2 || l[1].Day != "2026-03-06" || valueOf(l[0].Title) != "Fran" {
		t.Errorf("List() = %+v, %v, want the changes stored", l, err)
	}
	// A scored WOD moves within its week, keeping its results (Q-H), to a day
	// that has a WOD too (Q-M).
	if got, err := svc.Update(t.Context(), users["creator"], ids[0], scored.ID, draft("2026-03-06", same)); err != nil || got.Day != "2026-03-06" {
		t.Errorf("Update(scored, to a day with a WOD) = %+v, %v, want it moved", got, err)
	}
	if got, err := svc.Update(t.Context(), users["creator"], ids[0], scored.ID, draft("2026-03-07", same)); err != nil || got.Day != "2026-03-07" {
		t.Errorf("Update(scored, within its week) = %+v, %v, want it moved", got, err)
	}
	if err := pool.QueryRow(t.Context(), "SELECT count(*) FROM wod_results WHERE wod_id = $1", scored.ID).Scan(&results); err != nil || results != 1 {
		t.Errorf("%d results of the WOD moved within its week, %v, want 1", results, err)
	}
	// Its week locked, a WOD no longer changes, even to a week not locked.
	svc.clock.(*clock.FakeClock).Set(time.Date(2026, 3, 9, 12, 0, 0, 0, time.UTC))
	if _, err := svc.Update(t.Context(), users["creator"], ids[0], free.ID, draft("2026-03-10", same)); code(err) != apperr.CodeWeekLocked {
		t.Errorf("Update() in a locked week = %v, want week_locked", err)
	}
	// The WOD is found before its change is judged, as Delete does.
	if _, err := svc.Update(t.Context(), users["creator"], ids[0], "00000000-0000-0000-0000-000000000000", draft("2026-03-04", same)); code(err) != apperr.CodeWODNotFound {
		t.Errorf("Update() of a missing wod into a locked week = %v, want wod_not_found", err)
	}
}

// A WOD is a list of exercises, at least one, its title optional (README
// §2.5, Q-AB): without exercises, validation_failed on parts, the stored WOD
// unchanged; without a title, published and read back so. A WOD made before,
// without exercises, reads back without any, and changes once given one; its
// former description is neither read nor written.
func TestExercisesRequired(t *testing.T) {
	svc, pool, users, ids := setup(t, "crossfit", "crossfit")
	stored := create(t, svc, users["creator"], ids[0], "2026-03-04")
	draft := withoutScoreType("2026-03-04")
	draft.Parts = nil
	if _, err := svc.Create(t.Context(), users["creator"], ids[0], draft); outcome(err) != "parts" {
		t.Errorf("Create() without exercises = %v, want validation_failed on parts", err)
	}
	if _, err := svc.Update(t.Context(), users["creator"], ids[0], stored.ID, draft); outcome(err) != "parts" {
		t.Errorf("Update() without exercises = %v, want validation_failed on parts", err)
	}
	var exercises int
	if err := pool.QueryRow(t.Context(), "SELECT count(*) FROM wods WHERE jsonb_array_length(parts) = 1").Scan(&exercises); err != nil || exercises != 1 {
		t.Errorf("%d WODs with their exercise, %v, want the stored one unchanged", exercises, err)
	}
	var former string
	if err := pool.QueryRow(t.Context(), `INSERT INTO wods (challenge_id, day, description, created_by, format)
		VALUES ($1, '2026-03-05', 'Fran', $2, 'for_time') RETURNING id`, ids[0], users["creator"]).Scan(&former); err != nil {
		t.Fatal(err)
	}
	listed, err := svc.List(t.Context(), auth.Actor{ID: users["creator"]}, ids[0])
	if err != nil || len(listed) != 2 || listed[0].Title != nil || listed[1].ID != former || listed[1].Parts != nil {
		t.Fatalf("List() = %+v, %v, want the WOD without a title, then the former one without exercises", listed, err)
	}
	if _, err := svc.Update(t.Context(), users["creator"], ids[0], former, draft); outcome(err) != "parts" {
		t.Errorf("Update() of the former WOD without exercises = %v, want validation_failed on parts", err)
	}
	if _, err := svc.Update(t.Context(), users["creator"], ids[0], former, withoutScoreType("2026-03-05")); err != nil {
		t.Errorf("Update() of the former WOD with an exercise = %v, want accepted", err)
	}
	var description string
	if err := pool.QueryRow(t.Context(), "SELECT description FROM wods WHERE id = $1", former).Scan(&description); err != nil || description != "Fran" {
		t.Errorf("former description %q, %v, want it untouched", description, err)
	}
}

// tuesday is the AMRAP of README §2.5: 6 strict pull-ups, 8 dumbbell bench
// press and 12/10 cal of air bike.
func tuesday() []Part {
	return []Part{{Exercises: []Exercise{
		{Code: ptr("strict_pull_up"), Unit: "reps", Quantity: &Quantity{Men: 6}},
		{Code: ptr("dumbbell_bench_press"), Unit: "reps", Quantity: &Quantity{Men: 8}},
		{Code: ptr("air_bike"), Unit: "calories", Quantity: &Quantity{Men: 12, Women: ptr(10)}},
	}}}
}

// A WOD is published as a list of exercises and read back as it is, in
// order, whether its creator or an admin writes it; a WOD without exercises
// is still read (README §2.5, Q-AB to Q-AD).
func TestPublishExercises(t *testing.T) {
	svc, pool, users, ids := setup(t, "crossfit", "crossfit")
	partsOf := func(id string) Parts {
		t.Helper()
		found, err := svc.stored(t.Context(), ids[0], id)
		if err != nil {
			t.Fatal(err)
		}
		return found.Parts
	}
	amrap := Draft{Day: "2026-03-10", Title: ptr("Tuesday"), Format: FormatAMRAP, DurationSeconds: ptr(900), Parts: tuesday()}
	published, err := svc.Create(t.Context(), users["creator"], ids[0], amrap)
	if err != nil {
		t.Fatal(err)
	}
	if got := partsOf(published.ID); !reflect.DeepEqual([]Part(got), tuesday()) {
		t.Errorf("parts read %+v, want those of tuesday in order", got)
	}
	var stored string
	if err := pool.QueryRow(t.Context(), `SELECT parts->0->'exercises'->2->>'code' || ' ' || (parts->0->'exercises'->2->'quantity'->>'women') FROM wods WHERE id = $1`, published.ID).Scan(&stored); err != nil || stored != "air_bike 10" {
		t.Errorf("stored %q, %v, want air_bike for 10 calories for the women", stored, err)
	}

	// Changed by its creator: a created exercise, its name cleaned.
	changed := amrap
	changed.Parts = []Part{{Exercises: []Exercise{{Name: ptr(" Sled  push "), Unit: "meters", Quantity: &Quantity{Men: 20, Women: ptr(15)}}}}}
	if _, err := svc.Update(t.Context(), users["creator"], ids[0], published.ID, changed); err != nil {
		t.Fatal(err)
	}
	if got := partsOf(published.ID); len(got) != 1 || *got[0].Exercises[0].Name != "Sled push" || *got[0].Exercises[0].Quantity.Women != 15 {
		t.Errorf("parts read %+v, want the sled push", got)
	}

	// Added, then changed by an admin.
	admin := auth.Actor{ID: users["outsider"], Admin: true}
	added, _, err := svc.AdminCreate(t.Context(), admin, ids[0], amrap)
	if err != nil {
		t.Fatal(err)
	}
	if got := partsOf(added); !reflect.DeepEqual([]Part(got), tuesday()) {
		t.Errorf("parts of the admin read %+v, want those of tuesday", got)
	}
	if _, _, err := svc.AdminUpdate(t.Context(), admin, ids[0], added, changed); err != nil {
		t.Fatal(err)
	}
	if got := partsOf(added); len(got) != 1 || *got[0].Exercises[0].Name != "Sled push" {
		t.Errorf("parts changed by the admin read %+v, want the sled push", got)
	}

	// Their exercises taken away, by the creator and by the admin: refused
	// (Q-AB), the exercises kept.
	changed.Parts = nil
	if _, err := svc.Update(t.Context(), users["creator"], ids[0], published.ID, changed); outcome(err) != "parts" {
		t.Errorf("Update() without exercises = %v, want validation_failed on parts", err)
	}
	if _, _, err := svc.AdminUpdate(t.Context(), admin, ids[0], added, changed); outcome(err) != "parts" {
		t.Errorf("AdminUpdate() without exercises = %v, want validation_failed on parts", err)
	}
	var withParts int
	if err := pool.QueryRow(t.Context(), "SELECT count(*) FROM wods WHERE jsonb_array_length(parts) > 0").Scan(&withParts); err != nil || withParts != 2 {
		t.Errorf("%d WODs with exercises, %v, want both kept", withParts, err)
	}
}

// Sets, a rep scheme, several parts and the start interval of a Max are
// written and read back; the interval goes when the WOD loses it (README
// §2.5, Q-AF, Q-AH).
func TestPublishSets(t *testing.T) {
	svc, _, users, ids := setup(t, "crossfit", "crossfit")
	deadlift := []Part{{Rounds: ptr(5), Exercises: []Exercise{{Code: ptr("deadlift"), Unit: "reps", Quantity: &Quantity{Men: 3}}}}}
	maxWOD := Draft{Day: "2026-03-10", Title: ptr("Deadlift"), Format: FormatMax, MaxUnit: ptr("lbs"), Parts: deadlift, StartIntervalSeconds: ptr(120)}
	published, err := svc.Create(t.Context(), users["creator"], ids[0], maxWOD)
	if err != nil {
		t.Fatal(err)
	}
	listed, err := svc.List(t.Context(), auth.Actor{ID: users["creator"]}, ids[0])
	if err != nil || len(listed) != 1 || !reflect.DeepEqual([]Part(listed[0].Parts), deadlift) || listed[0].StartIntervalSeconds == nil || *listed[0].StartIntervalSeconds != 120 {
		t.Fatalf("List() = %+v, %v, want deadlift 5 x 3 every 2 min", listed, err)
	}

	twoParts := []Part{
		{Exercises: []Exercise{{Code: ptr("run"), Unit: "meters", Quantity: &Quantity{Men: 1000}}}},
		{Rounds: ptr(3), RepsScheme: []int{21, 15, 9}, Exercises: []Exercise{{Code: ptr("thruster"), Unit: "reps"}}},
	}
	forTime := Draft{Day: "2026-03-10", Title: ptr("Deadlift"), Format: FormatForTime, Parts: twoParts}
	if _, err := svc.Update(t.Context(), users["creator"], ids[0], published.ID, forTime); err != nil {
		t.Fatal(err)
	}
	listed, err = svc.List(t.Context(), auth.Actor{ID: users["creator"]}, ids[0])
	if err != nil || len(listed) != 1 || !reflect.DeepEqual([]Part(listed[0].Parts), twoParts) || listed[0].StartIntervalSeconds != nil {
		t.Fatalf("List() = %+v, %v, want the two parts, no interval", listed, err)
	}
}

// The coach note of a WOD is written and read with it, nil without one, and
// a change replaces it (README §2.5, Q-N).
func TestListCoachNote(t *testing.T) {
	svc, _, users, ids := setup(t, "crossfit", "crossfit")
	draft := withoutScoreType("2026-03-04")
	draft.CoachNote = ptr("Heavy")
	labeled, err := svc.Create(t.Context(), users["creator"], ids[0], draft)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Create(t.Context(), users["creator"], ids[0], withoutScoreType("2026-03-04")); err != nil {
		t.Fatal(err)
	}
	draft.CoachNote = ptr("Unbroken")
	if _, err := svc.Update(t.Context(), users["creator"], ids[0], labeled.ID, draft); err != nil {
		t.Fatal(err)
	}
	listed, err := svc.List(t.Context(), auth.Actor{ID: users["creator"]}, ids[0])
	if err != nil || len(listed) != 2 {
		t.Fatalf("List() = %+v, %v, want both wods", listed, err)
	}
	if got := listed[0]; got.ID != labeled.ID || !reflect.DeepEqual(got.CoachNote, ptr("Unbroken")) {
		t.Errorf("wod 1 = %+v, want its coach note", got)
	}
	if got := listed[1]; got.CoachNote != nil {
		t.Errorf("wod 2 = %+v, want none", got)
	}
}

// Once a result counts, its creator no longer changes the format, variant,
// duration or time cap of the WOD; its texts still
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
		changed := draft
		edit(&changed)
		_, err := svc.Update(t.Context(), users["creator"], ids[0], wod.ID, changed)
		return err
	}
	for name, edit := range map[string]func(*Draft){
		"another format": func(changed *Draft) {
			changed.Format, changed.TimeCapSeconds, changed.DurationSeconds = FormatAMRAP, nil, ptr(600)
		},
		"no time cap": func(changed *Draft) { changed.TimeCapSeconds = nil },
	} {
		if got := code(change(edit)); got != apperr.CodeWODScored {
			t.Errorf("a result counting, %s: Update() = %q, want wod_scored", name, got)
		}
	}
	if err := change(func(changed *Draft) {
		changed.Title, changed.CoachNote = ptr("Fran"), ptr("Unbroken")
	}); err != nil {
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
			changed.Format, changed.TimeCapSeconds, changed.DurationSeconds = FormatAMRAP, nil, ptr(600)
		}, false, false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			svc, pool, users, ids := setup(t, "crossfit", "crossfit")
			draft := withoutScoreType("2026-03-04")
			draft.TimeCapSeconds = ptr(600)
			if test.emom {
				draft.Format, draft.Variant, draft.DurationSeconds, draft.TimeCapSeconds = FormatEMOM, ptr(VariantDeathBy), ptr(600), nil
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
			changed := draft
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

// A result written while the change runs: as in TestDeleteRace, it is seen.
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
	result(t, tx, users["participant"], w.ID)
	draft := valid()
	draft.Day = "2026-03-11"
	done := make(chan error, 1)
	go func() { _, err := svc.Update(t.Context(), users["creator"], ids[0], w.ID, draft); done <- err }()
	awaitWaiting(t, pool, done, "$1 = ANY(pg_blocking_pids(pid))", pid)
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := <-done; code(err) != apperr.CodeWODScored {
		t.Errorf("Update() = %v, want wod_scored", err)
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

// An admin changes a WOD with a result once every week is locked (README
// §2.12, Q11): its result, which counts, stays, and a refusal writes nothing.
func TestAdminUpdate(t *testing.T) {
	svc, pool, users, ids := setup(t, "crossfit", "crossfit", "crossfit")
	scored := create(t, svc, users["creator"], ids[0], "2026-03-04")
	create(t, svc, users["creator"], ids[0], "2026-03-06")
	result(t, pool, users["participant"], scored.ID) // 300 s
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
		{"a day with a WOD (Q-M)", "", ids[0], "2026-03-06", admin, ptr(600), ""},
		{"the cap and the day", "", ids[0], "2026-03-05", admin, ptr(300), ""},
	} {
		if _, err := pool.Exec(t.Context(), tt.sql); err != nil {
			t.Fatal(err)
		}
		draft := valid()
		draft.Day = tt.day
		draft.TimeCapSeconds = tt.timeCap
		if _, _, err := svc.AdminUpdate(t.Context(), tt.actor, tt.challenge, scored.ID, draft); code(err) != tt.want {
			t.Errorf("%s: AdminUpdate() = %v, want %q", tt.name, err, tt.want)
		}
	}
	stored, err := svc.stored(t.Context(), ids[0], scored.ID)
	var results int
	if err := pool.QueryRow(t.Context(), "SELECT count(*) FROM wod_results").Scan(&results); err != nil {
		t.Fatal(err)
	}
	if err != nil || stored.Day != "2026-03-05" || valueOf(stored.TimeCapSeconds) != 300 || results != 1 {
		t.Errorf("stored %+v, %d results, %v, want the change accepted, its result kept", stored, results, err)
	}
}

// An admin moves a WOD with results of the participant and of the outsider,
// who left before the lock of week 1 (2026-03-09 11:00Z), once every week is
// locked (README §2.12): once the participant left before the lock too,
// within the week with both results kept, then, previewed, to week 2 with
// nothing deleted, and to week 2 with both results deleted, never their
// activities.
func TestAdminMoveDeletesResultsThatNoLongerCount(t *testing.T) {
	svc, pool, users, ids := setup(t, "crossfit", "crossfit")
	scored := create(t, svc, users["creator"], ids[0], "2026-03-04")
	if _, err := pool.Exec(t.Context(), `INSERT INTO participants (challenge_id, user_id, status, joined_at, abandoned_at)
		VALUES ($1, $2, 'abandoned', '2026-03-01Z', '2026-03-05Z')`, ids[0], users["outsider"]); err != nil {
		t.Fatal(err)
	}
	result(t, pool, users["participant"], scored.ID)
	result(t, pool, users["outsider"], scored.ID)
	svc.clock.(*clock.FakeClock).Set(time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC))
	admin := auth.Actor{ID: users["outsider"], Admin: true}
	errPreview := errors.New("preview")
	move := func(day string, preview bool) error {
		draft := valid()
		draft.Day = day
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
		results        int
	}{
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
		var results, activities int
		err := pool.QueryRow(t.Context(), `SELECT to_char(day, 'YYYY-MM-DD'), (SELECT count(*) FROM wod_results), (SELECT count(*) FROM activities)
			FROM wods WHERE id = $1`, scored.ID).Scan(&day, &results, &activities)
		if err != nil || day != tt.stored || results != tt.results || activities != 2 {
			t.Errorf("%s: on %s, %d results, %d activities, %v; want on %s, %d results, 2 activities", tt.name, day, results, activities, err, tt.stored, tt.results)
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
			changed := draft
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
	exec("INSERT INTO categories (challenge_id, type, position) VALUES ($1, 'wod', 7)", ids[0])
	wod := create(t, svc, users["creator"], ids[0], "2026-03-04")
	result(t, pool, users["creator"], wod.ID)
	result(t, pool, users["participant"], wod.ID)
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

// The journal of an admin change speaks of what changes only: neither the
// same exercises (Q-N) nor the description (Q-AB).
func TestAdminUpdateJournalWithoutParts(t *testing.T) {
	svc, _, users, ids := setup(t, "crossfit", "crossfit")
	stored := create(t, svc, users["creator"], ids[0], "2026-03-04")
	draft := valid()
	draft.Day, draft.Title = "2026-03-04", ptr("Fran")
	former, updated, err := svc.AdminUpdate(t.Context(), auth.Actor{ID: users["outsider"], Admin: true}, ids[0], stored.ID, draft)
	_, formerParts := former["parts"]
	_, titled := updated["title"]
	_, described := updated["description"]
	if _, updatedParts := updated["parts"]; err != nil || formerParts || updatedParts || !titled || described {
		t.Errorf("AdminUpdate() journal %v, %v, %v, want the title changed, no part nor description", former, updated, err)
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
			return r.Delete(ctx, w.ChallengeID, w.ID, func(context.Context) error { return nil }, func(StoredWOD) error {
				check()
				return nil
			})
		},
		"update": func(ctx context.Context, repo *Repository, stored WOD, check func()) error {
			_, err := repo.Update(ctx, stored.ChallengeID, stored.ID, nil, func(context.Context) error { return nil }, func(StoredWOD) (WOD, bool, error) {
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

// The WODs a result targets, with their format: none of a challenge deleted
// or not a CrossFit one, nor an unknown one.
func TestWODTargets(t *testing.T) {
	svc, pool, users, ids := setup(t, "crossfit", "crossfit", "crossfit", "crossfit")
	gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	typed := createDraft(t, svc, users["creator"], ids[0], withoutScoreType("2026-03-04"))
	other, gone := createDraft(t, svc, users["creator"], ids[1], withoutScoreType("2026-03-04")), create(t, svc, users["creator"], ids[2], "2026-03-04")
	// ids[1] not a CrossFit one (a safeguard: a challenge never leaves CrossFit, §2.1), ids[2] deleted since.
	if _, err := pool.Exec(t.Context(), `UPDATE challenges SET reference_sport = CASE id WHEN $1 THEN 'run' ELSE reference_sport END,
		deleted_at = CASE id WHEN $2 THEN now() ELSE deleted_at END WHERE id IN ($1, $2)`, ids[1], ids[2]); err != nil {
		t.Fatal(err)
	}
	repo := NewRepository(gdb)
	for index, read := range []func(context.Context, []string) ([]WOD, error){repo.PeekWODTargets, repo.WODTargets} {
		got, err := read(t.Context(), []string{typed.ID, other.ID, gone.ID, "00000000-0000-0000-0000-000000000000"})
		var keys []string
		for _, target := range got {
			keys = append(keys, fmt.Sprintf("%s %s %s %s", target.ID, target.ChallengeID, target.Day, target.Format))
		}
		slices.Sort(keys)
		want := []string{typed.ID + " " + ids[0] + " 2026-03-04 for_time"}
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
	if err := repo.DeleteResults(t.Context(), first); err != nil || results() != "600 f" {
		t.Errorf("DeleteResults() = %v, stored %q, want those of the other activity only", err, results())
	}
}

// The results of an activity: written once judged and valid; nothing written
// otherwise.
func TestRecordResults(t *testing.T) {
	svc, pool, users, ids := setup(t, "crossfit", "crossfit")
	gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	typed := createDraft(t, svc, users["creator"], ids[0], withoutScoreType("2026-03-04"))
	timed := ResultEntry{WODID: typed.ID, Rx: ptr(true), ResultDraft: ResultDraft{TimeSeconds: ptr(300)}}
	for _, tt := range []struct {
		name    string
		results []ResultEntry
		refuse  bool
		want    string // the WODs judged last then the error
	}{
		{"valid", []ResultEntry{timed}, false, ids[0] + " 2026-03-04 for_time: <nil>"},
		{"WOD twice", []ResultEntry{timed, timed}, false, "validation_failed wod_results.1.wod_id"},
		{"invalid value", []ResultEntry{{WODID: typed.ID, Rx: ptr(true), ResultDraft: ResultDraft{Reps: ptr(5)}}}, false, ids[0] + " 2026-03-04 for_time: validation_failed wod_results.0.reps,wod_results.0.time_seconds"},
		{"refused", []ResultEntry{timed}, true, ids[0] + " 2026-03-04 for_time: wod_part_unavailable"},
		{"wod not found", []ResultEntry{{WODID: "00000000-0000-0000-0000-000000000000"}}, true, "none: wod_part_unavailable"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			judged := ""
			err := db.InTx(t.Context(), gdb, func(ctx context.Context) error {
				return svc.RecordResults(ctx, newActivity(ctx, t, gdb, users["participant"]), users["participant"], tt.results, func(targets []*WOD) error {
					judged = "none: "
					if targets[0] != nil {
						judged = fmt.Sprintf("%s %s %s: ", targets[0].ChallengeID, targets[0].Day, targets[0].Format)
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
	entry := []ResultEntry{{WODID: typed.ID, Rx: ptr(false), ResultDraft: ResultDraft{TimeSeconds: ptr(250)}}}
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
	}, []ResultEntry{{WODID: typed.ID, Rx: ptr(false), ResultDraft: ResultDraft{TimeSeconds: ptr(300)}}})
	if !slices.Equal(found, []bool{true, false}) {
		t.Errorf("the WOD found at each judgment: %v, want found then gone", found)
	}
	record("250", nil, nil)
}

// A WOD is entered once per user (Q3): carried by a result on another
// activity, it is refused; replaced on the same activity, it is not.
func TestResultCarriedElsewhere(t *testing.T) {
	svc, pool, users, ids := setup(t, "crossfit", "crossfit")
	gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	typed := createDraft(t, svc, users["creator"], ids[0], withoutScoreType("2026-03-04"))
	first, second := newActivity(t.Context(), t, gdb, users["participant"]), newActivity(t.Context(), t, gdb, users["participant"])
	record := func(activityID string, timeSeconds int) error {
		return db.InTx(t.Context(), gdb, func(ctx context.Context) error {
			entry := []ResultEntry{{WODID: typed.ID, Rx: ptr(false), ResultDraft: ResultDraft{TimeSeconds: ptr(timeSeconds)}}}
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
	var stored string
	if err := pool.QueryRow(t.Context(), "SELECT string_agg(time_seconds::text, ', ') FROM wod_results").Scan(&stored); err != nil || stored != "250" {
		t.Errorf("wod_results = %q, %v, want the replaced result only", stored, err)
	}
}

// newActivity inserts a CrossFit activity of userID in the transaction of
// ctx, for its results.
func newActivity(ctx context.Context, t *testing.T, gdb *gorm.DB, userID string) string {
	t.Helper()
	var activity string
	if err := db.Conn(ctx, gdb).Raw(`INSERT INTO activities (user_id, sport_code, started_at, duration_seconds)
		VALUES (?, 'crossfit', '2026-03-03 12:00Z', 1800) RETURNING id`, userID).Scan(&activity).Error; err != nil {
		t.Fatal(err)
	}
	return activity
}

// TestByIDAndDays: a WOD is read by its id in its challenge only, and the
// days of the WODs of a challenge come in order.
func TestByIDAndDays(t *testing.T) {
	svc, _, users, ids := setup(t, "crossfit", "crossfit", "crossfit")
	first := create(t, svc, users["creator"], ids[0], "2026-03-04")
	create(t, svc, users["creator"], ids[0], "2026-03-02")
	other := create(t, svc, users["creator"], ids[1], "2026-03-03")
	repo := svc.repo

	got, found, err := repo.ByID(t.Context(), ids[0], first.ID)
	if err != nil || !found || got.ID != first.ID || got.Day != "2026-03-04" {
		t.Fatalf("ByID(present) = %+v, %v, %v, want the WOD of 2026-03-04", got, found, err)
	}
	for name, wodID := range map[string]string{"absent": "1b2c3d4e-0000-4000-8000-000000000000", "of another challenge": other.ID} {
		if _, found, err := repo.ByID(t.Context(), ids[0], wodID); err != nil || found {
			t.Errorf("ByID(%s) = %v, %v, want not found", name, found, err)
		}
	}

	days, err := repo.Days(t.Context(), ids[0])
	if err != nil || strings.Join(days, " ") != "2026-03-02 2026-03-04" {
		t.Fatalf("Days() = %v, %v, want the two days in order", days, err)
	}
	if days, err := repo.Days(t.Context(), ids[2]); err != nil || len(days) != 0 {
		t.Fatalf("Days() of a challenge without WOD = %v, %v, want none", days, err)
	}
}

// Once a result counts, its exercises are frozen for the creator, the same
// ones sent again are no change, and the admin changes them, the journal
// keeping both lists, none when they stay (README §2.5, §2.12, Q-AI).
func TestScoredExercisesFrozen(t *testing.T) {
	svc, pool, users, ids := setup(t, "crossfit", "crossfit")
	draft := valid()
	draft.Day, draft.Parts = "2026-03-04", tuesday()
	scored := createDraft(t, svc, users["creator"], ids[0], draft)
	result(t, pool, users["participant"], scored.ID)
	sledPush := draft
	sledPush.Parts = []Part{{Exercises: []Exercise{{Name: ptr("Sled push"), Unit: "meters", Quantity: &Quantity{Men: 20}}}}}
	if _, err := svc.Update(t.Context(), users["creator"], ids[0], scored.ID, sledPush); code(err) != apperr.CodeWODScored {
		t.Errorf("a result counting, other exercises: Update() = %v, want wod_scored", err)
	}
	titled := draft
	titled.Title = ptr("Tuesday")
	if _, err := svc.Update(t.Context(), users["creator"], ids[0], scored.ID, titled); err != nil {
		t.Errorf("a result counting, the same exercises and a title: Update() = %v, want accepted", err)
	}
	admin := auth.Actor{ID: users["outsider"], Admin: true}
	former, updated, err := svc.AdminUpdate(t.Context(), admin, ids[0], scored.ID, sledPush)
	if err != nil || !reflect.DeepEqual(former["parts"], Parts(tuesday())) || !reflect.DeepEqual(updated["parts"], Parts(sledPush.Parts)) {
		t.Errorf("a result counting: AdminUpdate() journal %+v, %+v, %v, want the exercises of tuesday, then the sled push", former["parts"], updated["parts"], err)
	}
	former, updated, err = svc.AdminUpdate(t.Context(), admin, ids[0], scored.ID, sledPush)
	_, formerParts := former["parts"]
	if _, updatedParts := updated["parts"]; err != nil || formerParts || updatedParts {
		t.Errorf("the same exercises: AdminUpdate() journal %+v, %+v, %v, want no exercises", former, updated, err)
	}
}

// Edge cases of the freeze of a scored WOD (README §2.5, Q-AI): each change of
// a part is refused to the creator while a result counts, a name cleaned to
// the stored value is no change, and nothing is frozen once no result counts.
func TestScoredExercisesFrozenEdgeCases(t *testing.T) {
	sled := func(name string) []Part {
		return []Part{{Exercises: []Exercise{{Name: ptr(name), Unit: "meters", Quantity: &Quantity{Men: 20}}}}}
	}
	jumps := func(mutate func(exercise *Exercise)) []Part {
		exercise := Exercise{Code: ptr("box_jump"), Unit: "reps", Quantity: &Quantity{Men: 10}, Height: &Measure{Men: 24, Unit: "in"}}
		mutate(&exercise)
		return []Part{{Exercises: []Exercise{exercise}}}
	}
	scheme := func(reps ...int) []Part {
		return []Part{{Rounds: ptr(len(reps)), RepsScheme: reps, Exercises: []Exercise{{Code: ptr("thruster"), Unit: "reps"}}}}
	}
	for _, tt := range []struct {
		name   string
		stored []Part
		sent   []Part
		want   apperr.Code
	}{
		{"a height changed", jumps(func(*Exercise) {}), jumps(func(exercise *Exercise) { exercise.Height.Men = 30 }), apperr.CodeWODScored},
		{"the same height sent again", jumps(func(*Exercise) {}), jumps(func(*Exercise) {}), ""},
		{"a women quantity added", jumps(func(*Exercise) {}), jumps(func(exercise *Exercise) { exercise.Quantity.Women = ptr(8) }), apperr.CodeWODScored},
		{"a reps scheme changed", scheme(21, 15, 9), scheme(21, 15, 10), apperr.CodeWODScored},
		{"the same reps scheme sent again", scheme(21, 15, 9), scheme(21, 15, 9), ""},
		{"a name cleaned to the stored value", sled("Sled push"), sled(" Sled  push "), ""},
		{"a name cleaned to another value", sled("Sled push"), sled(" Sled  pull "), apperr.CodeWODScored},
	} {
		t.Run(tt.name, func(t *testing.T) {
			svc, pool, users, ids := setup(t, "crossfit", "crossfit")
			draft := valid()
			draft.Day, draft.Parts = "2026-03-04", tt.stored
			scored := createDraft(t, svc, users["creator"], ids[0], draft)
			result(t, pool, users["participant"], scored.ID)
			draft.Parts = tt.sent
			if _, err := svc.Update(t.Context(), users["creator"], ids[0], scored.ID, draft); code(err) != tt.want {
				t.Errorf("a result counting: Update() = %v, want %q", err, tt.want)
			}
			// A result that no longer counts freezes nothing.
			if _, err := pool.Exec(t.Context(), "DELETE FROM wod_results"); err != nil {
				t.Fatal(err)
			}
			if _, err := svc.Update(t.Context(), users["creator"], ids[0], scored.ID, draft); err != nil {
				t.Errorf("no result counting: Update() = %v, want accepted", err)
			}
		})
	}
}

// The start interval of a Max is frozen as the exercises are, and an admin
// changes it at any time, the journal keeping the old and new values, none
// when it stays (README §2.5, §2.12, Q-AF, Q-AI).
func TestScoredStartIntervalFrozen(t *testing.T) {
	svc, pool, users, ids := setup(t, "crossfit", "crossfit")
	draft := Draft{
		Day: "2026-03-04", Title: ptr("Deadlift"), Format: FormatMax, MaxUnit: ptr("lbs"), StartIntervalSeconds: ptr(120),
		Parts: []Part{{Rounds: ptr(5), Exercises: []Exercise{{Code: ptr("deadlift"), Unit: "reps", Quantity: &Quantity{Men: 3}}}}},
	}
	scored := createDraft(t, svc, users["creator"], ids[0], draft)
	if _, err := pool.Exec(t.Context(), `WITH a AS (INSERT INTO activities (user_id, sport_code, started_at, duration_seconds)
			VALUES ($1, 'crossfit', '2026-03-04 12:00Z', 1800) RETURNING id, user_id)
		INSERT INTO wod_results (activity_id, user_id, wod_id, max_value, rx) SELECT a.id, a.user_id, $2, 100, false FROM a`, users["participant"], scored.ID); err != nil {
		t.Fatal(err)
	}
	slower := draft
	slower.StartIntervalSeconds = ptr(180)
	if _, err := svc.Update(t.Context(), users["creator"], ids[0], scored.ID, slower); code(err) != apperr.CodeWODScored {
		t.Errorf("a result counting, another start interval: Update() = %v, want wod_scored", err)
	}
	removed := draft
	removed.StartIntervalSeconds = nil
	if _, err := svc.Update(t.Context(), users["creator"], ids[0], scored.ID, removed); code(err) != apperr.CodeWODScored {
		t.Errorf("a result counting, the start interval removed: Update() = %v, want wod_scored", err)
	}
	retitled := draft
	retitled.Title = ptr("Heavy deadlift")
	if _, err := svc.Update(t.Context(), users["creator"], ids[0], scored.ID, retitled); err != nil {
		t.Errorf("a result counting, the same start interval and a title: Update() = %v, want accepted", err)
	}
	admin := auth.Actor{ID: users["outsider"], Admin: true}
	former, updated, err := svc.AdminUpdate(t.Context(), admin, ids[0], scored.ID, slower)
	if err != nil || !reflect.DeepEqual(former["start_interval_seconds"], ptr(120)) || !reflect.DeepEqual(updated["start_interval_seconds"], ptr(180)) {
		t.Errorf("AdminUpdate() journal %+v, %+v, %v, want the start interval 120, then 180", former, updated, err)
	}
	if _, parts := former["parts"]; parts {
		t.Errorf("the exercises stay: journal %+v, want no parts", former)
	}
	former, updated, err = svc.AdminUpdate(t.Context(), admin, ids[0], scored.ID, slower)
	_, formerInterval := former["start_interval_seconds"]
	if _, updatedInterval := updated["start_interval_seconds"]; err != nil || formerInterval || updatedInterval {
		t.Errorf("the same start interval: AdminUpdate() journal %+v, %+v, %v, want none", former, updated, err)
	}
}

// TestSetTimes: a For Time of 5 sets, every 3 min 30, takes one time per set,
// read back on an admin change, which keeps every result that counts valid
// (README §2.5, §2.12, Q-AG).
func TestSetTimes(t *testing.T) {
	svc, pool, users, ids := setup(t, "crossfit", "crossfit")
	gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	draft := Draft{
		Day: "2026-03-04", Title: ptr("Run"), Format: FormatForTime, StartIntervalSeconds: ptr(210),
		Parts: []Part{{Rounds: ptr(5), Exercises: []Exercise{{Code: ptr("run"), Unit: "meters", Quantity: &Quantity{Men: 400}}}}},
	}
	sets := createDraft(t, svc, users["creator"], ids[0], draft)
	entered := ResultEntry{WODID: sets.ID, Rx: ptr(true), ResultDraft: ResultDraft{SetTimes: SetTimes{ptr(200), ptr(205), nil, ptr(190), nil}}}
	err = db.InTx(t.Context(), gdb, func(ctx context.Context) error {
		return svc.RecordResults(ctx, newActivity(ctx, t, gdb, users["participant"]), users["participant"], []ResultEntry{entered}, func([]*WOD) error { return nil })
	})
	if err != nil {
		t.Fatalf("RecordResults() = %v, want accepted", err)
	}
	var stored string
	if err := pool.QueryRow(t.Context(), "SELECT set_times::text FROM wod_results WHERE wod_id = $1", sets.ID).Scan(&stored); err != nil || stored != "{200,205,NULL,190,NULL}" {
		t.Errorf("set_times = %q, %v, want {200,205,NULL,190,NULL}", stored, err)
	}
	admin := auth.Actor{ID: users["outsider"], Admin: true}
	for _, tt := range []struct {
		name string
		edit func(*Draft)
		want apperr.Code
	}{
		{"a start interval under a set time", func(changed *Draft) { changed.StartIntervalSeconds = ptr(204) }, apperr.CodeWODScored},
		{"the start interval removed", func(changed *Draft) { changed.StartIntervalSeconds = nil }, apperr.CodeWODScored},
		{"another number of sets", func(changed *Draft) { changed.Parts = []Part{{Rounds: ptr(6), Exercises: draft.Parts[0].Exercises}} }, apperr.CodeWODScored},
		{"a start interval at the longest set time", func(changed *Draft) { changed.StartIntervalSeconds = ptr(205) }, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			changed := draft
			tt.edit(&changed)
			if _, _, err := svc.AdminUpdate(t.Context(), admin, ids[0], sets.ID, changed); code(err) != tt.want {
				t.Errorf("AdminUpdate() = %v, want %q", err, tt.want)
			}
		})
	}
	// Once it no longer counts, its author gone before, the start interval
	// removed deletes it rather than refusing (README §2.5).
	if _, err := pool.Exec(t.Context(), "UPDATE participants SET status = 'abandoned', abandoned_at = '2026-03-03 11:00Z' WHERE user_id = $1", users["participant"]); err != nil {
		t.Fatal(err)
	}
	unstarted := draft
	unstarted.StartIntervalSeconds = nil
	if _, err := svc.Update(t.Context(), users["creator"], ids[0], sets.ID, unstarted); err != nil {
		t.Fatalf("a result that no longer counts, the start interval removed: Update() = %v, want accepted", err)
	}
	var results int
	if err := pool.QueryRow(t.Context(), "SELECT count(*) FROM wod_results WHERE wod_id = $1", sets.ID).Scan(&results); err != nil || results != 0 {
		t.Errorf("wod_results = %d, %v, want the set times deleted", results, err)
	}
}
