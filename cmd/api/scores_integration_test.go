//go:build integration

package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/damchi/sport-challenge-api/internal/activity"
	"github.com/damchi/sport-challenge-api/internal/admin"
	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/platform/auth"
	"github.com/damchi/sport-challenge-api/internal/platform/buildinfo"
	"github.com/damchi/sport-challenge-api/internal/wod"
)

// crossFit inserts a CrossFit challenge as challenge does, and on day its WOD
// with a part for time (capped at 10 min) then one for load in kg: their ids.
func (r recording) crossFit(start [3]int, weeks int, status, day string) [2]string {
	r.t.Helper()
	c := r.challenge(start, weeks, status, false)
	var parts [2]string
	if err := r.pool.QueryRow(r.t.Context(), `WITH c AS (UPDATE challenges SET reference_sport = 'crossfit' WHERE id = $1 RETURNING id, created_by),
		w AS (INSERT INTO wods (challenge_id, day, description, created_by) SELECT id, $2, 'Fran', created_by FROM c RETURNING id),
		p AS (INSERT INTO wod_parts (wod_id, position, description, score_type, time_cap_seconds, load_unit)
			SELECT id, 1, '21-15-9', 'time', 600, NULL FROM w UNION ALL SELECT id, 2, 'Squat', 'load', NULL, 'kg' FROM w RETURNING id, position)
		SELECT (SELECT id FROM p WHERE position = 1), (SELECT id FROM p WHERE position = 2)`, c, day).Scan(&parts[0], &parts[1]); err != nil {
		r.t.Fatal(err)
	}
	return parts
}

// The scores an activity carries are recorded with it, in its transaction,
// where it counts (README §2.5); a refusal writes neither.
func TestRecordScores(t *testing.T) {
	r := newRecording(t)
	// At recordNow: week 2 of the first ones, week 1 of the second.
	week2 := r.crossFit([3]int{2026, 6, 1}, 3, "active", "2026-06-09")
	second := r.crossFit([3]int{2026, 6, 8}, 2, "active", "2026-06-10")
	week3 := r.crossFit([3]int{2026, 6, 1}, 3, "active", "2026-06-16")
	week1 := r.crossFit([3]int{2026, 6, 1}, 3, "active", "2026-06-02")
	left := r.crossFit([3]int{2026, 6, 1}, 3, "abandoned", "2026-06-09")
	other := r.crossFit([3]int{2026, 6, 1}, 3, "", "2026-06-09")
	seconds, kg, key := 300, 100.0, "replayed"
	timed := func(part string) activity.Score { return activity.Score{PartID: part, Rx: true, TimeSeconds: &seconds} }
	tests := []struct {
		name, sport string
		day, hour   int // of June 2026, local start
		key         *string
		scores      []activity.Score
		want        apperr.Code // "" when recorded
	}{
		{name: "parts of two challenges", sport: "crossfit", day: 10, hour: 6, key: &key, scores: []activity.Score{timed(week2[0]), {PartID: week2[1], Load: &kg}, timed(second[0])}},
		{name: "replayed: nothing written again", sport: "crossfit", day: 10, hour: 6, key: &key, scores: []activity.Score{timed(week2[0])}},
		{name: "a part scored before", sport: "crossfit", day: 10, hour: 8, scores: []activity.Score{timed(week2[0])}, want: apperr.CodeScoreAlreadyEntered},
		{name: "another week", sport: "crossfit", day: 10, hour: 10, scores: []activity.Score{timed(week3[0])}, want: apperr.CodeWODOtherWeek},
		{name: "a challenge left", sport: "crossfit", day: 10, hour: 12, scores: []activity.Score{timed(left[0])}, want: apperr.CodeWODPartUnavailable},
		{name: "a challenge not joined", sport: "crossfit", day: 10, hour: 14, scores: []activity.Score{timed(other[0])}, want: apperr.CodeWODPartUnavailable},
		{name: "not CrossFit", sport: "strength", day: 10, hour: 16, scores: []activity.Score{timed(second[1])}, want: apperr.CodeScoresNotAllowed},
		{name: "a locked week", sport: "crossfit", day: 3, hour: 6, scores: []activity.Score{timed(week1[0])}, want: apperr.CodeWeekLocked},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before := r.count()
			_, err := r.activities.Record(t.Context(), r.user, tt.key, activity.Draft{SportCode: tt.sport, StartedAt: toronto(t, 2026, 6, tt.day, tt.hour), DurationSeconds: 3600, Scores: tt.scores})
			var appErr *apperr.Error
			if tt.want == "" && err != nil || tt.want != "" && (!errors.As(err, &appErr) || appErr.Code != tt.want) {
				t.Fatalf("Record() = %v, want %q", err, tt.want)
			}
			if tt.want != "" && r.count() != before {
				t.Errorf("activities %d, want %d: a refusal writes nothing", r.count(), before)
			}
		})
	}
	var scores string
	if err := r.pool.QueryRow(t.Context(), `SELECT string_agg(concat_ws(' ', score_type, time_seconds, load_grams, rx), ', ' ORDER BY wod_part_id = $1, score_type)
		FROM wod_scores`, second[0]).Scan(&scores); err != nil || scores != "load 100000 f, time 300 t, time 300 t" {
		t.Errorf("wod_scores = %q, %v", scores, err)
	}
}

// recordTogether runs first and second, two records of r.user, at the same
// time: the lock of the activities of the user (activity, lockActivities) is
// held until both wait for it, so that neither ends before the other starts.
// It gives their errors, in any order.
func (r recording) recordTogether(first, second func() error) []error {
	r.t.Helper()
	hold, err := r.pool.Begin(r.t.Context())
	if err != nil {
		r.t.Fatal(err)
	}
	defer func() { _ = hold.Rollback(context.Background()) }()
	if _, err := hold.Exec(r.t.Context(), "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))", "activities:"+r.user); err != nil {
		r.t.Fatal(err)
	}
	ended := make(chan error, 2)
	go func() { ended <- first() }()
	go func() { ended <- second() }()
	for deadline, waiting := time.Now().Add(10*time.Second), 0; waiting < 2; time.Sleep(10 * time.Millisecond) {
		if err := r.pool.QueryRow(r.t.Context(), `SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event = 'advisory'`).Scan(&waiting); err != nil || time.Now().After(deadline) {
			r.t.Fatalf("%d of 2 records wait for the lock after 10 s at most, %v", waiting, err)
		}
	}
	if err := hold.Commit(r.t.Context()); err != nil {
		r.t.Fatal(err)
	}
	return []error{<-ended, <-ended}
}

// A WOD is entered once per participant, all its parts on one activity
// (README §2.5, Q3), even by two records at the same time.
func TestOneWODOneActivity(t *testing.T) {
	r := newRecording(t)
	parts := r.crossFit([3]int{2026, 6, 1}, 3, "active", "2026-06-09")
	seconds, kg := 300, 100.0
	record := func(user string, day, hour int, score activity.Score) (activity.Recorded, error) {
		return r.activities.Record(t.Context(), user, nil, activity.Draft{SportCode: "crossfit", StartedAt: toronto(t, 2026, 6, day, hour), DurationSeconds: 3600, Scores: []activity.Score{score}})
	}
	first, err := record(r.user, 8, 6, activity.Score{PartID: parts[0], TimeSeconds: &seconds})
	if err != nil {
		t.Fatal(err)
	}
	before := r.count()
	var appErr *apperr.Error
	if _, err := record(r.user, 9, 6, activity.Score{PartID: parts[1], Load: &kg}); !errors.As(err, &appErr) || appErr.Code != apperr.CodeWODAlreadyEntered || r.count() != before {
		t.Errorf("another part on a second activity: %v, %d activities, want wod_already_entered and %d", err, r.count(), before)
	}
	if _, err := record(r.user, 11, 6, activity.Score{PartID: parts[0], TimeSeconds: &seconds}); !errors.As(err, &appErr) || appErr.Code != apperr.CodeScoreAlreadyEntered {
		t.Errorf("the same part on a second activity: %v, want score_already_entered", err)
	}
	mate := r.newUser("mate")
	var challengeID string
	if err := r.pool.QueryRow(t.Context(), "SELECT w.challenge_id FROM wod_parts p JOIN wods w ON w.id = p.wod_id WHERE p.id = $1", parts[0]).Scan(&challengeID); err != nil {
		t.Fatal(err)
	}
	r.join(challengeID, mate, "active")
	if _, err := record(mate, 9, 6, activity.Score{PartID: parts[1], Load: &kg}); err != nil {
		t.Errorf("the same WOD by another participant: %v", err)
	}
	if _, err := r.pool.Exec(t.Context(), "DELETE FROM wod_scores WHERE activity_id = $1", first.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := record(r.user, 10, 6, activity.Score{PartID: parts[1], Load: &kg}); err != nil {
		t.Errorf("once the scores of the first activity are deleted: %v", err)
	}

	// Two records of a WOD at the same time: one passes, the other is refused.
	other := r.crossFit([3]int{2026, 6, 1}, 3, "active", "2026-06-10") // its WOD on 2026-06-10
	got := r.recordTogether(func() error {
		_, err := record(r.user, 8, 8, activity.Score{PartID: other[0], TimeSeconds: &seconds})
		return err
	}, func() error {
		_, err := record(r.user, 9, 8, activity.Score{PartID: other[1], Load: &kg})
		return err
	})
	passed := slices.IndexFunc(got, func(err error) bool { return err == nil })
	if passed < 0 || !errors.As(got[1-passed], &appErr) || appErr.Code != apperr.CodeWODAlreadyEntered {
		t.Errorf("two records at the same time = %v, want one passed and one wod_already_entered", got)
	}
}

// A change replaces the scores of an activity, those left out removed, judged
// on its new start and sport (README §2.5, Q13); a refusal changes nothing.
func TestUpdateScores(t *testing.T) {
	harness := newRecording(t)
	parts := harness.crossFit([3]int{2026, 6, 1}, 4, "active", "2026-06-09")
	elsewhere := harness.crossFit([3]int{2026, 6, 1}, 4, "active", "2026-06-10")
	// Monday of week 3, before week 2 locks at 7 am.
	harness.clock.Set(toronto(t, 2026, 6, 15, 5))
	seconds, faster, kg := 300, 250, 100.0
	timed := activity.Score{PartID: parts[0], TimeSeconds: &seconds}
	loaded := activity.Score{PartID: parts[1], Load: &kg}
	draft := func(sport string, day, hour int, scores ...activity.Score) activity.Draft {
		return activity.Draft{SportCode: sport, StartedAt: toronto(t, 2026, 6, day, hour), DurationSeconds: 3600, Scores: scores}
	}
	recorded, err := harness.activities.Record(t.Context(), harness.user, nil, draft("crossfit", 10, 6, timed, loaded))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := harness.activities.Record(t.Context(), harness.user, nil, draft("crossfit", 11, 6, activity.Score{PartID: elsewhere[0], TimeSeconds: &seconds})); err != nil {
		t.Fatal(err)
	}
	stored := func() (out string) {
		t.Helper()
		if err := harness.pool.QueryRow(t.Context(), `SELECT concat_ws(' ', a.sport_code, to_char(a.started_at AT TIME ZONE 'America/Toronto', 'DD'),
			(SELECT string_agg(concat_ws(' ', score_type, time_seconds, load_grams), ', ' ORDER BY score_type) FROM wod_scores WHERE activity_id = a.id))
			FROM activities a WHERE a.id = $1`, recorded.ID).Scan(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	for _, tt := range []struct {
		name  string
		draft activity.Draft
		want  apperr.Code // "" when changed
		after string
	}{
		{name: "another week, kept", draft: draft("crossfit", 15, 1, timed), want: apperr.CodeWODOtherWeek, after: "crossfit 10 load 100000, time 300"},
		{name: "another sport, kept", draft: draft("strength", 10, 6, timed), want: apperr.CodeScoresNotAllowed, after: "crossfit 10 load 100000, time 300"},
		{name: "a locked week", draft: draft("crossfit", 3, 6), want: apperr.CodeWeekLocked, after: "crossfit 10 load 100000, time 300"},
		{name: "a part scored elsewhere", draft: draft("crossfit", 10, 6, activity.Score{PartID: elsewhere[0], TimeSeconds: &seconds}), want: apperr.CodeScoreAlreadyEntered, after: "crossfit 10 load 100000, time 300"},
		{name: "a wod entered elsewhere", draft: draft("crossfit", 10, 6, activity.Score{PartID: elsewhere[1], Load: &kg}), want: apperr.CodeWODAlreadyEntered, after: "crossfit 10 load 100000, time 300"},
		{name: "replaced, a part left out", draft: draft("crossfit", 9, 6, activity.Score{PartID: parts[0], TimeSeconds: &faster}), after: "crossfit 09 time 250"},
		{name: "another week, removed", draft: draft("crossfit", 15, 1), after: "crossfit 15"},
		{name: "another sport, removed", draft: draft("strength", 10, 6), after: "strength 10"},
		{name: "back, entered again", draft: draft("crossfit", 10, 6, timed), after: "crossfit 10 time 300"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := harness.activities.Update(t.Context(), harness.user, recorded.ID, tt.draft)
			var appErr *apperr.Error
			if tt.want == "" && err != nil || tt.want != "" && (!errors.As(err, &appErr) || appErr.Code != tt.want) {
				t.Errorf("Update() = %v, want %q", err, tt.want)
			}
			if got := stored(); got != tt.after {
				t.Errorf("stored %q, want %q", got, tt.after)
			}
		})
	}
	harness.clock.Set(toronto(t, 2026, 6, 15, 8)) // the current week is locked
	_, err = harness.activities.Update(t.Context(), harness.user, recorded.ID, draft("crossfit", 15, 1))
	if appErr, _ := errors.AsType[*apperr.Error](err); appErr == nil || appErr.Code != apperr.CodeWeekLocked || stored() != "crossfit 10 time 300" {
		t.Errorf("out of a locked week: %v, stored %q, want week_locked and nothing changed", err, stored())
	}
}

// A change keeps the scores of a deleted challenge, which come back with it
// (README §2.5); the deletion of the activity removes them too.
func TestUpdateKeepsScoresOfDeletedChallenge(t *testing.T) {
	harness := newRecording(t)
	open := harness.crossFit([3]int{2026, 6, 1}, 3, "active", "2026-06-09")
	deleted := harness.crossFit([3]int{2026, 6, 1}, 3, "active", "2026-06-09")
	seconds, faster, kg := 300, 250, 100.0
	draft := func(hour int, scores ...activity.Score) activity.Draft {
		return activity.Draft{SportCode: "crossfit", StartedAt: toronto(t, 2026, 6, 9, hour), DurationSeconds: 3600, Scores: scores}
	}
	setDeleted := func(at *time.Time) {
		t.Helper()
		if _, err := harness.pool.Exec(t.Context(), `UPDATE challenges SET deleted_at = $1
			WHERE id = (SELECT w.challenge_id FROM wod_parts p JOIN wods w ON w.id = p.wod_id WHERE p.id = $2)`, at, deleted[0]); err != nil {
			t.Fatal(err)
		}
	}
	recorded, err := harness.activities.Record(t.Context(), harness.user, nil, draft(6,
		activity.Score{PartID: open[0], TimeSeconds: &seconds}, activity.Score{PartID: deleted[0], TimeSeconds: &seconds}))
	if err != nil {
		t.Fatal(err)
	}
	wantStored := func(step, want string) {
		t.Helper()
		var got string
		if err := harness.pool.QueryRow(t.Context(), `SELECT COALESCE(string_agg(CASE WHEN wod_part_id = ANY($2::uuid[]) THEN 'open ' ELSE 'deleted ' END || time_seconds, ', ' ORDER BY time_seconds), '')
			FROM wod_scores WHERE activity_id = $1`, recorded.ID, open[:]).Scan(&got); err != nil || got != want {
			t.Errorf("%s: stored %q, %v, want %q", step, got, err, want)
		}
	}
	update := func(draft activity.Draft) error {
		_, err := harness.activities.Update(t.Context(), harness.user, recorded.ID, draft)
		return err
	}
	now := harness.clock.Now()
	setDeleted(&now)
	if err := update(draft(6, activity.Score{PartID: open[0], TimeSeconds: &faster})); err != nil {
		t.Fatal(err)
	}
	if err := update(draft(6, activity.Score{PartID: deleted[0], TimeSeconds: &faster})); !errors.Is(err, apperr.New(apperr.CodeWODPartUnavailable, nil)) {
		t.Errorf("a part of the deleted challenge sent: %v, want wod_part_unavailable", err)
	}
	wantStored("replaced", "open 250, deleted 300")
	if err := update(draft(6)); err != nil {
		t.Fatal(err)
	}
	wantStored("removed", "deleted 300")

	// Restored: the score is there, so its WOD is still entered, once.
	setDeleted(nil)
	for _, tt := range []struct {
		name  string
		score activity.Score
		want  apperr.Code
	}{
		{"the same part", activity.Score{PartID: deleted[0], TimeSeconds: &faster}, apperr.CodeScoreAlreadyEntered},
		{"another part", activity.Score{PartID: deleted[1], Load: &kg}, apperr.CodeWODAlreadyEntered},
	} {
		next := draft(8, tt.score)
		next.StartedAt = toronto(t, 2026, 6, 10, 6)
		if _, err := harness.activities.Record(t.Context(), harness.user, nil, next); !errors.Is(err, apperr.New(tt.want, nil)) {
			t.Errorf("%s on another activity: %v, want %s", tt.name, err, tt.want)
		}
	}
	if err := update(draft(6, activity.Score{PartID: deleted[0], TimeSeconds: &faster})); err != nil {
		t.Fatal(err)
	}
	wantStored("replaced once restored", "deleted 250")

	setDeleted(&now)
	if err := harness.activities.Delete(t.Context(), harness.user, recorded.ID); err != nil {
		t.Fatal(err)
	}
	wantStored("activity deleted", "")
}

// One WOD a day in each challenge (README §2.5, Q3), at the creation, at a
// change, and when two records run at the same time.
func TestOneWODADay(t *testing.T) {
	harness := newRecording(t)
	first := harness.crossFit([3]int{2026, 6, 1}, 3, "active", "2026-06-08")
	other := harness.crossFit([3]int{2026, 6, 1}, 3, "active", "2026-06-08")
	var second, third, challengeID string // parts of two more WODs of the challenge of first
	for day, part := range map[string]*string{"2026-06-09": &second, "2026-06-10": &third} {
		if err := harness.pool.QueryRow(t.Context(), `WITH w AS (INSERT INTO wods (challenge_id, day, description, created_by)
			SELECT w.challenge_id, $2, 'Grace', w.created_by FROM wod_parts p JOIN wods w ON w.id = p.wod_id WHERE p.id = $1 RETURNING id, challenge_id)
			INSERT INTO wod_parts (wod_id, position, description, score_type) SELECT id, 1, '30 reps', 'reps' FROM w RETURNING id, (SELECT challenge_id FROM w)`, first[0], day).Scan(part, &challengeID); err != nil {
			t.Fatal(err)
		}
	}
	seconds, reps := 300, 30
	draft := func(day, hour int, scores ...activity.Score) activity.Draft {
		return activity.Draft{SportCode: "crossfit", StartedAt: toronto(t, 2026, 6, day, hour), DurationSeconds: 3600, Scores: scores}
	}
	record := func(draft activity.Draft) (activity.Recorded, error) {
		return harness.activities.Record(t.Context(), harness.user, nil, draft)
	}
	refused := func(err error) bool { return errors.Is(err, apperr.New(apperr.CodeWODDayAlreadyEntered, nil)) }
	grace := activity.Score{PartID: second, Reps: &reps}
	if _, err := record(draft(8, 6, activity.Score{PartID: first[0], TimeSeconds: &seconds})); err != nil {
		t.Fatal(err)
	}
	if _, err := record(draft(8, 8, grace)); !refused(err) {
		t.Errorf("a second WOD the same day: %v, want wod_day_already_entered", err)
	}
	mate := harness.newUser("mate")
	harness.join(challengeID, mate, "active")
	if _, err := harness.activities.Record(t.Context(), mate, nil, draft(8, 8, grace)); err != nil {
		t.Errorf("another WOD the same day by another participant: %v", err)
	}
	if _, err := record(draft(8, 10)); err != nil {
		t.Errorf("a session without WOD the same day: %v", err)
	}
	if _, err := record(draft(8, 12, activity.Score{PartID: other[0], TimeSeconds: &seconds})); err != nil {
		t.Errorf("the WOD of another challenge the same day: %v", err)
	}
	moved, err := record(draft(9, 6, grace))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := harness.activities.Update(t.Context(), harness.user, moved.ID, draft(8, 14, grace)); !refused(err) {
		t.Errorf("moved onto a day with a WOD: %v, want wod_day_already_entered", err)
	}
	if _, err := harness.activities.Update(t.Context(), harness.user, moved.ID, draft(9, 7, activity.Score{PartID: third, Reps: &reps})); err != nil {
		t.Errorf("its WOD replaced by another the same day: %v", err)
	}
	if _, err := harness.activities.Update(t.Context(), harness.user, moved.ID, draft(9, 7)); err != nil {
		t.Fatal(err)
	}
	got := harness.recordTogether(func() error {
		_, err := record(draft(10, 6, grace))
		return err
	}, func() error {
		_, err := record(draft(10, 8, activity.Score{PartID: third, Reps: &reps}))
		return err
	})
	if (got[0] == nil) == (got[1] == nil) || !refused(errors.Join(got...)) {
		t.Errorf("two records at the same time: %v, want one passed and one wod_day_already_entered", got)
	}
}

// The scores of an activity go with it when its author deletes it (README
// §5.4): its WOD is entered again elsewhere, changed (Q10) or deleted, and its
// day takes another WOD. A refusal deletes none.
func TestDeleteActivityScores(t *testing.T) {
	harness := newRecording(t)
	wods := wire(harness.gdb, harness.clock, slog.New(slog.DiscardHandler), deletedAtAuth0{}, 24*time.Hour, buildinfo.Get()).wods
	parts := harness.crossFit([3]int{2026, 6, 1}, 3, "active", "2026-06-09")
	lockedParts := harness.crossFit([3]int{2026, 6, 1}, 3, "active", "2026-06-02")
	var challengeID, wodID string
	if err := harness.pool.QueryRow(t.Context(), "SELECT w.challenge_id, w.id FROM wod_parts p JOIN wods w ON w.id = p.wod_id WHERE p.id = $1", parts[0]).Scan(&challengeID, &wodID); err != nil {
		t.Fatal(err)
	}
	grace, err := wods.Create(t.Context(), harness.user, challengeID, wod.Draft{Day: "2026-06-11", Description: new("Grace"), Parts: []wod.PartDraft{{Description: "30 reps", ScoreType: "reps"}}})
	if err != nil {
		t.Fatal(err)
	}
	seconds, reps, kg := 300, 30, 100.0
	record := func(day, hour int, scores ...activity.Score) (string, error) {
		recorded, err := harness.activities.Record(t.Context(), harness.user, nil, activity.Draft{SportCode: "crossfit", StartedAt: toronto(t, 2026, 6, day, hour), DurationSeconds: 3600, Scores: scores})
		return recorded.ID, err
	}
	mustRecord := func(day, hour int, scores ...activity.Score) string {
		t.Helper()
		id, err := record(day, hour, scores...)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	wantScores := func(activityID string, want int) {
		t.Helper()
		var got int
		if err := harness.pool.QueryRow(t.Context(), "SELECT count(*) FROM wod_scores WHERE activity_id = $1", activityID).Scan(&got); err != nil || got != want {
			t.Errorf("%d scores, %v, want %d", got, err, want)
		}
	}
	wantRefused := func(err error, want apperr.Code) {
		t.Helper()
		if !errors.Is(err, apperr.New(want, nil)) {
			t.Errorf("error %v, want %s", err, want)
		}
	}

	harness.clock.Set(toronto(t, 2026, 6, 3, 12))
	locked := mustRecord(2, 6, activity.Score{PartID: lockedParts[0], TimeSeconds: &seconds})
	harness.clock.Set(recordNow)
	wantRefused(harness.activities.Delete(t.Context(), harness.user, locked), apperr.CodeWeekLocked)
	wantScores(locked, 1)

	fran := []activity.Score{{PartID: parts[0], TimeSeconds: &seconds}, {PartID: parts[1], Load: &kg}}
	thirtyReps := activity.Score{PartID: grace.Parts[0].ID, Reps: &reps}
	changed := wod.Draft{Day: "2026-06-09", Description: new("Fran"), Parts: []wod.PartDraft{{ID: parts[0], Description: "21-15-9", ScoreType: "time"}, {ID: parts[1], Description: "Row", ScoreType: "calories"}}}
	first := mustRecord(9, 6, fran...)
	_, err = record(9, 8, thirtyReps)
	wantRefused(err, apperr.CodeWODDayAlreadyEntered)
	_, err = wods.Update(t.Context(), harness.user, challengeID, wodID, changed)
	wantRefused(err, apperr.CodeWODPartScored)
	wantRefused(harness.activities.Delete(t.Context(), harness.newUser("mate"), first), apperr.CodeActivityNotFound)
	wantScores(first, 2)

	if err := harness.activities.Delete(t.Context(), harness.user, first); err != nil {
		t.Fatal(err)
	}
	wantScores(first, 0)
	wantScores(locked, 1)
	second := mustRecord(9, 8, thirtyReps)
	again := mustRecord(10, 6, fran...)
	wantRefused(wods.Delete(t.Context(), harness.user, challengeID, grace.ID), apperr.CodeWODScored)
	if err := harness.activities.Delete(t.Context(), harness.user, second); err != nil {
		t.Fatal(err)
	}
	if err := wods.Delete(t.Context(), harness.user, challengeID, grace.ID); err != nil {
		t.Errorf("a WOD without score left: %v, want it deleted", err)
	}
	if err := harness.activities.Delete(t.Context(), harness.user, again); err != nil {
		t.Fatal(err)
	}
	if _, err := wods.Update(t.Context(), harness.user, challengeID, wodID, changed); err != nil {
		t.Errorf("a part without score left: %v, want it changed", err)
	}
}

// The scores of an activity an admin deletes go with it, in a locked week too,
// and stay in its journal line (README §2.12); a preview deletes none.
func TestAdminDeleteActivityScores(t *testing.T) {
	harness := newRecording(t)
	corrections := wire(harness.gdb, harness.clock, slog.New(slog.DiscardHandler), deletedAtAuth0{}, 24*time.Hour, buildinfo.Get()).activityCorrections
	parts := harness.crossFit([3]int{2026, 6, 1}, 3, "active", "2026-06-09")
	lockedParts := harness.crossFit([3]int{2026, 6, 1}, 3, "active", "2026-06-02")
	deletedParts := harness.crossFit([3]int{2026, 6, 1}, 3, "active", "2026-06-09")
	if _, err := harness.pool.Exec(t.Context(), `INSERT INTO categories (challenge_id, type, position)
		SELECT id, type, position FROM challenges, (VALUES ('attendance', 6), ('wod', 7)) AS c (type, position)`); err != nil {
		t.Fatal(err)
	}
	seconds, kg := 300, 100.5
	record := func(day, hour int, scores ...activity.Score) (string, error) {
		recorded, err := harness.activities.Record(t.Context(), harness.user, nil, activity.Draft{SportCode: "crossfit", StartedAt: toronto(t, 2026, 6, day, hour), DurationSeconds: 3600, Scores: scores})
		return recorded.ID, err
	}
	fran := []activity.Score{{PartID: parts[0], Rx: true, TimeSeconds: &seconds}, {PartID: parts[1], Load: &kg}}
	open, err := record(9, 6, append(fran, activity.Score{PartID: deletedParts[0], TimeSeconds: &seconds})...)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := harness.pool.Exec(t.Context(), `UPDATE challenges SET deleted_at = now()
		WHERE id = (SELECT w.challenge_id FROM wod_parts p JOIN wods w ON w.id = p.wod_id WHERE p.id = $1)`, deletedParts[0]); err != nil {
		t.Fatal(err)
	}
	harness.clock.Set(toronto(t, 2026, 6, 3, 12))
	locked, err := record(2, 6, activity.Score{PartID: lockedParts[0], TimeSeconds: &seconds})
	if err != nil {
		t.Fatal(err)
	}
	harness.clock.Set(recordNow)
	actor := auth.Actor{ID: harness.newUser("admin"), Admin: true}
	for _, tt := range []struct {
		name, id   string
		dryRun     bool
		wantScores int
	}{
		{"a preview", locked, true, 1},
		{"in a locked week", locked, false, 0},
		{"in an open week", open, false, 0},
	} {
		previews, err := corrections.Delete(t.Context(), actor, tt.id, "Séance en double", tt.dryRun)
		var scores int
		if scanErr := harness.pool.QueryRow(t.Context(), "SELECT count(*) FROM wod_scores WHERE activity_id = $1", tt.id).Scan(&scores); scanErr != nil {
			t.Fatal(scanErr)
		}
		if err != nil || len(previews) != 2 || scores != tt.wantScores {
			t.Errorf("%s: %d challenges judged again, %v, %d scores left, want 2 and %d", tt.name, len(previews), err, scores, tt.wantScores)
		}
	}
	var journaled string
	if err := harness.pool.QueryRow(t.Context(), `SELECT string_agg(concat_ws(' ', score->>'rx', score->>'time_seconds', score->>'load_grams'), ', '
			ORDER BY array_position($2::text[], score->>'part_id'))
		FROM admin_actions, jsonb_array_elements(old_value->'scores') AS score
		WHERE target_id = $1`, open, []string{parts[0], parts[1], deletedParts[0]}).Scan(&journaled); err != nil || journaled != "true 300, false 100500, false 300" {
		t.Errorf("scores in the journal line: %q, %v, want the three, that of a deleted challenge included", journaled, err)
	}
	if _, err := record(10, 6, fran...); err != nil {
		t.Errorf("the same WOD entered again: %v", err)
	}
}

// An admin records and corrects the scores of an activity in a locked week,
// with the rules of an entry (README §2.12): the former ones and the new ones
// go to the journal, those of a deleted challenge stay; a refusal or a preview
// changes nothing.
func TestAdminCorrectsScores(t *testing.T) {
	harness := newRecording(t)
	corrections := wire(harness.gdb, harness.clock, slog.New(slog.DiscardHandler), deletedAtAuth0{}, 24*time.Hour, buildinfo.Get()).activityCorrections
	parts := harness.crossFit([3]int{2026, 6, 1}, 3, "active", "2026-06-02")
	deleted := harness.crossFit([3]int{2026, 6, 1}, 3, "active", "2026-06-02")
	foreign := harness.crossFit([3]int{2026, 6, 1}, 3, "active", "2026-06-02")
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := harness.pool.Exec(t.Context(), sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	const challengeOfPart = "(SELECT w.challenge_id FROM wod_parts p JOIN wods w ON w.id = p.wod_id WHERE p.id = $1)"
	exec("DELETE FROM participants WHERE challenge_id = "+challengeOfPart, foreign[0])
	exec(`INSERT INTO categories (challenge_id, type, position) SELECT id, type, position FROM challenges, (VALUES ('attendance', 6), ('wod', 7)) AS c (type, position)`)
	var nextPart string // of the WOD of the next day, in the challenge of parts
	if err := harness.pool.QueryRow(t.Context(), `WITH w AS (INSERT INTO wods (challenge_id, day, description, created_by)
		SELECT id, '2026-06-03', 'Grace', created_by FROM challenges WHERE id = `+challengeOfPart+` RETURNING id)
		INSERT INTO wod_parts (wod_id, position, description, score_type) SELECT id, 1, '30 reps', 'reps' FROM w RETURNING id`, parts[0]).Scan(&nextPart); err != nil {
		t.Fatal(err)
	}
	seconds, faster, reps := 300, 250, 30
	draft := func(day, hour int, scores ...activity.Score) activity.Draft {
		return activity.Draft{SportCode: "crossfit", StartedAt: toronto(t, 2026, 6, day, hour), DurationSeconds: 3600, Scores: scores}
	}
	timed := func(partID string, value *int) activity.Score {
		return activity.Score{PartID: partID, TimeSeconds: value}
	}
	actor := auth.Actor{ID: harness.newUser("admin"), Admin: true}
	// Week 1 locked on 2026-06-08; now is 2026-06-11.
	for _, entry := range []activity.Draft{draft(2, 6, timed(parts[0], &seconds), timed(deleted[0], &seconds)), draft(3, 6, activity.Score{PartID: nextPart, Reps: &reps})} {
		key := entry.StartedAt.String()
		if _, err := corrections.Record(t.Context(), actor, harness.user, &key, entry, "Oubli du participant", false); err != nil {
			t.Fatal(err)
		}
		// Sent again with its key, whatever the scores: nothing is written.
		entry.Scores = []activity.Score{timed(parts[0], &faster)}
		if previews, err := corrections.Record(t.Context(), actor, harness.user, &key, entry, "Oubli du participant", false); err != nil || len(previews) != 0 {
			t.Errorf("sent again: Record() = %d challenges judged again, %v, want none", len(previews), err)
		}
	}
	var corrected string
	if err := harness.pool.QueryRow(t.Context(), "SELECT activity_id FROM wod_scores WHERE wod_part_id = $1", parts[0]).Scan(&corrected); err != nil {
		t.Fatal(err)
	}
	exec("UPDATE challenges SET deleted_at = now() WHERE id = "+challengeOfPart, deleted[0])
	for index, tt := range []struct {
		name    string
		draft   activity.Draft
		dryRun  bool
		want    apperr.Code // "" when changed
		stored  string      // the times of the activity
		journal string      // those of its last journal line, before > after
	}{
		{"a preview", draft(2, 6), true, "", "300 300", "> 300 300"},
		{"a part of a deleted challenge", draft(2, 6, timed(deleted[0], &faster)), false, apperr.CodeWODPartUnavailable, "300 300", "> 300 300"},
		{"a part of a challenge never joined", draft(2, 6, timed(foreign[0], &faster)), false, apperr.CodeWODPartUnavailable, "300 300", "> 300 300"},
		{"a WOD of another week", draft(9, 6, timed(parts[0], &seconds)), false, apperr.CodeWODOtherWeek, "300 300", "> 300 300"},
		{"a part scored on another activity", draft(2, 6, activity.Score{PartID: nextPart, Reps: &reps}), false, apperr.CodeScoreAlreadyEntered, "300 300", "> 300 300"},
		{"moved onto a day with a WOD", draft(3, 8, timed(parts[0], &seconds)), false, apperr.CodeWODDayAlreadyEntered, "300 300", "> 300 300"},
		{"corrected", draft(2, 6, timed(parts[0], &faster)), false, "", "250 300", "300 300 > 250 300"},
		{"left out: removed", draft(2, 6), false, "", "300", "250 300 > 300"},
	} {
		harness.clock.Set(recordNow.Add(time.Duration(index+1) * time.Minute)) // orders the journal
		previews, err := corrections.Update(t.Context(), actor, corrected, tt.draft, "Score mal saisi", tt.dryRun)
		if tt.want != "" && !errors.Is(err, apperr.New(tt.want, nil)) || tt.want == "" && (err != nil || len(previews) != 1) {
			t.Errorf("%s: Update() = %d challenges judged again, %v, want %q", tt.name, len(previews), err, tt.want)
		}
		var stored, journal string
		if err := harness.pool.QueryRow(t.Context(), `SELECT (SELECT string_agg(time_seconds::text, ' ' ORDER BY time_seconds) FROM wod_scores WHERE activity_id = $1),
			(SELECT concat_ws(' ', (SELECT string_agg(score->>'time_seconds', ' ' ORDER BY score->>'time_seconds') FROM jsonb_array_elements(old_value->'scores') AS score), '>',
				(SELECT string_agg(score->>'time_seconds', ' ' ORDER BY score->>'time_seconds') FROM jsonb_array_elements(new_value->'scores') AS score))
			FROM admin_actions WHERE target_id = $1 ORDER BY created_at DESC, id DESC LIMIT 1)`, corrected).Scan(&stored, &journal); err != nil || stored != tt.stored || journal != tt.journal {
			t.Errorf("%s: stored %q, journal %q, %v, want %q and %q", tt.name, stored, journal, err, tt.stored, tt.journal)
		}
	}
	// Left after the lock of week 1, its scores still count: they are corrected;
	// left before, they do not.
	for _, tt := range []struct {
		name   string
		leftAt time.Time
		want   apperr.Code
		added  apperr.Code // the same part on an activity added: judged, then entered before
	}{
		{"left after the lock", toronto(t, 2026, 6, 9, 12), "", apperr.CodeScoreAlreadyEntered},
		{"left before the lock", toronto(t, 2026, 6, 5, 12), apperr.CodeWODPartUnavailable, apperr.CodeWODPartUnavailable},
	} {
		exec("UPDATE participants SET status = 'abandoned', abandoned_at = $2 WHERE challenge_id = "+challengeOfPart, parts[0], tt.leftAt)
		_, err := corrections.Update(t.Context(), actor, corrected, draft(2, 6, timed(parts[0], &faster)), "Score mal saisi", false)
		if tt.want == "" && err != nil || tt.want != "" && !errors.Is(err, apperr.New(tt.want, nil)) {
			t.Errorf("%s: Update() = %v, want %q", tt.name, err, tt.want)
		}
		// Removed above, entered again by the first one, kept by the refusal.
		var entered int
		if err := harness.pool.QueryRow(t.Context(), "SELECT count(*) FROM wod_scores WHERE wod_part_id = $1 AND time_seconds = $2", parts[0], faster).Scan(&entered); err != nil || entered != 1 {
			t.Errorf("%s: %d scores stored, %v, want 1", tt.name, entered, err)
		}
		if _, err := corrections.Record(t.Context(), actor, harness.user, nil, draft(4, 6, timed(parts[0], &faster)), "Oubli du participant", false); !errors.Is(err, apperr.New(tt.added, nil)) {
			t.Errorf("%s: Record() = %v, want %q", tt.name, err, tt.added)
		}
	}
}

// An admin corrects a score through the route, in a locked week; left out, it
// is removed. Without the permission, 404 not_found and nothing changes.
func TestAdminCorrectsScoreByRoute(t *testing.T) {
	harness := newRecording(t)
	services := wire(harness.gdb, harness.clock, slog.New(slog.DiscardHandler), deletedAtAuth0{}, 24*time.Hour, buildinfo.Get())
	parts := harness.crossFit([3]int{2026, 6, 1}, 3, "active", "2026-06-02")
	if _, err := harness.pool.Exec(t.Context(), `INSERT INTO categories (challenge_id, type, position)
		SELECT id, type, position FROM challenges, (VALUES ('attendance', 6), ('wod', 7)) AS c (type, position)`); err != nil {
		t.Fatal(err)
	}
	harness.clock.Set(toronto(t, 2026, 6, 3, 12))
	seconds := 300
	recorded, err := harness.activities.Record(t.Context(), harness.user, nil, activity.Draft{
		SportCode: "crossfit", StartedAt: toronto(t, 2026, 6, 2, 6), DurationSeconds: 3600, Scores: []activity.Score{{PartID: parts[0], TimeSeconds: &seconds}},
	})
	if err != nil {
		t.Fatal(err)
	}
	harness.clock.Set(recordNow) // week 1 locked on 2026-06-08
	adminID := harness.newUser("admin")
	handlers := testHandlers()
	handlers.adminHandler = admin.NewHandler(services.admin, services.challengeCorrections, services.memberCorrections, services.activityCorrections, services.accountCorrections, services.wodCorrections)
	options := routerOptions{allowedOrigins: []string{webOrigin}, ipLimiter: testLimiter(1000), userLimiter: testLimiter(1000)}
	resolve := func(context.Context, auth.Claims, string) (string, error) { return adminID, nil }
	corrected := `, "scores": [{"part_id": "` + parts[0] + `", "rx": true, "time_seconds": 250}]`
	for _, tt := range []struct {
		name, scores string
		verifier     auth.TokenVerifier
		status       int
		code, want   string
	}{
		{"without the permission", corrected, acceptingVerifier{}, http.StatusNotFound, "not_found", "300 false"},
		{"corrected", corrected, adminVerifier{}, http.StatusOK, "", "250 true"},
		{"left out", "", adminVerifier{}, http.StatusOK, "", ""},
	} {
		router := newTestRouterWith(t, options, handlers, tt.verifier, resolve)
		request := httptest.NewRequest(http.MethodPatch, "/api/v1/admin/activities/"+recorded.ID, strings.NewReader(
			`{"sport_code": "crossfit", "started_at": "2026-06-02T10:00:00Z", "duration_seconds": 3600, "reason": "Score mal saisi"`+tt.scores+`}`))
		request.Header.Set("Authorization", "Bearer some.access.token")
		request.Header.Set("Content-Type", "application/json")
		status, code := serve(t, router, request)
		var stored string
		if err := harness.pool.QueryRow(t.Context(), "SELECT COALESCE(string_agg(time_seconds || ' ' || rx, ', '), '') FROM wod_scores WHERE activity_id = $1", recorded.ID).Scan(&stored); err != nil || status != tt.status || code != tt.code || stored != tt.want {
			t.Errorf("%s: got %d %q, stored %q, %v; want %d %q and %q", tt.name, status, code, stored, err, tt.status, tt.code, tt.want)
		}
	}
}

// The lists read the scores of an activity (README §2.5, Q14): all of them
// in my activities and for an admin, those of a deleted challenge left out;
// those of the WODs of the challenge only in its lists.
func TestReadScores(t *testing.T) {
	r := newRecording(t)
	first := r.crossFit([3]int{2026, 6, 1}, 3, "active", "2026-06-09")
	second := r.crossFit([3]int{2026, 6, 8}, 2, "active", "2026-06-10")
	deleted := r.crossFit([3]int{2026, 6, 1}, 3, "active", "2026-06-10")
	seconds, capReps, kg, lbs, meters := 300, 92, 100.5, 102.75, 1.25
	var height string // a third part, for height or distance, kept in cm
	if err := r.pool.QueryRow(t.Context(), "INSERT INTO wod_parts (wod_id, position, description, score_type) SELECT wod_id, 3, 'Box jump', 'height_distance' FROM wod_parts WHERE id = $1 RETURNING id", first[0]).Scan(&height); err != nil {
		t.Fatal(err)
	}
	if _, err := r.pool.Exec(t.Context(), "UPDATE wod_parts SET load_unit = 'lbs' WHERE id = $1", second[1]); err != nil {
		t.Fatal(err)
	}
	// The WOD of first has a title, that of second none.
	if _, err := r.pool.Exec(t.Context(), "UPDATE wods SET title = 'Fran' WHERE id = (SELECT wod_id FROM wod_parts WHERE id = $1)", first[0]); err != nil {
		t.Fatal(err)
	}
	rec, err := r.activities.Record(t.Context(), r.user, nil, activity.Draft{SportCode: "crossfit", StartedAt: toronto(t, 2026, 6, 10, 6), DurationSeconds: 3600, Scores: []activity.Score{
		{PartID: second[0], Reps: &capReps}, {PartID: second[1], Load: &lbs}, {PartID: first[1], Load: &kg}, {PartID: first[0], Rx: true, TimeSeconds: &seconds}, {PartID: deleted[0], TimeSeconds: &seconds}, {PartID: height, Rx: true, HeightDistance: &meters},
	}})
	if err != nil {
		t.Fatal(err)
	}
	challengeOf := func(part string) (id string) {
		if err := r.pool.QueryRow(t.Context(), "SELECT w.challenge_id FROM wod_parts p JOIN wods w ON w.id = p.wod_id WHERE p.id = $1", part).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	if _, err := r.pool.Exec(t.Context(), "UPDATE challenges SET deleted_at = now() WHERE id = $1", challengeOf(deleted[0])); err != nil {
		t.Fatal(err)
	}
	parts := func(scores []activity.WODScore) []string {
		out := make([]string, len(scores))
		for i, s := range scores {
			out[i] = s.PartID
		}
		return out
	}
	mine, err := r.activities.Mine(t.Context(), r.user, activity.Filter{}, 20, nil)
	if err != nil || len(mine.Items) != 1 || !slices.Equal(parts(mine.Items[0].Scores), []string{first[0], first[1], height, second[0], second[1]}) {
		t.Fatalf("Mine() = %+v, %v, want the parts of both challenges, by WOD day then position", mine, err)
	}
	if got := mine.Items[0].Scores[1]; got.ActivityID != rec.ID || got.Load == nil || *got.Load != kg || got.Day.Format(time.DateOnly) != "2026-06-09" || got.Rx {
		t.Errorf("load score %+v, want %v kg, Scaled, of the WOD of 2026-06-09", got, kg)
	}
	if got := mine.Items[0].Scores[2]; got.HeightDistance == nil || *got.HeightDistance != meters || !got.Rx || got.Load != nil {
		t.Errorf("height score %+v, want %v m, Rx", got, meters)
	}
	if got := mine.Items[0].Scores[4].Load; got == nil || *got != lbs {
		t.Errorf("load %v, want %v lbs back from grams", got, lbs)
	}
	described := make([]string, len(mine.Items[0].Scores))
	for index, score := range mine.Items[0].Scores {
		title, unit := "untitled", "no unit"
		if score.WODTitle != nil {
			title = *score.WODTitle
		}
		if score.LoadUnit != nil {
			unit = *score.LoadUnit
		}
		described[index] = fmt.Sprintf("%s %d %s %s", title, score.PartPosition, score.ScoreType, unit)
	}
	if want := []string{"Fran 1 time no unit", "Fran 2 load kg", "Fran 3 height_distance no unit", "untitled 1 time no unit", "untitled 2 load lbs"}; !slices.Equal(described, want) {
		t.Errorf("scores of %q, want %q", described, want)
	}
	// Stopped at the time cap: reps in a part for time.
	if got := mine.Items[0].Scores[3]; got.TimeSeconds != nil || got.Reps == nil || *got.Reps != capReps {
		t.Errorf("score at the cap %+v, want %d reps and no time", got, capReps)
	}
	// An admin reads them as their author does, that of a deleted challenge left out.
	adminReads := wire(r.gdb, r.clock, slog.New(slog.DiscardHandler), deletedAtAuth0{}, 24*time.Hour, buildinfo.Get()).admin
	if page, err := adminReads.UserActivities(t.Context(), auth.Actor{ID: r.newUser("admin"), Admin: true}, r.user, 20, ""); err != nil || len(page.Items) != 1 || !slices.Equal(parts(page.Items[0].Scores), parts(mine.Items[0].Scores)) {
		t.Errorf("UserActivities() = %+v, %v, want the scores of Mine()", page, err)
	}
	ofFirst, err := r.activities.OfParticipant(t.Context(), auth.Actor{ID: r.user}, challengeOf(first[0]), r.user, 20, nil)
	if err != nil || len(ofFirst.Items) != 1 || !slices.Equal(parts(ofFirst.Items[0].Scores), []string{first[0], first[1], height}) {
		t.Errorf("OfParticipant(first) = %+v, %v, want its parts only", ofFirst, err)
	}
	// Another member scored the same part later that day: each keeps theirs.
	mate := r.newUser("mate")
	r.join(challengeOf(second[0]), mate, "active")
	if _, err := r.activities.Record(t.Context(), mate, nil, activity.Draft{SportCode: "crossfit", StartedAt: toronto(t, 2026, 6, 10, 8), DurationSeconds: 3600, Scores: []activity.Score{{PartID: second[0], TimeSeconds: &seconds}}}); err != nil {
		t.Fatal(err)
	}
	ofSecond, err := r.activities.OfChallenge(t.Context(), auth.Actor{ID: r.user}, challengeOf(second[0]), 20, nil)
	if err != nil || len(ofSecond.Items) != 2 || ofSecond.Items[0].UserID != mate || !slices.Equal(parts(ofSecond.Items[0].Scores), []string{second[0]}) ||
		!slices.Equal(parts(ofSecond.Items[1].Scores), []string{second[0], second[1]}) {
		t.Errorf("OfChallenge(second) = %+v, %v, want the part of the mate, then both parts of the user", ofSecond, err)
	}
	// Someone who never joined reads no score: the scope refuses first.
	if _, err := r.activities.OfChallenge(t.Context(), auth.Actor{ID: r.newUser("outsider")}, challengeOf(second[0]), 20, nil); err == nil {
		t.Error("OfChallenge(second) by an outsider: no error, want a refusal")
	}
}
