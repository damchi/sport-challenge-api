//go:build integration

package main

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/damchi/sport-challenge-api/internal/activity"
	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/platform/auth"
)

// crossFit inserts a CrossFit challenge as challenge does, and on day its For
// Time WOD, without a time cap, of two parts: their ids.
func (r recording) crossFit(start [3]int, weeks int, status, day string) [2]string {
	r.t.Helper()
	challengeID := r.challenge(start, weeks, status, false)
	var parts [2]string
	if err := r.pool.QueryRow(r.t.Context(), `WITH c AS (UPDATE challenges SET reference_sport = 'crossfit' WHERE id = $1 RETURNING id, created_by),
		w AS (INSERT INTO wods (challenge_id, day, description, created_by, format) SELECT id, $2, 'Fran', created_by, 'for_time' FROM c RETURNING id),
		p AS (INSERT INTO wod_parts (wod_id, position, description)
			SELECT id, 1, '21-15-9' FROM w UNION ALL SELECT id, 2, 'Squat' FROM w RETURNING id, position)
		SELECT (SELECT id FROM p WHERE position = 1), (SELECT id FROM p WHERE position = 2)`, challengeID, day).Scan(&parts[0], &parts[1]); err != nil {
		r.t.Fatal(err)
	}
	return parts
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

// typedWOD is a WOD of a type and its single part.
type typedWOD struct{ wodID, partID string }

// forTime adds a For Time WOD on day to the challenge of part, with a single
// part, and returns their ids.
func (r recording) forTime(part, day string) typedWOD {
	r.t.Helper()
	var added typedWOD
	if err := r.pool.QueryRow(r.t.Context(), `WITH added AS (INSERT INTO wods (challenge_id, day, description, format, created_by)
		SELECT w.challenge_id, $2, '21-15-9', 'for_time', w.created_by FROM wod_parts p JOIN wods w ON w.id = p.wod_id WHERE p.id = $1 RETURNING id)
		INSERT INTO wod_parts (wod_id, position, description) SELECT id, 1, '21-15-9' FROM added RETURNING wod_id, id`, part, day).Scan(&added.wodID, &added.partID); err != nil {
		r.t.Fatal(err)
	}
	return added
}

// The results of an activity follow the rules of an entry (README §2.5),
// under the lock of the activities of its author: a session carries any WODs
// of its week (Q-S), each WOD on a single activity, two records at the same
// time included.
func TestRecordResults(t *testing.T) {
	r := newRecording(t)
	anchor := r.crossFit([3]int{2026, 6, 1}, 3, "active", "2026-06-08")
	wods := map[int]typedWOD{} // the WOD of each day of june
	for day := 9; day <= 14; day++ {
		wods[day] = r.forTime(anchor[0], fmt.Sprintf("2026-06-%02d", day))
	}
	seconds, prescribed := 300, true
	result := func(day int) []activity.Result {
		return []activity.Result{{WODID: wods[day].wodID, Rx: &prescribed, TimeSeconds: &seconds}}
	}
	record := func(day, hour int, results []activity.Result) func() error {
		return func() error {
			_, err := r.activities.Record(t.Context(), r.user, nil, activity.Draft{SportCode: "crossfit", StartedAt: toronto(t, 2026, 6, day, hour), DurationSeconds: 3600, Results: results})
			return err
		}
	}
	recorded, err := r.activities.Record(t.Context(), r.user, nil, activity.Draft{
		SportCode: "crossfit", StartedAt: toronto(t, 2026, 6, 9, 6), DurationSeconds: 3600,
		Results: []activity.Result{{WODID: wods[9].wodID, Rx: &prescribed, TimeSeconds: &seconds}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var (
		wodID                     string
		rx                        bool
		timeSeconds, rounds, reps *int
	)
	if err := r.pool.QueryRow(t.Context(), "SELECT wod_id, rx, time_seconds, rounds, reps FROM wod_results WHERE activity_id = $1", recorded.ID).Scan(&wodID, &rx, &timeSeconds, &rounds, &reps); err != nil ||
		wodID != wods[9].wodID || !rx || timeSeconds == nil || *timeSeconds != seconds || rounds != nil || reps != nil {
		t.Errorf("stored result: WOD %s, rx %t, time %v, rounds %v, reps %v, %v; want WOD %s, rx, %d s, no rounds nor reps",
			wodID, rx, timeSeconds, rounds, reps, err, wods[9].wodID, seconds)
	}
	// A second session of the day carries another WOD; a change adds one of
	// another day of the week (Q-S).
	if err := record(9, 8, result(10))(); err != nil {
		t.Errorf("the result of another WOD the day of a result: %v", err)
	}
	if _, err := r.activities.Update(t.Context(), r.user, recorded.ID, activity.Draft{SportCode: "crossfit", StartedAt: toronto(t, 2026, 6, 9, 6), DurationSeconds: 3600, Results: append(result(9), result(11)...)}); err != nil {
		t.Errorf("a WOD of another day added to its results: %v", err)
	}
	if err := r.activities.Delete(t.Context(), r.user, recorded.ID); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := r.pool.QueryRow(t.Context(), "SELECT count(*) FROM wod_results WHERE activity_id = $1", recorded.ID).Scan(&left); err != nil || left != 0 {
		t.Errorf("results of a deleted activity: %d, %v, want none", left, err)
	}
	// Two WODs of one day and one of another day on a session (Q-S).
	sameDay := r.forTime(anchor[0], "2026-06-12")
	twoDays := append(append(result(12), activity.Result{WODID: sameDay.wodID, Rx: &prescribed, TimeSeconds: &seconds}), result(9)...)
	if err := record(10, 20, twoDays)(); err != nil {
		t.Errorf("results of two WODs of a day and of another day: %v", err)
	}
	// A WOD already entered refuses the session: nothing written.
	before := r.count()
	if err := record(11, 10, append(result(14), result(12)...))(); !errors.Is(err, apperr.New(apperr.CodeWODAlreadyEntered, nil)) || r.count() != before {
		t.Errorf("a WOD already entered: %v, %d activities, want wod_already_entered and %d", err, r.count(), before)
	}
	var written int
	if err := r.pool.QueryRow(t.Context(), "SELECT count(*) FROM wod_results WHERE wod_id = $1", wods[14].wodID).Scan(&written); err != nil || written != 0 {
		t.Errorf("results of a refused activity: %d, %v, want none", written, err)
	}
	for _, tt := range []struct {
		name          string
		first, second func() error
		code          apperr.Code
	}{
		{"two results of a WOD", record(10, 6, result(11)), record(10, 8, result(11)), apperr.CodeWODAlreadyEntered},
	} {
		got := r.recordTogether(tt.first, tt.second)
		if (got[0] == nil) == (got[1] == nil) || !errors.Is(errors.Join(got...), apperr.New(tt.code, nil)) {
			t.Errorf("%s at the same time: %v, want one passed and one %s", tt.name, got, tt.code)
		}
	}
}

// A WOD of a challenge where the activity does not count is refused as
// unavailable before its result is checked: a time over its cap tells
// nothing of it, nor does one within the WOD without a cap.
func TestRecordResultsUnavailable(t *testing.T) {
	r := newRecording(t)
	overCap := 700
	for _, tt := range []struct {
		name, status string
		deleted      bool
	}{
		{name: "not a participant"},
		{name: "abandoned", status: "abandoned"},
		{name: "deleted challenge", status: "active", deleted: true},
	} {
		uncapped := r.crossFit([3]int{2026, 6, 1}, 3, tt.status, "2026-06-09")
		typed := r.forTime(uncapped[0], "2026-06-10")
		var uncappedID string
		if err := r.pool.QueryRow(t.Context(), `WITH capped AS (UPDATE wods SET time_cap_seconds = 600 WHERE id = $1 RETURNING challenge_id)
			UPDATE challenges SET deleted_at = CASE WHEN $2 THEN now() END WHERE id = (SELECT challenge_id FROM capped)
			RETURNING (SELECT wod_id FROM wod_parts WHERE id = $3)`, typed.wodID, tt.deleted, uncapped[0]).Scan(&uncappedID); err != nil {
			t.Fatal(err)
		}
		for _, result := range []activity.Result{{WODID: typed.wodID, TimeSeconds: &overCap}, {WODID: uncappedID, TimeSeconds: &overCap}} {
			before := r.count()
			_, err := r.activities.Record(t.Context(), r.user, nil, activity.Draft{SportCode: "crossfit", StartedAt: toronto(t, 2026, 6, 10, 6), DurationSeconds: 3600, Results: []activity.Result{result}})
			if !errors.Is(err, apperr.New(apperr.CodeWODPartUnavailable, nil)) || r.count() != before {
				t.Errorf("%s, WOD %s: %v, %d activities, want wod_part_unavailable and %d", tt.name, result.WODID, err, r.count(), before)
			}
		}
	}
}

// The lists read the results of an activity (README §2.5):
// all of them in my activities, those of a deleted challenge left out; those
// of the WODs of the challenge only in the activities of a participant, with
// the title, day, format and way of counting of their WOD.
func TestReadResults(t *testing.T) {
	r := newRecording(t)
	first := r.forTime(r.crossFit([3]int{2026, 6, 1}, 3, "active", "2026-06-09")[0], "2026-06-10")
	second := r.forTime(r.crossFit([3]int{2026, 6, 8}, 2, "active", "2026-06-09")[0], "2026-06-10")
	deleted := r.forTime(r.crossFit([3]int{2026, 6, 1}, 3, "active", "2026-06-09")[0], "2026-06-10")
	seconds, rx, scaled := 300, true, false
	results := []activity.Result{{WODID: second.wodID, Rx: &scaled, TimeSeconds: &seconds}, {WODID: first.wodID, Rx: &rx, TimeSeconds: &seconds}, {WODID: deleted.wodID, Rx: &scaled, TimeSeconds: &seconds}}
	if _, err := r.activities.Record(t.Context(), r.user, nil, activity.Draft{SportCode: "crossfit", StartedAt: toronto(t, 2026, 6, 10, 6), DurationSeconds: 3600, Results: results}); err != nil {
		t.Fatal(err)
	}
	var firstChallenge string
	if err := r.pool.QueryRow(t.Context(), `WITH removed AS (UPDATE challenges SET deleted_at = now() WHERE id = (SELECT challenge_id FROM wods WHERE id = $2))
		UPDATE wods SET title = 'Fran' WHERE id = $1 RETURNING challenge_id`, first.wodID, deleted.wodID).Scan(&firstChallenge); err != nil {
		t.Fatal(err)
	}
	wodIDs := func(results []activity.WODResult) []string {
		out := make([]string, len(results))
		for index, result := range results {
			out[index] = result.WODID
		}
		slices.Sort(out)
		return out
	}
	mine, err := r.activities.Mine(t.Context(), r.user, activity.Filter{}, 20, nil)
	if want := []string{first.wodID, second.wodID}; err != nil || len(mine.Items) != 1 || !slices.Equal(wodIDs(mine.Items[0].Results), slices.Sorted(slices.Values(want))) {
		t.Fatalf("Mine() = %+v, %v, want the results of both challenges, not that of the deleted one", mine, err)
	}
	ofFirst, err := r.activities.OfParticipant(t.Context(), auth.Actor{ID: r.user}, firstChallenge, r.user, 20, nil)
	if err != nil || len(ofFirst.Items) != 1 || len(ofFirst.Items[0].Results) != 1 {
		t.Fatalf("OfParticipant(first) = %+v, %v, want its result only", ofFirst, err)
	}
	if got := ofFirst.Items[0].Results[0]; got.WODID != first.wodID || got.WODTitle == nil || *got.WODTitle != "Fran" || got.Day.Format(time.DateOnly) != "2026-06-10" ||
		got.Format != "for_time" || got.Scoring != "time" || got.Rx == nil || !*got.Rx || got.TimeSeconds == nil || *got.TimeSeconds != seconds {
		t.Errorf("result %+v, want Fran of 2026-06-10, for time, Rx in %d s", got, seconds)
	}
}

// The result of a Max: its value, without Rx/Scaled (README §2.5, Q-O, Q-T),
// entered then read back with the time given of its WOD, which changes
// neither (Q-Y) (rx sent for a Max: internal/wod TestRecordResultsRace).
func TestMaxResult(t *testing.T) {
	r := newRecording(t)
	lift := r.forTime(r.crossFit([3]int{2026, 6, 1}, 3, "active", "2026-06-09")[0], "2026-06-10")
	if _, err := r.pool.Exec(t.Context(), `UPDATE wods SET format = 'max', max_unit = 'kg', time_cap_seconds = NULL, duration_seconds = 600 WHERE id = $1`, lift.wodID); err != nil {
		t.Fatal(err)
	}
	value := 102.5
	draft := activity.Draft{SportCode: "crossfit", StartedAt: toronto(t, 2026, 6, 10, 6), DurationSeconds: 3600, Results: []activity.Result{{WODID: lift.wodID, MaxValue: &value}}}
	if _, err := r.activities.Record(t.Context(), r.user, nil, draft); err != nil {
		t.Fatal(err)
	}
	mine, err := r.activities.Mine(t.Context(), r.user, activity.Filter{}, 20, nil)
	if err != nil || len(mine.Items) != 1 || len(mine.Items[0].Results) != 1 {
		t.Fatalf("Mine() = %+v, %v, want the result of the Max", mine, err)
	}
	if got := mine.Items[0].Results[0]; got.Scoring != "max" || got.Rx != nil || got.MaxValue == nil || *got.MaxValue != 102.5 || got.DurationSeconds == nil || *got.DurationSeconds != 600 {
		t.Errorf("result %+v, want a max of 102.5 without rx, of 10 min", got)
	}
}

// The times of the sets of a For Time with a start interval, a set not
// finished null, entered then read back with the activity (README §2.5,
// Q-AG).
func TestSetTimesResult(t *testing.T) {
	r := newRecording(t)
	sets := r.forTime(r.crossFit([3]int{2026, 6, 1}, 3, "active", "2026-06-09")[0], "2026-06-10")
	if _, err := r.pool.Exec(t.Context(), `UPDATE wods SET start_interval_seconds = 210,
		parts = '[{"rounds": 2, "exercises": [{"code": "burpee", "unit": "reps", "quantity": {"men": 10}}]}]' WHERE id = $1`, sets.wodID); err != nil {
		t.Fatal(err)
	}
	finished, rx := 180, true
	draft := activity.Draft{SportCode: "crossfit", StartedAt: toronto(t, 2026, 6, 10, 6), DurationSeconds: 3600, Results: []activity.Result{{WODID: sets.wodID, Rx: &rx, SetTimes: []*int{&finished, nil}}}}
	if _, err := r.activities.Record(t.Context(), r.user, nil, draft); err != nil {
		t.Fatal(err)
	}
	mine, err := r.activities.Mine(t.Context(), r.user, activity.Filter{}, 20, nil)
	if err != nil || len(mine.Items) != 1 || len(mine.Items[0].Results) != 1 {
		t.Fatalf("Mine() = %+v, %v, want the result of the sets", mine, err)
	}
	if got := mine.Items[0].Results[0]; got.Scoring != "set_times" || got.TimeSeconds != nil || !reflect.DeepEqual(got.SetTimes, []*int{&finished, nil}) {
		t.Errorf("result %+v, want set times of 180 s, then a set not finished", got)
	}
}
