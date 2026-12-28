//go:build integration

package activity

import (
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"
)

// insert stores an activity of userID started at startedAt, deleted when
// deleted, and returns its id.
func (f fixture) insert(userID string, startedAt time.Time, deleted bool) string {
	f.t.Helper()
	var deletedAt *time.Time
	if deleted {
		deletedAt = &recordNow
	}
	var id string
	if err := f.pool.QueryRow(f.t.Context(), `INSERT INTO activities (user_id, sport_code, started_at, duration_seconds, deleted_at)
		VALUES ($1, 'yoga', $2, 3600, $3) RETURNING id`, userID, startedAt, deletedAt).Scan(&id); err != nil {
		f.t.Fatal(err)
	}
	return id
}

func ids(as []Activity) []string {
	out := make([]string, 0, len(as))
	for _, a := range as {
		out = append(out, a.ID)
	}
	return out
}

func TestListFiltersAndOrders(t *testing.T) {
	f := setupRecord(t)
	var other string
	if err := f.pool.QueryRow(t.Context(), "INSERT INTO users (auth_subject, pseudo) VALUES ('email|other', 'other') RETURNING id").Scan(&other); err != nil {
		t.Fatal(err)
	}
	from, to := toronto(t, 2026, 6, 1, 0), toronto(t, 2026, 6, 8, 0)
	first := f.insert(f.user, from, false) // at the start: in
	middle := f.insert(f.user, toronto(t, 2026, 6, 3, 7), false)
	f.insert(f.user, toronto(t, 2026, 6, 4, 7), true) // deleted
	f.insert(f.user, to, false)                       // at the end: out
	f.insert(f.user, from.Add(-time.Second), false)   // before: out
	f.insert(other, toronto(t, 2026, 6, 3, 7), false) // someone else
	repo := NewRepository(f.gdb)

	got, err := repo.List(t.Context(), ListQuery{UserIDs: []string{f.user}, From: &from, To: &to, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(ids(got), []string{middle, first}) {
		t.Fatalf("List() = %v, want [%s %s], most recent first", ids(got), middle, first)
	}
	if a := got[0]; a.UserID != f.user || a.SportCode != "yoga" || a.DurationSeconds != 3600 || a.Source != SourceManual || !a.StartedAt.Equal(toronto(t, 2026, 6, 3, 7)) {
		t.Fatalf("first activity %+v, want the row as stored", a)
	}

	all, err := repo.List(t.Context(), ListQuery{UserIDs: []string{f.user}, Limit: 10})
	if err != nil || len(all) != 4 {
		t.Fatalf("List() without a period = %v, %v, want the 4 not deleted", ids(all), err)
	}
}

func TestGetLeavesOutDeleted(t *testing.T) {
	f := setupRecord(t)
	start := toronto(t, 2026, 6, 3, 7)
	kept, deleted := f.insert(f.user, start, false), f.insert(f.user, start, true)
	repo := NewRepository(f.gdb)

	if got, err := repo.Get(t.Context(), kept); err != nil || got.ID != kept || got.UserID != f.user {
		t.Fatalf("Get() = %+v, %v, want %s of its author", got, err, kept)
	}
	if _, err := repo.Get(t.Context(), deleted); !errors.Is(err, errActivityNotFound) {
		t.Fatalf("Get() of a deleted activity: error = %v, want errActivityNotFound", err)
	}
}

// TestListPages walks every page, activities started at the same instant
// included: each one comes once, ordered by id among equals.
func TestListPages(t *testing.T) {
	f := setupRecord(t)
	same := toronto(t, 2026, 6, 3, 7)
	for range 3 {
		f.insert(f.user, same, false)
	}
	f.insert(f.user, toronto(t, 2026, 6, 4, 7), false)
	f.insert(f.user, toronto(t, 2026, 6, 2, 7), false)
	repo := NewRepository(f.gdb)

	want, err := repo.List(t.Context(), ListQuery{UserIDs: []string{f.user}, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	var walked []string
	var after *Position
	for range 10 {
		page, err := repo.List(t.Context(), ListQuery{UserIDs: []string{f.user}, Limit: 2, After: after})
		if err != nil {
			t.Fatal(err)
		}
		if len(page) == 0 {
			break
		}
		walked = append(walked, ids(page)...)
		last := page[len(page)-1]
		after = &Position{StartedAt: last.StartedAt, ID: last.ID}
	}
	if !slices.Equal(walked, ids(want)) {
		t.Fatalf("pages %v, want %v", walked, ids(want))
	}
	for i := 1; i < len(want); i++ {
		prev, cur := want[i-1], want[i]
		if cur.StartedAt.After(prev.StartedAt) || (cur.StartedAt.Equal(prev.StartedAt) && cur.ID > prev.ID) {
			t.Fatalf("order %v, want most recent first, then id descending", ids(want))
		}
	}
}

// TestResultsFilters reads the results of an activity carried for the WODs
// of three challenges, one deleted: those of one challenge when asked, all
// the others otherwise, never those of the deleted one.
func TestResultsFilters(t *testing.T) {
	f := setupRecord(t)
	activityID := f.insert(f.user, toronto(t, 2026, 6, 3, 7), false)
	wodOf := func(deleted bool) string {
		var challengeID, wodID string
		if err := f.pool.QueryRow(t.Context(), `INSERT INTO challenges (title, visibility, timezone, starts_at, ends_at, created_by, deleted_at)
			VALUES ('C', 'public', 'America/Toronto', $1, $2, $3, CASE WHEN $4 THEN now() END) RETURNING id`,
			toronto(t, 2026, 6, 1, 0), toronto(t, 2026, 6, 15, 0), f.user, deleted).Scan(&challengeID); err != nil {
			t.Fatal(err)
		}
		if err := f.pool.QueryRow(t.Context(), `INSERT INTO wods (challenge_id, day, created_by, format, time_cap_seconds, parts)
			VALUES ($1, '2026-06-03', $2, 'for_time', 600, '[]') RETURNING id`, challengeID, f.user).Scan(&wodID); err != nil {
			t.Fatal(err)
		}
		if _, err := f.pool.Exec(t.Context(), `INSERT INTO wod_results (activity_id, user_id, wod_id, time_seconds, rx)
			VALUES ($1, $2, $3, 300, true)`, activityID, f.user, wodID); err != nil {
			t.Fatal(err)
		}
		return challengeID
	}
	first, second := wodOf(false), wodOf(false)
	wodOf(true)
	repo := NewRepository(f.gdb)
	tests := []struct {
		name string
		of   *string
		want []string
	}{
		{name: "one challenge", of: &first, want: []string{first}},
		{name: "every challenge", want: []string{first, second}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := repo.Results(t.Context(), []string{activityID}, tt.of)
			if err != nil {
				t.Fatal(err)
			}
			challenges := make([]string, 0, len(got))
			for _, result := range got {
				challenges = append(challenges, result.ChallengeID)
			}
			slices.Sort(challenges)
			want := slices.Sorted(slices.Values(tt.want))
			if !slices.Equal(challenges, want) {
				t.Errorf("Results() challenges = %v, want %v", challenges, want)
			}
		})
	}
}

// TestResultsOfWOD reads, with each result, the duration and the unit of its
// WOD: the time given of an AMRAP or an EMOM, the unit of a Max, none for a
// For Time.
func TestResultsOfWOD(t *testing.T) {
	f := setupRecord(t)
	activityID := f.insert(f.user, toronto(t, 2026, 6, 3, 7), false)
	var challengeID string
	if err := f.pool.QueryRow(t.Context(), `INSERT INTO challenges (title, visibility, timezone, starts_at, ends_at, created_by)
		VALUES ('C', 'public', 'America/Toronto', $1, $2, $3) RETURNING id`,
		toronto(t, 2026, 6, 1, 0), toronto(t, 2026, 6, 15, 0), f.user).Scan(&challengeID); err != nil {
		t.Fatal(err)
	}
	type wodValues struct {
		duration *int
		unit     *string
	}
	want := map[string]wodValues{}
	for _, wod := range []struct {
		format, variant              string
		duration, time, rounds, reps *int
		unit                         *string
		maxValue                     *float64
	}{
		{format: "amrap", duration: new(900), rounds: new(5), reps: new(3)},
		{format: "emom", variant: "max_reps", duration: new(720), reps: new(40)},
		{format: "for_time", time: new(300)},
		{format: "max", unit: new("kg"), maxValue: new(112.5)},
		{format: "max", unit: new("cm"), duration: new(600), maxValue: new(60.0)}, // a time given (Q-Y)
	} {
		var wodID string
		if err := f.pool.QueryRow(t.Context(), `INSERT INTO wods (challenge_id, day, created_by, format, variant, duration_seconds, max_unit, parts)
			VALUES ($1, '2026-06-03', $2, $3, NULLIF($4, ''), $5, $6, '[]') RETURNING id`,
			challengeID, f.user, wod.format, wod.variant, wod.duration, wod.unit).Scan(&wodID); err != nil {
			t.Fatal(err)
		}
		// A Max has no Rx: rx is false (migration 000049).
		if _, err := f.pool.Exec(t.Context(), `INSERT INTO wod_results (activity_id, user_id, wod_id, rx, time_seconds, rounds, reps, max_value)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`, activityID, f.user, wodID, wod.maxValue == nil, wod.time, wod.rounds, wod.reps, wod.maxValue); err != nil {
			t.Fatal(err)
		}
		want[wodID] = wodValues{duration: wod.duration, unit: wod.unit}
	}
	got, err := NewRepository(f.gdb).Results(t.Context(), []string{activityID}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(want) {
		t.Fatalf("Results() = %d results, want %d", len(got), len(want))
	}
	for _, result := range got {
		if wantValues := want[result.WODID]; !reflect.DeepEqual(result.DurationSeconds, wantValues.duration) || !reflect.DeepEqual(result.MaxUnit, wantValues.unit) {
			t.Errorf("%s: duration %v and unit %v, want %v and %v", result.Format, result.DurationSeconds, result.MaxUnit, wantValues.duration, wantValues.unit)
		}
	}
}
