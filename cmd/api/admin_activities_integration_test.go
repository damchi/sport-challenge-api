//go:build integration

package main

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/damchi/sport-challenge-api/internal/activity"
	"github.com/damchi/sport-challenge-api/internal/admin"
	"github.com/damchi/sport-challenge-api/internal/closure"
	"github.com/damchi/sport-challenge-api/internal/leaderboard"
	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/platform/auth"
	"github.com/damchi/sport-challenge-api/internal/platform/buildinfo"
	"github.com/damchi/sport-challenge-api/internal/platform/clock"
	"github.com/damchi/sport-challenge-api/internal/platform/db"
	"github.com/damchi/sport-challenge-api/internal/platform/db/testdb"
)

// TestAdminActivityCorrections: an admin changes, in weeks locked and in
// finished challenges, the activities a user can no longer change; every
// challenge where the activity counts, before or after the change, is
// judged again and named in the journal line; a preview changes nothing.
// Once its author's account is deleted, the lines of their activities keep
// no value.
func TestAdminActivityCorrections(t *testing.T) {
	pool := testdb.New(t)
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	gdb, err := db.NewGorm(pool, logger)
	if err != nil {
		t.Fatal(err)
	}
	// Every challenge below is over, its weeks judged and its results
	// frozen at now.
	now := toronto(t, 2026, 5, 20, 12)
	clk := clock.NewFake(now)
	svc := wire(gdb, clk, logger, deletedAtAuth0{}, 24*time.Hour, buildinfo.Get(), testSubjectKey)
	users, activities, corrections := svc.users, svc.activities, svc.activityCorrections
	// The admin journal and the weeks are read and judged as the worker
	// (cmd/worker) does, beside the services.
	adminRepo := admin.NewRepository(gdb)
	worker := closure.NewService(closure.NewRepository(gdb), leaderboard.NewRepository(gdb), clk, logger)

	memberProfile := userProfile{pseudo: true, division: "women"}
	ann, bob, dan := insertUser(t, pool, "ann", memberProfile), insertUser(t, pool, "bob", memberProfile), insertUser(t, pool, "dan", memberProfile)
	// insertChallenge creates a challenge of weeks weeks from start, its
	// categories those of categories (SQL values of $1), ann and bob its
	// participants.
	insertChallenge := func(title string, start time.Time, weeks int, categories string) string {
		t.Helper()
		var id string
		if err := pool.QueryRow(t.Context(), `INSERT INTO challenges (title, visibility, timezone, starts_at, ends_at, created_by)
			VALUES ($1, 'private', 'America/Toronto', $2, $3, $4) RETURNING id`, title, start, weeksAfter(t, start, weeks), ann).Scan(&id); err != nil {
			t.Fatal(err)
		}
		exec(t, pool, `INSERT INTO categories (challenge_id, type, position, params) VALUES `+categories, id)
		exec(t, pool, `INSERT INTO challenge_creators (challenge_id, user_id) VALUES ($1, $2)`, id, ann)
		for _, u := range []string{ann, bob} {
			exec(t, pool, `INSERT INTO participants (challenge_id, user_id, joined_at) VALUES ($1, $2, $3)`, id, u, start)
		}
		return id
	}
	// spring and april share their weeks; may comes after them.
	spring := insertChallenge("Spring", toronto(t, 2026, 4, 6, 0), 2, `($1, 'cumulative_time', 1, '{}'),
		($1, 'cumulative_distance', 2, '{}'), ($1, 'elimination', 3, '{"sport": "run", "step_meters": 2000}')`)
	april := insertChallenge("April", toronto(t, 2026, 4, 6, 0), 3, `($1, 'cumulative_time', 1, '{}'),
		($1, 'points', 2, '{"criteria": ["longest_duration"], "podium": 5, "min_session_seconds": 1200}')`)
	may := insertChallenge("May", toronto(t, 2026, 5, 4, 0), 2, `($1, 'cumulative_time', 1, '{}')`)

	insertRun := func(userID string, at time.Time, meters int) string {
		t.Helper()
		var id string
		if err := pool.QueryRow(t.Context(), `INSERT INTO activities (user_id, sport_code, started_at, duration_seconds, distance_meters)
			VALUES ($1, 'run', $2, 1800, $3) RETURNING id`, userID, at, meters).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	// Week 2 of spring needs 7 km: ann, at 6 km, is eliminated in it.
	insertRun(ann, toronto(t, 2026, 4, 7, 10), 5000)
	annWeek2 := insertRun(ann, toronto(t, 2026, 4, 14, 10), 6000)
	bobWeek1 := insertRun(bob, toronto(t, 2026, 4, 7, 10), 5000)
	insertRun(bob, toronto(t, 2026, 4, 14, 10), 7000)
	if _, err := worker.CloseWeeks(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := worker.FinalizeChallenges(t.Context()); err != nil {
		t.Fatal(err)
	}

	adminActor := auth.Actor{ID: dan, Admin: true}
	eliminated := func(challengeID string) []string {
		t.Helper()
		rows, err := pool.Query(t.Context(), `SELECT user_id FROM elimination WHERE challenge_id = $1 ORDER BY user_id`, challengeID)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				t.Fatal(err)
			}
			out = append(out, id)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return out
	}
	// journal reads the journal lines; those of the tests share the instant
	// of the fake clock, each one found by its reason.
	journal := func() []admin.Action {
		t.Helper()
		list, err := adminRepo.ListActions(t.Context(), admin.ActionQuery{Limit: 50})
		if err != nil {
			t.Fatal(err)
		}
		return list
	}
	line := func(reason string) admin.Action {
		t.Helper()
		var found []admin.Action
		for _, a := range journal() {
			if a.Reason == reason {
				slices.Sort(a.ChallengeIDs)
				found = append(found, a)
			}
		}
		if len(found) != 1 {
			t.Fatalf("%d journal lines %q, want one", len(found), reason)
		}
		return found[0]
	}
	sorted := func(ids ...string) []string { return slices.Sorted(slices.Values(ids)) }
	previewed := func(previews []admin.ChallengePreview) []string {
		ids := make([]string, len(previews))
		for i, p := range previews {
			ids[i] = p.ChallengeID
		}
		return sorted(ids...)
	}
	run := func(at time.Time, meters int) activity.Draft {
		return activity.Draft{SportCode: "run", StartedAt: at, DurationSeconds: 1800, DistanceMeters: &meters}
	}
	if got := eliminated(spring); !slices.Equal(got, []string{ann}) {
		t.Fatalf("eliminated in spring %v, want ann", got)
	}

	t.Run("its author can no longer change it", func(t *testing.T) {
		_, err := activities.Update(t.Context(), ann, annWeek2, run(toronto(t, 2026, 4, 14, 10), 7500))
		if !errors.Is(err, apperr.New(apperr.CodeWeekLocked, nil)) {
			t.Fatalf("update by its author: %v, want week_locked", err)
		}
	})

	t.Run("a preview changes nothing", func(t *testing.T) {
		before := len(journal())
		previews, err := corrections.Delete(t.Context(), adminActor, annWeek2, "Doublon", true)
		if err != nil {
			t.Fatal(err)
		}
		if got := previewed(previews); !slices.Equal(got, sorted(spring, april)) {
			t.Fatalf("previewed %v, want spring and april", got)
		}
		if got := eliminated(spring); !slices.Equal(got, []string{ann}) || len(journal()) != before {
			t.Fatalf("after a preview: eliminated %v, a journal line written", got)
		}
		// Both over and frozen: frozen again. In spring, ann is still out
		// in week 2, with 0 km instead of 6; in april, she loses the points
		// of week 2, where bob alone has a session.
		annRef := admin.UserRef{ID: ann, Pseudo: new("ann"), FirstName: new("Test"), LastName: new("User")}
		for _, p := range previews {
			if p.Status != admin.StatusFinished || p.Results != admin.ResultsRefrozen || p.ReferenceSport != (admin.SportChange{Before: "run", After: "run"}) {
				t.Fatalf("preview of %s: status %q, results %q, reference %+v; want finished, refrozen, run", p.Title, p.Status, p.Results, p.ReferenceSport)
			}
			wantWeeks := []admin.WeekChange{{Number: 2, Locked: true}}
			var wantPoints []admin.PointsChange
			if p.ChallengeID == april {
				wantPoints = []admin.PointsChange{{User: annRef, Week: 2, Before: 10, After: 0}}
			}
			if !reflect.DeepEqual(p.Weeks, wantWeeks) || !reflect.DeepEqual(p.Points, wantPoints) {
				t.Fatalf("preview of %s: weeks %+v, points %+v; want %+v, %+v", p.Title, p.Weeks, p.Points, wantWeeks, wantPoints)
			}
		}
	})

	t.Run("counting in two challenges: both judged again and marked", func(t *testing.T) {
		previews, err := corrections.Update(t.Context(), adminActor, annWeek2, run(toronto(t, 2026, 4, 14, 10), 7500), "Montre mal réglée", false)
		if err != nil {
			t.Fatal(err)
		}
		if got := previewed(previews); !slices.Equal(got, sorted(spring, april)) {
			t.Fatalf("previewed %v, want spring and april", got)
		}
		if got := eliminated(spring); len(got) != 0 {
			t.Fatalf("eliminated in spring %v, want nobody: ann ran 7.5 km in week 2", got)
		}
		a := line("Montre mal réglée")
		if a.Action != admin.ActionActivityUpdate || a.TargetType != admin.TargetActivity || a.TargetID != annWeek2 ||
			!slices.Equal(a.ChallengeIDs, sorted(spring, april)) || string(a.OldValue) != `{"distance_meters": 6000}` || string(a.NewValue) != `{"distance_meters": 7500}` {
			t.Fatalf("journal line %+v %s %s", a, a.OldValue, a.NewValue)
		}
	})

	t.Run("moved from a challenge to another: all judged again", func(t *testing.T) {
		previews, err := corrections.Update(t.Context(), adminActor, annWeek2, run(toronto(t, 2026, 5, 6, 10), 7500), "Mauvaise date", false)
		if err != nil {
			t.Fatal(err)
		}
		if got := previewed(previews); !slices.Equal(got, sorted(spring, april, may)) {
			t.Fatalf("previewed %v, want spring, april and may", got)
		}
		// Nothing left in week 2 of spring for ann.
		if got := eliminated(spring); !slices.Equal(got, []string{ann}) {
			t.Fatalf("eliminated in spring %v, want ann", got)
		}
		if a := line("Mauvaise date"); !slices.Equal(a.ChallengeIDs, sorted(spring, april, may)) {
			t.Fatalf("journal line touches %v, want the three challenges", a.ChallengeIDs)
		}
	})

	t.Run("recorded and deleted in a finished challenge", func(t *testing.T) {
		previews, err := corrections.Record(t.Context(), adminActor, ann, nil, run(toronto(t, 2026, 4, 15, 10), 8000), "Séance oubliée", false)
		if err != nil {
			t.Fatal(err)
		}
		if got := previewed(previews); !slices.Equal(got, sorted(spring, april)) || len(eliminated(spring)) != 0 {
			t.Fatalf("previewed %v, eliminated %v; want spring and april, nobody out", got, eliminated(spring))
		}
		a := line("Séance oubliée")
		var source string
		if err := pool.QueryRow(t.Context(), `SELECT source FROM activities WHERE id = $1`, a.TargetID).Scan(&source); err != nil {
			t.Fatal(err)
		}
		if a.Action != admin.ActionActivityCreate || a.OldValue != nil || source != activity.SourceManual {
			t.Fatalf("journal line %+v, source %q; want a creation, manual", a, source)
		}
		if _, err := corrections.Delete(t.Context(), adminActor, a.TargetID, "Séance en double", false); err != nil {
			t.Fatal(err)
		}
		if got := eliminated(spring); !slices.Equal(got, []string{ann}) {
			t.Fatalf("eliminated in spring %v, want ann again", got)
		}
		_, err = corrections.Delete(t.Context(), adminActor, a.TargetID, "Séance en double", false)
		if !errors.Is(err, apperr.New(apperr.CodeActivityNotFound, nil)) {
			t.Fatalf("deleted twice: %v, want activity_not_found", err)
		}
	})

	t.Run("idempotency key: a dry run leaves it free, a replay records nothing", func(t *testing.T) {
		key, before := "admin-key", len(journal())
		for _, dryRun := range []bool{true, false, false} {
			if _, err := corrections.Record(t.Context(), adminActor, bob, &key, run(toronto(t, 2026, 5, 12, 10), 3000), "Clé rejouée", dryRun); err != nil {
				t.Fatal(err)
			}
		}
		var n int
		err := pool.QueryRow(t.Context(), `SELECT count(*) FROM activities WHERE user_id = $1 AND idempotency_key = $2`, bob, key).Scan(&n)
		if err != nil || n != 1 || len(journal()) != before+1 {
			t.Fatalf("%d activities, %d new journal lines, %v; want one of each", n, len(journal())-before, err)
		}
	})

	// keyed counts the activities of userID recorded with key, and those of
	// them not deleted.
	keyed := func(userID, key string) (all, live int) {
		t.Helper()
		err := pool.QueryRow(t.Context(), `SELECT count(*), count(*) FILTER (WHERE deleted_at IS NULL)
			FROM activities WHERE user_id = $1 AND idempotency_key = $2`, userID, key).Scan(&all, &live)
		if err != nil {
			t.Fatal(err)
		}
		return all, live
	}
	// results reads the eliminations and the frozen results of every
	// challenge.
	results := func() []string {
		t.Helper()
		out := []string{}
		for _, c := range []string{spring, april, may} {
			out = append(out, eliminated(c)...)
		}
		rows, err := pool.Query(t.Context(), `SELECT category_id::text || payload::text FROM result_snapshot ORDER BY category_id`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				t.Fatal(err)
			}
			out = append(out, s)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return out
	}

	t.Run("idempotency key: two requests at once record one activity", func(t *testing.T) {
		key, before := "simultaneous-key", len(journal())
		errs := make(chan error, 2)
		for range 2 {
			go func() {
				_, err := corrections.Record(t.Context(), adminActor, bob, &key, run(toronto(t, 2026, 5, 12, 15), 3000), "Clé simultanée", false)
				errs <- err
			}()
		}
		for range 2 {
			if err := <-errs; err != nil {
				t.Error(err)
			}
		}
		if all, _ := keyed(bob, key); all != 1 || len(journal()) != before+1 {
			t.Fatalf("%d activities, %d new journal lines, want one of each", all, len(journal())-before)
		}
	})

	t.Run("idempotency key: the same key for two accounts records two activities", func(t *testing.T) {
		key, before := "shared-key", len(journal())
		for _, userID := range []string{bob, dan} {
			if _, err := corrections.Record(t.Context(), adminActor, userID, &key, run(toronto(t, 2026, 5, 13, 10), 3000), "Clé partagée "+userID, false); err != nil {
				t.Fatal(err)
			}
			if all, _ := keyed(userID, key); all != 1 {
				t.Fatalf("%d activities with the key for %s, want one", all, userID)
			}
		}
		if got := len(journal()) - before; got != 2 {
			t.Fatalf("%d new journal lines, want two", got)
		}
	})

	t.Run("idempotency key: a key of the account's own entry records nothing", func(t *testing.T) {
		key := "own-key"
		// After every challenge: counts nowhere, locked nowhere.
		if _, err := activities.Record(t.Context(), bob, &key, run(toronto(t, 2026, 5, 19, 10), 3000)); err != nil {
			t.Fatal(err)
		}
		before := len(journal())
		previews, err := corrections.Record(t.Context(), adminActor, bob, &key, run(toronto(t, 2026, 5, 14, 10), 3000), "Clé de bob", false)
		if err != nil {
			t.Fatal(err)
		}
		if all, _ := keyed(bob, key); len(previews) != 0 || all != 1 || len(journal()) != before {
			t.Fatalf("%d previews, %d activities, %d new journal lines; want none, one, none", len(previews), all, len(journal())-before)
		}
	})

	t.Run("idempotency key: a replay with another body records nothing and judges nothing again", func(t *testing.T) {
		key := "body-key"
		if _, err := corrections.Record(t.Context(), adminActor, bob, &key, run(toronto(t, 2026, 5, 14, 10), 3000), "Clé de bob avant rejeu", false); err != nil {
			t.Fatal(err)
		}
		before, judged := len(journal()), results()
		// Counted, a long run in week 2 of spring and april would change
		// their frozen results, which carry the proof; the eliminations
		// are only a guard, since it would eliminate nobody.
		long := activity.Draft{SportCode: "run", StartedAt: toronto(t, 2026, 4, 15, 10), DurationSeconds: 7200, DistanceMeters: new(20000)}
		previews, err := corrections.Record(t.Context(), adminActor, bob, &key, long, "Clé rejouée autrement", false)
		if err != nil {
			t.Fatal(err)
		}
		if all, _ := keyed(bob, key); len(previews) != 0 || all != 1 || len(journal()) != before {
			t.Fatalf("%d previews, %d activities, %d new journal lines; want none, one, none", len(previews), all, len(journal())-before)
		}
		if got := results(); !slices.Equal(got, judged) {
			t.Fatalf("results after the replay\n%v\nwant\n%v", got, judged)
		}
	})

	t.Run("idempotency key: a replay after the deletion answers activity_not_found", func(t *testing.T) {
		key := "deleted-key"
		if _, err := corrections.Record(t.Context(), adminActor, bob, &key, run(toronto(t, 2026, 5, 15, 10), 3000), "Séance de bob supprimée", false); err != nil {
			t.Fatal(err)
		}
		if _, err := corrections.Delete(t.Context(), adminActor, line("Séance de bob supprimée").TargetID, "Suppression de bob", false); err != nil {
			t.Fatal(err)
		}
		before := len(journal())
		_, err := corrections.Record(t.Context(), adminActor, bob, &key, run(toronto(t, 2026, 5, 15, 10), 3000), "Séance de bob rejouée", false)
		if !errors.Is(err, apperr.New(apperr.CodeActivityNotFound, nil)) {
			t.Fatalf("replayed after the deletion: %v, want activity_not_found", err)
		}
		if all, live := keyed(bob, key); all != 1 || live != 0 || len(journal()) != before {
			t.Fatalf("%d activities, %d not deleted, %d new journal lines; want one, none, none", all, live, len(journal())-before)
		}
	})

	t.Run("validation and overlap unchanged", func(t *testing.T) {
		before := len(journal())
		_, err := corrections.Record(t.Context(), adminActor, bob, nil, run(toronto(t, 2026, 4, 14, 10), 4000), "Séance de bob", false)
		if !errors.Is(err, apperr.New(apperr.CodeActivityOverlap, nil)) {
			t.Fatalf("overlapping: %v, want activity_overlap", err)
		}
		_, err = corrections.Record(t.Context(), adminActor, bob, nil, run(now.Add(time.Hour), 4000), "Séance de bob", false)
		if !errors.Is(err, apperr.New(apperr.CodeValidationFailed, nil)) {
			t.Fatalf("in the future: %v, want validation_failed", err)
		}
		if len(journal()) != before {
			t.Fatal("a refused change wrote a journal line")
		}
	})

	t.Run("left once its week was locked: still judged again", func(t *testing.T) {
		// bob leaves spring after week 1 locked: it still judges him there.
		exec(t, pool, `UPDATE participants SET status = 'abandoned', abandoned_at = $3 WHERE challenge_id = $1 AND user_id = $2`,
			spring, bob, toronto(t, 2026, 4, 16, 12))
		previews, err := corrections.Update(t.Context(), adminActor, bobWeek1, run(toronto(t, 2026, 4, 7, 10), 5500), "Distance corrigée", false)
		if err != nil {
			t.Fatal(err)
		}
		if got := previewed(previews); !slices.Equal(got, sorted(spring, april)) {
			t.Fatalf("previewed %v, want spring (left after week 1 locked) and april", got)
		}
		if a := line("Distance corrigée"); !slices.Equal(a.ChallengeIDs, sorted(spring, april)) {
			t.Fatalf("journal line touches %v, want spring and april", a.ChallengeIDs)
		}
	})

	t.Run("the account deleted: the lines of its activities keep no value", func(t *testing.T) {
		// An activity of ann recorded, changed then deleted by the admin,
		// in may.
		previews, err := corrections.Record(t.Context(), adminActor, ann, nil, run(toronto(t, 2026, 5, 5, 10), 4000), "Séance de mai", false)
		if err != nil || len(previews) != 1 {
			t.Fatalf("recorded in may: %d previews, %v", len(previews), err)
		}
		recorded := line("Séance de mai").TargetID
		if _, err := corrections.Update(t.Context(), adminActor, recorded, run(toronto(t, 2026, 5, 5, 10), 4500), "Distance de mai", false); err != nil {
			t.Fatal(err)
		}
		if _, err := corrections.Delete(t.Context(), adminActor, recorded, "Séance de mai en double", false); err != nil {
			t.Fatal(err)
		}
		// The reasons of the lines of ann written here.
		mayReasons := []string{"Séance de mai", "Distance de mai", "Séance de mai en double"}
		// And one of bob, which keeps its values: from what the cases
		// before left, or from its first distance.
		var bobMeters int
		if err := pool.QueryRow(t.Context(), `SELECT distance_meters FROM activities WHERE id = $1`, bobWeek1).Scan(&bobMeters); err != nil {
			t.Fatal(err)
		}
		if _, err := corrections.Update(t.Context(), adminActor, bobWeek1, run(toronto(t, 2026, 4, 7, 10), 6000), "Distance de bob", false); err != nil {
			t.Fatal(err)
		}
		before := journal()
		if err := users.Delete(t.Context(), ann); err != nil {
			t.Fatal(err)
		}
		after := journal()
		if len(after) != len(before) {
			t.Fatalf("%d journal lines after the deletion, want the %d before", len(after), len(before))
		}
		erased := 0
		for i, a := range after {
			b := before[i]
			ofAnn := slices.Contains(mayReasons, b.Reason) ||
				slices.Contains([]string{"Montre mal réglée", "Mauvaise date", "Séance oubliée", "Séance en double"}, b.Reason)
			want := b
			if ofAnn {
				if slices.Contains(mayReasons, b.Reason) {
					erased++
				}
				// No value left; a creation still has no old value, a
				// deletion no new one.
				if b.OldValue != nil {
					want.OldValue = []byte(`{}`)
				}
				if b.NewValue != nil {
					want.NewValue = []byte(`{}`)
				}
				if len(b.NewValue) <= 2 && len(b.OldValue) <= 2 {
					t.Fatalf("line %q had no value to erase: %s %s", b.Reason, b.OldValue, b.NewValue)
				}
			}
			if !reflect.DeepEqual(a, want) {
				t.Fatalf("journal line after the deletion\n%+v %s %s\nwant\n%+v %s %s", a, a.OldValue, a.NewValue, want, want.OldValue, want.NewValue)
			}
		}
		// The lines of ann written above, those of the cases before too
		// when they ran (any line of ann not erased fails above).
		if erased != 3 {
			t.Fatalf("%d lines of ann's activities written here erased, want 3", erased)
		}
		// Bob's line is untouched (checked above), and still has its values.
		if b := line("Distance de bob"); string(b.OldValue) != fmt.Sprintf(`{"distance_meters": %d}`, bobMeters) || string(b.NewValue) != `{"distance_meters": 6000}` {
			t.Fatalf("line of bob %s %s, want its values", b.OldValue, b.NewValue)
		}
	})
}

// TestAdminCorrectsWODResults: an admin records, replaces and removes the WOD
// results of an activity in a locked week, with the validations of an entry,
// those of an author who left after the lock of that week included (README
// §2.12); a preview gives the points of the WOD ranking before and after and
// writes nothing.
func TestAdminCorrectsWODResults(t *testing.T) {
	fixture := newRecording(t)
	svc := wire(fixture.gdb, fixture.clock, slog.New(slog.NewJSONHandler(io.Discard, nil)), deletedAtAuth0{}, 24*time.Hour, buildinfo.Get(), testSubjectKey)
	// Week 1, which holds the WOD of 2026-06-02, is locked at recordNow.
	challengeID, wodID := fixture.crossFit([3]int{2026, 6, 1}, 3, "active", "2026-06-02")
	rival := fixture.newUser("rival")
	fixture.join(challengeID, rival, "active")
	if _, err := fixture.pool.Exec(t.Context(), `WITH c AS (INSERT INTO categories (challenge_id, type, position) VALUES ($1, 'wod', 2)),
		a AS (INSERT INTO activities (user_id, sport_code, started_at, duration_seconds) VALUES ($2, 'crossfit', '2026-06-02 22:00Z', 3600) RETURNING id, user_id)
		INSERT INTO wod_results (activity_id, user_id, wod_id, time_seconds, rx) SELECT id, user_id, $3, 400, true FROM a`, challengeID, rival, wodID); err != nil {
		t.Fatal(err)
	}
	// The user is ranked in the women and the scratch, the rival in the scratch only.
	if _, err := fixture.pool.Exec(t.Context(), `UPDATE participants SET division = 'women' WHERE user_id = $1`, fixture.user); err != nil {
		t.Fatal(err)
	}
	adminActor := auth.Actor{ID: fixture.newUser("admin"), Admin: true}
	draft := func(results ...activity.Result) activity.Draft {
		return activity.Draft{SportCode: "crossfit", StartedAt: toronto(t, 2026, 6, 2, 18), DurationSeconds: 3600, Results: results}
	}
	prescribed := true
	timed := func(seconds int) activity.Result {
		return activity.Result{WODID: wodID, Rx: &prescribed, TimeSeconds: &seconds}
	}
	// stored is the time of the result of the user, 0 for none.
	stored := func() int {
		t.Helper()
		var seconds int
		if err := fixture.pool.QueryRow(t.Context(), `SELECT coalesce(max(time_seconds), 0) FROM wod_results WHERE user_id = $1`, fixture.user).Scan(&seconds); err != nil {
			t.Fatal(err)
		}
		return seconds
	}
	// rows are the activities of the user and the journal lines written.
	type rows struct{ activities, journalLines int }
	rowCounts := func() rows {
		t.Helper()
		var counted rows
		if err := fixture.pool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM activities WHERE user_id = $1), (SELECT count(*) FROM admin_actions)`, fixture.user).Scan(&counted.activities, &counted.journalLines); err != nil {
			t.Fatal(err)
		}
		return counted
	}
	// The judge of an entry refuses, and nothing is written (README §2.5).
	weekTwo := draft(timed(300))
	weekTwo.StartedAt = toronto(t, 2026, 6, 9, 18)
	notCrossFit := draft(timed(300))
	notCrossFit.SportCode = "strength"
	for _, tt := range []struct {
		name  string
		draft activity.Draft
		want  apperr.Code
	}{
		{"the WOD of another week", weekTwo, apperr.CodeWODOtherWeek},
		{"another sport than CrossFit", notCrossFit, apperr.CodeScoresNotAllowed},
	} {
		_, err := svc.activityCorrections.Record(t.Context(), adminActor, fixture.user, nil, tt.draft, "Refusé : "+tt.name, false)
		if !errors.Is(err, apperr.New(tt.want, nil)) {
			t.Errorf("%s: Record() = %v, want %s", tt.name, err, tt.want)
		}
		if counted := rowCounts(); counted != (rows{}) || stored() != 0 {
			t.Errorf("%s: %+v, stored %d; want nothing written", tt.name, counted, stored())
		}
	}
	// The preview gives, in week 1, locked, the points of the user in their
	// division then the scratch, and those of the rival they pass.
	previews, err := svc.activityCorrections.Record(t.Context(), adminActor, fixture.user, nil, draft(timed(300)), "", true)
	if err != nil || len(previews) != 1 {
		t.Fatalf("preview = %+v, %v; want one challenge", previews, err)
	}
	if counted := rowCounts(); counted != (rows{}) || stored() != 0 {
		t.Fatalf("preview: %+v, stored %d; want nothing written", counted, stored())
	}
	type pointsLine struct {
		user, division      string
		week, before, after int
		provisional         bool
	}
	var lines []pointsLine
	for _, change := range previews[0].Points {
		lines = append(lines, pointsLine{change.User.ID, change.Division, change.Week, change.Before, change.After, change.Provisional})
	}
	wantByUser := map[string][]pointsLine{
		fixture.user: {{fixture.user, "women", 1, 0, 25, false}, {fixture.user, "scratch", 1, 0, 25, false}},
		rival:        {{rival, "scratch", 1, 25, 18, false}},
	}
	// The preview lists the participants by ID.
	var wantLines []pointsLine
	for _, user := range slices.Sorted(maps.Keys(wantByUser)) {
		wantLines = append(wantLines, wantByUser[user]...)
	}
	if !reflect.DeepEqual(lines, wantLines) {
		t.Fatalf("points of the preview = %+v, want %+v", lines, wantLines)
	}
	key := "wod-correction"
	if _, err := svc.activityCorrections.Record(t.Context(), adminActor, fixture.user, &key, draft(timed(300)), "Résultat oublié", false); err != nil || stored() != 300 {
		t.Fatalf("Record() = %v, stored %d; want 300 s in a locked week", err, stored())
	}
	// Its key replayed with other results changes nothing, touches no challenge.
	before := rowCounts()
	if replayed, err := svc.activityCorrections.Record(t.Context(), adminActor, fixture.user, &key, draft(timed(200)), "Rejoué", false); err != nil || len(replayed) != 0 {
		t.Fatalf("replayed key: %+v, %v; want no challenge touched", replayed, err)
	}
	if counted := rowCounts(); counted != before || stored() != 300 {
		t.Fatalf("replayed key: %+v, stored %d; want %+v, 300 s", counted, stored(), before)
	}
	var activityID string
	if err := fixture.pool.QueryRow(t.Context(), `SELECT id FROM activities WHERE user_id = $1`, fixture.user).Scan(&activityID); err != nil {
		t.Fatal(err)
	}
	reps := 50
	sameDay, sameDaySeconds := fixture.forTime(challengeID, "2026-06-02"), 270
	for _, tt := range []struct {
		name, sql string
		args      []any
		draft     activity.Draft
		want      apperr.Code
		stored    int
	}{
		{"reps for a WOD without a time cap", "SELECT 1", nil, draft(activity.Result{WODID: wodID, Rx: &prescribed, Reps: &reps}), apperr.CodeValidationFailed, 300},
		{"replaced", "SELECT 1", nil, draft(timed(250)), "", 250},
		{"two WODs of its day (Q-S)", "SELECT 1", nil, draft(timed(250), activity.Result{WODID: sameDay, Rx: &prescribed, TimeSeconds: &sameDaySeconds}), "", 270},
		{"its author left after the lock: still counted", `UPDATE participants SET status = 'abandoned', abandoned_at = '2026-06-09 12:00Z' WHERE user_id = $1`, []any{fixture.user}, draft(timed(260)), "", 260},
		{"left out: removed", "SELECT 1", nil, draft(), "", 0},
	} {
		if _, err := fixture.pool.Exec(t.Context(), tt.sql, tt.args...); err != nil {
			t.Fatal(err)
		}
		_, err := svc.activityCorrections.Update(t.Context(), adminActor, activityID, tt.draft, "Résultat corrigé : "+tt.name, false)
		if tt.want == "" && err != nil || tt.want != "" && !errors.Is(err, apperr.New(tt.want, nil)) || stored() != tt.stored {
			t.Errorf("%s: Update() = %v, stored %d; want %q, %d", tt.name, err, stored(), tt.want, tt.stored)
		}
	}
	// A result recorded for an author who left the challenge: refused when they
	// left before the lock of its week, added when after (README §2.3). The
	// user has no result left (left out: removed).
	morning := draft(timed(280))
	morning.StartedAt = toronto(t, 2026, 6, 2, 8)
	for _, tt := range []struct {
		name, abandonedAt string
		want              apperr.Code
		stored, added     int
	}{
		{"left before the lock", "2026-06-05 12:00Z", apperr.CodeWODPartUnavailable, 0, 0},
		{"left after the lock", "2026-06-09 12:00Z", "", 280, 1},
	} {
		before := rowCounts()
		if _, err := fixture.pool.Exec(t.Context(), `UPDATE participants SET abandoned_at = $2 WHERE user_id = $1`, fixture.user, tt.abandonedAt); err != nil {
			t.Fatal(err)
		}
		_, err := svc.activityCorrections.Record(t.Context(), adminActor, fixture.user, nil, morning, "Résultat ajouté : "+tt.name, false)
		if tt.want == "" && err != nil || tt.want != "" && !errors.Is(err, apperr.New(tt.want, nil)) || stored() != tt.stored {
			t.Errorf("%s: Record() = %v, stored %d; want %q, %d", tt.name, err, stored(), tt.want, tt.stored)
		}
		if counted, want := rowCounts(), (rows{before.activities + tt.added, before.journalLines + tt.added}); counted != want {
			t.Errorf("%s: %+v, want %+v", tt.name, counted, want)
		}
	}

	// The journal keeps the results before and after, those changed alone,
	// each with the way its WOD counts (a For Time: in time, no variant),
	// until the deletion of the account erases them (README §2.12).
	journaled := func(reason string, old, written any) {
		t.Helper()
		var equal bool
		if err := fixture.pool.QueryRow(t.Context(), `SELECT old_value IS NOT DISTINCT FROM CAST($2 AS jsonb) AND new_value IS NOT DISTINCT FROM CAST($3 AS jsonb)
			FROM admin_actions WHERE reason = $1`, reason, old, written).Scan(&equal); err != nil || !equal {
			t.Fatalf("journal line %q: %v, want old %v, new %v", reason, err, old, written)
		}
	}
	result := func(seconds int) string {
		return `[{"wod_id": "` + wodID + `", "scoring": "time", "variant": null, "rx": true, "time_seconds": ` + strconv.Itoa(seconds) + `, "rounds": null, "reps": null, "max_value": null, "max_unit": null}]`
	}
	journaled("Résultat oublié", nil, `{"sport_code": "crossfit", "sport_label": null, "started_at": "2026-06-02T22:00:00Z", "duration_seconds": 3600,
		"distance_meters": null, "elevation_gain_meters": null, "wod_results": `+result(300)+`}`)
	journaled("Résultat corrigé : replaced", `{"wod_results": `+result(300)+`}`, `{"wod_results": `+result(250)+`}`)
	journaled("Résultat corrigé : left out: removed", `{"wod_results": `+result(260)+`}`, `{"wod_results": []}`)
	// rival as creator too: the deletion of the last creator of a challenge
	// in progress is refused (README §2.2).
	if _, err := fixture.pool.Exec(t.Context(), "INSERT INTO challenge_creators (challenge_id, user_id) VALUES ($1, $2)", challengeID, rival); err != nil {
		t.Fatal(err)
	}
	if err := svc.users.Delete(t.Context(), fixture.user); err != nil {
		t.Fatal(err)
	}
	journaled("Résultat oublié", nil, `{}`)
	journaled("Résultat corrigé : replaced", `{}`, `{}`)
	var kept int
	if err := fixture.pool.QueryRow(t.Context(), `SELECT count(*) FROM admin_actions WHERE target_id = $1
		AND (coalesce(old_value, '{}') <> '{}' OR coalesce(new_value, '{}') <> '{}')`, activityID).Scan(&kept); err != nil || kept != 0 {
		t.Fatalf("%d lines of the activity keep values, %v; want none", kept, err)
	}
}
