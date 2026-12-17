package exercise

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/damchi/sport-challenge-api/internal/api"
	"github.com/damchi/sport-challenge-api/internal/api/apitest"
	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/platform/auth"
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
	return "0b9d4a5e-6a43-4c8e-9d1f-7a2b3c4d5e6f", nil
}

func blockedAccount(context.Context, auth.Claims, string) (string, error) {
	return "", apperr.New(apperr.CodeAccountBlocked, nil)
}

// getExercises serves GET /api/v1/exercises as cmd/api does (authentication,
// then the handler) and checks the response against the contract.
func getExercises(t *testing.T, token bool, resolve auth.UserIDResolver) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	router := httpx.NewRouter(logger)
	router.Use(auth.Protect(nil,
		auth.Authenticate(acceptingVerifier{}, logger),
		auth.CurrentUser(resolve, logger),
	))
	api.RegisterHandlers(router, api.NewStrictHandlerWithOptions(exercisesOnly{Handler: NewHandler()}, nil, api.StrictGinServerOptions{
		RequestErrorHandlerFunc:  httpx.BadRequestHandler(logger, nil),
		HandlerErrorFunc:         httpx.ErrorHandler(logger),
		ResponseErrorHandlerFunc: httpx.ErrorHandler(logger),
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/exercises", nil)
	if token {
		req.Header.Set("Authorization", "Bearer some.access.token")
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	apitest.ValidateResponse(t, req, rec)
	return rec
}

func TestGetExercises(t *testing.T) {
	rec := getExercises(t, true, activeAccount)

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

func TestGetExercisesRefusals(t *testing.T) {
	tests := []struct {
		name       string
		token      bool
		resolve    auth.UserIDResolver
		wantStatus int
		wantCode   string
	}{
		{name: "without a token", resolve: activeAccount, wantStatus: http.StatusUnauthorized, wantCode: "unauthenticated"},
		{name: "blocked account", token: true, resolve: blockedAccount, wantStatus: http.StatusForbidden, wantCode: "account_blocked"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := getExercises(t, tt.token, tt.resolve)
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
