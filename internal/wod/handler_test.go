package wod

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/damchi/sport-challenge-api/internal/api"
	"github.com/damchi/sport-challenge-api/internal/api/apitest"
	"github.com/damchi/sport-challenge-api/internal/challenge"
	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/platform/auth"
	"github.com/damchi/sport-challenge-api/internal/platform/clock"
	"github.com/damchi/sport-challenge-api/internal/platform/httpx"
)

const challengeID = "8f14e45f-ceea-467a-9a36-dedd4bea2543"

// thrustersJSON is the parts of thrusters(), as a body sends them.
const thrustersJSON = `[{"exercises": [{"code": "thruster", "unit": "reps", "quantity": {"men": 21}}]}]`

type acceptingVerifier struct{}

func (acceptingVerifier) Verify(context.Context, string) (auth.Claims, error) {
	return auth.Claims{Subject: "email|123"}, nil
}

type fakeChallenges struct {
	c   challenge.Challenge
	m   challenge.Membership
	err error
}

func (f fakeChallenges) WithMembership(context.Context, string, string) (challenge.Challenge, challenge.Membership, error) {
	return f.c, f.m, f.err
}

func (f fakeChallenges) LockWithMembership(ctx context.Context, actorID, id string) (challenge.Challenge, challenge.Membership, error) {
	return f.WithMembership(ctx, actorID, id)
}

type fakeRepository struct {
	// repository gives the score methods, no route calls them: unset, they panic.
	repository
	err  error
	wods func() []WOD
	// day and resultCounted are the stored WOD Delete and Update decide on.
	day           string
	resultCounted bool
	// created, when set, receives the WOD Create stores.
	created *WOD
}

// Delete gives decide the WOD of f, unless f.err.
func (f fakeRepository) Delete(ctx context.Context, _, _ string, authorize func(context.Context) error, decide func(StoredWOD) error) error {
	if f.err != nil {
		return f.err
	}
	if err := authorize(ctx); err != nil {
		return err
	}
	return decide(StoredWOD{Day: f.day, ResultCounted: f.resultCounted})
}

// Update is as Delete, for a For Time capped at 10 min, and stores the WOD
// decide gives.
func (f fakeRepository) Update(ctx context.Context, challengeID, id string, _ *time.Time, authorize func(context.Context) error, decide func(StoredWOD) (WOD, bool, error)) (WOD, error) {
	if f.err != nil {
		return WOD{}, f.err
	}
	if err := authorize(ctx); err != nil {
		return WOD{}, err
	}
	forTime := StoredWOD{Day: f.day, Format: FormatForTime, TimeCapSeconds: ptr(600), Parts: thrusters(), ResultCounted: f.resultCounted}
	changed, _, err := decide(forTime)
	if err != nil {
		return WOD{}, err
	}
	changed.ID, changed.ChallengeID = id, challengeID
	return changed, nil
}

// List returns the WODs of f.wods, built anew for each call, of a day
// before before, or all of them when it is "".
func (f fakeRepository) List(_ context.Context, _, _, before string) ([]WOD, error) {
	var out []WOD
	if f.wods != nil {
		for _, w := range f.wods() {
			if before == "" || w.Day < before {
				out = append(out, w)
			}
		}
	}
	return out, f.err
}

// ByID returns the WOD of f.wods of id wodID.
func (f fakeRepository) ByID(ctx context.Context, challengeID, wodID string) (WOD, bool, error) {
	wods, err := f.List(ctx, challengeID, "", "")
	for _, wod := range wods {
		if wod.ID == wodID {
			return wod, true, err
		}
	}
	return WOD{}, false, err
}

// Days returns the days of f.wods.
func (f fakeRepository) Days(ctx context.Context, challengeID string) ([]string, error) {
	wods, err := f.List(ctx, challengeID, "", "")
	days := make([]string, len(wods))
	for index, wod := range wods {
		days[index] = wod.Day
	}
	return days, err
}

func (f fakeRepository) Create(ctx context.Context, build func(context.Context) (WOD, error)) (WOD, error) {
	w, err := build(ctx)
	if err != nil {
		return WOD{}, err
	}
	w.ID = "c4ca4238-a0b9-4382-8dcc-509a6f75849b"
	if f.created != nil && f.err == nil {
		*f.created = w
	}
	return w, f.err
}

type wodsOnly struct {
	*Handler
	apitest.Others
}

// serve serves a request as cmd/api does (authentication, contract
// validation, handler) and checks the response against the contract.
func serve(t *testing.T, svc *Service, method, path, body string, authenticated bool) (int, apperr.Code, string) {
	t.Helper()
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
	r.Use(auth.Protect(nil, auth.Authenticate(acceptingVerifier{}, logger),
		auth.CurrentUser(func(context.Context, auth.Claims, string) (string, error) { return "u-1", nil }, logger)))
	api.RegisterHandlersWithOptions(r, api.NewStrictHandlerWithOptions(wodsOnly{Handler: NewHandler(svc)}, nil, api.StrictGinServerOptions{
		RequestErrorHandlerFunc: httpx.BadRequestHandler(logger, nil), HandlerErrorFunc: httpx.ErrorHandler(logger), ResponseErrorHandlerFunc: httpx.ErrorHandler(logger),
	}), api.GinServerOptions{ErrorHandler: httpx.InvalidParamHandler(logger, nil), Middlewares: []api.MiddlewareFunc{api.MiddlewareFunc(validate)}})

	target := "/api/v1/challenges/" + challengeID + "/wods" + path
	newRequest := func() *http.Request {
		req := httptest.NewRequest(method, target, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		return req
	}
	req := newRequest()
	if authenticated {
		req.Header.Set("Authorization", "Bearer some.access.token")
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	apitest.ValidateResponse(t, newRequest(), rec)
	var out struct {
		Error struct{ Code apperr.Code } `json:"error"`
	}
	if rec.Code == http.StatusNoContent {
		return rec.Code, "", rec.Body.String()
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("body is not JSON: %s", rec.Body)
	}
	return rec.Code, out.Error.Code, rec.Body.String()
}

func TestCreateWod(t *testing.T) {
	toronto, err := time.LoadLocation("America/Toronto")
	if err != nil {
		t.Fatal(err)
	}
	// A CrossFit challenge of 2 weeks from Monday 2026-06-08, read on the
	// Wednesday of week 2: week 1 is locked.
	start := time.Date(2026, 6, 8, 0, 0, 0, 0, toronto)
	crossFit := challenge.Challenge{ID: challengeID, Visibility: challenge.VisibilityPrivate, ReferenceSport: "crossfit", Timezone: "America/Toronto", StartsAt: start, EndsAt: start.AddDate(0, 0, 14)}
	running := crossFit
	running.ReferenceSport = "run"
	creator := challenge.Membership{Creator: true, Participant: challenge.ParticipantActive}
	const valid = `{"day": "2026-06-17", "title": "Fran", "format": "for_time", "time_cap_seconds": 600, "parts": ` + thrustersJSON + `}`
	const created = `{"coach_note":null,"day":"2026-06-17","duration_seconds":null,"editable":true,"format":"for_time","has_counting_result":false,"id":"c4ca4238-a0b9-4382-8dcc-509a6f75849b","max_unit":null,"my_result_activity_id":null,"parts":[{"exercises":[{"code":"thruster","quantity":{"men":21},"unit":"reps"}]}],"scoring":"time","start_interval_seconds":null,"time_cap_seconds":600,"title":%s,"variant":null}`
	tests := []struct {
		name          string
		challenges    fakeChallenges
		repo          fakeRepository
		body          string
		unauthorized  bool
		wantStatus    int
		wantErrorCode apperr.Code
		wantBody      string
		wantFields    string // those of validation_failed, when given
	}{
		{name: "a creator", challenges: fakeChallenges{c: crossFit, m: creator}, body: valid, wantStatus: http.StatusCreated, wantBody: fmt.Sprintf(created, `"Fran"`)},
		{name: "an emom death by, its scoring given", challenges: fakeChallenges{c: crossFit, m: creator}, body: `{"day": "2026-06-17", "format": "emom", "variant": "death_by", "duration_seconds": 720, "parts": [{"exercises": [{"code": "thruster", "unit": "reps"}]}]}`, wantStatus: http.StatusCreated, wantBody: `{"coach_note":null,"day":"2026-06-17","duration_seconds":720,"editable":true,"format":"emom","has_counting_result":false,"id":"c4ca4238-a0b9-4382-8dcc-509a6f75849b","max_unit":null,"my_result_activity_id":null,"parts":[{"exercises":[{"code":"thruster","unit":"reps"}]}],"scoring":"rounds_reps","start_interval_seconds":null,"time_cap_seconds":null,"title":null,"variant":"death_by"}`},
		{name: "a tabata without a variant: total", challenges: fakeChallenges{c: crossFit, m: creator}, body: `{"day": "2026-06-17", "format": "tabata", "parts": [{"exercises": [{"code": "thruster", "unit": "reps"}]}]}`, wantStatus: http.StatusCreated, wantBody: `{"coach_note":null,"day":"2026-06-17","duration_seconds":null,"editable":true,"format":"tabata","has_counting_result":false,"id":"c4ca4238-a0b9-4382-8dcc-509a6f75849b","max_unit":null,"my_result_activity_id":null,"parts":[{"exercises":[{"code":"thruster","unit":"reps"}]}],"scoring":"reps","start_interval_seconds":null,"time_cap_seconds":null,"title":null,"variant":"total"}`},
		{name: "an emom without a variant", challenges: fakeChallenges{c: crossFit, m: creator}, body: `{"day": "2026-06-17", "format": "emom", "duration_seconds": 720, "parts": [{"exercises": [{"code": "thruster", "unit": "reps"}]}]}`, wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed},
		{name: "box jumps, a max in inches (Q-AD)", challenges: fakeChallenges{c: crossFit, m: creator}, body: `{"day": "2026-06-17", "title": "Box jumps", "format": "max", "max_unit": "in", "duration_seconds": 600, "parts": [{"exercises": [{"code": "deadlift", "unit": "reps"}]}]}`, wantStatus: http.StatusCreated, wantBody: `{"coach_note":null,"day":"2026-06-17","duration_seconds":600,"editable":true,"format":"max","has_counting_result":false,"id":"c4ca4238-a0b9-4382-8dcc-509a6f75849b","max_unit":"in","my_result_activity_id":null,"parts":[{"exercises":[{"code":"deadlift","unit":"reps"}]}],"scoring":"max","start_interval_seconds":null,"time_cap_seconds":null,"title":"Box jumps","variant":null}`},
		{name: "a max with a time given (Q-Y)", challenges: fakeChallenges{c: crossFit, m: creator}, body: `{"day": "2026-06-17", "title": "Box jump", "format": "max", "max_unit": "cm", "duration_seconds": 600, "parts": [{"exercises": [{"code": "deadlift", "unit": "reps"}]}]}`, wantStatus: http.StatusCreated, wantBody: `{"coach_note":null,"day":"2026-06-17","duration_seconds":600,"editable":true,"format":"max","has_counting_result":false,"id":"c4ca4238-a0b9-4382-8dcc-509a6f75849b","max_unit":"cm","my_result_activity_id":null,"parts":[{"exercises":[{"code":"deadlift","unit":"reps"}]}],"scoring":"max","start_interval_seconds":null,"time_cap_seconds":null,"title":"Box jump","variant":null}`},
		{name: "a max with a time given of 59 s", challenges: fakeChallenges{c: crossFit, m: creator}, body: `{"day": "2026-06-17", "format": "max", "max_unit": "cm", "duration_seconds": 59, "parts": [{"exercises": [{"code": "deadlift", "unit": "reps"}]}]}`, wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed, wantFields: "duration_seconds"},
		{name: "a max with a time given over 4 h, refused by the contract", challenges: fakeChallenges{c: crossFit, m: creator}, body: `{"day": "2026-06-17", "format": "max", "max_unit": "cm", "duration_seconds": 14401, "parts": [{"exercises": [{"code": "deadlift", "unit": "reps"}]}]}`, wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed, wantFields: "duration_seconds"},
		{name: "no title", challenges: fakeChallenges{c: crossFit, m: creator}, body: strings.Replace(valid, `"title": "Fran", `, "", 1), wantStatus: http.StatusCreated, wantBody: fmt.Sprintf(created, "null")},
		{name: "a coach note (Q-N)", challenges: fakeChallenges{c: crossFit, m: creator}, body: strings.Replace(valid, `"format"`, `"coach_note": "Scale\nthe thrusters", "format"`, 1), wantStatus: http.StatusCreated, wantBody: strings.Replace(fmt.Sprintf(created, `"Fran"`), `{"coach_note":null`, `{"coach_note":"Scale\nthe thrusters"`, 1)},
		{name: "a kind, refused by the contract (Q-X)", challenges: fakeChallenges{c: crossFit, m: creator}, body: strings.Replace(valid, `"format"`, `"kind": "metcon", "format"`, 1), wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed},
		{name: "a blank coach note", challenges: fakeChallenges{c: crossFit, m: creator}, body: strings.Replace(valid, `"format"`, `"coach_note": " ", "format"`, 1), wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed, wantFields: "coach_note"},
		{name: "a description, refused by the contract (Q-AB)", challenges: fakeChallenges{c: crossFit, m: creator}, body: strings.Replace(valid, `"format"`, `"description": "21-15-9", "format"`, 1), wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed},
		{name: "without exercises, refused by the contract (Q-AB)", challenges: fakeChallenges{c: crossFit, m: creator}, body: strings.Replace(valid, `, "parts": `+thrustersJSON, "", 1), wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed, wantFields: "parts"},
		{name: "an empty list of exercises, refused by the contract (Q-AB)", challenges: fakeChallenges{c: crossFit, m: creator}, body: strings.Replace(valid, thrustersJSON, "[]", 1), wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed, wantFields: "parts"},
		{name: "without a format, refused by the contract", challenges: fakeChallenges{c: crossFit, m: creator}, body: strings.Replace(valid, `, "format": "for_time", "time_cap_seconds": 600`, "", 1), wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed, wantFields: "format"},
		{name: "a null format, refused by the contract", challenges: fakeChallenges{c: crossFit, m: creator}, body: strings.Replace(valid, `"format": "for_time"`, `"format": null`, 1), wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed, wantFields: "format"},
		// Trimmed, the title would pass the service: only the technical
		// bound of the contract (200) refuses the 230 characters sent.
		{name: "a title over the 200 characters of the contract, spaces included", challenges: fakeChallenges{c: crossFit, m: creator}, body: strings.Replace(valid, `"Fran"`, `"`+strings.Repeat("a", 80)+strings.Repeat(" ", 150)+`"`, 1), wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed, wantFields: "title"},
		{name: "an empty format, refused by the contract", challenges: fakeChallenges{c: crossFit, m: creator}, body: strings.Replace(valid, `"format": "for_time"`, `"format": ""`, 1), wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed, wantFields: "format"},
		{name: "a part of the former model, refused by the contract (Q-N)", challenges: fakeChallenges{c: crossFit, m: creator}, body: strings.Replace(valid, thrustersJSON, `[{"description": "Thrusters"}]`, 1), wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed},
		{name: "a creator who abandoned", challenges: fakeChallenges{c: crossFit, m: challenge.Membership{Creator: true, Participant: challenge.ParticipantAbandoned}}, body: valid, wantStatus: http.StatusCreated, wantBody: fmt.Sprintf(created, `"Fran"`)},
		{name: "an outsider of a private challenge", challenges: fakeChallenges{c: crossFit}, body: valid, wantStatus: http.StatusNotFound, wantErrorCode: apperr.CodeChallengeNotFound},
		{name: "storage error", challenges: fakeChallenges{c: crossFit, m: creator}, repo: fakeRepository{err: errors.New("connection reset")}, body: valid, wantStatus: http.StatusInternalServerError, wantErrorCode: apperr.CodeInternal},
		{name: "a participant", challenges: fakeChallenges{c: crossFit, m: challenge.Membership{Participant: challenge.ParticipantActive}}, body: valid, wantStatus: http.StatusForbidden, wantErrorCode: apperr.CodeForbidden},
		{name: "unknown challenge", challenges: fakeChallenges{err: apperr.New(apperr.CodeChallengeNotFound, nil)}, body: valid, wantStatus: http.StatusNotFound, wantErrorCode: apperr.CodeChallengeNotFound},
		{name: "not a crossfit challenge", challenges: fakeChallenges{c: running, m: creator}, body: valid, wantStatus: http.StatusUnprocessableEntity, wantErrorCode: apperr.CodeNotCrossFitChallenge},
		{name: "week locked", challenges: fakeChallenges{c: crossFit, m: creator}, body: strings.Replace(valid, "2026-06-17", "2026-06-10", 1), wantStatus: http.StatusUnprocessableEntity, wantErrorCode: apperr.CodeWeekLocked},
		{name: "the amrap of tuesday, as a list of exercises in order (Q-AB)", challenges: fakeChallenges{c: crossFit, m: creator}, body: `{"day": "2026-06-17", "format": "amrap", "duration_seconds": 900, "parts": [{"exercises": [{"code": "strict_pull_up", "unit": "reps", "quantity": {"men": 6}}, {"code": "dumbbell_bench_press", "unit": "reps", "quantity": {"men": 8}}, {"code": "air_bike", "unit": "calories", "quantity": {"men": 12, "women": 10}}]}], "title": "AMRAP"}`, wantStatus: http.StatusCreated, wantBody: `{"coach_note":null,"day":"2026-06-17","duration_seconds":900,"editable":true,"format":"amrap","has_counting_result":false,"id":"c4ca4238-a0b9-4382-8dcc-509a6f75849b","max_unit":null,"my_result_activity_id":null,"parts":[{"exercises":[{"code":"strict_pull_up","quantity":{"men":6},"unit":"reps"},{"code":"dumbbell_bench_press","quantity":{"men":8},"unit":"reps"},{"code":"air_bike","quantity":{"men":12,"women":10},"unit":"calories"}]}],"scoring":"rounds_reps","start_interval_seconds":null,"time_cap_seconds":null,"title":"AMRAP","variant":null}`},
		{name: "a created exercise, its name cleaned (Q-AC)", challenges: fakeChallenges{c: crossFit, m: creator}, body: `{"day": "2026-06-17", "title": "Sled", "format": "for_time", "parts": [{"exercises": [{"name": " Sled  push ", "unit": "meters", "quantity": {"men": 20, "women": 15}}]}]}`, wantStatus: http.StatusCreated, wantBody: `{"coach_note":null,"day":"2026-06-17","duration_seconds":null,"editable":true,"format":"for_time","has_counting_result":false,"id":"c4ca4238-a0b9-4382-8dcc-509a6f75849b","max_unit":null,"my_result_activity_id":null,"parts":[{"exercises":[{"name":"Sled push","quantity":{"men":20,"women":15},"unit":"meters"}]}],"scoring":"time","start_interval_seconds":null,"time_cap_seconds":null,"title":"Sled","variant":null}`},
		{name: "an amrap of one exercise, its quantity optional", challenges: fakeChallenges{c: crossFit, m: creator}, body: `{"day": "2026-06-17", "title": "DU", "format": "amrap", "duration_seconds": 300, "parts": [{"exercises": [{"code": "double_under", "unit": "reps"}]}]}`, wantStatus: http.StatusCreated, wantBody: `{"coach_note":null,"day":"2026-06-17","duration_seconds":300,"editable":true,"format":"amrap","has_counting_result":false,"id":"c4ca4238-a0b9-4382-8dcc-509a6f75849b","max_unit":null,"my_result_activity_id":null,"parts":[{"exercises":[{"code":"double_under","unit":"reps"}]}],"scoring":"rounds_reps","start_interval_seconds":null,"time_cap_seconds":null,"title":"DU","variant":null}`},
		{name: "loads, heights and scaled versions, read back with their unit (Q-AD, Q-AE)", challenges: fakeChallenges{c: crossFit, m: creator}, body: `{"day": "2026-06-17", "title": "WOD", "format": "for_time", "parts": [{"exercises": [{"code": "back_squat", "unit": "reps", "quantity": {"men": 10}, "load": {"men": 135, "women": 95, "unit": "lbs"}, "scaled": {"load": {"men": 95, "women": 65, "unit": "lbs"}}}, {"code": "box_jump", "unit": "reps", "quantity": {"men": 15}, "height": {"men": 30, "women": 24, "unit": "in"}, "scaled": {"height": {"men": 24, "women": 20, "unit": "in"}}}, {"code": "toes_to_bar", "unit": "reps", "quantity": {"men": 10}, "scaled": {"name": "Hanging knee raises"}}, {"code": "deadlift", "unit": "reps", "quantity": {"men": 5}, "load": {"men": 62.5, "unit": "kg"}}]}]}`, wantStatus: http.StatusCreated, wantBody: `{"coach_note":null,"day":"2026-06-17","duration_seconds":null,"editable":true,"format":"for_time","has_counting_result":false,"id":"c4ca4238-a0b9-4382-8dcc-509a6f75849b","max_unit":null,"my_result_activity_id":null,"parts":[{"exercises":[{"code":"back_squat","load":{"men":135,"unit":"lbs","women":95},"quantity":{"men":10},"scaled":{"load":{"men":95,"unit":"lbs","women":65}},"unit":"reps"},{"code":"box_jump","height":{"men":30,"unit":"in","women":24},"quantity":{"men":15},"scaled":{"height":{"men":24,"unit":"in","women":20}},"unit":"reps"},{"code":"toes_to_bar","quantity":{"men":10},"scaled":{"name":"Hanging knee raises"},"unit":"reps"},{"code":"deadlift","load":{"men":62.5,"unit":"kg"},"quantity":{"men":5},"unit":"reps"}]}],"scoring":"time","start_interval_seconds":null,"time_cap_seconds":null,"title":"WOD","variant":null}`},
		{name: "a load not by 0.5", challenges: fakeChallenges{c: crossFit, m: creator}, body: `{"day": "2026-06-17", "title": "WOD", "format": "for_time", "parts": [{"exercises": [{"code": "deadlift", "unit": "reps", "quantity": {"men": 5}, "load": {"men": 100.25, "unit": "kg"}}]}]}`, wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed, wantFields: "parts.0.exercises.0.load"},
		{name: "an empty scaled version", challenges: fakeChallenges{c: crossFit, m: creator}, body: `{"day": "2026-06-17", "title": "WOD", "format": "for_time", "parts": [{"exercises": [{"code": "thruster", "unit": "reps", "quantity": {"men": 21}, "scaled": {}}]}]}`, wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed, wantFields: "parts.0.exercises.0.scaled"},
		{name: "a max with a load", challenges: fakeChallenges{c: crossFit, m: creator}, body: `{"day": "2026-06-17", "title": "Deadlift", "format": "max", "max_unit": "kg", "parts": [{"exercises": [{"code": "deadlift", "unit": "reps", "load": {"men": 100, "unit": "kg"}}]}]}`, wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed, wantFields: "parts.0.exercises.0.load"},
		{name: "a rep scheme, 2-4-6-8-10-12 thrusters and bar muscle-ups (Q-AF)", challenges: fakeChallenges{c: crossFit, m: creator}, body: `{"day": "2026-06-17", "title": "WOD", "format": "for_time", "parts": [{"rounds": 6, "reps_scheme": [2, 4, 6, 8, 10, 12], "exercises": [{"code": "thruster", "unit": "reps"}, {"code": "bar_muscle_up", "unit": "reps"}]}]}`, wantStatus: http.StatusCreated, wantBody: `{"coach_note":null,"day":"2026-06-17","duration_seconds":null,"editable":true,"format":"for_time","has_counting_result":false,"id":"c4ca4238-a0b9-4382-8dcc-509a6f75849b","max_unit":null,"my_result_activity_id":null,"parts":[{"exercises":[{"code":"thruster","unit":"reps"},{"code":"bar_muscle_up","unit":"reps"}],"reps_scheme":[2,4,6,8,10,12],"rounds":6}],"scoring":"time","start_interval_seconds":null,"time_cap_seconds":null,"title":"WOD","variant":null}`},
		{name: "two parts, 1 km of run then 3 sets (Q-AH)", challenges: fakeChallenges{c: crossFit, m: creator}, body: `{"day": "2026-06-17", "title": "WOD", "format": "for_time", "parts": [{"exercises": [{"code": "run", "unit": "meters", "quantity": {"men": 1000}}]}, {"rounds": 3, "exercises": [{"code": "ghd_sit_up", "unit": "reps", "quantity": {"men": 30}}, {"code": "deadlift", "unit": "reps", "quantity": {"men": 7}}]}]}`, wantStatus: http.StatusCreated, wantBody: `{"coach_note":null,"day":"2026-06-17","duration_seconds":null,"editable":true,"format":"for_time","has_counting_result":false,"id":"c4ca4238-a0b9-4382-8dcc-509a6f75849b","max_unit":null,"my_result_activity_id":null,"parts":[{"exercises":[{"code":"run","quantity":{"men":1000},"unit":"meters"}]},{"exercises":[{"code":"ghd_sit_up","quantity":{"men":30},"unit":"reps"},{"code":"deadlift","quantity":{"men":7},"unit":"reps"}],"rounds":3}],"scoring":"time","start_interval_seconds":null,"time_cap_seconds":null,"title":"WOD","variant":null}`},
		{name: "deadlift 5 x 3, every 2 min, displayed only (Q-AF)", challenges: fakeChallenges{c: crossFit, m: creator}, body: `{"day": "2026-06-17", "title": "WOD", "format": "max", "max_unit": "lbs", "start_interval_seconds": 120, "parts": [{"rounds": 5, "exercises": [{"code": "deadlift", "unit": "reps", "quantity": {"men": 3}}]}]}`, wantStatus: http.StatusCreated, wantBody: `{"coach_note":null,"day":"2026-06-17","duration_seconds":null,"editable":true,"format":"max","has_counting_result":false,"id":"c4ca4238-a0b9-4382-8dcc-509a6f75849b","max_unit":"lbs","my_result_activity_id":null,"parts":[{"exercises":[{"code":"deadlift","quantity":{"men":3},"unit":"reps"}],"rounds":5}],"scoring":"max","start_interval_seconds":120,"time_cap_seconds":null,"title":"WOD","variant":null}`},
		{name: "5 sets for time, every 3 min 30, one time per set (Q-AG)", challenges: fakeChallenges{c: crossFit, m: creator}, body: `{"day": "2026-06-17", "title": "WOD", "format": "for_time", "start_interval_seconds": 210, "parts": [{"rounds": 5, "exercises": [{"code": "run", "unit": "meters", "quantity": {"men": 400}}]}]}`, wantStatus: http.StatusCreated, wantBody: `{"coach_note":null,"day":"2026-06-17","duration_seconds":null,"editable":true,"format":"for_time","has_counting_result":false,"id":"c4ca4238-a0b9-4382-8dcc-509a6f75849b","max_unit":null,"my_result_activity_id":null,"parts":[{"exercises":[{"code":"run","quantity":{"men":400},"unit":"meters"}],"rounds":5}],"scoring":"set_times","start_interval_seconds":210,"time_cap_seconds":null,"title":"WOD","variant":null}`},
		{name: "a start interval of a for time with a time cap", challenges: fakeChallenges{c: crossFit, m: creator}, body: `{"day": "2026-06-17", "title": "WOD", "format": "for_time", "time_cap_seconds": 1200, "start_interval_seconds": 210, "parts": [{"rounds": 5, "exercises": [{"code": "run", "unit": "meters", "quantity": {"men": 400}}]}]}`, wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed, wantFields: "start_interval_seconds"},
		{name: "sets of the last part of an amrap", challenges: fakeChallenges{c: crossFit, m: creator}, body: `{"day": "2026-06-17", "title": "WOD", "format": "amrap", "duration_seconds": 900, "parts": [{"rounds": 3, "exercises": [{"code": "thruster", "unit": "reps", "quantity": {"men": 10}}]}]}`, wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed, wantFields: "parts.0.rounds"},
		{name: "fewer reps than sets", challenges: fakeChallenges{c: crossFit, m: creator}, body: `{"day": "2026-06-17", "title": "WOD", "format": "for_time", "parts": [{"rounds": 3, "reps_scheme": [21, 15], "exercises": [{"code": "thruster", "unit": "reps"}]}]}`, wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed, wantFields: "parts.0.reps_scheme"},
		{name: "two parts of an emom", challenges: fakeChallenges{c: crossFit, m: creator}, body: `{"day": "2026-06-17", "title": "WOD", "format": "emom", "variant": "max_reps", "duration_seconds": 600, "parts": [{"exercises": [{"code": "thruster", "unit": "reps"}]}, {"exercises": [{"code": "row", "unit": "calories"}]}]}`, wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed, wantFields: "parts"},
		{name: "an unknown code", challenges: fakeChallenges{c: crossFit, m: creator}, body: `{"day": "2026-06-17", "title": "WOD", "format": "for_time", "parts": [{"exercises": [{"code": "burpee", "unit": "reps", "quantity": {"men": 10}}]}]}`, wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed, wantFields: "parts.0.exercises.0.code"},
		{name: "a code and a name", challenges: fakeChallenges{c: crossFit, m: creator}, body: `{"day": "2026-06-17", "title": "WOD", "format": "for_time", "parts": [{"exercises": [{"code": "thruster", "name": "Thruster", "unit": "reps", "quantity": {"men": 10}}]}]}`, wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed, wantFields: "parts.0.exercises.0.code"},
		{name: "neither a code nor a name", challenges: fakeChallenges{c: crossFit, m: creator}, body: `{"day": "2026-06-17", "title": "WOD", "format": "for_time", "parts": [{"exercises": [{"code": "thruster", "unit": "reps", "quantity": {"men": 21}}, {"unit": "reps", "quantity": {"men": 10}}]}]}`, wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed, wantFields: "parts.0.exercises.1.code"},
		{name: "a unit the catalogue refuses", challenges: fakeChallenges{c: crossFit, m: creator}, body: `{"day": "2026-06-17", "title": "WOD", "format": "for_time", "parts": [{"exercises": [{"code": "strict_pull_up", "unit": "meters", "quantity": {"men": 10}}]}]}`, wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed, wantFields: "parts.0.exercises.0.unit"},
		{name: "a for time without a quantity", challenges: fakeChallenges{c: crossFit, m: creator}, body: `{"day": "2026-06-17", "title": "WOD", "format": "for_time", "parts": [{"exercises": [{"code": "thruster", "unit": "reps"}]}]}`, wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed, wantFields: "parts.0.exercises.0.quantity"},
		{name: "a quantity over its bound", challenges: fakeChallenges{c: crossFit, m: creator}, body: `{"day": "2026-06-17", "title": "WOD", "format": "for_time", "parts": [{"exercises": [{"code": "thruster", "unit": "reps", "quantity": {"men": 10001}}]}]}`, wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed, wantFields: "parts.0.exercises.0.quantity"},
		{name: "a part without exercises, refused by the contract", challenges: fakeChallenges{c: crossFit, m: creator}, body: `{"day": "2026-06-17", "title": "Rest", "format": "for_time", "parts": [{"exercises": []}]}`, wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed},
		{name: "not authenticated", body: valid, unauthorized: true, wantStatus: http.StatusUnauthorized, wantErrorCode: apperr.CodeUnauthenticated},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := NewService(tt.challenges, tt.repo, clock.NewFake(time.Date(2026, 6, 17, 16, 0, 0, 0, time.UTC)))
			status, code, body := serve(t, svc, http.MethodPost, "", tt.body, !tt.unauthorized)
			if status != tt.wantStatus || code != tt.wantErrorCode {
				t.Fatalf("got %d %q, want %d %q", status, code, tt.wantStatus, tt.wantErrorCode)
			}
			if tt.wantBody != "" && strings.TrimSpace(body) != tt.wantBody {
				t.Fatalf("body %s, want %s", body, tt.wantBody)
			}
			if tt.wantFields != "" && !strings.Contains(body, `"fields":"`+tt.wantFields+`"`) {
				t.Errorf("body %s, want validation_failed on %s", body, tt.wantFields)
			}
		})
	}
}

func TestListWods(t *testing.T) {
	toronto, err := time.LoadLocation("America/Toronto")
	if err != nil {
		t.Fatal(err)
	}
	// A CrossFit challenge of 3 weeks from Monday 2026-06-08, read on the
	// Wednesday of week 2: week 1 is locked, week 3 not visible to all yet.
	// Week 1 locks on Monday 2026-06-15 at 7 am in Toronto.
	wednesday := time.Date(2026, 6, 17, 16, 0, 0, 0, time.UTC)
	beforeLock := time.Date(2026, 6, 15, 6, 59, 0, 0, toronto)
	atLock := time.Date(2026, 6, 15, 7, 0, 0, 0, toronto)
	start := time.Date(2026, 6, 8, 0, 0, 0, 0, toronto)
	crossFit := challenge.Challenge{ID: challengeID, Visibility: challenge.VisibilityPrivate, ReferenceSport: "crossfit", Timezone: "America/Toronto", StartsAt: start, EndsAt: start.AddDate(0, 0, 21)}
	public, running := crossFit, crossFit
	public.Visibility = challenge.VisibilityPublic
	running.ReferenceSport = "run"
	program := func() []WOD {
		wod := func(id, day string) WOD {
			return WOD{ID: "c4ca4238-a0b9-4382-8dcc-509a6f75849" + id, Day: day, Format: FormatForTime}
		}
		counted := wod("b", "2026-06-16")
		counted.Authors.Active = true
		counted.MyResultActivityID = ptr("7d1c4f2a-0b9e-4c3d-8a1f-2e3d4c5b6a79")
		return []WOD{wod("a", "2026-06-09"), wod("d", "2026-06-10"), counted, wod("c", "2026-06-23")}
	}
	repo := fakeRepository{wods: program}
	// Each WOD as its day, whether it is editable, then whether one of its
	// results counts, and the activity of the result of the reader if any.
	const all = "2026-06-09:false|false 2026-06-10:false|false 2026-06-16:true|true|7d1c4f2a-0b9e-4c3d-8a1f-2e3d4c5b6a79 2026-06-23:true|false"
	tests := []struct {
		name          string
		challenges    fakeChallenges
		repo          fakeRepository
		now           time.Time
		unauthorized  bool
		wantStatus    int
		wantErrorCode apperr.Code
		want          string
	}{
		{name: "a creator sees the next weeks", challenges: fakeChallenges{c: crossFit, m: challenge.Membership{Creator: true}}, repo: repo, wantStatus: http.StatusOK, want: all},
		{name: "the past week not locked yet, before 7 am", challenges: fakeChallenges{c: crossFit, m: challenge.Membership{Creator: true}}, repo: repo, now: beforeLock, wantStatus: http.StatusOK, want: "2026-06-09:true|false 2026-06-10:true|false 2026-06-16:true|true|7d1c4f2a-0b9e-4c3d-8a1f-2e3d4c5b6a79 2026-06-23:true|false"},
		{name: "the past week locked at 7 am", challenges: fakeChallenges{c: crossFit, m: challenge.Membership{Creator: true}}, repo: repo, now: atLock, wantStatus: http.StatusOK, want: all},
		{name: "a participant: not the next weeks", challenges: fakeChallenges{c: crossFit, m: challenge.Membership{Participant: challenge.ParticipantActive}}, repo: repo, wantStatus: http.StatusOK, want: "2026-06-09:false|false 2026-06-10:false|false 2026-06-16:true|true|7d1c4f2a-0b9e-4c3d-8a1f-2e3d4c5b6a79"},
		{name: "not a crossfit challenge", challenges: fakeChallenges{c: running, m: challenge.Membership{Creator: true}}, repo: repo, wantStatus: http.StatusOK},
		{name: "no wod", challenges: fakeChallenges{c: crossFit, m: challenge.Membership{Creator: true}}, wantStatus: http.StatusOK},
		{name: "an invited user", challenges: fakeChallenges{c: crossFit, m: challenge.Membership{Invited: true}}, repo: repo, wantStatus: http.StatusNotFound, wantErrorCode: apperr.CodeNotFound},
		{name: "a reader of a public challenge", challenges: fakeChallenges{c: public}, repo: repo, wantStatus: http.StatusNotFound, wantErrorCode: apperr.CodeNotFound},
		{name: "an outsider of a private challenge", challenges: fakeChallenges{c: crossFit}, repo: repo, wantStatus: http.StatusNotFound, wantErrorCode: apperr.CodeChallengeNotFound},
		{name: "storage error", challenges: fakeChallenges{c: crossFit, m: challenge.Membership{Creator: true}}, repo: fakeRepository{err: errors.New("connection reset")}, wantStatus: http.StatusInternalServerError, wantErrorCode: apperr.CodeInternal},
		{name: "not authenticated", unauthorized: true, wantStatus: http.StatusUnauthorized, wantErrorCode: apperr.CodeUnauthenticated},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			now := tt.now
			if now.IsZero() {
				now = wednesday
			}
			svc := NewService(tt.challenges, tt.repo, clock.NewFake(now))
			status, code, body := serve(t, svc, http.MethodGet, "", "", !tt.unauthorized)
			if status != tt.wantStatus || code != tt.wantErrorCode {
				t.Fatalf("got %d %q, want %d %q", status, code, tt.wantStatus, tt.wantErrorCode)
			}
			if status != http.StatusOK {
				return
			}
			var out struct {
				Wods []struct {
					Day                string
					Editable           bool
					HasCountingResult  bool    `json:"has_counting_result"`
					MyResultActivityID *string `json:"my_result_activity_id"`
				}
			}
			if err := json.Unmarshal([]byte(body), &out); err != nil || out.Wods == nil {
				t.Fatalf("body %s: %v", body, err)
			}
			var got []string
			for _, w := range out.Wods {
				got = append(got, fmt.Sprintf("%s:%t|%t", w.Day, w.Editable, w.HasCountingResult))
				if w.MyResultActivityID != nil {
					got[len(got)-1] += "|" + *w.MyResultActivityID
				}
			}
			if strings.Join(got, " ") != tt.want {
				t.Errorf("got %q, want %q", strings.Join(got, " "), tt.want)
			}
		})
	}
}

func TestListWodCoachNote(t *testing.T) {
	start := time.Date(2026, 6, 8, 0, 0, 0, 0, time.UTC)
	crossFit := challenge.Challenge{ID: challengeID, Visibility: challenge.VisibilityPrivate, ReferenceSport: "crossfit", Timezone: "UTC", StartsAt: start, EndsAt: start.AddDate(0, 0, 7)}
	repo := fakeRepository{wods: func() []WOD {
		return []WOD{
			{ID: "c4ca4238-a0b9-4382-8dcc-509a6f75849b", Day: "2026-06-09", Format: FormatForTime, CoachNote: ptr("135/95 lbs")},
			{ID: "eccbc87e-4b5c-4e2f-a83f-1b2a3c4d5e6f", Day: "2026-06-09", Format: FormatForTime},
		}
	}}
	svc := NewService(fakeChallenges{c: crossFit, m: challenge.Membership{Creator: true}}, repo, clock.NewFake(start.Add(time.Hour)))
	status, _, body := serve(t, svc, http.MethodGet, "", "", true)
	labeled := `"coach_note":"135/95 lbs","day":"2026-06-09","duration_seconds"`
	plain := `"coach_note":null,"day":"2026-06-09","duration_seconds"`
	if status != http.StatusOK || !strings.Contains(body, labeled) || !strings.Contains(body, plain) || strings.Contains(body, `"kind"`) || strings.Contains(body, `"description"`) {
		t.Errorf("got %d %s, want the coach note of wod 1, none for wod 2, no kind (Q-X) nor description (Q-AB)", status, body)
	}
}

func TestDeleteWod(t *testing.T) {
	toronto, err := time.LoadLocation("America/Toronto")
	if err != nil {
		t.Fatal(err)
	}
	// A CrossFit challenge of 2 weeks from Monday 2026-06-08, read on the
	// Wednesday of week 2: week 1 is locked.
	start := time.Date(2026, 6, 8, 0, 0, 0, 0, toronto)
	crossFit := challenge.Challenge{ID: challengeID, Visibility: challenge.VisibilityPrivate, ReferenceSport: "crossfit", Timezone: "America/Toronto", StartsAt: start, EndsAt: start.AddDate(0, 0, 14)}
	running := crossFit
	running.ReferenceSport = "run"
	creator := challenge.Membership{Creator: true, Participant: challenge.ParticipantActive}
	week2 := fakeRepository{day: "2026-06-17"}
	tests := []struct {
		name          string
		challenges    fakeChallenges
		repo          fakeRepository
		path          string
		unauthorized  bool
		wantStatus    int
		wantErrorCode apperr.Code
	}{
		{name: "a creator", challenges: fakeChallenges{c: crossFit, m: creator}, repo: week2, wantStatus: http.StatusNoContent},
		{name: "a wod id that is not a uuid", challenges: fakeChallenges{c: crossFit, m: creator}, repo: week2, path: "/fran", wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed},
		{name: "a creator who abandoned", challenges: fakeChallenges{c: crossFit, m: challenge.Membership{Creator: true, Participant: challenge.ParticipantAbandoned}}, repo: week2, wantStatus: http.StatusNoContent},
		{name: "a result counted", challenges: fakeChallenges{c: crossFit, m: creator}, repo: fakeRepository{day: "2026-06-17", resultCounted: true}, wantStatus: http.StatusUnprocessableEntity, wantErrorCode: apperr.CodeWODScored},
		{name: "week locked", challenges: fakeChallenges{c: crossFit, m: creator}, repo: fakeRepository{day: "2026-06-10"}, wantStatus: http.StatusUnprocessableEntity, wantErrorCode: apperr.CodeWeekLocked},
		{name: "no such wod in the challenge", challenges: fakeChallenges{c: crossFit, m: creator}, repo: fakeRepository{err: errWODNotFound}, wantStatus: http.StatusNotFound, wantErrorCode: apperr.CodeWODNotFound},
		{name: "a participant", challenges: fakeChallenges{c: crossFit, m: challenge.Membership{Participant: challenge.ParticipantActive}}, repo: week2, wantStatus: http.StatusForbidden, wantErrorCode: apperr.CodeForbidden},
		{name: "an outsider of a private challenge", challenges: fakeChallenges{c: crossFit}, repo: week2, wantStatus: http.StatusNotFound, wantErrorCode: apperr.CodeChallengeNotFound},
		{name: "not a crossfit challenge", challenges: fakeChallenges{c: running, m: creator}, repo: week2, wantStatus: http.StatusUnprocessableEntity, wantErrorCode: apperr.CodeNotCrossFitChallenge},
		{name: "storage error", challenges: fakeChallenges{c: crossFit, m: creator}, repo: fakeRepository{err: errors.New("connection reset")}, wantStatus: http.StatusInternalServerError, wantErrorCode: apperr.CodeInternal},
		{name: "not authenticated", unauthorized: true, wantStatus: http.StatusUnauthorized, wantErrorCode: apperr.CodeUnauthenticated},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := NewService(tt.challenges, tt.repo, clock.NewFake(time.Date(2026, 6, 17, 16, 0, 0, 0, time.UTC)))
			path := "/c4ca4238-a0b9-4382-8dcc-509a6f75849b"
			if tt.path != "" {
				path = tt.path
			}
			status, code, _ := serve(t, svc, http.MethodDelete, path, "", !tt.unauthorized)
			if status != tt.wantStatus || code != tt.wantErrorCode {
				t.Fatalf("got %d %q, want %d %q", status, code, tt.wantStatus, tt.wantErrorCode)
			}
		})
	}
}

func TestUpdateWod(t *testing.T) {
	// As in TestDeleteWod, in UTC: week 1 is locked, week 2 in progress.
	start := time.Date(2026, 6, 8, 0, 0, 0, 0, time.UTC)
	crossFit := challenge.Challenge{ID: challengeID, Visibility: challenge.VisibilityPrivate, ReferenceSport: "crossfit", Timezone: "UTC", StartsAt: start, EndsAt: start.AddDate(0, 0, 14)}
	running := crossFit
	running.ReferenceSport = "run"
	creator := fakeChallenges{c: crossFit, m: challenge.Membership{Creator: true, Participant: challenge.ParticipantActive}}
	free, scored := fakeRepository{day: "2026-06-17"}, fakeRepository{day: "2026-06-17", resultCounted: true}
	const valid = `{"day": "2026-06-17", "title": "Fran", "format": "for_time", "time_cap_seconds": 600, "parts": ` + thrustersJSON + `}`
	const updated = `{"coach_note":null,"day":"2026-06-17","duration_seconds":null,"editable":true,"format":"for_time","has_counting_result":false,"id":"c4ca4238-a0b9-4382-8dcc-509a6f75849b","max_unit":null,"my_result_activity_id":null,"parts":[{"exercises":[{"code":"thruster","quantity":{"men":21},"unit":"reps"}]}],"scoring":"time","start_interval_seconds":null,"time_cap_seconds":600,"title":"Fran","variant":null}`
	// The same, one of its results counting.
	counted := strings.Replace(updated, `"has_counting_result":false`, `"has_counting_result":true`, 1)
	tests := []struct {
		name          string
		challenges    fakeChallenges
		repo          fakeRepository
		body          string
		wantStatus    int
		wantErrorCode apperr.Code
		wantBody      string
		wantFields    string // those of validation_failed, when given
	}{
		{name: "no result counted", challenges: creator, repo: free, body: valid, wantStatus: http.StatusOK, wantBody: updated},
		{name: "a result counted: its texts still change", challenges: creator, repo: scored, body: valid, wantStatus: http.StatusOK, wantBody: counted},
		{name: "a kind, refused by the contract (Q-X)", challenges: creator, repo: free, body: strings.Replace(valid, `"format"`, `"kind": "metcon", "format"`, 1), wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed},
		{name: "a result counted: its coach note still changes (Q-H, Q-N)", challenges: creator, repo: scored, body: strings.Replace(valid, `"format"`, `"coach_note": "Heavy", "format"`, 1), wantStatus: http.StatusOK, wantBody: strings.Replace(counted, `{"coach_note":null`, `{"coach_note":"Heavy"`, 1)},
		{name: "without a format, refused by the contract", challenges: creator, repo: free, body: strings.Replace(valid, `, "format": "for_time", "time_cap_seconds": 600`, "", 1), wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed, wantFields: "format"},
		{name: "a null format, refused by the contract", challenges: creator, repo: free, body: strings.Replace(valid, `"format": "for_time"`, `"format": null`, 1), wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed, wantFields: "format"},
		{name: "an empty format, refused by the contract", challenges: creator, repo: free, body: strings.Replace(valid, `"format": "for_time"`, `"format": ""`, 1), wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed, wantFields: "format"},
		{name: "a part of the former model, refused by the contract (Q-N)", challenges: creator, repo: free, body: strings.Replace(valid, thrustersJSON, `[{"id": "c81e728d-9d4c-4f63-ae5b-0c0b6b9b6c00", "description": "Thrusters"}]`, 1), wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed},
		{name: "made an emom death by", challenges: creator, repo: free, body: `{"day": "2026-06-17", "format": "emom", "variant": "death_by", "duration_seconds": 720, "parts": [{"exercises": [{"code": "thruster", "unit": "reps"}]}]}`, wantStatus: http.StatusOK},
		{name: "made an emom without a duration", challenges: creator, repo: free, body: `{"day": "2026-06-17", "format": "emom", "variant": "death_by", "parts": [{"exercises": [{"code": "thruster", "unit": "reps"}]}]}`, wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed},
		{name: "the title removed (Q-AB)", challenges: creator, repo: free, body: strings.Replace(valid, `"title": "Fran", `, "", 1), wantStatus: http.StatusOK, wantBody: strings.Replace(updated, `"title":"Fran"`, `"title":null`, 1)},
		{name: "a result counted: another title (Q-H)", challenges: creator, repo: scored, body: strings.Replace(valid, `"Fran"`, `"Fran 2"`, 1), wantStatus: http.StatusOK, wantBody: strings.Replace(counted, `"Fran"`, `"Fran 2"`, 1)},
		{name: "without exercises, refused by the contract (Q-AB)", challenges: creator, repo: free, body: strings.Replace(valid, `, "parts": `+thrustersJSON, "", 1), wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed, wantFields: "parts"},
		{name: "a description, refused by the contract (Q-AB)", challenges: creator, repo: free, body: strings.Replace(valid, `"format"`, `"description": "21-15-9", "format"`, 1), wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed},
		{name: "a participant", challenges: fakeChallenges{c: crossFit, m: challenge.Membership{Participant: challenge.ParticipantActive}}, repo: free, body: valid, wantStatus: http.StatusForbidden, wantErrorCode: apperr.CodeForbidden},
		{name: "an outsider of a private challenge", challenges: fakeChallenges{c: crossFit}, repo: free, body: valid, wantStatus: http.StatusNotFound, wantErrorCode: apperr.CodeChallengeNotFound},
		{name: "unknown or deleted challenge", challenges: fakeChallenges{err: apperr.New(apperr.CodeChallengeNotFound, nil)}, repo: free, body: valid, wantStatus: http.StatusNotFound, wantErrorCode: apperr.CodeChallengeNotFound},
		{name: "no such wod in the challenge", challenges: creator, repo: fakeRepository{err: errWODNotFound}, body: valid, wantStatus: http.StatusNotFound, wantErrorCode: apperr.CodeWODNotFound},
		// The WOD is found before the change is judged, as DELETE does.
		{name: "no such wod, moved into a locked week", challenges: creator, repo: fakeRepository{err: errWODNotFound}, body: strings.Replace(valid, "2026-06-17", "2026-06-10", 1), wantStatus: http.StatusNotFound, wantErrorCode: apperr.CodeWODNotFound},
		{name: "no such wod, a day out of the challenge", challenges: creator, repo: fakeRepository{err: errWODNotFound}, body: strings.Replace(valid, "2026-06-17", "2026-07-30", 1), wantStatus: http.StatusNotFound, wantErrorCode: apperr.CodeWODNotFound},
		{name: "not a crossfit challenge", challenges: fakeChallenges{c: running, m: creator.m}, repo: free, body: valid, wantStatus: http.StatusUnprocessableEntity, wantErrorCode: apperr.CodeNotCrossFitChallenge},
		{name: "week locked", challenges: creator, repo: fakeRepository{day: "2026-06-10"}, body: valid, wantStatus: http.StatusUnprocessableEntity, wantErrorCode: apperr.CodeWeekLocked},
		{name: "moved into a locked week", challenges: creator, repo: free, body: strings.Replace(valid, "2026-06-17", "2026-06-10", 1), wantStatus: http.StatusUnprocessableEntity, wantErrorCode: apperr.CodeWeekLocked},
		{name: "moved to a past day of the week in progress", challenges: creator, repo: free, body: strings.Replace(valid, "2026-06-17", "2026-06-16", 1), wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed},
		{name: "a wod a result of which counts, moved within its week", challenges: creator, repo: scored, body: strings.Replace(valid, "2026-06-17", "2026-06-18", 1), wantStatus: http.StatusOK, wantBody: strings.Replace(counted, "2026-06-17", "2026-06-18", 1)},
		{name: "a result counted: another time cap", challenges: creator, repo: scored, body: strings.Replace(valid, `"time_cap_seconds": 600`, `"time_cap_seconds": 900`, 1), wantStatus: http.StatusUnprocessableEntity, wantErrorCode: apperr.CodeWODScored},
		{name: "storage error", challenges: creator, repo: fakeRepository{err: errors.New("connection reset")}, body: valid, wantStatus: http.StatusInternalServerError, wantErrorCode: apperr.CodeInternal},
		{name: "not authenticated", body: valid, wantStatus: http.StatusUnauthorized, wantErrorCode: apperr.CodeUnauthenticated},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := NewService(tt.challenges, tt.repo, clock.NewFake(time.Date(2026, 6, 17, 16, 0, 0, 0, time.UTC)))
			status, code, body := serve(t, svc, http.MethodPatch, "/c4ca4238-a0b9-4382-8dcc-509a6f75849b", tt.body, tt.wantStatus != http.StatusUnauthorized)
			if status != tt.wantStatus || code != tt.wantErrorCode {
				t.Fatalf("got %d %q, want %d %q", status, code, tt.wantStatus, tt.wantErrorCode)
			}
			if tt.wantBody != "" && strings.TrimSpace(body) != tt.wantBody {
				t.Fatalf("body %s, want %s", body, tt.wantBody)
			}
			if tt.wantFields != "" && !strings.Contains(body, `"fields":"`+tt.wantFields+`"`) {
				t.Errorf("body %s, want validation_failed on %s", body, tt.wantFields)
			}
		})
	}
}

// A stored WOD without a way of counting is no case of the product: an
// internal error rather than a WOD without its scoring.
func TestToAPIWithoutScoring(t *testing.T) {
	stored := WOD{ID: "c4ca4238-a0b9-4382-8dcc-509a6f75849b", Day: "2026-06-09", Format: FormatEMOM}
	if got, err := toAPI(stored); err == nil {
		t.Errorf("toAPI(an EMOM without a variant) = %+v, want an error", got)
	}
}
