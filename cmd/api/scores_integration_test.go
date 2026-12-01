//go:build integration

package main

import (
	"errors"
	"testing"

	"github.com/damchi/sport-challenge-api/internal/activity"
	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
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
