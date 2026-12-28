package activity

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/damchi/sport-challenge-api/internal/api"
	"github.com/damchi/sport-challenge-api/internal/api/apitest"
	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/platform/auth"
	"github.com/damchi/sport-challenge-api/internal/platform/clock"
	"github.com/damchi/sport-challenge-api/internal/platform/httpx"
	"github.com/damchi/sport-challenge-api/internal/scoring"
)

// adminToken is the access token acceptingVerifier grants the admin
// permission to; it accepts any other one without it.
const adminToken = "admin.access.token"

type acceptingVerifier struct{}

func (acceptingVerifier) Verify(_ context.Context, raw string) (auth.Claims, error) {
	return auth.Claims{Subject: "email|123", Admin: raw == adminToken}, nil
}

type activitiesOnly struct {
	*Handler
	apitest.Others
}

// postActivity serves POST /api/v1/activities (serve).
func postActivity(t *testing.T, svc *Service, body string, headers map[string]string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	return serve(t, svc, http.MethodPost, "/api/v1/activities", body, headers)
}

// serve serves a request as cmd/api does (authentication, contract
// validation, handler) and checks the response against the contract; the
// body is nil when the response has none. headers are added to the request;
// an Authorization of "" leaves the request without a token.
func serve(t *testing.T, svc *Service, method, target, body string, headers map[string]string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	spec, err := api.GetSpec()
	if err != nil {
		t.Fatal(err)
	}
	validate, err := httpx.RequestValidator(spec, logger, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := httpx.NewRouter(logger)
	r.Use(auth.Protect(nil,
		auth.Authenticate(acceptingVerifier{}, logger),
		auth.CurrentUser(func(context.Context, auth.Claims, string) (string, error) { return actor, nil }, logger),
	))
	api.RegisterHandlersWithOptions(r, api.NewStrictHandlerWithOptions(activitiesOnly{Handler: NewHandler(svc)}, nil, api.StrictGinServerOptions{
		RequestErrorHandlerFunc:  httpx.BadRequestHandler(logger, nil),
		HandlerErrorFunc:         httpx.ErrorHandler(logger),
		ResponseErrorHandlerFunc: httpx.ErrorHandler(logger),
	}), api.GinServerOptions{
		ErrorHandler: httpx.InvalidParamHandler(logger, nil),
		Middlewares:  []api.MiddlewareFunc{api.MiddlewareFunc(validate)},
	})

	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer some.access.token")
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		if v == "" {
			req.Header.Del(k)
			continue
		}
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	apitest.ValidateResponse(t, httptest.NewRequest(method, target, nil), rec)

	if rec.Body.Len() == 0 {
		return rec, nil
	}
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("body %q is not JSON: %v", rec.Body.String(), err)
	}
	return rec, got
}

// contributionIDs are the challenge ids of the contributions of an activity
// in a response.
func contributionIDs(activity map[string]any) []any {
	cs, _ := activity["contributions"].([]any)
	ids := make([]any, 0, len(cs))
	for _, c := range cs {
		m, _ := c.(map[string]any)
		ids = append(ids, m["challenge_id"])
	}
	return ids
}

func errorCode(body map[string]any) any {
	e, _ := body["error"].(map[string]any)
	return e["code"]
}

const runBody = `{"sport_code":"run","started_at":"2026-06-10T11:00:00Z","duration_seconds":1500,"distance_meters":5000}`

func TestCreateActivityRecords(t *testing.T) {
	repo := &fakeRepository{}
	c1 := challengeOf(t, "8a0c2f4e-1b3d-4e5f-9a7b-6c8d0e2f4a6b")
	svc := newService(t, repo, fakeParticipations{challenges: []Participation{c1}})
	rec, body := postActivity(t, svc, runBody, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status %d (%s), want 201", rec.Code, rec.Body)
	}
	// 5 km in 25 min: 3.33 m/s, 300 s/km.
	if body["source"] != "manual" || body["pace_seconds_per_km"] != 300.0 || body["speed_mps"] != 5000.0/1500 || body["sport_label"] != nil {
		t.Fatalf("body %v, want a manual activity with its computed speed", body)
	}
	// 5 km of run, its real distance in c1, and its 1500 s.
	want := map[string]any{"challenge_id": c1.ChallengeID, "challenge_title": "Spring run", "distance_meters": 5000.0, "duration_seconds": 1500.0}
	if cs, _ := body["contributions"].([]any); len(cs) != 1 || !reflect.DeepEqual(cs[0], want) {
		t.Fatalf("contributions %v, want [%v]", body["contributions"], want)
	}
}

// A body with repetitions answers 400 validation_failed, at the creation as
// at a change: the contract takes them no more (SC-API-248).
func TestActivityRepetitionsRefused(t *testing.T) {
	repo := &fakeRepository{stored: map[string]Activity{activityID: storedRun(t)}}
	svc := newService(t, repo, fakeParticipations{challenges: []Participation{challengeOf(t, "c1")}})
	body := `{"sport_code":"crossfit","started_at":"2026-06-10T11:00:00Z","duration_seconds":1500,"repetitions":[{"exercise":"burpee","repetitions":40}]}`
	for _, method := range []string{http.MethodPost, http.MethodPatch} {
		target := "/api/v1/activities"
		if method == http.MethodPatch {
			target = activityTarget
		}
		rec, out := serve(t, svc, method, target, body, nil)
		if rec.Code != http.StatusBadRequest || errorCode(out) != "validation_failed" {
			t.Fatalf("%s: got %d %v, want 400 validation_failed", method, rec.Code, out)
		}
	}
	if repo.recorded != nil || repo.updated != nil {
		t.Fatal("written despite the refusal")
	}
}

// recordedResults records the results RecordResults gets, or refuses them
// with err.
type recordedResults struct {
	results []Result
	err     error
}

func (r *recordedResults) RecordResults(_ context.Context, _, _ string, results []Result, _ func([]*ScoreTarget) error) error {
	r.results = results
	return r.err
}

func (r *recordedResults) DeleteResults(context.Context, string) error {
	r.results = nil
	return r.err
}

// Scoring counts the WODs the tests list as wod.Scoring does: an amrap and
// an emom death_by in rounds and reps, a for_time in time, or in set times
// with a start interval.
func (r *recordedResults) Scoring(format, variant string, startInterval *int) string {
	switch {
	case format == "amrap" && variant == "", format == "emom" && variant == "death_by":
		return "rounds_reps"
	case format == "for_time" && variant == "" && startInterval != nil:
		return "set_times"
	case format == "for_time" && variant == "":
		return "time"
	case format == "max" && variant == "":
		return "max"
	}
	return ""
}

const partID = "3c9e5a7b-2d4f-4a6c-8e1b-5f7a9c0d2e4b"

// Scores by part are no longer entered (SC-API-494): a body that still
// sends them is refused by the contract and writes nothing.
func TestActivityScoresRefused(t *testing.T) {
	body := `{"sport_code":"crossfit","started_at":"2026-06-10T11:00:00Z","duration_seconds":3600,"scores":[{"part_id":"` + partID + `","rx":true}]}`
	for _, method := range []string{http.MethodPost, http.MethodPatch} {
		t.Run(method, func(t *testing.T) {
			repo := &fakeRepository{stored: map[string]Activity{activityID: storedRun(t)}}
			svc := NewService(repo, fakeProfiles{complete: true}, catalogue, fakeParticipations{t: t}, nil, &recordedResults{}, clock.NewFake(recordNow))
			target := "/api/v1/activities"
			if method == http.MethodPatch {
				target = activityTarget
			}
			rec, got := serve(t, svc, method, target, body, nil)
			if rec.Code != http.StatusBadRequest || errorCode(got) != "validation_failed" {
				t.Fatalf("got %d %v, want 400 validation_failed", rec.Code, got)
			}
			if repo.recorded != nil || repo.updated != nil {
				t.Error("written despite the refusal")
			}
		})
	}
}

// resultsBody is a CrossFit activity carrying results, a JSON array.
func resultsBody(results string) string {
	return `{"sport_code":"crossfit","started_at":"2026-06-10T11:00:00Z","duration_seconds":3600,"wod_results":` + results + `}`
}

// The results reach module wod as entered, whatever way their WOD counts;
// the response does not show them.
func TestCreateActivityResults(t *testing.T) {
	wods := &recordedResults{}
	svc := NewService(&fakeRepository{}, fakeProfiles{complete: true}, catalogue, fakeParticipations{t: t}, nil, wods, clock.NewFake(recordNow))
	rec, body := postActivity(t, svc, resultsBody(`[
		{"wod_id":"`+partID+`","rx":true,"time_seconds":300},
		{"wod_id":"4c9e5a7b-2d4f-4a6c-8e1b-5f7a9c0d2e4b","rx":false,"rounds":4,"reps":12},
		{"wod_id":"5c9e5a7b-2d4f-4a6c-8e1b-5f7a9c0d2e4b","rx":true,"reps":80},
		{"wod_id":"6c9e5a7b-2d4f-4a6c-8e1b-5f7a9c0d2e4b","rx":true,"set_times":[200,null,190]}]`), nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status %d (%s), want 201", rec.Code, rec.Body)
	}
	if _, present := body["wod_results"]; present {
		t.Errorf("body %v, want no results", body)
	}
	seconds, rounds, reps, total, first, third := 300, 4, 12, 80, 200, 190
	want := []Result{
		{WODID: partID, Rx: ptr(true), TimeSeconds: &seconds},
		{WODID: "4c9e5a7b-2d4f-4a6c-8e1b-5f7a9c0d2e4b", Rx: ptr(false), Rounds: &rounds, Reps: &reps},
		{WODID: "5c9e5a7b-2d4f-4a6c-8e1b-5f7a9c0d2e4b", Rx: ptr(true), Reps: &total},
		{WODID: "6c9e5a7b-2d4f-4a6c-8e1b-5f7a9c0d2e4b", Rx: ptr(true), SetTimes: []*int{&first, nil, &third}},
	}
	if !reflect.DeepEqual(wods.results, want) {
		t.Errorf("results %+v, want %+v", wods.results, want)
	}
}

// A change replaces the results, those left out of the body being removed;
// the response does not show them.
func TestUpdateActivityResults(t *testing.T) {
	for _, tt := range []struct {
		name, body string
		want       []Result
	}{
		{name: "sent", body: resultsBody(`[{"wod_id":"` + partID + `","rx":true}]`), want: []Result{{WODID: partID, Rx: ptr(true)}}},
		{name: "left out", body: runBody},
	} {
		t.Run(tt.name, func(t *testing.T) {
			wods := &recordedResults{results: []Result{{WODID: "before"}}}
			repo := &fakeRepository{stored: map[string]Activity{activityID: storedRun(t)}}
			svc := NewService(repo, fakeProfiles{}, catalogue, fakeParticipations{t: t}, nil, wods, clock.NewFake(recordNow))
			rec, body := serve(t, svc, http.MethodPatch, activityTarget, tt.body, nil)
			if _, present := body["wod_results"]; rec.Code != http.StatusOK || present || !reflect.DeepEqual(wods.results, tt.want) {
				t.Errorf("got %d %v, results %+v, want 200 without results and %+v", rec.Code, body, wods.results, tt.want)
			}
		})
	}
}

// Each refusal of a result names its value, by the contract or by module
// wod, and writes nothing.
func TestActivityResultsRefusals(t *testing.T) {
	result := `{"wod_id":"` + partID + `","rx":true,"reps":12}`
	tests := []struct {
		name, method, results string
		refusal               error // of module wod
		status                int
		code, fields          string
	}{
		{name: "wod_id not a UUID", results: `[{"wod_id":"wod","rx":true}]`, status: 400, code: "validation_failed", fields: "wod_results.0.wod_id"},
		{name: "rx missing", results: `[{"wod_id":"` + partID + `"}]`, refusal: apperr.InvalidFields(nil, "wod_results.0.rx"), status: 400, code: "validation_failed", fields: "wod_results.0.rx"},
		{name: "max value out of bounds", results: `[{"wod_id":"` + partID + `","max_value":1000.5}]`, status: 400, code: "validation_failed", fields: "wod_results.0.max_value"},
		{name: "a set time out of bounds", results: `[{"wod_id":"` + partID + `","rx":true,"set_times":[200,3601]}]`, status: 400, code: "validation_failed", fields: "wod_results.0.set_times.1"},
		{name: "a single set time", results: `[{"wod_id":"` + partID + `","rx":true,"set_times":[200]}]`, status: 400, code: "validation_failed", fields: "wod_results.0.set_times"},
		{name: "set times of another count", results: "[" + `{"wod_id":"` + partID + `","rx":true,"set_times":[200,190]}` + "]", refusal: apperr.InvalidFields(nil, "wod_results.0.set_times"), status: 400, code: "validation_failed", fields: "wod_results.0.set_times"},
		{name: "time out of bounds", results: `[{"wod_id":"` + partID + `","rx":true,"time_seconds":0}]`, status: 400, code: "validation_failed", fields: "wod_results.0.time_seconds"},
		{name: "101 results", results: "[" + strings.Repeat(result+",", 100) + result + "]", status: 400, code: "validation_failed", fields: "wod_results"},
		{name: "value of another scoring", results: "[" + result + "]", refusal: apperr.InvalidFields(nil, "wod_results.0.reps"), status: 400, code: "validation_failed", fields: "wod_results.0.reps"},
		{name: "change, value of another scoring", method: http.MethodPatch, results: "[" + result + "]", refusal: apperr.InvalidFields(nil, "wod_results.0.reps"), status: 400, code: "validation_failed", fields: "wod_results.0.reps"},
		{name: "not CrossFit", results: "[" + result + "]", refusal: apperr.New(apperr.CodeScoresNotAllowed, nil), status: 422, code: "scores_not_allowed"},
		{name: "wod unavailable", results: "[" + result + "]", refusal: apperr.New(apperr.CodeWODPartUnavailable, nil), status: 422, code: "wod_part_unavailable"},
		{name: "other week", results: "[" + result + "]", refusal: apperr.New(apperr.CodeWODOtherWeek, nil), status: 422, code: "wod_other_week"},
		{name: "WOD twice", results: "[" + result + "," + result + "]", refusal: apperr.InvalidFields(nil, "wod_results.1.wod_id"), status: 400, code: "validation_failed", fields: "wod_results.1.wod_id"},
		{name: "change, already entered", method: http.MethodPatch, results: "[" + result + "]", refusal: apperr.New(apperr.CodeWODAlreadyEntered, nil), status: 422, code: "wod_already_entered"},
		{name: "change, not CrossFit", method: http.MethodPatch, results: "[" + result + "]", refusal: apperr.New(apperr.CodeScoresNotAllowed, nil), status: 422, code: "scores_not_allowed"},
		{name: "change, wod unavailable", method: http.MethodPatch, results: "[" + result + "]", refusal: apperr.New(apperr.CodeWODPartUnavailable, nil), status: 422, code: "wod_part_unavailable"},
		{name: "change, other week", method: http.MethodPatch, results: "[" + result + "]", refusal: apperr.New(apperr.CodeWODOtherWeek, nil), status: 422, code: "wod_other_week"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wods := &recordedResults{err: tt.refusal}
			repo := &fakeRepository{stored: map[string]Activity{activityID: storedRun(t)}}
			svc := NewService(repo, fakeProfiles{complete: true}, catalogue, fakeParticipations{t: t}, nil, wods, clock.NewFake(recordNow))
			method, target := http.MethodPost, "/api/v1/activities"
			if tt.method == http.MethodPatch {
				method, target = tt.method, activityTarget
			}
			rec, body := serve(t, svc, method, target, resultsBody(tt.results), nil)
			if rec.Code != tt.status || errorCode(body) != tt.code {
				t.Fatalf("got %d %v, want %d %s", rec.Code, body, tt.status, tt.code)
			}
			if !strings.Contains(rec.Body.String(), `"fields":"`+tt.fields+`"`) && tt.fields != "" {
				t.Errorf("body %s, want fields %s", rec.Body, tt.fields)
			}
			if repo.recorded != nil || repo.updated != nil {
				t.Error("written despite the refusal")
			}
		})
	}
}

// A refusal of WODs names them in params.wods, as the contract describes it
// (SC-API-577), on the creation and on the change.
func TestActivityResultsRefusalNamesWODs(t *testing.T) {
	refusal := apperr.New(apperr.CodeWODOtherWeek, nil)
	refusal.Params = map[string]string{apperr.WODsParam: partID}
	for _, method := range []string{http.MethodPost, http.MethodPatch} {
		t.Run(method, func(t *testing.T) {
			repo := &fakeRepository{stored: map[string]Activity{activityID: storedRun(t)}}
			svc := NewService(repo, fakeProfiles{complete: true}, catalogue, fakeParticipations{t: t}, nil, &recordedResults{err: refusal}, clock.NewFake(recordNow))
			target := "/api/v1/activities"
			if method == http.MethodPatch {
				target = activityTarget
			}
			rec, body := serve(t, svc, method, target, resultsBody(`[{"wod_id":"`+partID+`","rx":true}]`), nil)
			if rec.Code != http.StatusUnprocessableEntity || errorCode(body) != "wod_other_week" || !strings.Contains(rec.Body.String(), `"params":{"wods":"`+partID+`"}`) {
				t.Fatalf("got %d %s, want 422 wod_other_week naming %s", rec.Code, rec.Body, partID)
			}
		})
	}
}

// The elevation gain is shown as entered; null when not entered
// (SC-API-149).
func TestCreateActivityElevationGain(t *testing.T) {
	repo := &fakeRepository{}
	svc := newService(t, repo, fakeParticipations{})
	rec, body := postActivity(t, svc, `{"sport_code":"run","started_at":"2026-06-10T11:00:00Z","duration_seconds":1500,"distance_meters":5000,"elevation_gain_meters":320}`, nil)
	if rec.Code != http.StatusCreated || body["elevation_gain_meters"] != 320.0 {
		t.Fatalf("got %d %v, want 201 with elevation_gain_meters 320", rec.Code, body)
	}
	if repo.recorded == nil || repo.recorded.ElevationGainMeters == nil || *repo.recorded.ElevationGainMeters != 320 {
		t.Fatalf("recorded %+v, want the elevation gain stored", repo.recorded)
	}

	rec, body = postActivity(t, newService(t, &fakeRepository{}, fakeParticipations{}), runBody, nil)
	if v, present := body["elevation_gain_meters"]; rec.Code != http.StatusCreated || !present || v != nil {
		t.Fatalf("got %d %v, want 201 with elevation_gain_meters null", rec.Code, body)
	}
}

// A code of the catalogue may hold digits (constraint sports_code_check):
// the contract lets it through.
func TestCreateActivityCodeWithADigit(t *testing.T) {
	svc := newService(t, &fakeRepository{}, fakeParticipations{})
	rec, body := postActivity(t, svc, `{"sport_code":"ski_2","started_at":"2026-06-10T11:00:00Z","duration_seconds":3600}`, nil)
	if rec.Code != http.StatusCreated || body["sport_code"] != "ski_2" {
		t.Fatalf("status %d (%s), want 201 for ski_2", rec.Code, rec.Body)
	}
}

func TestCreateActivityWithoutDistanceOrChallenge(t *testing.T) {
	svc := newService(t, &fakeRepository{}, fakeParticipations{})
	rec, body := postActivity(t, svc, `{"sport_code":"yoga","started_at":"2026-06-10T11:00:00Z","duration_seconds":3600}`, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status %d (%s), want 201", rec.Code, rec.Body)
	}
	if body["distance_meters"] != nil || body["speed_mps"] != nil || body["pace_seconds_per_km"] != nil {
		t.Fatalf("body %v, want no distance and no speed", body)
	}
	// An empty list, never null.
	if cs, ok := body["contributions"].([]any); !ok || len(cs) != 0 {
		t.Fatalf("contributions %v, want []", body["contributions"])
	}
}

// An activity without distance brings its duration only: the
// distance of the contribution is null, never left out.
func TestCreateActivityContributionWithoutDistance(t *testing.T) {
	c1 := challengeOf(t, "8a0c2f4e-1b3d-4e5f-9a7b-6c8d0e2f4a6b")
	svc := newService(t, &fakeRepository{}, fakeParticipations{challenges: []Participation{c1}})
	rec, body := postActivity(t, svc, `{"sport_code":"yoga","started_at":"2026-06-10T11:00:00Z","duration_seconds":3600}`, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status %d (%s), want 201", rec.Code, rec.Body)
	}
	cs, _ := body["contributions"].([]any)
	if len(cs) != 1 {
		t.Fatalf("contributions %v, want one", body["contributions"])
	}
	c, _ := cs[0].(map[string]any)
	if d, present := c["distance_meters"]; !present || d != nil || c["duration_seconds"] != 3600.0 {
		t.Fatalf("contribution %v, want distance_meters null and the duration", c)
	}
}

func TestCreateActivityIdempotencyKey(t *testing.T) {
	key := "1f0c6e2a-5b7d-4c9e-8a1b-3d5f7e9a0c2b"
	repo := &fakeRepository{}
	svc := newService(t, repo, fakeParticipations{})
	rec, _ := postActivity(t, svc, runBody, map[string]string{"Idempotency-Key": key})
	if rec.Code != http.StatusCreated || repo.recorded.IdempotencyKey == nil || *repo.recorded.IdempotencyKey != key {
		t.Fatalf("status %d, recorded %+v, want 201 with the key", rec.Code, repo.recorded)
	}

	repo.existing = repo.recorded
	repo.recorded = nil
	rec, body := postActivity(t, svc, runBody, map[string]string{"Idempotency-Key": key})
	if rec.Code != http.StatusOK || body["id"] != repo.existing.ID || repo.recorded != nil {
		t.Fatalf("status %d, body %v, want 200 with the first activity and nothing written", rec.Code, body)
	}
}

func TestCreateActivityRefusals(t *testing.T) {
	locked := []Participation{challengeOf(t, "8a0c2f4e-1b3d-4e5f-9a7b-6c8d0e2f4a6b")}
	tests := []struct {
		name    string
		body    string
		headers map[string]string
		status  int
		code    string
	}{
		{name: "no token", body: runBody, headers: map[string]string{"Authorization": ""}, status: http.StatusUnauthorized, code: "unauthenticated"},
		{name: "week locked", body: `{"sport_code":"run","started_at":"2026-06-03T11:00:00Z","duration_seconds":1500,"distance_meters":5000}`, status: http.StatusUnprocessableEntity, code: "week_locked"},
		{name: "distance required", body: `{"sport_code":"run","started_at":"2026-06-10T11:00:00Z","duration_seconds":1500}`, status: http.StatusUnprocessableEntity, code: "distance_required"},
		{name: "elevation gain for swimming", body: `{"sport_code":"swim","started_at":"2026-06-10T11:00:00Z","duration_seconds":1500,"distance_meters":1500,"elevation_gain_meters":10}`, status: http.StatusUnprocessableEntity, code: "elevation_not_allowed"},
		{name: "elevation gain without distance", body: `{"sport_code":"other","sport_label":"Trail","started_at":"2026-06-10T11:00:00Z","duration_seconds":1500,"elevation_gain_meters":10}`, status: http.StatusUnprocessableEntity, code: "elevation_not_allowed"},
		{name: "elevation gain over 20000 m", body: `{"sport_code":"run","started_at":"2026-06-10T11:00:00Z","duration_seconds":1500,"distance_meters":5000,"elevation_gain_meters":20001}`, status: http.StatusBadRequest, code: "validation_failed"},
		{name: "negative elevation gain", body: `{"sport_code":"run","started_at":"2026-06-10T11:00:00Z","duration_seconds":1500,"distance_meters":5000,"elevation_gain_meters":-1}`, status: http.StatusBadRequest, code: "validation_failed"},
		{name: "code starting with a digit", body: `{"sport_code":"2ski","started_at":"2026-06-10T11:00:00Z","duration_seconds":1500}`, status: http.StatusBadRequest, code: "validation_failed"},
		{name: "code of 33 characters", body: `{"sport_code":"a` + strings.Repeat("b", 32) + `","started_at":"2026-06-10T11:00:00Z","duration_seconds":1500}`, status: http.StatusBadRequest, code: "validation_failed"},
		{name: "unknown sport", body: `{"sport_code":"chess","started_at":"2026-06-10T11:00:00Z","duration_seconds":1500}`, status: http.StatusBadRequest, code: "validation_failed"},
		{name: "speed sent", body: `{"sport_code":"run","started_at":"2026-06-10T11:00:00Z","duration_seconds":1500,"distance_meters":5000,"speed_mps":3}`, status: http.StatusBadRequest, code: "validation_failed"},
		{name: "source sent", body: `{"sport_code":"run","started_at":"2026-06-10T11:00:00Z","duration_seconds":1500,"distance_meters":5000,"source":"strava"}`, status: http.StatusBadRequest, code: "validation_failed"},
		{name: "duration missing", body: `{"sport_code":"run","started_at":"2026-06-10T11:00:00Z","distance_meters":5000}`, status: http.StatusBadRequest, code: "validation_failed"},
		{name: "duration zero", body: `{"sport_code":"run","started_at":"2026-06-10T11:00:00Z","duration_seconds":0,"distance_meters":5000}`, status: http.StatusBadRequest, code: "validation_failed"},
		{name: "ends in the future", body: `{"sport_code":"run","started_at":"2026-06-11T15:50:00Z","duration_seconds":1500,"distance_meters":5000}`, status: http.StatusBadRequest, code: "validation_failed"},
		{name: "starts before 2000", body: `{"sport_code":"run","started_at":"1999-12-31T23:59:59Z","duration_seconds":1500,"distance_meters":5000}`, status: http.StatusBadRequest, code: "validation_failed"},
		{name: "key with a space", body: runBody, headers: map[string]string{"Idempotency-Key": "a key"}, status: http.StatusBadRequest, code: "validation_failed"},
		{name: "key too long", body: runBody, headers: map[string]string{"Idempotency-Key": strings.Repeat("k", 129)}, status: http.StatusBadRequest, code: "validation_failed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := &fakeRepository{}
			svc := NewService(repo, fakeProfiles{complete: true}, catalogue, fakeParticipations{t: t, challenges: locked}, nil, nil, clock.NewFake(recordNow))
			rec, body := postActivity(t, svc, tt.body, tt.headers)
			if rec.Code != tt.status || errorCode(body) != tt.code {
				t.Fatalf("got %d %v, want %d %s", rec.Code, body, tt.status, tt.code)
			}
			if repo.recorded != nil {
				t.Fatalf("recorded %+v, want nothing", repo.recorded)
			}
		})
	}
}

func TestCreateActivityKeyOfDeletedActivity(t *testing.T) {
	repo := &fakeRepository{err: errActivityNotFound}
	rec, body := postActivity(t, newService(t, repo, fakeParticipations{}), runBody, map[string]string{"Idempotency-Key": "deleted-key"})
	if rec.Code != http.StatusNotFound || errorCode(body) != "activity_not_found" {
		t.Fatalf("got %d %v, want 404 activity_not_found", rec.Code, body)
	}
}

const activityTarget = "/api/v1/activities/" + activityID

// The body replaces every field entered: an elevation gain sent is set, one
// left out is removed (SC-API-149).
func TestUpdateActivityElevationGain(t *testing.T) {
	withGain := storedRun(t)
	withGain.ElevationGainMeters = new(int)
	*withGain.ElevationGainMeters = 150
	for _, tt := range []struct {
		name string
		body string
		want any
	}{
		{name: "set", body: `{"sport_code":"run","started_at":"2026-06-10T11:00:00Z","duration_seconds":1500,"distance_meters":5000,"elevation_gain_meters":420}`, want: 420.0},
		{name: "left out", body: runBody, want: nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			repo := &fakeRepository{stored: map[string]Activity{activityID: withGain}}
			rec, body := serve(t, newService(t, repo, fakeParticipations{}), http.MethodPatch, activityTarget, tt.body, nil)
			if v, present := body["elevation_gain_meters"]; rec.Code != http.StatusOK || !present || v != tt.want {
				t.Fatalf("got %d %v, want 200 with elevation_gain_meters %v", rec.Code, body, tt.want)
			}
		})
	}
}

func TestUpdateActivityReplaces(t *testing.T) {
	repo := &fakeRepository{stored: map[string]Activity{activityID: storedRun(t)}}
	c1 := challengeOf(t, "8a0c2f4e-1b3d-4e5f-9a7b-6c8d0e2f4a6b")
	svc := newService(t, repo, fakeParticipations{challenges: []Participation{c1}})
	rec, body := serve(t, svc, http.MethodPatch, activityTarget, `{"sport_code":"yoga","started_at":"2026-06-10T12:00:00Z","duration_seconds":3600}`, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d (%s), want 200", rec.Code, rec.Body)
	}
	if body["id"] != activityID || body["sport_code"] != "yoga" || body["distance_meters"] != nil || body["speed_mps"] != nil || body["source"] != "manual" {
		t.Fatalf("body %v, want the activity replaced, its distance cleared", body)
	}
	if ids := contributionIDs(body); len(ids) != 1 || ids[0] != c1.ChallengeID {
		t.Fatalf("contributions %v, want [%s]", body["contributions"], c1.ChallengeID)
	}
}

func TestDeleteActivityDeletes(t *testing.T) {
	repo := &fakeRepository{stored: map[string]Activity{activityID: storedRun(t)}}
	rec, _ := serve(t, newService(t, repo, fakeParticipations{}), http.MethodDelete, activityTarget, "", nil)
	if rec.Code != http.StatusNoContent || repo.deleted != activityID {
		t.Fatalf("status %d (%s), deleted %q, want 204 and the activity deleted", rec.Code, rec.Body, repo.deleted)
	}
}

// TestActivityOverlap checks the 422 activity_overlap of the storage on POST
// and PATCH, as the contract describes it.
func TestActivityOverlap(t *testing.T) {
	overlap := fmt.Errorf("record activity: %w", errActivityOverlap)
	svc := NewService(&fakeRepository{err: overlap}, fakeProfiles{complete: true}, catalogue, fakeParticipations{t: t}, nil, nil, clock.NewFake(recordNow))
	rec, body := postActivity(t, svc, runBody, nil)
	if rec.Code != http.StatusUnprocessableEntity || errorCode(body) != "activity_overlap" {
		t.Fatalf("POST: got %d %v, want 422 activity_overlap", rec.Code, body)
	}
	repo := &fakeRepository{stored: map[string]Activity{activityID: storedRun(t)}, err: overlap}
	rec, body = serve(t, newService(t, repo, fakeParticipations{}), http.MethodPatch, activityTarget, runBody, nil)
	if rec.Code != http.StatusUnprocessableEntity || errorCode(body) != "activity_overlap" {
		t.Fatalf("PATCH: got %d %v, want 422 activity_overlap", rec.Code, body)
	}
}

// TestGetActivity: an activity read alone is the one the list gives, in a
// locked week with a WOD result.
func TestGetActivity(t *testing.T) {
	joined := challengeOf(t, "8a0c2f4e-1b3d-4e5f-9a7b-6c8d0e2f4a6b")
	locked := storedRun(t)
	locked.StartedAt = toronto(t, 2026, 6, 3, 7)
	repo := &fakeRepository{
		stored: map[string]Activity{activityID: locked}, listing: []Activity{locked},
		results: []WODResult{{ActivityID: activityID, ChallengeID: joined.ChallengeID, WODID: activityID, Day: locked.StartedAt, Format: "amrap", Rx: ptr(true), Rounds: ptr(7)}},
	}
	svc := NewService(repo, fakeProfiles{}, catalogue, fakeParticipations{t: t, challenges: []Participation{joined}}, fakeChallenges{}, &recordedResults{}, clock.NewFake(recordNow))

	_, page := serve(t, svc, http.MethodGet, "/api/v1/me/activities", "", nil)
	items, _ := page["items"].([]any)
	rec, got := serve(t, svc, http.MethodGet, activityTarget, "", nil)
	if rec.Code != http.StatusOK || len(items) != 1 || !reflect.DeepEqual(any(got), items[0]) {
		t.Fatalf("got %d %v, want 200 and the activity of the list %v", rec.Code, got, items)
	}
	results, _ := got["wod_results"].([]any)
	if got["locked"] != true || len(contributionIDs(got)) != 1 || len(results) != 1 || got["pace_seconds_per_km"] != 300.0 {
		t.Fatalf("got %v, want it locked, with its contribution, result and pace", got)
	}
}

func TestChangeActivityRefusals(t *testing.T) {
	someoneElse := storedRun(t)
	someoneElse.UserID = "7c6b5a49-3827-4165-9f0e-d1c2b3a4f5e6"
	locked := storedRun(t)
	locked.StartedAt = toronto(t, 2026, 6, 3, 7)
	tests := []struct {
		name    string
		method  string
		target  string
		body    string
		headers map[string]string
		stored  *Activity
		status  int
		code    string
	}{
		{name: "update without token", method: http.MethodPatch, body: runBody, headers: map[string]string{"Authorization": ""}, status: http.StatusUnauthorized, code: "unauthenticated"},
		{name: "update of someone else", method: http.MethodPatch, body: runBody, stored: &someoneElse, status: http.StatusNotFound, code: "activity_not_found"},
		{name: "update of a missing activity", method: http.MethodPatch, body: runBody, status: http.StatusNotFound, code: "activity_not_found"},
		{name: "update in a locked week", method: http.MethodPatch, body: runBody, stored: &locked, status: http.StatusUnprocessableEntity, code: "week_locked"},
		{name: "moved into a locked week", method: http.MethodPatch, body: `{"sport_code":"run","started_at":"2026-06-03T11:00:00Z","duration_seconds":1500,"distance_meters":5000}`, status: http.StatusUnprocessableEntity, code: "week_locked"},
		{name: "update without duration", method: http.MethodPatch, body: `{"sport_code":"run","started_at":"2026-06-10T11:00:00Z","distance_meters":5000}`, status: http.StatusBadRequest, code: "validation_failed"},
		{name: "update with a source", method: http.MethodPatch, body: `{"sport_code":"run","started_at":"2026-06-10T11:00:00Z","duration_seconds":1500,"distance_meters":5000,"source":"strava"}`, status: http.StatusBadRequest, code: "validation_failed"},
		{name: "update with a malformed id", method: http.MethodPatch, target: "/api/v1/activities/not-a-uuid", body: runBody, status: http.StatusBadRequest, code: "validation_failed"},
		{name: "read without token", method: http.MethodGet, headers: map[string]string{"Authorization": ""}, status: http.StatusUnauthorized, code: "unauthenticated"},
		{name: "read of someone else", method: http.MethodGet, stored: &someoneElse, status: http.StatusNotFound, code: "activity_not_found"},
		{name: "read of a missing activity", method: http.MethodGet, status: http.StatusNotFound, code: "activity_not_found"},
		{name: "read with a malformed id", method: http.MethodGet, target: "/api/v1/activities/not-a-uuid", status: http.StatusBadRequest, code: "validation_failed"},
		{name: "delete without token", method: http.MethodDelete, headers: map[string]string{"Authorization": ""}, status: http.StatusUnauthorized, code: "unauthenticated"},
		{name: "delete of someone else", method: http.MethodDelete, stored: &someoneElse, status: http.StatusNotFound, code: "activity_not_found"},
		{name: "delete of a missing activity", method: http.MethodDelete, status: http.StatusNotFound, code: "activity_not_found"},
		{name: "delete in a locked week", method: http.MethodDelete, stored: &locked, status: http.StatusUnprocessableEntity, code: "week_locked"},
		{name: "delete with a malformed id", method: http.MethodDelete, target: "/api/v1/activities/not-a-uuid", status: http.StatusBadRequest, code: "validation_failed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stored := map[string]Activity{}
			if tt.stored != nil {
				stored[activityID] = *tt.stored
			} else if tt.code != "activity_not_found" {
				stored[activityID] = storedRun(t)
			}
			target := tt.target
			if target == "" {
				target = activityTarget
			}
			repo := &fakeRepository{stored: stored}
			svc := newService(t, repo, fakeParticipations{challenges: []Participation{challengeOf(t, "8a0c2f4e-1b3d-4e5f-9a7b-6c8d0e2f4a6b")}})
			rec, body := serve(t, svc, tt.method, target, tt.body, tt.headers)
			if rec.Code != tt.status || errorCode(body) != tt.code {
				t.Fatalf("got %d %v, want %d %s", rec.Code, body, tt.status, tt.code)
			}
			if repo.updated != nil || repo.deleted != "" {
				t.Fatalf("updated %+v, deleted %q: want nothing written", repo.updated, repo.deleted)
			}
		})
	}
}

func TestListMyActivities(t *testing.T) {
	c1 := challengeOf(t, "8a0c2f4e-1b3d-4e5f-9a7b-6c8d0e2f4a6b")
	week1 := storedRun(t)
	week1.ID, week1.StartedAt = "5f1e7c1a-0000-4000-8000-000000000003", toronto(t, 2026, 6, 3, 7)
	repo := &fakeRepository{listing: []Activity{storedRun(t), week1}}
	svc := newService(t, repo, fakeParticipations{challenges: []Participation{c1}})
	rec, body := serve(t, svc, http.MethodGet, "/api/v1/me/activities?limit=1&from=2026-06-01T04:00:00Z&to=2026-06-22T04:00:00Z", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d (%s), want 200", rec.Code, rec.Body)
	}
	items, _ := body["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("items %v, want one", body["items"])
	}
	first, _ := items[0].(map[string]any)
	if first["id"] != activityID || first["locked"] != false || first["speed_mps"] == nil || first["source"] != "manual" {
		t.Fatalf("item %v, want the run of week 2, unlocked, with its speed", first)
	}
	if q := repo.listed; q == nil || q.From == nil || q.To == nil || !q.From.Equal(toronto(t, 2026, 6, 1, 0)) || !reflect.DeepEqual(q.UserIDs, []string{actor}) {
		t.Fatalf("query %+v, want the actor's activities in the period", q)
	}

	// The next page starts after the cursor.
	cursor, _ := body["next_cursor"].(string)
	if cursor == "" {
		t.Fatalf("next_cursor %v, want one", body["next_cursor"])
	}
	repo.listing = []Activity{week1}
	rec, body = serve(t, svc, http.MethodGet, "/api/v1/me/activities?limit=1&cursor="+cursor, "", nil)
	if rec.Code != http.StatusOK || body["next_cursor"] != nil {
		t.Fatalf("status %d, body %v, want the last page", rec.Code, body)
	}
	if after := repo.listed.After; after == nil || after.ID != activityID || !after.StartedAt.Equal(storedRun(t).StartedAt) {
		t.Fatalf("after %+v, want the position of the first page's last item", after)
	}
	items, _ = body["items"].([]any)
	if second, _ := items[0].(map[string]any); second["locked"] != true {
		t.Fatalf("item %v, want the run of week 1 locked", second)
	}
}

func TestListMyActivitiesRefusals(t *testing.T) {
	noDate, err := httpx.EncodeCursor(Position{ID: activityID})
	if err != nil {
		t.Fatal(err)
	}
	badID, err := httpx.EncodeCursor(map[string]string{"s": "2026-06-10T11:00:00Z", "i": "nope"})
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name    string
		query   string
		headers map[string]string
		status  int
		code    string
	}{
		{name: "no token", headers: map[string]string{"Authorization": ""}, status: http.StatusUnauthorized, code: "unauthenticated"},
		{name: "to before from", query: "?from=2026-06-10T00:00:00Z&to=2026-06-01T00:00:00Z", status: http.StatusBadRequest, code: "validation_failed"},
		{name: "malformed from", query: "?from=yesterday", status: http.StatusBadRequest, code: "validation_failed"},
		{name: "limit too high", query: "?limit=101", status: http.StatusBadRequest, code: "validation_failed"},
		{name: "cursor not base64", query: "?cursor=%25%25", status: http.StatusBadRequest, code: "validation_failed"},
		{name: "cursor without its date", query: "?cursor=" + noDate, status: http.StatusBadRequest, code: "validation_failed"},
		{name: "cursor with a bad id", query: "?cursor=" + badID, status: http.StatusBadRequest, code: "validation_failed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := &fakeRepository{}
			rec, body := serve(t, newService(t, repo, fakeParticipations{}), http.MethodGet, "/api/v1/me/activities"+tt.query, "", tt.headers)
			if rec.Code != tt.status || errorCode(body) != tt.code {
				t.Fatalf("got %d %v, want %d %s", rec.Code, body, tt.status, tt.code)
			}
			if repo.listed != nil {
				t.Fatal("activities read despite the refusal")
			}
		})
	}
}

const participantActivities = "/api/v1/challenges/8a0c2f4e-1b3d-4e5f-9a7b-6c8d0e2f4a6b/participants/" + participant + "/activities"

func TestListParticipantActivities(t *testing.T) {
	c1 := challengeOf(t, "8a0c2f4e-1b3d-4e5f-9a7b-6c8d0e2f4a6b")
	other := challengeOf(t, "1d2c3b4a-5f6e-4d7c-8b9a-0f1e2d3c4b5a")
	run := storedRun(t)
	run.UserID = participant
	repo := &fakeRepository{listing: []Activity{run}}
	var asked scopeCall
	ps := fakeParticipations{t: t, user: participant, challenges: []Participation{c1, other}}
	svc := NewService(repo, fakeProfiles{}, catalogue, ps, fakeChallenges{scope: c1, asked: &asked}, nil, clock.NewFake(recordNow))
	rec, body := serve(t, svc, http.MethodGet, participantActivities, "", nil)
	if rec.Code != http.StatusOK || body["next_cursor"] != nil {
		t.Fatalf("status %d (%s), want 200 and a single page", rec.Code, rec.Body)
	}
	if asked != (scopeCall{actor: auth.Actor{ID: actor}, challengeID: c1.ChallengeID, userID: participant}) {
		t.Fatalf("scope asked for %v", asked)
	}
	items, _ := body["items"].([]any)
	first, _ := items[0].(map[string]any)
	// The other challenge of the participant is never shown.
	if ids := contributionIDs(first); len(ids) != 1 || ids[0] != c1.ChallengeID {
		t.Fatalf("contributions %v, want [%s] only", first["contributions"], c1.ChallengeID)
	}
	// Wednesday 2026-06-10 is in week 2 of c1.
	if first["week"] != float64(2) {
		t.Fatalf("week %v, want 2", first["week"])
	}
}

// TestListActivitiesPassTheAdminPermission: the actor asked for the scope
// carries the admin permission of the token, on both lists.
func TestListActivitiesPassTheAdminPermission(t *testing.T) {
	c1 := challengeOf(t, "8a0c2f4e-1b3d-4e5f-9a7b-6c8d0e2f4a6b")
	admin := map[string]string{"Authorization": "Bearer " + adminToken}
	for _, target := range []string{participantActivities, challengeActivities} {
		var asked scopeCall
		scope := fakeChallenges{scope: c1, members: map[string]Participation{}, asked: &asked}
		svc := NewService(&fakeRepository{}, fakeProfiles{}, catalogue, fakeParticipations{t: t, user: participant}, scope, nil, clock.NewFake(recordNow))
		rec, _ := serve(t, svc, http.MethodGet, target, "", admin)
		if rec.Code != http.StatusOK || asked.actor != (auth.Actor{ID: actor, Admin: true}) {
			t.Fatalf("%s: status %d (%s), actor %+v, want 200 and the admin permission", target, rec.Code, rec.Body, asked.actor)
		}
	}
}

func TestListParticipantActivitiesRefusals(t *testing.T) {
	tests := []struct {
		name     string
		target   string
		headers  map[string]string
		scopeErr error
		status   int
		code     string
	}{
		{name: "no token", headers: map[string]string{"Authorization": ""}, status: http.StatusUnauthorized, code: "unauthenticated"},
		{name: "non-participant of a public challenge", scopeErr: apperr.New(apperr.CodeNotFound, nil), status: http.StatusNotFound, code: "not_found"},
		{name: "private challenge hidden", scopeErr: apperr.New(apperr.CodeChallengeNotFound, nil), status: http.StatusNotFound, code: "challenge_not_found"},
		{name: "malformed user id", target: "/api/v1/challenges/8a0c2f4e-1b3d-4e5f-9a7b-6c8d0e2f4a6b/participants/nope/activities", status: http.StatusBadRequest, code: "validation_failed"},
		{name: "limit zero", target: participantActivities + "?limit=0", status: http.StatusBadRequest, code: "validation_failed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			target := tt.target
			if target == "" {
				target = participantActivities
			}
			repo := &fakeRepository{}
			svc := NewService(repo, fakeProfiles{}, catalogue, fakeParticipations{t: t, user: participant}, fakeChallenges{err: tt.scopeErr}, nil, clock.NewFake(recordNow))
			rec, body := serve(t, svc, http.MethodGet, target, "", tt.headers)
			if rec.Code != tt.status || errorCode(body) != tt.code {
				t.Fatalf("got %d %v, want %d %s", rec.Code, body, tt.status, tt.code)
			}
			if repo.listed != nil {
				t.Fatal("activities read despite the refusal")
			}
		})
	}
}

const challengeActivities = "/api/v1/challenges/8a0c2f4e-1b3d-4e5f-9a7b-6c8d0e2f4a6b/activities"

func TestListChallengeActivities(t *testing.T) {
	c1 := challengeOf(t, "8a0c2f4e-1b3d-4e5f-9a7b-6c8d0e2f4a6b")
	run := storedRun(t)
	run.UserID = participant
	older := run
	older.ID = "5f1e7c1a-0000-4000-8000-000000000003"
	repo := &fakeRepository{listing: []Activity{run, older}}
	pseudo := "lea"
	profiles := fakeProfiles{names: map[string]Name{participant: {Pseudo: &pseudo}}}
	var asked scopeCall
	scope := fakeChallenges{scope: c1, members: map[string]Participation{participant: c1}, asked: &asked}
	svc := NewService(repo, profiles, catalogue, fakeParticipations{t: t, user: "nobody"}, scope, nil, clock.NewFake(recordNow))
	rec, body := serve(t, svc, http.MethodGet, challengeActivities+"?limit=1", "", nil)
	if rec.Code != http.StatusOK || body["next_cursor"] == nil {
		t.Fatalf("status %d (%s), want 200 and a next page", rec.Code, rec.Body)
	}
	if asked != (scopeCall{actor: auth.Actor{ID: actor}, challengeID: c1.ChallengeID}) {
		t.Fatalf("scope asked for %v", asked)
	}
	items, _ := body["items"].([]any)
	first, _ := items[0].(map[string]any)
	if ids := contributionIDs(first); len(ids) != 1 || ids[0] != c1.ChallengeID || first["locked"] != false || first["speed_mps"] == nil || first["week"] != float64(2) {
		t.Fatalf("item %v, want the activity counting in %s, not locked, with its speed, in week 2", first, c1.ChallengeID)
	}
	want := map[string]any{"id": participant, "pseudo": pseudo, "first_name": nil, "last_name": nil, "avatar": nil}
	if !reflect.DeepEqual(first["user"], want) {
		t.Fatalf("user %v, want %v", first["user"], want)
	}
}

// The activities of their author, of a participant and of a challenge show
// their results of typed WODs, an empty list without any, with the way each
// WOD counts, the unit of a Max and the times of the sets, a set not finished
// null (Q-AG).
func TestListsShowResults(t *testing.T) {
	c1 := challengeOf(t, "8a0c2f4e-1b3d-4e5f-9a7b-6c8d0e2f4a6b")
	const wodID = "2b8d4f6a-1c3e-4d5f-8a7b-9c0d1e2f3a4b"
	const maxWODID = "3c9e5a7b-2d4f-4e6a-9b8c-0d1e2f3a4b5c"
	const setsWODID = "4d0f6b8c-3e5a-4f7b-8c9d-1e2f3a4b5c6d"
	rounds, reps, variant, duration, interval := 7, 3, "death_by", 720, 210
	run := storedRun(t)
	run.UserID = participant
	bare := run
	bare.ID = "5f1e7c1a-0000-4000-8000-000000000003"
	repo := &fakeRepository{listing: []Activity{run, bare}, results: []WODResult{{
		ActivityID: activityID, ChallengeID: c1.ChallengeID, WODID: wodID, Day: time.Date(2026, 6, 9, 0, 0, 0, 0, time.UTC),
		Format: "emom", Variant: &variant, DurationSeconds: &duration, Rx: ptr(true), Rounds: &rounds, Reps: &reps,
	}, {
		ActivityID: activityID, ChallengeID: c1.ChallengeID, WODID: maxWODID, Day: time.Date(2026, 6, 9, 0, 0, 0, 0, time.UTC),
		Format: "max", MaxUnit: ptr("in"), Rx: ptr(false), MaxValue: ptr(36.5),
	}, {
		ActivityID: activityID, ChallengeID: c1.ChallengeID, WODID: setsWODID, Day: time.Date(2026, 6, 9, 0, 0, 0, 0, time.UTC),
		Format: "for_time", StartIntervalSeconds: &interval, Rx: ptr(true), SetTimes: []*int{ptr(180), nil},
	}}}
	scope := fakeChallenges{scope: c1, members: map[string]Participation{participant: c1}}
	profiles := fakeProfiles{names: map[string]Name{participant: {}}}
	svc := NewService(repo, profiles, catalogue, fakeParticipations{}, scope, &recordedResults{}, clock.NewFake(recordNow))
	want := []any{map[string]any{
		"challenge_id": c1.ChallengeID, "wod_id": wodID, "wod_title": nil, "day": "2026-06-09", "format": "emom", "variant": "death_by", "duration_seconds": 720.0,
		"scoring": "rounds_reps", "rx": true, "time_seconds": nil, "rounds": 7.0, "reps": 3.0, "max_value": nil, "max_unit": nil, "set_times": nil,
	}, map[string]any{
		"challenge_id": c1.ChallengeID, "wod_id": maxWODID, "wod_title": nil, "day": "2026-06-09", "format": "max", "variant": nil, "duration_seconds": nil,
		"scoring": "max", "rx": nil, "time_seconds": nil, "rounds": nil, "reps": nil, "max_value": 36.5, "max_unit": "in", "set_times": nil,
	}, map[string]any{
		"challenge_id": c1.ChallengeID, "wod_id": setsWODID, "wod_title": nil, "day": "2026-06-09", "format": "for_time", "variant": nil, "duration_seconds": nil,
		"scoring": "set_times", "rx": true, "time_seconds": nil, "rounds": nil, "reps": nil, "max_value": nil, "max_unit": nil, "set_times": []any{180.0, nil},
	}}
	for _, target := range []string{"/api/v1/me/activities", participantActivities, challengeActivities} {
		rec, body := serve(t, svc, http.MethodGet, target, "", nil)
		items, _ := body["items"].([]any)
		if rec.Code != http.StatusOK || len(items) != 2 {
			t.Fatalf("%s: status %d (%s), want 200 and two activities", target, rec.Code, rec.Body)
		}
		entered, _ := items[0].(map[string]any)
		empty, _ := items[1].(map[string]any)
		if !reflect.DeepEqual(entered["wod_results"], want) || !reflect.DeepEqual(empty["wod_results"], []any{}) {
			t.Errorf("%s: results %v and %v, want %v and []", target, entered["wod_results"], empty["wod_results"], want)
		}
	}
	if repo.resultsOf == nil || *repo.resultsOf != c1.ChallengeID {
		t.Errorf("results of challenge %v, want those of %s only in a challenge", repo.resultsOf, c1.ChallengeID)
	}
}

// TestToChallengeActivityWithoutResults: an activity of the feed whose
// results were not read still carries the list of the contract, empty.
func TestToChallengeActivityWithoutResults(t *testing.T) {
	run := storedRun(t)
	run.UserID = participant
	got, err := toChallengeActivity(Authored{Recorded: Recorded{Activity: run}})
	if err != nil || got.WodResults == nil || len(got.WodResults) != 0 {
		t.Fatalf("toChallengeActivity() = %+v, %v; want an empty list of results", got.WodResults, err)
	}
}

func TestListChallengeActivitiesRefusals(t *testing.T) {
	tests := []struct {
		name     string
		target   string
		headers  map[string]string
		scopeErr error
		status   int
		code     string
	}{
		{name: "no token", headers: map[string]string{"Authorization": ""}, status: http.StatusUnauthorized, code: "unauthenticated"},
		{name: "non-participant of a public challenge", scopeErr: apperr.New(apperr.CodeNotFound, nil), status: http.StatusNotFound, code: "not_found"},
		{name: "private challenge hidden", scopeErr: apperr.New(apperr.CodeChallengeNotFound, nil), status: http.StatusNotFound, code: "challenge_not_found"},
		{name: "malformed challenge id", target: "/api/v1/challenges/nope/activities", status: http.StatusBadRequest, code: "validation_failed"},
		{name: "limit zero", target: challengeActivities + "?limit=0", status: http.StatusBadRequest, code: "validation_failed"},
		{name: "forged cursor", target: challengeActivities + "?cursor=nope", status: http.StatusBadRequest, code: "validation_failed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			target := tt.target
			if target == "" {
				target = challengeActivities
			}
			repo := &fakeRepository{}
			scope := fakeChallenges{members: map[string]Participation{participant: challengeOf(t, "c1")}, err: tt.scopeErr}
			svc := NewService(repo, fakeProfiles{}, catalogue, fakeParticipations{}, scope, nil, clock.NewFake(recordNow))
			rec, body := serve(t, svc, http.MethodGet, target, "", tt.headers)
			if rec.Code != tt.status || errorCode(body) != tt.code {
				t.Fatalf("got %d %v, want %d %s", rec.Code, body, tt.status, tt.code)
			}
			if repo.listed != nil {
				t.Fatal("activities read despite the refusal")
			}
		})
	}
}

func TestGetMyActivityLock(t *testing.T) {
	// A CrossFit session on Friday 2026-06-05, 10 am in Toronto.
	startQuery := "?start=" + toronto(t, 2026, 6, 5, 10).Format(time.RFC3339)
	crossFitOn := func(day int) Participation {
		challenge := participation(t, [3]int{2026, 6, day}, 3)
		challenge.ReferenceSport = scoring.CrossFitSport
		return challenge
	}
	// Week 1 locks at 7 am in Toronto: on Thursday 2026-06-11, Monday 2026-06-08.
	crossFitThursday, crossFitMonday := crossFitOn(4), crossFitOn(1)
	// A run challenge in Vancouver: week 1 locks on 2026-06-08, 7 am there.
	pacific, err := time.LoadLocation("America/Vancouver")
	if err != nil {
		t.Fatal(err)
	}
	vancouverStart := time.Date(2026, 6, 1, 0, 0, 0, 0, pacific)
	runVancouver := Participation{StartsAt: vancouverStart.UTC(), EndsAt: vancouverStart.AddDate(0, 0, 21).UTC(), Location: pacific, Active: true}

	tests := []struct {
		name       string
		query      string
		headers    map[string]string
		challenges []Participation
		status     int
		want       map[string]any
		code       string
	}{
		{name: "one CrossFit challenge", query: startQuery, challenges: []Participation{crossFitThursday}, status: http.StatusOK, want: map[string]any{"locks_at": "2026-06-11T11:00:00Z", "timezone": "America/Toronto"}},
		{name: "a run challenge in another zone locks first", query: startQuery, challenges: []Participation{crossFitThursday, runVancouver}, status: http.StatusOK, want: map[string]any{"locks_at": "2026-06-08T14:00:00Z", "timezone": "America/Vancouver"}},
		{name: "two CrossFit challenges", query: startQuery, challenges: []Participation{crossFitThursday, crossFitMonday}, status: http.StatusOK, want: map[string]any{"locks_at": "2026-06-08T11:00:00Z", "timezone": "America/Toronto"}},
		{name: "a challenge left before the lock is ignored", query: startQuery, challenges: []Participation{crossFitThursday, leftAt(runVancouver, toronto(t, 2026, 6, 3, 10))}, status: http.StatusOK, want: map[string]any{"locks_at": "2026-06-11T11:00:00Z", "timezone": "America/Toronto"}},
		{name: "a challenge left after the lock still locks", query: startQuery, challenges: []Participation{crossFitThursday, leftAt(runVancouver, toronto(t, 2026, 6, 9, 10))}, status: http.StatusOK, want: map[string]any{"locks_at": "2026-06-08T14:00:00Z", "timezone": "America/Vancouver"}},
		{name: "outside every window", query: "?start=2026-01-05T15:00:00Z", challenges: []Participation{crossFitThursday, runVancouver}, status: http.StatusNoContent},
		{name: "no challenge", query: startQuery, status: http.StatusNoContent},
		{name: "a challenge without a time zone", query: startQuery, challenges: []Participation{func() Participation { noZone := crossFitThursday; noZone.Location = nil; return noZone }()}, status: http.StatusInternalServerError, code: "internal_error"},
		{name: "no start", status: http.StatusBadRequest, code: "validation_failed"},
		{name: "malformed start", query: "?start=yesterday", status: http.StatusBadRequest, code: "validation_failed"},
		{name: "no token", query: startQuery, headers: map[string]string{"Authorization": ""}, status: http.StatusUnauthorized, code: "unauthenticated"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := newService(t, &fakeRepository{}, fakeParticipations{challenges: tt.challenges})
			rec, body := serve(t, svc, http.MethodGet, "/api/v1/me/activities/lock"+tt.query, "", tt.headers)
			if rec.Code != tt.status {
				t.Fatalf("status %d (%s), want %d", rec.Code, rec.Body, tt.status)
			}
			if tt.code != "" && errorCode(body) != tt.code {
				t.Fatalf("body %v, want %s", body, tt.code)
			}
			if tt.want != nil && !reflect.DeepEqual(body, tt.want) {
				t.Fatalf("body %v, want %v", body, tt.want)
			}
		})
	}
}

// No list shows scores by part any more (SC-API-494): neither my activities,
// those of a participant nor those of the challenge carry a `scores` key.
func TestListsCarryNoScores(t *testing.T) {
	c1 := challengeOf(t, "8a0c2f4e-1b3d-4e5f-9a7b-6c8d0e2f4a6b")
	run := storedRun(t)
	run.UserID = participant
	repo := &fakeRepository{listing: []Activity{run}}
	scope := fakeChallenges{scope: c1, members: map[string]Participation{participant: c1}}
	for _, target := range []string{"/api/v1/me/activities", participantActivities, challengeActivities} {
		t.Run(target, func(t *testing.T) {
			// The list of a challenge reads no participation of the actor.
			participations := fakeParticipations{}
			if target == challengeActivities {
				participations = fakeParticipations{t: t, user: "nobody"}
			}
			svc := NewService(repo, fakeProfiles{names: map[string]Name{participant: {}}}, catalogue, participations, scope, &recordedResults{}, clock.NewFake(recordNow))
			rec, body := serve(t, svc, http.MethodGet, target, "", nil)
			items, _ := body["items"].([]any)
			if rec.Code != http.StatusOK || len(items) != 1 {
				t.Fatalf("status %d (%s), want 200 and one activity", rec.Code, rec.Body)
			}
			item, _ := items[0].(map[string]any)
			if _, present := item["scores"]; present {
				t.Errorf("item %v, want no scores key", item)
			}
		})
	}
}
