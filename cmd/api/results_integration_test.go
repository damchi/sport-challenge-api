//go:build integration

package main

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/damchi/sport-challenge-api/internal/activity"
	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/platform/auth"
)

// typedWOD is a WOD of a type and its single part.
type typedWOD struct{ wodID, partID string }

// forTime adds a For Time WOD on day to the challenge of part, with a single
// part for time, which module wod still scores, and returns their ids.
func (r recording) forTime(part, day string) typedWOD {
	r.t.Helper()
	var added typedWOD
	if err := r.pool.QueryRow(r.t.Context(), `WITH added AS (INSERT INTO wods (challenge_id, day, format, created_by)
		SELECT w.challenge_id, $2, 'for_time', w.created_by FROM wod_parts p JOIN wods w ON w.id = p.wod_id WHERE p.id = $1 RETURNING id)
		INSERT INTO wod_parts (wod_id, position, description, score_type) SELECT id, 1, '21-15-9', 'time' FROM added RETURNING wod_id, id`, part, day).Scan(&added.wodID, &added.partID); err != nil {
		r.t.Fatal(err)
	}
	return added
}

// The results of an activity follow the rules of its scores (README §2.5),
// under the lock of the activities of its author: one WOD a day, scores and
// results alike, and a WOD on a single activity, two records at the same
// time included.
func TestRecordResults(t *testing.T) {
	r := newRecording(t)
	anchor := r.crossFit([3]int{2026, 6, 1}, 3, "active", "2026-06-08")
	wods := map[int]typedWOD{} // the WOD of each day of june
	for day := 9; day <= 14; day++ {
		wods[day] = r.forTime(anchor[0], fmt.Sprintf("2026-06-%02d", day))
	}
	seconds := 300
	result := func(day int) []activity.Result {
		return []activity.Result{{WODID: wods[day].wodID, TimeSeconds: &seconds}}
	}
	scores := func(day int) []activity.Score {
		return []activity.Score{{PartID: wods[day].partID, TimeSeconds: &seconds}}
	}
	record := func(day, hour int, results []activity.Result, scores []activity.Score) func() error {
		return func() error {
			_, err := r.activities.Record(t.Context(), r.user, nil, activity.Draft{SportCode: "crossfit", StartedAt: toronto(t, 2026, 6, day, hour), DurationSeconds: 3600, Scores: scores, Results: results})
			return err
		}
	}
	recorded, err := r.activities.Record(t.Context(), r.user, nil, activity.Draft{
		SportCode: "crossfit", StartedAt: toronto(t, 2026, 6, 9, 6), DurationSeconds: 3600,
		Results: []activity.Result{{WODID: wods[9].wodID, Rx: true, TimeSeconds: &seconds}},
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
	refused := func(name string, err error, before int) {
		t.Helper()
		if !errors.Is(err, apperr.New(apperr.CodeWODDayAlreadyEntered, nil)) || r.count() != before {
			t.Errorf("%s: %v, %d activities, want wod_day_already_entered and %d", name, err, r.count(), before)
		}
	}
	before := r.count()
	refused("another WOD scored the day of a result", record(9, 8, nil, scores(10))(), before)
	refused("the result of another WOD the day of a result", record(9, 8, result(10), nil)(), before)
	if _, err := r.activities.Update(t.Context(), r.user, recorded.ID, activity.Draft{SportCode: "crossfit", StartedAt: toronto(t, 2026, 6, 9, 6), DurationSeconds: 3600, Results: result(10)}); err != nil {
		t.Errorf("its result replaced by that of another WOD: %v", err)
	}
	if err := r.activities.Delete(t.Context(), r.user, recorded.ID); err != nil {
		t.Fatal(err)
	}
	if err := record(9, 8, nil, scores(10))(); err != nil {
		t.Errorf("another WOD scored the day of a deleted result: %v", err)
	}
	// Scores accepted, then a result of another day: nothing written.
	before = r.count()
	refused("scores and a result of two days", record(10, 20, result(9), scores(14))(), before)
	var written int
	if err := r.pool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM wod_scores WHERE wod_part_id = $1)
		+ (SELECT count(*) FROM wod_results WHERE wod_id = $2)`, wods[14].partID, wods[9].wodID).Scan(&written); err != nil || written != 0 {
		t.Errorf("scores or result of a refused activity: %d, %v, want none", written, err)
	}
	for _, tt := range []struct {
		name          string
		first, second func() error
		code          apperr.Code
	}{
		{"two results of a WOD", record(10, 6, result(11), nil), record(10, 8, result(11), nil), apperr.CodeWODAlreadyEntered},
		{"a result and scores of a WOD", record(8, 6, result(12), nil), record(8, 8, nil, scores(12)), apperr.CodeWODAlreadyEntered},
		{"a result and another WOD scored the same day", record(11, 6, result(13), nil), record(11, 8, nil, scores(14)), apperr.CodeWODDayAlreadyEntered},
	} {
		got := r.recordTogether(tt.first, tt.second)
		if (got[0] == nil) == (got[1] == nil) || !errors.Is(errors.Join(got...), apperr.New(tt.code, nil)) {
			t.Errorf("%s at the same time: %v, want one passed and one %s", tt.name, got, tt.code)
		}
	}
}

// A WOD of a challenge where the activity does not count is refused as
// unavailable before its result is checked: a time over its cap or a WOD
// without a format tell nothing of it.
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
		untyped := r.crossFit([3]int{2026, 6, 1}, 3, tt.status, "2026-06-09")
		typed := r.forTime(untyped[0], "2026-06-10")
		var untypedID string
		if err := r.pool.QueryRow(t.Context(), `WITH capped AS (UPDATE wods SET time_cap_seconds = 600 WHERE id = $1 RETURNING challenge_id)
			UPDATE challenges SET deleted_at = CASE WHEN $2 THEN now() END WHERE id = (SELECT challenge_id FROM capped)
			RETURNING (SELECT wod_id FROM wod_parts WHERE id = $3)`, typed.wodID, tt.deleted, untyped[0]).Scan(&untypedID); err != nil {
			t.Fatal(err)
		}
		for _, result := range []activity.Result{{WODID: typed.wodID, TimeSeconds: &overCap}, {WODID: untypedID, TimeSeconds: &overCap}} {
			before := r.count()
			_, err := r.activities.Record(t.Context(), r.user, nil, activity.Draft{SportCode: "crossfit", StartedAt: toronto(t, 2026, 6, 10, 6), DurationSeconds: 3600, Results: []activity.Result{result}})
			if !errors.Is(err, apperr.New(apperr.CodeWODPartUnavailable, nil)) || r.count() != before {
				t.Errorf("%s, WOD %s: %v, %d activities, want wod_part_unavailable and %d", tt.name, result.WODID, err, r.count(), before)
			}
		}
	}
}

// The lists read the results of an activity as its scores (README §2.5):
// all of them in my activities, those of a deleted challenge left out; those
// of the WODs of the challenge only in the activities of a participant, with
// the title, day, format and way of counting of their WOD.
func TestReadResults(t *testing.T) {
	r := newRecording(t)
	first := r.forTime(r.crossFit([3]int{2026, 6, 1}, 3, "active", "2026-06-09")[0], "2026-06-10")
	second := r.forTime(r.crossFit([3]int{2026, 6, 8}, 2, "active", "2026-06-09")[0], "2026-06-10")
	deleted := r.forTime(r.crossFit([3]int{2026, 6, 1}, 3, "active", "2026-06-09")[0], "2026-06-10")
	seconds := 300
	results := []activity.Result{{WODID: second.wodID, TimeSeconds: &seconds}, {WODID: first.wodID, Rx: true, TimeSeconds: &seconds}, {WODID: deleted.wodID, TimeSeconds: &seconds}}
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
		got.Format != "for_time" || got.Scoring != "time" || !got.Rx || got.TimeSeconds == nil || *got.TimeSeconds != seconds {
		t.Errorf("result %+v, want Fran of 2026-06-10, for time, Rx in %d s", got, seconds)
	}
}
