//go:build integration

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/damchi/sport-challenge-api/internal/activity"
	"github.com/damchi/sport-challenge-api/internal/challenge"
	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/platform/auth"
	"github.com/damchi/sport-challenge-api/internal/platform/buildinfo"
)

// TestCreateChallengeWithWODs: a CrossFit challenge is created with its WODs,
// listed by day and, within a day, in the order given (README §2.1, Q-AA,
// Q-M); a refused WOD names its place, and nothing is written: no
// challenge, participation nor WOD.
func TestCreateChallengeWithWODs(t *testing.T) {
	r := newRecording(t) // at Thursday 2026-06-11
	svc := wire(r.gdb, r.clock, slog.New(slog.NewJSONHandler(io.Discard, nil)), deletedAtAuth0{}, 24*time.Hour, buildinfo.Get(), testSubjectKey)
	text := func(value string) *string { return &value }
	seconds := func(value int) *int { return &value }
	crossFit := func(wods ...challenge.WODDraft) challenge.Draft {
		return challenge.Draft{
			Title: "Box", Visibility: "private", Timezone: "America/Toronto", StartDate: "2026-06-15", Weeks: 2,
			ReferenceSport: text("crossfit"), WODs: wods,
		}
	}
	thrusters := []challenge.WODPart{{Exercises: []challenge.WODExercise{{Code: text("thruster"), Unit: "reps", Quantity: &challenge.WODQuantity{Men: 21}}}}}
	forTime := func(day, title string) challenge.WODDraft {
		return challenge.WODDraft{Day: day, Title: text(title), Format: "for_time", Parts: thrusters}
	}

	for _, tt := range []struct {
		name  string
		draft challenge.Draft
		want  string // the fields of validation_failed
	}{
		{"a wod refused, named by its place", crossFit(forTime("2026-06-15", "A"), challenge.WODDraft{Day: "2026-06-16", Title: text("B"), Format: "amrap", Parts: thrusters}), "wods.1.duration_seconds"},
		{"a wod without exercises (Q-AB)", crossFit(forTime("2026-06-15", "A"), challenge.WODDraft{Day: "2026-06-16", Format: "for_time"}), "wods.1.parts"},
		{"a past day", crossFit(forTime("2026-06-10", "A")), "wods.0.day"},
		{"a day after the challenge", crossFit(forTime("2026-06-29", "A")), "wods.0.day"},
		{"an unknown exercise, named by its place", crossFit(forTime("2026-06-15", "A"), challenge.WODDraft{Day: "2026-06-16", Title: text("B"), Format: "for_time", Parts: []challenge.WODPart{{Exercises: []challenge.WODExercise{
			{Code: text("burpee"), Unit: "reps", Quantity: &challenge.WODQuantity{Men: 10}},
		}}}}), "wods.1.parts.0.exercises.0.code"},
		{"wods of another sport", func() challenge.Draft {
			draft := crossFit(forTime("2026-06-15", "A"))
			draft.ReferenceSport = text("run")
			return draft
		}(), "wods"},
	} {
		_, err := svc.challenges.Create(t.Context(), r.user, tt.draft)
		if e, _ := errors.AsType[*apperr.Error](err); e == nil || e.Code != apperr.CodeValidationFailed || e.Params[apperr.FieldsParam] != tt.want {
			t.Errorf("%s: Create() = %v, want validation_failed on %s", tt.name, err, tt.want)
		}
		var stored string
		if err := r.pool.QueryRow(t.Context(), `SELECT concat_ws(' ', (SELECT count(*) FROM challenges), (SELECT count(*) FROM participants),
			(SELECT count(*) FROM wods))`).Scan(&stored); err != nil || stored != "0 0 0" {
			t.Errorf("%s: challenges, participations and WODs %s, %v, want none", tt.name, stored, err)
		}
	}

	squatWomen := 95.0
	created, err := svc.challenges.Create(t.Context(), r.user, crossFit(
		forTime("2026-06-16", "B"),
		forTime("2026-06-15", "A"),
		challenge.WODDraft{Day: "2026-06-16", Title: text("C"), Format: "amrap", DurationSeconds: seconds(600), Parts: []challenge.WODPart{{Exercises: []challenge.WODExercise{
			{Code: text("strict_pull_up"), Unit: "reps", Quantity: &challenge.WODQuantity{Men: 6}},
			{Name: text("Sled push"), Unit: "meters", Quantity: &challenge.WODQuantity{Men: 20, Women: seconds(15)}},
			{Code: text("back_squat"), Unit: "reps", Quantity: &challenge.WODQuantity{Men: 10}, Load: &challenge.WODMeasure{Men: 135, Women: &squatWomen, Unit: "lbs"}, Scaled: &challenge.WODScaledExercise{Name: text("Air squats")}},
			{Code: text("box_jump"), Unit: "reps", Quantity: &challenge.WODQuantity{Men: 15}, Height: &challenge.WODMeasure{Men: 30, Unit: "in"}, Scaled: &challenge.WODScaledExercise{Height: &challenge.WODMeasure{Men: 24, Unit: "in"}}},
		}}}},
	))
	if err != nil {
		t.Fatal(err)
	}
	listed, err := svc.wods.List(t.Context(), auth.Actor{ID: r.user}, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	var titles string
	for _, wod := range listed {
		titles += *wod.Title
	}
	if titles != "ABC" || listed[2].DurationSeconds == nil || *listed[2].DurationSeconds != 600 {
		t.Errorf("List() = %+v, want A on 2026-06-15, then B and C in the order given", listed)
	}
	// C keeps its exercises, in order, with their load, height and scaled version;
	// A and B have their thrusters.
	if parts := listed[2].Parts; len(parts) != 1 || *parts[0].Exercises[0].Code != "strict_pull_up" || *parts[0].Exercises[1].Name != "Sled push" ||
		*parts[0].Exercises[2].Load.Women != 95 || parts[0].Exercises[2].Load.Unit != "lbs" || *parts[0].Exercises[2].Scaled.Name != "Air squats" ||
		parts[0].Exercises[3].Height.Men != 30 || parts[0].Exercises[3].Scaled.Height.Men != 24 || len(listed[0].Parts) != 1 {
		t.Errorf("parts %+v, want those of C", listed[2].Parts)
	}
	var byCreator int
	if err := r.pool.QueryRow(t.Context(), `SELECT count(*) FROM wods WHERE created_by = $1`, r.user).Scan(&byCreator); err != nil || byCreator != 3 {
		t.Errorf("%d WODs by the creator, %v, want 3", byCreator, err)
	}
}

// TestCreateChallengeWithWODsBounds: the first day of the challenge, today,
// and its last day are accepted, the day after the last is refused, and 50
// WODs of a day keep the order given (README §2.1, Q-AA, Q-M).
func TestCreateChallengeWithWODsBounds(t *testing.T) {
	r := newRecording(t) // at Thursday 2026-06-11
	svc := wire(r.gdb, r.clock, slog.New(slog.NewJSONHandler(io.Discard, nil)), deletedAtAuth0{}, 24*time.Hour, buildinfo.Get(), testSubjectKey)
	crossFit := func(wods []challenge.WODDraft) challenge.Draft {
		crossfit := "crossfit"
		return challenge.Draft{
			Title: "Box", Visibility: "private", Timezone: "America/Toronto", StartDate: "2026-06-11", Weeks: 2,
			ReferenceSport: &crossfit, WODs: wods,
		}
	}
	thruster := "thruster"
	forTime := func(day string, title string) challenge.WODDraft {
		return challenge.WODDraft{Day: day, Title: &title, Format: "for_time", Parts: []challenge.WODPart{{Exercises: []challenge.WODExercise{{Code: &thruster, Unit: "reps", Quantity: &challenge.WODQuantity{Men: 21}}}}}}
	}

	if _, err := svc.challenges.Create(t.Context(), r.user, crossFit([]challenge.WODDraft{forTime("2026-06-11", "A"), forTime("2026-06-25", "B")})); err == nil {
		t.Fatal("Create() with a wod the day after the last day = nil, want validation_failed")
	} else if e, _ := errors.AsType[*apperr.Error](err); e == nil || e.Params[apperr.FieldsParam] != "wods.1.day" {
		t.Fatalf("Create() = %v, want validation_failed on wods.1.day", err)
	}

	drafts := []challenge.WODDraft{forTime("2026-06-24", "last")}
	for index := range 49 {
		drafts = append(drafts, forTime("2026-06-11", fmt.Sprintf("%02d", index)))
	}
	created, err := svc.challenges.Create(t.Context(), r.user, crossFit(drafts))
	if err != nil {
		t.Fatal(err)
	}
	listed, err := svc.wods.List(t.Context(), auth.Actor{ID: r.user}, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 50 || *listed[0].Title != "00" || *listed[48].Title != "48" || *listed[49].Title != "last" {
		t.Fatalf("List() = %d WODs, want 50: today's in the order given, then the last day's", len(listed))
	}
}

// TestCreateChallengeWithFiftyDetailedWODs: a challenge comes with 50 WODs of
// a Wednesday of the posters, 9 exercises each, with their loads and scaled
// versions, in one request of more than 64 KiB; past 256 KiB, its body is
// refused, as one of more than 64 KiB on any other route (README §2.1,
// Q-AA).
func TestCreateChallengeWithFiftyDetailedWODs(t *testing.T) {
	fixture := newRecording(t) // at Thursday 2026-06-11
	services := wire(fixture.gdb, fixture.clock, slog.New(slog.DiscardHandler), deletedAtAuth0{}, 24*time.Hour, buildinfo.Get(), testSubjectKey)
	handlers := testHandlers()
	handlers.challengeHandler = challenge.NewHandler(services.challenges)
	handlers.activityHandler = activity.NewHandler(services.activities)
	options := routerOptions{allowedOrigins: []string{webOrigin}, ipLimiter: testLimiter(1000), userLimiter: testLimiter(1000)}
	router := newTestRouterWith(t, options, handlers, acceptingVerifier{}, func(context.Context, auth.Claims, string) (string, error) { return fixture.user, nil })
	post := func(path string, body []byte) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest(http.MethodPost, "/api/v1"+path, strings.NewReader(string(body)))
		request.Header.Set("Authorization", "Bearer some.access.token")
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		return response
	}

	squat := map[string]any{
		"code": "back_squat", "unit": "reps", "quantity": map[string]any{"men": 12, "women": 10},
		"load":   map[string]any{"men": 135, "women": 95, "unit": "lbs"},
		"scaled": map[string]any{"name": "Goblet squat", "quantity": map[string]any{"men": 10, "women": 8}, "load": map[string]any{"men": 53, "women": 35, "unit": "lbs"}},
	}
	exercises := make([]any, 9)
	for index := range exercises {
		exercises[index] = squat
	}
	wods := make([]any, 50)
	for index := range wods {
		wods[index] = map[string]any{
			"day": "2026-06-17", "title": fmt.Sprintf("Wednesday %02d", index), "coach_note": strings.Repeat("Steady pace. ", 23),
			"format": "for_time", "time_cap_seconds": 1500, "parts": []any{map[string]any{"rounds": 3, "exercises": exercises}},
		}
	}
	draft := map[string]any{
		"title": "Box", "visibility": "private", "timezone": "America/Toronto", "start_date": "2026-06-15", "weeks": 2,
		"reference_sport": "crossfit", "wods": wods,
	}
	body, err := json.Marshal(draft)
	if err != nil {
		t.Fatal(err)
	}
	if len(body) <= 64<<10 {
		t.Fatalf("body of %d bytes, want more than 64 KiB", len(body))
	}
	if response := post("/challenges", body); response.Code != http.StatusCreated {
		t.Fatalf("50 detailed WODs, %d bytes: got %d %s, want 201", len(body), response.Code, response.Body)
	}
	var stored int
	if err := fixture.pool.QueryRow(t.Context(), "SELECT count(*) FROM wods WHERE created_by = $1 AND jsonb_array_length(parts->0->'exercises') = 9", fixture.user).Scan(&stored); err != nil || stored != 50 {
		t.Fatalf("%d WODs of 9 exercises, %v, want 50", stored, err)
	}

	// Valid bodies, padded with white space: only their size is refused.
	padded := func(body []byte, size int) []byte {
		return append(slices.Clone(body), strings.Repeat(" ", size-len(body))...)
	}
	if response := post("/challenges", padded(body, 256<<10+1)); response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "validation_failed") {
		t.Errorf("a challenge a byte over 256 KiB: got %d %s, want 400 validation_failed", response.Code, response.Body)
	}
	run := []byte(`{"sport_code": "run", "started_at": "2026-06-10T10:00:00Z", "duration_seconds": 1800, "distance_meters": 5000}`)
	if response := post("/activities", padded(run, 64<<10+1)); response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "validation_failed") {
		t.Errorf("an activity a byte over 64 KiB: got %d %s, want 400 validation_failed", response.Code, response.Body)
	}
	if response := post("/activities", padded(run, 64<<10)); response.Code != http.StatusCreated {
		t.Errorf("an activity of 64 KiB: got %d %s, want 201", response.Code, response.Body)
	}
}
