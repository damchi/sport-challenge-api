package exercise

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/damchi/sport-challenge-api/internal/api"
	"github.com/damchi/sport-challenge-api/internal/api/apitest"
	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/platform/auth"
	"github.com/damchi/sport-challenge-api/internal/platform/clock"
	"github.com/damchi/sport-challenge-api/internal/platform/httpx"
)

type acceptingVerifier struct{}

func (acceptingVerifier) Verify(context.Context, string) (auth.Claims, error) {
	return auth.Claims{Subject: "email|123"}, nil
}

// exercisesOnly completes the contract with the operations of other modules,
// never called here.
type exercisesOnly struct {
	*Handler
	apitest.Others
}

func activeAccount(context.Context, auth.Claims, string) (string, error) {
	return actorID, nil
}

func blockedAccount(context.Context, auth.Claims, string) (string, error) {
	return "", apperr.New(apperr.CodeAccountBlocked, nil)
}

// getExercises serves GET /api/v1/exercises of the active account.
func getExercises(t *testing.T) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/exercises", nil)
	req.Header.Set("Authorization", "Bearer some.access.token")
	return serve(t, NewHandler(nil), req, activeAccount)
}

// serve serves req as cmd/api does (authentication, contract validation,
// handler) and checks the response against the contract.
func serve(t *testing.T, handler *Handler, req *http.Request, resolve auth.UserIDResolver) *httptest.ResponseRecorder {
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
	router := httpx.NewRouter(logger)
	router.Use(auth.Protect(nil,
		auth.Authenticate(acceptingVerifier{}, logger),
		auth.CurrentUser(resolve, logger),
	))
	api.RegisterHandlersWithOptions(router, api.NewStrictHandlerWithOptions(exercisesOnly{Handler: handler}, nil, api.StrictGinServerOptions{
		RequestErrorHandlerFunc:  httpx.BadRequestHandler(logger, nil),
		HandlerErrorFunc:         httpx.ErrorHandler(logger),
		ResponseErrorHandlerFunc: httpx.ErrorHandler(logger),
	}), api.GinServerOptions{ErrorHandler: httpx.InvalidParamHandler(logger, nil), Middlewares: []api.MiddlewareFunc{api.MiddlewareFunc(validate)}})

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	apitest.ValidateResponse(t, req, rec)
	return rec
}

func TestGetExercises(t *testing.T) {
	rec := getExercises(t)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body)
	}
	// One value: the handler's replaces the no-store of httpx.SecurityHeaders.
	if got := rec.Header().Values("Cache-Control"); len(got) != 1 || got[0] != "private, max-age=300" {
		t.Fatalf("Cache-Control = %q, want private, max-age=300", got)
	}
	var body struct {
		Exercises []map[string]any `json:"exercises"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Exercises) != len(Catalogue()) {
		t.Fatalf("%d exercises, want %d", len(body.Exercises), len(Catalogue()))
	}
	// One of each kind: a load, a height, two units with the default first.
	want := map[string]map[string]any{
		"air_bike":   {"code": "air_bike", "units": []any{"calories", "meters"}, "takes_load": false, "takes_height": false},
		"back_squat": {"code": "back_squat", "units": []any{"reps"}, "takes_load": true, "takes_height": false},
		"box_jump":   {"code": "box_jump", "units": []any{"reps"}, "takes_load": false, "takes_height": true},
		"row":        {"code": "row", "units": []any{"meters", "calories"}, "takes_load": false, "takes_height": false},
	}
	for index, exercise := range body.Exercises {
		if exercise["code"] != Catalogue()[index].Code {
			t.Fatalf("exercises[%d] = %v, want %s in catalogue order", index, exercise["code"], Catalogue()[index].Code)
		}
		if expected, ok := want[exercise["code"].(string)]; ok {
			got, _ := json.Marshal(exercise)
			wanted, _ := json.Marshal(expected)
			if string(got) != string(wanted) {
				t.Errorf("exercise = %s, want %s", got, wanted)
			}
		}
	}
}

// TestRefusals: every route refuses a request without a token or of a
// blocked account, and the author of an exercise is never taken from the body.
func TestRefusals(t *testing.T) {
	const body = `{"name": "Sled push", "unit": "meters"}`
	tests := []struct {
		name       string
		method     string
		path       string
		body       string
		token      bool
		resolve    auth.UserIDResolver
		wantStatus int
		wantCode   string
	}{
		{name: "catalogue without a token", method: http.MethodGet, path: "/api/v1/exercises", resolve: activeAccount, wantStatus: http.StatusUnauthorized, wantCode: "unauthenticated"},
		{name: "catalogue of a blocked account", method: http.MethodGet, path: "/api/v1/exercises", token: true, resolve: blockedAccount, wantStatus: http.StatusForbidden, wantCode: "account_blocked"},
		{name: "list without a token", method: http.MethodGet, path: "/api/v1/me/exercises", resolve: activeAccount, wantStatus: http.StatusUnauthorized, wantCode: "unauthenticated"},
		{name: "list of a blocked account", method: http.MethodGet, path: "/api/v1/me/exercises", token: true, resolve: blockedAccount, wantStatus: http.StatusForbidden, wantCode: "account_blocked"},
		{name: "creation without a token", method: http.MethodPost, path: "/api/v1/me/exercises", body: body, resolve: activeAccount, wantStatus: http.StatusUnauthorized, wantCode: "unauthenticated"},
		{name: "creation of a blocked account", method: http.MethodPost, path: "/api/v1/me/exercises", body: body, token: true, resolve: blockedAccount, wantStatus: http.StatusForbidden, wantCode: "account_blocked"},
		{name: "creation for another user", method: http.MethodPost, path: "/api/v1/me/exercises", body: `{"name": "Sled push", "unit": "meters", "user_id": "0b9d4a5e-6a43-4c8e-9d1f-7a2b3c4d5e70"}`, token: true, resolve: activeAccount, wantStatus: http.StatusBadRequest, wantCode: "validation_failed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, tt.path, strings.NewReader(tt.body))
			if tt.body != "" {
				req.Header.Set("Content-Type", "application/json")
			}
			if tt.token {
				req.Header.Set("Authorization", "Bearer some.access.token")
			}
			repo := &fakeRepository{}
			rec := serve(t, NewHandler(NewService(repo, clock.NewFake(now))), req, tt.resolve)
			var body struct {
				Error struct {
					Code string `json:"code"`
				} `json:"error"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if rec.Code != tt.wantStatus || body.Error.Code != tt.wantCode {
				t.Fatalf("got %d %q, want %d %q", rec.Code, body.Error.Code, tt.wantStatus, tt.wantCode)
			}
			if len(repo.created) > 0 || repo.listedFor != "" {
				t.Fatalf("the repository was reached: %+v, %q", repo.created, repo.listedFor)
			}
		})
	}
}

// myExercises serves a request of /api/v1/me/exercises of the active account
// on repo.
func myExercises(t *testing.T, repo *fakeRepository, method, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, "/api/v1/me/exercises", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer some.access.token")
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	return serve(t, NewHandler(NewService(repo, clock.NewFake(now))), req, activeAccount)
}

func TestCreateMyExercise(t *testing.T) {
	repo := &fakeRepository{}
	rec := myExercises(t, repo, http.MethodPost, `{"name": "Sled push", "unit": "meters", "takes_load": true}`)

	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201: %s", rec.Code, rec.Body)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["name"] != "Sled push" || body["unit"] != "meters" || body["takes_load"] != true || body["takes_height"] != false {
		t.Fatalf("body = %v", body)
	}
	if len(repo.created) != 1 || repo.created[0].UserID != actorID {
		t.Fatalf("stored %+v, want one exercise of the authenticated user", repo.created)
	}
}

func TestCreateMyExerciseRefusals(t *testing.T) {
	tests := []struct {
		name       string
		body       string
		repoError  error
		wantStatus int
		wantCode   string
	}{
		{name: "name too short", body: `{"name": "A", "unit": "reps"}`, wantStatus: http.StatusBadRequest, wantCode: "validation_failed"},
		{name: "name taken", body: `{"name": "Sled push", "unit": "meters"}`, repoError: errExerciseExists, wantStatus: http.StatusConflict, wantCode: "exercise_already_exists"},
		{name: "200 exercises already", body: `{"name": "Sled push", "unit": "meters"}`, repoError: errTooManyExercises, wantStatus: http.StatusUnprocessableEntity, wantCode: "too_many_exercises"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := myExercises(t, &fakeRepository{createError: tt.repoError}, http.MethodPost, tt.body)
			var body struct {
				Error struct {
					Code string `json:"code"`
				} `json:"error"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if rec.Code != tt.wantStatus || body.Error.Code != tt.wantCode {
				t.Fatalf("got %d %q, want %d %q", rec.Code, body.Error.Code, tt.wantStatus, tt.wantCode)
			}
		})
	}
}

func TestListMyExercises(t *testing.T) {
	repo := &fakeRepository{exercises: []CreatorExercise{
		{ID: "5f1c2a3b-4d5e-6f70-8192-a3b4c5d6e7f8", UserID: actorID, Name: "Sled push", Unit: Meters, TakesLoad: true, CreatedAt: now},
	}}
	rec := myExercises(t, repo, http.MethodGet, "")

	if rec.Code != http.StatusOK || repo.listedFor != actorID {
		t.Fatalf("got %d for %q, want 200 for the authenticated user: %s", rec.Code, repo.listedFor, rec.Body)
	}
	var body struct {
		Exercises []map[string]any `json:"exercises"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Exercises) != 1 || body.Exercises[0]["name"] != "Sled push" {
		t.Fatalf("exercises = %v", body.Exercises)
	}
}
