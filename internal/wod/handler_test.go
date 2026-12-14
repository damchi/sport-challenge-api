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

// Update is as Delete, for a For Time capped at 10 min with two parts, and
// stores the WOD decide gives.
func (f fakeRepository) Update(ctx context.Context, challengeID, id string, _ *time.Time, authorize func(context.Context) error, decide func(StoredWOD, []PartDraft) (WOD, bool, error)) (WOD, error) {
	if f.err != nil {
		return WOD{}, f.err
	}
	if err := authorize(ctx); err != nil {
		return WOD{}, err
	}
	stored := []PartDraft{{ID: "c81e728d-9d4c-4f63-ae5b-0c0b6b9b6c00"}, {ID: "c81e728d-9d4c-4f63-ae5b-0c0b6b9b6c01"}}
	forTime := StoredWOD{Day: f.day, Format: FormatForTime, TimeCapSeconds: ptr(600), ResultCounted: f.resultCounted}
	changed, _, err := decide(forTime, stored)
	if err != nil {
		return WOD{}, err
	}
	changed.ID, changed.ChallengeID = id, challengeID
	for index := range changed.Parts {
		if changed.Parts[index].ID == "" { // a new part
			changed.Parts[index].ID = fmt.Sprintf("c81e728d-9d4c-4f63-ae5b-0c0b6b9b6c0%d", index)
		}
	}
	return changed, nil
}

// List returns the WODs of f.wods, built anew for each call, of a day
// before before, or all of them when it is "".
func (f fakeRepository) List(_ context.Context, _, before string) ([]WOD, error) {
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
	wods, err := f.List(ctx, challengeID, "")
	for _, wod := range wods {
		if wod.ID == wodID {
			return wod, true, err
		}
	}
	return WOD{}, false, err
}

// Days returns the days of f.wods.
func (f fakeRepository) Days(ctx context.Context, challengeID string) ([]string, error) {
	wods, err := f.List(ctx, challengeID, "")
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
	for i := range w.Parts {
		w.Parts[i].ID = fmt.Sprintf("c81e728d-9d4c-4f63-ae5b-0c0b6b9b6c0%d", i)
	}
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
	const valid = `{"day": "2026-06-17", "title": "Fran", "description": "21-15-9", "format": "for_time", "time_cap_seconds": 600, "parts": [{"description": "Thrusters, pull-ups"}, {"description": "Max deadlift"}]}`
	const created = `{"coach_note":null,"day":"2026-06-17","description":"21-15-9","duration_seconds":null,"editable":true,"format":"for_time","has_counting_result":false,"id":"c4ca4238-a0b9-4382-8dcc-509a6f75849b","kind":null,"parts":[{"coach_note":null,"description":"Thrusters, pull-ups","editable":true,"id":"c81e728d-9d4c-4f63-ae5b-0c0b6b9b6c00","kind":null,"name":null,"position":1},{"coach_note":null,"description":"Max deadlift","editable":true,"id":"c81e728d-9d4c-4f63-ae5b-0c0b6b9b6c01","kind":null,"name":null,"position":2}],"scoring":"time","time_cap_seconds":600,"title":%s,"variant":null}`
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
		{name: "an emom death by, its scoring given", challenges: fakeChallenges{c: crossFit, m: creator}, body: `{"day": "2026-06-17", "description": "Death by pull-ups", "format": "emom", "variant": "death_by", "duration_seconds": 720, "parts": [{"description": "Pull-ups"}]}`, wantStatus: http.StatusCreated, wantBody: `{"coach_note":null,"day":"2026-06-17","description":"Death by pull-ups","duration_seconds":720,"editable":true,"format":"emom","has_counting_result":false,"id":"c4ca4238-a0b9-4382-8dcc-509a6f75849b","kind":null,"parts":[{"coach_note":null,"description":"Pull-ups","editable":true,"id":"c81e728d-9d4c-4f63-ae5b-0c0b6b9b6c00","kind":null,"name":null,"position":1}],"scoring":"rounds_reps","time_cap_seconds":null,"title":null,"variant":"death_by"}`},
		{name: "a tabata without a variant: total", challenges: fakeChallenges{c: crossFit, m: creator}, body: `{"day": "2026-06-17", "description": "Tabata air squats", "format": "tabata", "parts": [{"description": "Air squats"}]}`, wantStatus: http.StatusCreated, wantBody: `{"coach_note":null,"day":"2026-06-17","description":"Tabata air squats","duration_seconds":null,"editable":true,"format":"tabata","has_counting_result":false,"id":"c4ca4238-a0b9-4382-8dcc-509a6f75849b","kind":null,"parts":[{"coach_note":null,"description":"Air squats","editable":true,"id":"c81e728d-9d4c-4f63-ae5b-0c0b6b9b6c00","kind":null,"name":null,"position":1}],"scoring":"reps","time_cap_seconds":null,"title":null,"variant":"total"}`},
		{name: "an emom without a variant", challenges: fakeChallenges{c: crossFit, m: creator}, body: `{"day": "2026-06-17", "description": "Death by pull-ups", "format": "emom", "duration_seconds": 720, "parts": [{"description": "Pull-ups"}]}`, wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed},
		{name: "no title", challenges: fakeChallenges{c: crossFit, m: creator}, body: strings.Replace(valid, `"title": "Fran", `, "", 1), wantStatus: http.StatusCreated, wantBody: fmt.Sprintf(created, "null")},
		{name: "a kind and a coach note (Q-N)", challenges: fakeChallenges{c: crossFit, m: creator}, body: strings.Replace(valid, `"format"`, `"kind": "metcon", "coach_note": "Scale\nthe thrusters", "format"`, 1), wantStatus: http.StatusCreated, wantBody: strings.Replace(strings.Replace(fmt.Sprintf(created, `"Fran"`), `{"coach_note":null`, `{"coach_note":"Scale\nthe thrusters"`, 1), `"kind":null,"parts"`, `"kind":"metcon","parts"`, 1)},
		{name: "an unknown kind, refused by the contract", challenges: fakeChallenges{c: crossFit, m: creator}, body: strings.Replace(valid, `"format"`, `"kind": "cardio", "format"`, 1), wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed},
		{name: "a blank coach note", challenges: fakeChallenges{c: crossFit, m: creator}, body: strings.Replace(valid, `"format"`, `"coach_note": " ", "format"`, 1), wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed, wantFields: "coach_note"},
		{name: "no description (Q-K)", challenges: fakeChallenges{c: crossFit, m: creator}, body: strings.Replace(valid, `"description": "21-15-9", `, "", 1), wantStatus: http.StatusCreated, wantBody: strings.Replace(fmt.Sprintf(created, `"Fran"`), `"description":"21-15-9"`, `"description":null`, 1)},
		{name: "a null description", challenges: fakeChallenges{c: crossFit, m: creator}, body: strings.Replace(valid, `"21-15-9"`, "null", 1), wantStatus: http.StatusCreated, wantBody: strings.Replace(fmt.Sprintf(created, `"Fran"`), `"description":"21-15-9"`, `"description":null`, 1)},
		{name: "a description of spaces only", challenges: fakeChallenges{c: crossFit, m: creator}, body: strings.Replace(valid, `"21-15-9"`, `"  "`, 1), wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed},
		{name: "without a format, refused by the contract", challenges: fakeChallenges{c: crossFit, m: creator}, body: strings.Replace(valid, `"format": "for_time", "time_cap_seconds": 600, `, "", 1), wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed, wantFields: "format"},
		{name: "a null format, refused by the contract", challenges: fakeChallenges{c: crossFit, m: creator}, body: strings.Replace(valid, `"format": "for_time"`, `"format": null`, 1), wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed, wantFields: "format"},
		// Trimmed, the title would pass the service: only the technical
		// bound of the contract (200) refuses the 230 characters sent.
		{name: "a title over the 200 characters of the contract, spaces included", challenges: fakeChallenges{c: crossFit, m: creator}, body: strings.Replace(valid, `"Fran"`, `"`+strings.Repeat("a", 80)+strings.Repeat(" ", 150)+`"`, 1), wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed, wantFields: "title"},
		{name: "a description over the 4000 characters of the contract", challenges: fakeChallenges{c: crossFit, m: creator}, body: strings.Replace(valid, `"21-15-9"`, `"`+strings.Repeat("a", 4001)+`"`, 1), wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed, wantFields: "description"},
		{name: "an empty format, refused by the contract", challenges: fakeChallenges{c: crossFit, m: creator}, body: strings.Replace(valid, `"format": "for_time"`, `"format": ""`, 1), wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed, wantFields: "format"},
		{name: "a part with a score type, refused by the contract", challenges: fakeChallenges{c: crossFit, m: creator}, body: strings.Replace(valid, `"Max deadlift"`, `"Max deadlift", "score_type": "load"`, 1), wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed},
		{name: "a part with a time cap, refused by the contract", challenges: fakeChallenges{c: crossFit, m: creator}, body: strings.Replace(valid, `"Max deadlift"`, `"Max deadlift", "time_cap_seconds": 600`, 1), wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed},
		{name: "a part with a unit, refused by the contract", challenges: fakeChallenges{c: crossFit, m: creator}, body: strings.Replace(valid, `"Max deadlift"`, `"Max deadlift", "load_unit": "kg"`, 1), wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed},
		{name: "a field of a part dropped (fixed duration), refused by the contract", challenges: fakeChallenges{c: crossFit, m: creator}, body: strings.Replace(valid, `"Max deadlift"`, `"Max deadlift", "fixed_duration_seconds": 600`, 1), wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed},
		{name: "a part with an id at its creation, refused by the contract", challenges: fakeChallenges{c: crossFit, m: creator}, body: strings.Replace(valid, `"Max deadlift"`, `"Max deadlift", "id": "`+challengeID+`"`, 1), wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed},
		{name: "a creator who abandoned", challenges: fakeChallenges{c: crossFit, m: challenge.Membership{Creator: true, Participant: challenge.ParticipantAbandoned}}, body: valid, wantStatus: http.StatusCreated, wantBody: fmt.Sprintf(created, `"Fran"`)},
		{name: "an outsider of a private challenge", challenges: fakeChallenges{c: crossFit}, body: valid, wantStatus: http.StatusNotFound, wantErrorCode: apperr.CodeChallengeNotFound},
		{name: "storage error", challenges: fakeChallenges{c: crossFit, m: creator}, repo: fakeRepository{err: errors.New("connection reset")}, body: valid, wantStatus: http.StatusInternalServerError, wantErrorCode: apperr.CodeInternal},
		{name: "a participant", challenges: fakeChallenges{c: crossFit, m: challenge.Membership{Participant: challenge.ParticipantActive}}, body: valid, wantStatus: http.StatusForbidden, wantErrorCode: apperr.CodeForbidden},
		{name: "unknown challenge", challenges: fakeChallenges{err: apperr.New(apperr.CodeChallengeNotFound, nil)}, body: valid, wantStatus: http.StatusNotFound, wantErrorCode: apperr.CodeChallengeNotFound},
		{name: "not a crossfit challenge", challenges: fakeChallenges{c: running, m: creator}, body: valid, wantStatus: http.StatusUnprocessableEntity, wantErrorCode: apperr.CodeNotCrossFitChallenge},
		{name: "week locked", challenges: fakeChallenges{c: crossFit, m: creator}, body: strings.Replace(valid, "2026-06-17", "2026-06-10", 1), wantStatus: http.StatusUnprocessableEntity, wantErrorCode: apperr.CodeWeekLocked},
		{name: "no part", challenges: fakeChallenges{c: crossFit, m: creator}, body: `{"day": "2026-06-17", "description": "Rest", "format": "for_time", "parts": []}`, wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed},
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
		wod := func(id, day string, parts int) WOD {
			w := WOD{ID: "c4ca4238-a0b9-4382-8dcc-509a6f75849" + id, Day: day, Description: ptr("21-15-9"), Format: FormatForTime}
			for index := range parts {
				w.Parts = append(w.Parts, Part{ID: fmt.Sprintf("c81e728d-9d4c-4f63-ae5b-0c0b6b9b6c%s%d", id, index), Position: index + 1, Description: "Thrusters"})
			}
			return w
		}
		counted := wod("b", "2026-06-16", 2)
		counted.Authors.Active = true
		return []WOD{wod("a", "2026-06-09", 1), wod("d", "2026-06-10", 1), counted, wod("c", "2026-06-23", 1)}
	}
	repo := fakeRepository{wods: program}
	// Each WOD as its day, whether it is editable, whether each of its parts
	// is, then whether one of its results counts.
	const all = "2026-06-09:false|false|false 2026-06-10:false|false|false 2026-06-16:true|true,true|true 2026-06-23:true|true|false"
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
		{name: "the past week not locked yet, before 7 am", challenges: fakeChallenges{c: crossFit, m: challenge.Membership{Creator: true}}, repo: repo, now: beforeLock, wantStatus: http.StatusOK, want: "2026-06-09:true|true|false 2026-06-10:true|true|false 2026-06-16:true|true,true|true 2026-06-23:true|true|false"},
		{name: "the past week locked at 7 am", challenges: fakeChallenges{c: crossFit, m: challenge.Membership{Creator: true}}, repo: repo, now: atLock, wantStatus: http.StatusOK, want: all},
		{name: "a participant: not the next weeks", challenges: fakeChallenges{c: crossFit, m: challenge.Membership{Participant: challenge.ParticipantActive}}, repo: repo, wantStatus: http.StatusOK, want: "2026-06-09:false|false|false 2026-06-10:false|false|false 2026-06-16:true|true,true|true"},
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
					Day               string
					Editable          bool
					Parts             []struct{ Editable bool }
					HasCountingResult bool `json:"has_counting_result"`
				}
			}
			if err := json.Unmarshal([]byte(body), &out); err != nil || out.Wods == nil {
				t.Fatalf("body %s: %v", body, err)
			}
			var got []string
			for _, w := range out.Wods {
				var parts []string
				for _, p := range w.Parts {
					parts = append(parts, fmt.Sprint(p.Editable))
				}
				got = append(got, fmt.Sprintf("%s:%t|%s|%t", w.Day, w.Editable, strings.Join(parts, ","), w.HasCountingResult))
			}
			if strings.Join(got, " ") != tt.want {
				t.Errorf("got %q, want %q", strings.Join(got, " "), tt.want)
			}
		})
	}
}

// A part is read with its name, kind and coach note, null without one, as
// the contract has them.
func TestListWodPartLabels(t *testing.T) {
	start := time.Date(2026, 6, 8, 0, 0, 0, 0, time.UTC)
	crossFit := challenge.Challenge{ID: challengeID, Visibility: challenge.VisibilityPrivate, ReferenceSport: "crossfit", Timezone: "UTC", StartsAt: start, EndsAt: start.AddDate(0, 0, 7)}
	repo := fakeRepository{wods: func() []WOD {
		return []WOD{{ID: "c4ca4238-a0b9-4382-8dcc-509a6f75849b", Day: "2026-06-09", Format: FormatForTime, Parts: []Part{
			{ID: "c81e728d-9d4c-4f63-ae5b-0c0b6b9b6c00", Position: 1, Description: "Back squat", Name: ptr("Part A"), Kind: ptr("strength_skill"), CoachNote: ptr("Heavy\nthen light")},
			{ID: "c81e728d-9d4c-4f63-ae5b-0c0b6b9b6c01", Position: 2, Description: "Thrusters"},
		}}}
	}}
	svc := NewService(fakeChallenges{c: crossFit, m: challenge.Membership{Creator: true}}, repo, clock.NewFake(start.Add(time.Hour)))
	status, _, body := serve(t, svc, http.MethodGet, "", "", true)
	labeled := `"coach_note":"Heavy\nthen light","description":"Back squat","editable":true,"id":"c81e728d-9d4c-4f63-ae5b-0c0b6b9b6c00","kind":"strength_skill","name":"Part A"`
	plain := `"coach_note":null,"description":"Thrusters","editable":true,"id":"c81e728d-9d4c-4f63-ae5b-0c0b6b9b6c01","kind":null,"name":null`
	if status != http.StatusOK || !strings.Contains(body, labeled) || !strings.Contains(body, plain) {
		t.Errorf("got %d %s, want the labels of part 1 and none for part 2", status, body)
	}
}

func TestListWodKindAndCoachNote(t *testing.T) {
	start := time.Date(2026, 6, 8, 0, 0, 0, 0, time.UTC)
	crossFit := challenge.Challenge{ID: challengeID, Visibility: challenge.VisibilityPrivate, ReferenceSport: "crossfit", Timezone: "UTC", StartsAt: start, EndsAt: start.AddDate(0, 0, 7)}
	part := []Part{{ID: "c81e728d-9d4c-4f63-ae5b-0c0b6b9b6c00", Position: 1, Description: "Back squat"}}
	repo := fakeRepository{wods: func() []WOD {
		return []WOD{
			{ID: "c4ca4238-a0b9-4382-8dcc-509a6f75849b", Day: "2026-06-09", Format: FormatForTime, Description: ptr("100 back squats"), Kind: ptr("strength_skill"), CoachNote: ptr("135/95 lbs"), Parts: part},
			{ID: "eccbc87e-4b5c-4e2f-a83f-1b2a3c4d5e6f", Day: "2026-06-09", Format: FormatForTime, Description: ptr("Thrusters"), Parts: part},
		}
	}}
	svc := NewService(fakeChallenges{c: crossFit, m: challenge.Membership{Creator: true}}, repo, clock.NewFake(start.Add(time.Hour)))
	status, _, body := serve(t, svc, http.MethodGet, "", "", true)
	labeled := `"coach_note":"135/95 lbs","day":"2026-06-09","description":"100 back squats"`
	plain := `"coach_note":null,"day":"2026-06-09","description":"Thrusters"`
	if status != http.StatusOK || !strings.Contains(body, labeled) || !strings.Contains(body, `"kind":"strength_skill","parts"`) ||
		!strings.Contains(body, plain) || !strings.Contains(body, `"kind":null,"parts"`) {
		t.Errorf("got %d %s, want the kind and coach note of wod 1 and none for wod 2", status, body)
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
	const (
		thrusters = `{"id": "c81e728d-9d4c-4f63-ae5b-0c0b6b9b6c00", "description": "Thrusters"}`
		deadlift  = `{"id": "c81e728d-9d4c-4f63-ae5b-0c0b6b9b6c01", "description": "Max deadlift"}`
		valid     = `{"day": "2026-06-17", "title": "Fran", "description": "21-15-9", "format": "for_time", "time_cap_seconds": 600, "parts": [` + thrusters + `, ` + deadlift + `]}`
	)
	const updated = `{"coach_note":null,"day":"2026-06-17","description":"21-15-9","duration_seconds":null,"editable":true,"format":"for_time","has_counting_result":false,"id":"c4ca4238-a0b9-4382-8dcc-509a6f75849b","kind":null,"parts":[{"coach_note":null,"description":"Thrusters","editable":true,"id":"c81e728d-9d4c-4f63-ae5b-0c0b6b9b6c00","kind":null,"name":null,"position":1},{"coach_note":null,"description":"Max deadlift","editable":true,"id":"c81e728d-9d4c-4f63-ae5b-0c0b6b9b6c01","kind":null,"name":null,"position":2}],"scoring":"time","time_cap_seconds":600,"title":"Fran","variant":null}`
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
		{name: "a result counted: its parts still editable", challenges: creator, repo: scored, body: valid, wantStatus: http.StatusOK, wantBody: counted},
		{name: "a result counted: its kind and coach note still change (Q-H, Q-N)", challenges: creator, repo: scored, body: strings.Replace(valid, `"format"`, `"kind": "strength_skill", "coach_note": "Heavy", "format"`, 1), wantStatus: http.StatusOK, wantBody: strings.Replace(strings.Replace(counted, `{"coach_note":null`, `{"coach_note":"Heavy"`, 1), `"kind":null,"parts"`, `"kind":"strength_skill","parts"`, 1)},
		{name: "a result counted: the parts reordered", challenges: creator, repo: scored, body: strings.Replace(valid, thrusters+`, `+deadlift, deadlift+`, `+thrusters, 1), wantStatus: http.StatusOK, wantBody: `{"coach_note":null,"day":"2026-06-17","description":"21-15-9","duration_seconds":null,"editable":true,"format":"for_time","has_counting_result":true,"id":"c4ca4238-a0b9-4382-8dcc-509a6f75849b","kind":null,"parts":[{"coach_note":null,"description":"Max deadlift","editable":true,"id":"c81e728d-9d4c-4f63-ae5b-0c0b6b9b6c01","kind":null,"name":null,"position":1},{"coach_note":null,"description":"Thrusters","editable":true,"id":"c81e728d-9d4c-4f63-ae5b-0c0b6b9b6c00","kind":null,"name":null,"position":2}],"scoring":"time","time_cap_seconds":600,"title":"Fran","variant":null}`},
		{name: "without a format, refused by the contract", challenges: creator, repo: free, body: strings.Replace(valid, `"format": "for_time", "time_cap_seconds": 600, `, "", 1), wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed, wantFields: "format"},
		{name: "a null format, refused by the contract", challenges: creator, repo: free, body: strings.Replace(valid, `"format": "for_time"`, `"format": null`, 1), wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed, wantFields: "format"},
		{name: "an empty format, refused by the contract", challenges: creator, repo: free, body: strings.Replace(valid, `"format": "for_time"`, `"format": ""`, 1), wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed, wantFields: "format"},
		{name: "a part with a score type, refused by the contract", challenges: creator, repo: free, body: strings.Replace(valid, `"Thrusters"`, `"Thrusters", "score_type": "reps"`, 1), wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed},
		{name: "made an emom death by", challenges: creator, repo: free, body: `{"day": "2026-06-17", "description": "Death by thrusters", "format": "emom", "variant": "death_by", "duration_seconds": 720, "parts": [{"id": "c81e728d-9d4c-4f63-ae5b-0c0b6b9b6c00", "description": "Thrusters"}]}`, wantStatus: http.StatusOK},
		{name: "made an emom without a duration", challenges: creator, repo: free, body: `{"day": "2026-06-17", "description": "Death by thrusters", "format": "emom", "variant": "death_by", "parts": [{"id": "c81e728d-9d4c-4f63-ae5b-0c0b6b9b6c00", "description": "Thrusters"}]}`, wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed},
		{name: "a field of a part dropped (reps counted), refused by the contract", challenges: creator, repo: free, body: strings.Replace(valid, `"Thrusters"`, `"Thrusters", "reps_counted": true`, 1), wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed},
		{name: "a result counted: a part replaced by a new one", challenges: creator, repo: scored, body: strings.Replace(valid, `"id": "c81e728d-9d4c-4f63-ae5b-0c0b6b9b6c01", `, "", 1), wantStatus: http.StatusUnprocessableEntity, wantErrorCode: apperr.CodeWODScored},
		{name: "a part of another wod", challenges: creator, repo: free, body: strings.Replace(valid, "6c01", "6c09", 1), wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed},
		{name: "not a uuid part id", challenges: creator, repo: free, body: strings.Replace(valid, "c81e728d-9d4c-4f63-ae5b-0c0b6b9b6c01", "second", 1), wantStatus: http.StatusBadRequest, wantErrorCode: apperr.CodeValidationFailed},
		{name: "the description removed (Q-K)", challenges: creator, repo: free, body: strings.Replace(valid, `"description": "21-15-9", `, "", 1), wantStatus: http.StatusOK, wantBody: strings.Replace(updated, `"description":"21-15-9"`, `"description":null`, 1)},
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
