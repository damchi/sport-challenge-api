package admin

import (
	"cmp"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/damchi/sport-challenge-api/internal/activity"
	"github.com/damchi/sport-challenge-api/internal/api"
	"github.com/damchi/sport-challenge-api/internal/api/apitest"
	"github.com/damchi/sport-challenge-api/internal/leaderboard"
	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/platform/auth"
	"github.com/damchi/sport-challenge-api/internal/platform/buildinfo"
	"github.com/damchi/sport-challenge-api/internal/platform/clock"
	"github.com/damchi/sport-challenge-api/internal/platform/httpx"
	"github.com/damchi/sport-challenge-api/internal/scoring"
	"github.com/damchi/sport-challenge-api/internal/wod"
)

// adminToken is the access token acceptingVerifier grants the admin
// permission to; it accepts any other one without it.
const adminToken = "admin.access.token"

type acceptingVerifier struct{}

func (acceptingVerifier) Verify(_ context.Context, raw string) (auth.Claims, error) {
	return auth.Claims{Subject: "email|123", Admin: raw == adminToken}, nil
}

type adminOnly struct {
	*Handler
	apitest.Others
}

// getStats serves GET /api/v1/admin/stats with token (serve).
func getStats(t *testing.T, svc *Service, token string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	return serve(t, svc, token, "/api/v1/admin/stats")
}

// serve serves GET target as cmd/api does (authentication, contract
// validation, handler) with token, and checks the response against the
// contract.
func serve(t *testing.T, svc *Service, token, target string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	return serveLogged(t, svc, token, http.MethodGet, target, "", io.Discard)
}

// serveLogged is serve for method with body (none when ""), the logs of the
// API, as JSON, written to logs.
func serveLogged(t *testing.T, svc *Service, token, method, target, body string, logs io.Writer) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	return serveWith(t, NewHandler(svc, nil, nil, nil, nil, nil), token, method, target, body, logs)
}

// serveWith is serveLogged on handler h.
func serveWith(t *testing.T, h *Handler, token, method, target, body string, logs io.Writer, headers ...http.Header) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	logger := slog.New(slog.NewJSONHandler(logs, nil))
	spec, err := api.GetSpec()
	if err != nil {
		t.Fatal(err)
	}
	validate, err := httpx.RequestValidator(spec, logger, HideInvalidRequest)
	if err != nil {
		t.Fatal(err)
	}
	r := httpx.NewRouter(logger)
	r.Use(auth.Protect(nil,
		auth.Authenticate(acceptingVerifier{}, logger),
		auth.CurrentUser(func(context.Context, auth.Claims, string) (string, error) {
			return "11111111-1111-4111-8111-111111111111", nil
		}, logger),
	))
	api.RegisterHandlersWithOptions(r, api.NewStrictHandlerWithOptions(adminOnly{Handler: h}, nil, api.StrictGinServerOptions{
		RequestErrorHandlerFunc:  httpx.BadRequestHandler(logger, HideInvalidRequest),
		HandlerErrorFunc:         httpx.ErrorHandler(logger),
		ResponseErrorHandlerFunc: httpx.ErrorHandler(logger),
	}), api.GinServerOptions{
		ErrorHandler: httpx.InvalidParamHandler(logger, HideInvalidRequest),
		Middlewares:  []api.MiddlewareFunc{api.MiddlewareFunc(validate)},
	})

	newRequest := func() *http.Request {
		if body == "" {
			return httptest.NewRequest(method, target, nil)
		}
		req := httptest.NewRequest(method, target, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		for _, hs := range headers {
			maps.Copy(req.Header, hs)
		}
		return req
	}
	req := newRequest()
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	apitest.ValidateResponse(t, newRequest(), rec)

	var got map[string]any
	if rec.Code == http.StatusNoContent {
		return rec, got
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("body %q is not JSON: %v", rec.Body.String(), err)
	}
	return rec, got
}

func TestGetAdminStatsWithoutThePermission(t *testing.T) {
	repo := &fakeRepo{}
	rec, body := getStats(t, NewService(repo, nil, clock.NewFake(statsAt), buildinfo.Info{}), "some.access.token")
	e, _ := body["error"].(map[string]any)
	if rec.Code != http.StatusNotFound || e["code"] != "not_found" {
		t.Fatalf("got %d %v, want 404 not_found", rec.Code, body)
	}
	if repo.calls != 0 {
		t.Fatalf("repository called %d times for a non-admin", repo.calls)
	}
}

func TestGetAdminStats(t *testing.T) {
	ended := statsAt.Add(-time.Hour)
	failed := "failed"
	repo := &fakeRepo{
		figures: Figures{AccountsTotal: 9, AccountsNew: 2, AccountsActive: 4, AccountsBlocked: 3, Upcoming: 1, Ongoing: 2, Finished: 3, Deleted: 1, Activities: 12, PendingAuth0Deletions: 1, BlockedAuth0Deletions: 1},
		runs: []TaskRun{
			{Task: "close-weeks", Run: WorkerRun{StartedAt: statsAt.Add(-time.Minute)}},
			{Task: "close-weeks", Failure: true, Run: WorkerRun{StartedAt: statsAt.Add(-2 * time.Hour), EndedAt: &ended, Outcome: &failed, ErrorCode: ptr("internal_error")}},
		},
	}
	svc := NewService(repo, nil, clock.NewFake(statsAt), buildinfo.Info{Version: "v1.2.3", Commit: "abc"})

	rec, got := getStats(t, svc, adminToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body.String())
	}
	want := map[string]any{
		"computed_at":             "2026-11-23T15:30:00Z",
		"accounts":                map[string]any{"total": 9.0, "new_last_7_days": 2.0, "active_last_7_days": 4.0, "blocked": 3.0},
		"challenges":              map[string]any{"upcoming": 1.0, "ongoing": 2.0, "finished": 3.0, "deleted": 1.0},
		"activities_last_7_days":  12.0,
		"pending_auth0_deletions": 1.0,
		"blocked_auth0_deletions": 1.0,
		"worker_tasks": []any{
			map[string]any{
				"task":     "close-weeks",
				"last_run": map[string]any{"started_at": "2026-11-23T15:29:00Z"},
				"last_failure": map[string]any{
					"started_at": "2026-11-23T13:30:00Z", "ended_at": "2026-11-23T14:30:00Z",
					"outcome": "failed", "error_code": "internal_error",
				},
			},
			map[string]any{"task": "finalize-challenges"},
			map[string]any{"task": "retry-auth0-deletions"},
			map[string]any{"task": "purge-deleted-subjects"},
		},
		"build": map[string]any{"version": "v1.2.3", "commit": "abc"},
	}
	gotJSON, _ := json.Marshal(got)
	wantJSON, _ := json.Marshal(want)
	if string(gotJSON) != string(wantJSON) {
		t.Fatalf("body =\n%s\nwant\n%s", gotJSON, wantJSON)
	}
}

// TestWorkerTasksMatchTheContract: the dashboard lists the tasks of the enum
// of the contract, in its order: a task added on one side only fails. The
// worker compares its own to the same enum (cmd/worker).
func TestWorkerTasksMatchTheContract(t *testing.T) {
	spec, err := api.GetSpec()
	if err != nil {
		t.Fatal(err)
	}
	enum := spec.Components.Schemas["AdminWorkerTask"].Value.Properties["task"].Value.Enum
	if len(workerTasks) != len(enum) {
		t.Fatalf("workerTasks = %v, contract = %v", workerTasks, enum)
	}
	for index, task := range workerTasks {
		if enum[index] != task {
			t.Errorf("workerTasks[%d] = %q, contract has %v", index, task, enum[index])
		}
	}
}

// TestInvalidAdminRequestIsHiddenWithoutThePermission: a malformed request to
// an /admin route (body, path parameter, query parameter) answers 404
// not_found without the admin permission, like a valid one, and names no
// field; an admin keeps 400 validation_failed with the fields (README §5.7).
func TestInvalidAdminRequestIsHiddenWithoutThePermission(t *testing.T) {
	requests := []struct {
		name, method, target, body, fields string
	}{
		{name: "empty reason", method: http.MethodPatch, target: "/api/v1/admin/challenges/" + challengeID, body: `{"reason": ""}`, fields: "reason"},
		{name: "null reason", method: http.MethodPatch, target: "/api/v1/admin/challenges/" + challengeID, body: `{"reason": null, "dry_run": true}`, fields: "reason"},
		{name: "unknown field", method: http.MethodPost, target: "/api/v1/admin/users/search", body: `{"x": 1}`},
		{name: "path id not a UUID", method: http.MethodGet, target: "/api/v1/admin/challenges/not-a-uuid"},
		{name: "query out of bounds", method: http.MethodGet, target: "/api/v1/admin/users?limit=0", fields: "limit"},
	}
	for _, rq := range requests {
		t.Run(rq.name, func(t *testing.T) {
			for _, tt := range []struct {
				token      string
				wantStatus int
				wantCode   string
			}{
				{token: "some.access.token", wantStatus: http.StatusNotFound, wantCode: "not_found"},
				{token: adminToken, wantStatus: http.StatusBadRequest, wantCode: "validation_failed"},
			} {
				repo := &fakeRepo{}
				rec, got := serveWith(t, NewHandler(NewService(repo, nil, clock.NewFake(statsAt), buildinfo.Info{}), nil, nil, nil, nil, nil), tt.token, rq.method, rq.target, rq.body, io.Discard)
				e, _ := got["error"].(map[string]any)
				if rec.Code != tt.wantStatus || e["code"] != tt.wantCode {
					t.Fatalf("%s: got %d %v, want %d %s", tt.token, rec.Code, got, tt.wantStatus, tt.wantCode)
				}
				params, _ := e["params"].(map[string]any)
				if tt.wantStatus == http.StatusNotFound && params != nil {
					t.Fatalf("%s: a hidden route sends params back: %v", tt.token, got)
				}
				if tt.wantStatus == http.StatusBadRequest && rq.fields != "" && params["fields"] != rq.fields {
					t.Fatalf("%s: fields = %v, want %q", tt.token, params["fields"], rq.fields)
				}
				if repo.calls != 0 {
					t.Fatalf("%s: repository called %d times for an invalid request", tt.token, repo.calls)
				}
			}
		})
	}
}

// uncategorizedBoards ranks every challenge in no category.
type uncategorizedBoards struct{}

func (uncategorizedBoards) Get(context.Context, auth.Actor, string) (leaderboard.Leaderboard, error) {
	return leaderboard.Leaderboard{Categories: []leaderboard.CategoryRanking{}}, nil
}

func (uncategorizedBoards) Weeks(context.Context, auth.Actor, string) (leaderboard.Weeks, error) {
	return leaderboard.Weeks{}, nil
}

// medalBoards gives a challenge where bob holds a bronze before the change,
// and no medal after it: it stands for the rankings a change gives, without
// computing them (the medals are computed and tested in the leaderboard).
type medalBoards struct{ reads int }

func (b *medalBoards) Get(context.Context, auth.Actor, string) (leaderboard.Leaderboard, error) {
	b.reads++
	bronze := 1
	if b.reads > 1 {
		bronze = 0
	}
	return leaderboard.Leaderboard{Categories: []leaderboard.CategoryRanking{}, Overall: []leaderboard.OverallRanked{
		{OverallEntry: scoring.OverallEntry{UserID: annID, Rank: 1, Gold: 1}},
		{OverallEntry: scoring.OverallEntry{UserID: bobID, Rank: 2, Bronze: bronze}},
	}}, nil
}

func (*medalBoards) Weeks(context.Context, auth.Actor, string) (leaderboard.Weeks, error) {
	return leaderboard.Weeks{}, nil
}

// TestAdminPreviewShowsTheOverallRanking: the rankings before and after a
// change carry the overall ranking, whole, so the admin sees a medal lost
// (README §2.12, decision of 2026-12-07); every answer matches the contract.
func TestAdminPreviewShowsTheOverallRanking(t *testing.T) {
	log := &correctionLog{}
	corrections := NewCorrections(log, NewJournal(&journalLog{log: log}, clock.NewFake(statsAt)), log, &medalBoards{})
	settings := &fakeSettings{log: log}
	handler := NewHandler(NewService(&fakeRepo{}, nil, clock.NewFake(statsAt), buildinfo.Info{}),
		NewChallengeCorrections(corrections, settings, settings), NewMemberCorrections(corrections, &fakeMembers{log: log}), nil, nil, nil)
	rec, got := serveWith(t, handler, adminToken, http.MethodPost, "/api/v1/admin/challenges/"+challengeID+"/participants",
		`{"user_id": "`+bobID+`", "dry_run": true}`, io.Discard)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d (%v), want 200", rec.Code, got)
	}
	preview := got["challenges"].([]any)[0].(map[string]any)
	bronzeOfBob := func(board string) any {
		overall := preview[board].(map[string]any)["overall"].(map[string]any)
		if overall["podium"] != nil || overall["me"] != nil || overall["next_cursor"] != nil {
			t.Fatalf("%s overall %v, want it whole: no podium, line of mine nor cursor", board, overall)
		}
		return overall["entries"].([]any)[1].(map[string]any)["bronze"]
	}
	if before, after := bronzeOfBob("before"), bronzeOfBob("after"); before != 1.0 || after != 0.0 {
		t.Fatalf("bob's bronzes %v then %v, want 1 then 0", before, after)
	}
}

// TestAdminPreviewWithoutAReason: through each kind of body that takes
// dry_run, a preview goes without a reason (README §2.12), writing no
// journal line; a change without one is refused before anything is locked.
func TestAdminPreviewWithoutAReason(t *testing.T) {
	// Each body is open, its fields followed by a comma: dry_run ends it.
	routes := []struct {
		name, method, target, body string
	}{
		{name: "settings", method: http.MethodPatch, target: "/api/v1/admin/challenges/" + challengeID, body: `{"title": "Printemps", `},
		{name: "challenge deletion", method: http.MethodDelete, target: "/api/v1/admin/challenges/" + challengeID, body: `{`},
		{name: "wod creation", method: http.MethodPost, target: "/api/v1/admin/challenges/" + challengeID + "/wods", body: `{"day": "2026-06-02", "format": "for_time", "parts": [{"exercises": [{"code": "thruster", "unit": "reps", "quantity": {"men": 21}}]}], `},
		{name: "wod change", method: http.MethodPatch, target: "/api/v1/admin/challenges/" + challengeID + "/wods/" + actionID, body: `{"day": "2026-06-02", "format": "for_time", "parts": [{"exercises": [{"code": "thruster", "unit": "reps", "quantity": {"men": 21}}]}], `},
		{name: "wod deletion", method: http.MethodDelete, target: "/api/v1/admin/challenges/" + challengeID + "/wods/" + actionID, body: `{`},
		{name: "participant", method: http.MethodPost, target: "/api/v1/admin/challenges/" + challengeID + "/participants", body: `{"user_id": "` + bobID + `", `},
		{name: "division", method: http.MethodPut, target: "/api/v1/admin/challenges/" + challengeID + "/participants/" + bobID + "/division", body: `{"division": "men", `},
		{
			name: "activity", method: http.MethodPost, target: "/api/v1/admin/users/" + bobID + "/activities",
			body: `{"sport_code": "run", "started_at": "2026-06-03T11:00:00Z", "duration_seconds": 1500, `,
		},
	}
	for _, r := range routes {
		t.Run(r.name, func(t *testing.T) {
			for _, tt := range []struct {
				name, dryRun string
				wantStatus   int
			}{
				{name: "preview", dryRun: `"dry_run": true}`, wantStatus: http.StatusOK},
				{name: "change", dryRun: `"dry_run": false}`, wantStatus: http.StatusBadRequest},
				{name: "change, dry_run absent", wantStatus: http.StatusBadRequest},
			} {
				body := r.body + tt.dryRun
				if tt.dryRun == "" {
					body = strings.TrimSuffix(r.body, ", ") + "}"
				}
				log := &correctionLog{}
				journal := &journalLog{log: log}
				corrections := NewCorrections(log, NewJournal(journal, clock.NewFake(statsAt)), log, uncategorizedBoards{})
				settings := &fakeSettings{log: log}
				h := NewHandler(NewService(&fakeRepo{}, nil, clock.NewFake(statsAt), buildinfo.Info{}),
					NewChallengeCorrections(corrections, settings, settings),
					NewMemberCorrections(corrections, &fakeMembers{log: log}),
					NewActivityCorrections(corrections, &fakeActivities{log: log, touched: []string{challengeID}, change: activity.AdminChange{ActivityID: actionID}}),
					nil, NewWODCorrections(corrections, fakeWODs{}))
				rec, got := serveWith(t, h, adminToken, r.method, r.target, body, io.Discard)
				if rec.Code != tt.wantStatus {
					t.Fatalf("%s: got %d %v, want %d", tt.name, rec.Code, got, tt.wantStatus)
				}
				if len(journal.records) != 0 {
					t.Fatalf("%s: journal %v, want no line", tt.name, journal.records)
				}
				if tt.wantStatus == http.StatusOK && (got["dry_run"] != true || !log.rolledBack) {
					t.Fatalf("%s: body %v, rolled back %v: want a preview, rolled back", tt.name, got, log.rolledBack)
				}
				if tt.wantStatus == http.StatusBadRequest {
					e, _ := got["error"].(map[string]any)
					params, _ := e["params"].(map[string]any)
					if e["code"] != "validation_failed" || params["fields"] != "reason" || len(log.steps) != 0 {
						t.Fatalf("%s: got %v, steps %v: want validation_failed on reason, nothing locked", tt.name, got, log.steps)
					}
				}
			}
		})
	}
}

// TestAdminSettingsRefusal: the refusal of a WOD left outside its challenge
// (README §2.12) answers as the contract says.
func TestAdminSettingsRefusal(t *testing.T) {
	checkSettingsRefusal(t, apperr.CodeWODOutsideChallenge)
	checkSettingsRefusal(t, apperr.CodeWODSessionSeparated)
}

func checkSettingsRefusal(t *testing.T, refusal apperr.Code) {
	t.Helper()
	log := &correctionLog{}
	settings := &fakeSettings{log: log, err: apperr.New(refusal, nil)}
	corrections := NewCorrections(log, NewJournal(&journalLog{log: log}, clock.NewFake(statsAt)), log, uncategorizedBoards{})
	h := NewHandler(nil, NewChallengeCorrections(corrections, settings, settings), nil, nil, nil, nil)
	rec, got := serveWith(t, h, adminToken, http.MethodPatch, "/api/v1/admin/challenges/"+challengeID, `{"weeks": 4, "dry_run": true}`, io.Discard)
	if e, _ := got["error"].(map[string]any); rec.Code != http.StatusUnprocessableEntity || e["code"] != string(refusal) {
		t.Fatalf("got %d %v, want 422 %s", rec.Code, got, refusal)
	}
}

// fakeWODs fakes the WODWriter of module wod: it adds actionID to
// challengeID, changes or deletes it, or answers refusal.
type fakeWODs struct{ refusal apperr.Code }

// AdminCreate gives the journal the draft it got.
func (f fakeWODs) AdminCreate(_ context.Context, _ auth.Actor, id string, draft wod.Draft) (string, map[string]any, error) {
	if f.refusal != "" || id != challengeID {
		return "", nil, apperr.New(f.refusal, nil)
	}
	return actionID, map[string]any{"draft": draft}, nil
}

// AdminUpdate is as AdminCreate.
func (f fakeWODs) AdminUpdate(_ context.Context, _ auth.Actor, id, wodID string, draft wod.Draft) (former, updated map[string]any, err error) {
	if f.refusal != "" || id != challengeID || wodID != actionID {
		return nil, nil, apperr.New(f.refusal, nil)
	}
	return map[string]any{}, map[string]any{"draft": draft}, nil
}

func (f fakeWODs) AdminDelete(_ context.Context, _ auth.Actor, id, wodID string) (map[string]any, error) {
	if f.refusal != "" || id != challengeID || wodID != actionID {
		return nil, apperr.New(f.refusal, nil)
	}
	return map[string]any{"day": "2026-06-02"}, nil
}

// TestAdminWodRoutes: the routes answer as the other corrections (README
// §2.12): a reason for a change, none for a preview, which writes nothing;
// 404 not_found without the permission, whatever the request.
func TestAdminWodRoutes(t *testing.T) {
	wods := "/api/v1/admin/challenges/" + challengeID + "/wods"
	target := wods + "/" + actionID
	// A WOD to add, open: the reason or dry_run ends it.
	added := `{"day": "2026-06-02", "title": "Fran", "format": "for_time", "time_cap_seconds": 600, "parts": [{"exercises": [{"code": "thruster", "unit": "reps", "quantity": {"men": 21}}]}], `
	// A WOD of one exercise (Q-AB).
	changed := `{"day": "2026-06-02", "format": "for_time", "parts": [{"exercises": [{"code": "thruster", "unit": "reps", "quantity": {"men": 21}}]}], `
	for _, tt := range []struct {
		name, token, target, body string
		method                    string // DELETE when empty
		refusal                   apperr.Code
		wantStatus                int
		wantCode                  string
		wantJournal               int
		wantNewValue              string
	}{
		{name: "deletion", token: adminToken, target: target, body: `{"reason": "WOD en double"}`, wantStatus: http.StatusOK, wantJournal: 1},
		{name: "preview without a reason", token: adminToken, target: target, body: `{"dry_run": true}`, wantStatus: http.StatusOK},
		{name: "no reason", token: adminToken, target: target, body: `{}`, wantStatus: http.StatusBadRequest, wantCode: "validation_failed"},
		{name: "no body", token: adminToken, target: target, wantStatus: http.StatusBadRequest, wantCode: "validation_failed"},
		{name: "id not a UUID", token: adminToken, target: target + "x", body: `{"reason": "WOD en double"}`, wantStatus: http.StatusBadRequest, wantCode: "validation_failed"},
		{name: "unknown WOD", token: adminToken, target: target, body: `{"reason": "WOD en double"}`, refusal: apperr.CodeWODNotFound, wantStatus: http.StatusNotFound, wantCode: "wod_not_found"},
		{name: "unknown challenge", token: adminToken, target: target, body: `{"dry_run": true}`, refusal: apperr.CodeChallengeNotFound, wantStatus: http.StatusNotFound, wantCode: "challenge_not_found"},
		{name: "not a CrossFit challenge", token: adminToken, target: target, body: `{"dry_run": true}`, refusal: apperr.CodeNotCrossFitChallenge, wantStatus: http.StatusUnprocessableEntity, wantCode: "not_crossfit_challenge"},
		{name: "without the permission", token: "some.access.token", target: target, body: `{"reason": "WOD en double"}`, wantStatus: http.StatusNotFound, wantCode: "not_found"},
		{name: "creation", token: adminToken, method: http.MethodPost, target: wods, body: added + `"reason": "WOD oublié"}`, wantStatus: http.StatusOK, wantJournal: 1, wantNewValue: `{"draft":{"Day":"2026-06-02","Title":"Fran","CoachNote":null,"Format":"for_time","Variant":null,"DurationSeconds":null,"TimeCapSeconds":600,"MaxUnit":null,"Parts":[{"exercises":[{"code":"thruster","unit":"reps","quantity":{"men":21}}]}],"StartIntervalSeconds":null}}`},
		{name: "creation without a format, refused by the contract", token: adminToken, method: http.MethodPost, target: wods, body: strings.Replace(added, `"format": "for_time", "time_cap_seconds": 600, `, "", 1) + `"dry_run": true}`, wantStatus: http.StatusBadRequest, wantCode: "validation_failed"},
		{name: "creation, a typed WOD", token: adminToken, method: http.MethodPost, target: wods, body: `{"day": "2026-06-02", "format": "tabata", "variant": "lowest_interval", "parts": [{"exercises": [{"code": "thruster", "unit": "reps", "quantity": {"men": 21}}]}], "reason": "WOD oublié"}`, wantStatus: http.StatusOK, wantJournal: 1, wantNewValue: `{"draft":{"Day":"2026-06-02","Title":null,"CoachNote":null,"Format":"tabata","Variant":"lowest_interval","DurationSeconds":null,"TimeCapSeconds":null,"MaxUnit":null,"Parts":[{"exercises":[{"code":"thruster","unit":"reps","quantity":{"men":21}}]}],"StartIntervalSeconds":null}}`},
		{name: "creation, an unknown format, refused by the contract", token: adminToken, method: http.MethodPost, target: wods, body: `{"day": "2026-06-02", "format": "chipper", "dry_run": true}`, wantStatus: http.StatusBadRequest, wantCode: "validation_failed"},
		{name: "creation, without a title (Q-AB)", token: adminToken, method: http.MethodPost, target: wods, body: strings.Replace(added, `"title": "Fran", `, "", 1) + `"reason": "WOD oublié"}`, wantStatus: http.StatusOK, wantJournal: 1, wantNewValue: `{"draft":{"Day":"2026-06-02","Title":null,"CoachNote":null,"Format":"for_time","Variant":null,"DurationSeconds":null,"TimeCapSeconds":600,"MaxUnit":null,"Parts":[{"exercises":[{"code":"thruster","unit":"reps","quantity":{"men":21}}]}],"StartIntervalSeconds":null}}`},
		{name: "creation, without exercises, refused by the contract (Q-AB)", token: adminToken, method: http.MethodPost, target: wods, body: strings.Replace(added, `"parts": [{"exercises": [{"code": "thruster", "unit": "reps", "quantity": {"men": 21}}]}], `, "", 1) + `"dry_run": true}`, wantStatus: http.StatusBadRequest, wantCode: "validation_failed"},
		{name: "creation, a description, refused by the contract (Q-AB)", token: adminToken, method: http.MethodPost, target: wods, body: strings.Replace(added, `"format"`, `"description": "For time", "format"`, 1) + `"dry_run": true}`, wantStatus: http.StatusBadRequest, wantCode: "validation_failed"},
		{name: "creation, preview without a reason", token: adminToken, method: http.MethodPost, target: wods, body: added + `"dry_run": true}`, wantStatus: http.StatusOK},
		{name: "creation, no reason", token: adminToken, method: http.MethodPost, target: wods, body: added + `"dry_run": false}`, wantStatus: http.StatusBadRequest, wantCode: "validation_failed"},
		{name: "creation, no body", token: adminToken, method: http.MethodPost, target: wods, wantStatus: http.StatusBadRequest, wantCode: "validation_failed"},
		{name: "creation, a part of the former model, refused by the contract (Q-N)", token: adminToken, method: http.MethodPost, target: wods, body: `{"day": "2026-06-02", "format": "for_time", "parts": [{"description": "21-15-9"}], "dry_run": true}`, wantStatus: http.StatusBadRequest, wantCode: "validation_failed"},
		{name: "creation, a list of exercises (Q-AB)", token: adminToken, method: http.MethodPost, target: wods, body: `{"day": "2026-06-02", "title": "Fran", "format": "for_time", "parts": [{"exercises": [{"code": "thruster", "unit": "reps", "quantity": {"men": 21}}, {"name": "Sled push", "unit": "meters", "quantity": {"men": 20, "women": 15}}]}], "reason": "WOD oublié"}`, wantStatus: http.StatusOK, wantJournal: 1, wantNewValue: `{"draft":{"Day":"2026-06-02","Title":"Fran","CoachNote":null,"Format":"for_time","Variant":null,"DurationSeconds":null,"TimeCapSeconds":null,"MaxUnit":null,"Parts":[{"exercises":[{"code":"thruster","unit":"reps","quantity":{"men":21}},{"name":"Sled push","unit":"meters","quantity":{"men":20,"women":15}}]}],"StartIntervalSeconds":null}}`},
		{name: "creation, sets and a start interval (Q-AF)", token: adminToken, method: http.MethodPost, target: wods, body: `{"day": "2026-06-02", "title": "Deadlift", "format": "max", "max_unit": "lbs", "start_interval_seconds": 120, "parts": [{"rounds": 5, "exercises": [{"code": "deadlift", "unit": "reps", "quantity": {"men": 3}}]}], "reason": "Séries"}`, wantStatus: http.StatusOK, wantJournal: 1, wantNewValue: `{"draft":{"Day":"2026-06-02","Title":"Deadlift","CoachNote":null,"Format":"max","Variant":null,"DurationSeconds":null,"TimeCapSeconds":null,"MaxUnit":"lbs","Parts":[{"exercises":[{"code":"deadlift","unit":"reps","quantity":{"men":3}}],"rounds":5}],"StartIntervalSeconds":120}}`},
		{name: "change, sets and a start interval (Q-AF)", token: adminToken, method: http.MethodPatch, target: target, body: `{"day": "2026-06-02", "title": "Deadlift", "format": "max", "max_unit": "lbs", "start_interval_seconds": 120, "parts": [{"rounds": 5, "exercises": [{"code": "deadlift", "unit": "reps", "quantity": {"men": 3}}]}], "reason": "Séries"}`, wantStatus: http.StatusOK, wantJournal: 1, wantNewValue: `{"draft":{"Day":"2026-06-02","Title":"Deadlift","CoachNote":null,"Format":"max","Variant":null,"DurationSeconds":null,"TimeCapSeconds":null,"MaxUnit":"lbs","Parts":[{"exercises":[{"code":"deadlift","unit":"reps","quantity":{"men":3}}],"rounds":5}],"StartIntervalSeconds":120}}`},
		{name: "change, a list of exercises (Q-AB)", token: adminToken, method: http.MethodPatch, target: target, body: strings.Replace(changed, `[{"exercises": [{"code": "thruster", "unit": "reps", "quantity": {"men": 21}}]}]`, `[{"exercises": [{"code": "double_under", "unit": "reps", "quantity": {"men": 50}}]}]`, 1) + `"reason": "Exercices"}`, wantStatus: http.StatusOK, wantJournal: 1},
		{name: "creation, WOD refused", token: adminToken, method: http.MethodPost, target: wods, body: added + `"dry_run": true}`, refusal: apperr.CodeValidationFailed, wantStatus: http.StatusBadRequest, wantCode: "validation_failed"},
		{name: "creation, unknown challenge", token: adminToken, method: http.MethodPost, target: wods, body: added + `"dry_run": true}`, refusal: apperr.CodeChallengeNotFound, wantStatus: http.StatusNotFound, wantCode: "challenge_not_found"},
		{name: "creation, not a CrossFit challenge", token: adminToken, method: http.MethodPost, target: wods, body: added + `"dry_run": true}`, refusal: apperr.CodeNotCrossFitChallenge, wantStatus: http.StatusUnprocessableEntity, wantCode: "not_crossfit_challenge"},
		{name: "creation, without the permission", token: "some.access.token", method: http.MethodPost, target: wods, body: added + `"reason": "WOD oublié"}`, wantStatus: http.StatusNotFound, wantCode: "not_found"},
		{name: "change without a format, refused by the contract", token: adminToken, method: http.MethodPatch, target: target, body: strings.Replace(changed, `"format": "for_time", `, "", 1) + `"dry_run": true}`, wantStatus: http.StatusBadRequest, wantCode: "validation_failed"},
		{name: "change, an unknown field, refused by the contract", token: adminToken, method: http.MethodPatch, target: target, body: changed + `"author_id": "` + bobID + `", "dry_run": true}`, wantStatus: http.StatusBadRequest, wantCode: "validation_failed"},
		{name: "change, a time given of a max (Q-Y)", token: adminToken, method: http.MethodPatch, target: target, body: `{"day": "2026-06-02", "format": "max", "max_unit": "cm", "duration_seconds": 600, "parts": [{"exercises": [{"code": "deadlift", "unit": "reps"}]}], "reason": "Temps imparti"}`, wantStatus: http.StatusOK, wantJournal: 1, wantNewValue: `{"draft":{"Day":"2026-06-02","Title":null,"CoachNote":null,"Format":"max","Variant":null,"DurationSeconds":600,"TimeCapSeconds":null,"MaxUnit":"cm","Parts":[{"exercises":[{"code":"deadlift","unit":"reps"}]}],"StartIntervalSeconds":null}}`},
		{name: "change, made an amrap", token: adminToken, method: http.MethodPatch, target: target, body: `{"day": "2026-06-02", "format": "amrap", "duration_seconds": 1200, "parts": [{"exercises": [{"code": "thruster", "unit": "reps", "quantity": {"men": 21}}]}], "reason": "AMRAP"}`, wantStatus: http.StatusOK, wantJournal: 1, wantNewValue: `{"draft":{"Day":"2026-06-02","Title":null,"CoachNote":null,"Format":"amrap","Variant":null,"DurationSeconds":1200,"TimeCapSeconds":null,"MaxUnit":null,"Parts":[{"exercises":[{"code":"thruster","unit":"reps","quantity":{"men":21}}]}],"StartIntervalSeconds":null}}`},
		{name: "change", token: adminToken, method: http.MethodPatch, target: target, body: changed + `"reason": "Mauvais type"}`, wantStatus: http.StatusOK, wantJournal: 1, wantNewValue: `{"draft":{"Day":"2026-06-02","Title":null,"CoachNote":null,"Format":"for_time","Variant":null,"DurationSeconds":null,"TimeCapSeconds":null,"MaxUnit":null,"Parts":[{"exercises":[{"code":"thruster","unit":"reps","quantity":{"men":21}}]}],"StartIntervalSeconds":null}}`},
		{name: "change, a title (Q-AB)", token: adminToken, method: http.MethodPatch, target: target, body: strings.Replace(changed, `"format"`, `"title": "Fran", "format"`, 1) + `"reason": "Texte"}`, wantStatus: http.StatusOK, wantJournal: 1, wantNewValue: `{"draft":{"Day":"2026-06-02","Title":"Fran","CoachNote":null,"Format":"for_time","Variant":null,"DurationSeconds":null,"TimeCapSeconds":null,"MaxUnit":null,"Parts":[{"exercises":[{"code":"thruster","unit":"reps","quantity":{"men":21}}]}],"StartIntervalSeconds":null}}`},
		{name: "change, parts refused by the contract (Q-N)", token: adminToken, method: http.MethodPatch, target: target, body: strings.Replace(changed, `[{"exercises": [{"code": "thruster", "unit": "reps", "quantity": {"men": 21}}]}]`, `[{"id": "`+bobID+`", "description": "21-15-9"}]`, 1) + `"dry_run": true}`, wantStatus: http.StatusBadRequest, wantCode: "validation_failed"},
		{name: "change, the coach note of the WOD (Q-N)", token: adminToken, method: http.MethodPatch, target: target, body: strings.Replace(changed, `"format"`, `"coach_note": "Heavy", "format"`, 1) + `"reason": "Affiche"}`, wantStatus: http.StatusOK, wantJournal: 1, wantNewValue: `{"draft":{"Day":"2026-06-02","Title":null,"CoachNote":"Heavy","Format":"for_time","Variant":null,"DurationSeconds":null,"TimeCapSeconds":null,"MaxUnit":null,"Parts":[{"exercises":[{"code":"thruster","unit":"reps","quantity":{"men":21}}]}],"StartIntervalSeconds":null}}`},
		{name: "change, a kind refused by the contract (Q-X)", token: adminToken, method: http.MethodPatch, target: target, body: strings.Replace(changed, `"format"`, `"kind": "metcon", "format"`, 1) + `"dry_run": true}`, wantStatus: http.StatusBadRequest, wantCode: "validation_failed"},
		{name: "creation, a kind refused by the contract (Q-X)", token: adminToken, method: http.MethodPost, target: wods, body: strings.Replace(added, `"format"`, `"kind": "metcon", "format"`, 1) + `"dry_run": true}`, wantStatus: http.StatusBadRequest, wantCode: "validation_failed"},
		{name: "creation, an unknown field, refused by the contract", token: adminToken, method: http.MethodPost, target: wods, body: added + `"author_id": "` + bobID + `", "dry_run": true}`, wantStatus: http.StatusBadRequest, wantCode: "validation_failed"},
		{name: "change, preview without a reason", token: adminToken, method: http.MethodPatch, target: target, body: changed + `"dry_run": true}`, wantStatus: http.StatusOK},
		{name: "change, no reason", token: adminToken, method: http.MethodPatch, target: target, body: changed + `"dry_run": false}`, wantStatus: http.StatusBadRequest, wantCode: "validation_failed"},
		{name: "change, no body", token: adminToken, method: http.MethodPatch, target: target, wantStatus: http.StatusBadRequest, wantCode: "validation_failed"},
		{name: "change, an unknown format, without the permission", token: "some.access.token", method: http.MethodPatch, target: target, body: strings.Replace(changed, `"for_time"`, `"chipper"`, 1) + `"dry_run": true}`, wantStatus: http.StatusNotFound, wantCode: "not_found"},
		{name: "change, without the permission", token: "some.access.token", method: http.MethodPatch, target: target, body: changed + `"reason": "Mauvais type"}`, wantStatus: http.StatusNotFound, wantCode: "not_found"},
		{name: "change, WOD refused", token: adminToken, method: http.MethodPatch, target: target, body: changed + `"dry_run": true}`, refusal: apperr.CodeValidationFailed, wantStatus: http.StatusBadRequest, wantCode: "validation_failed"},
		{name: "change, unknown WOD", token: adminToken, method: http.MethodPatch, target: target, body: changed + `"dry_run": true}`, refusal: apperr.CodeWODNotFound, wantStatus: http.StatusNotFound, wantCode: "wod_not_found"},
		{name: "change, unknown challenge", token: adminToken, method: http.MethodPatch, target: target, body: changed + `"dry_run": true}`, refusal: apperr.CodeChallengeNotFound, wantStatus: http.StatusNotFound, wantCode: "challenge_not_found"},
		{name: "change, a counted result broken", token: adminToken, method: http.MethodPatch, target: target, body: changed + `"dry_run": true}`, refusal: apperr.CodeWODScored, wantStatus: http.StatusUnprocessableEntity, wantCode: "wod_scored"},
		{name: "change, a session separated", token: adminToken, method: http.MethodPatch, target: target, body: changed + `"dry_run": true}`, refusal: apperr.CodeWODSessionSeparated, wantStatus: http.StatusUnprocessableEntity, wantCode: "wod_session_separated"},
		{name: "change, not a CrossFit challenge", token: adminToken, method: http.MethodPatch, target: target, body: changed + `"dry_run": true}`, refusal: apperr.CodeNotCrossFitChallenge, wantStatus: http.StatusUnprocessableEntity, wantCode: "not_crossfit_challenge"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			log := &correctionLog{}
			journal := &journalLog{log: log}
			corrections := NewCorrections(log, NewJournal(journal, clock.NewFake(statsAt)), log, uncategorizedBoards{})
			handler := NewHandler(NewService(&fakeRepo{}, nil, clock.NewFake(statsAt), buildinfo.Info{}), nil, nil, nil, nil, NewWODCorrections(corrections, fakeWODs{refusal: tt.refusal}))
			rec, got := serveWith(t, handler, tt.token, cmp.Or(tt.method, http.MethodDelete), tt.target, tt.body, io.Discard)
			answered, _ := got["error"].(map[string]any)
			if rec.Code != tt.wantStatus || (tt.wantCode != "" && answered["code"] != tt.wantCode) {
				t.Fatalf("got %d %v, want %d %s", rec.Code, got, tt.wantStatus, tt.wantCode)
			}
			if len(journal.records) != tt.wantJournal {
				t.Fatalf("journal %+v, want %d lines", journal.records, tt.wantJournal)
			}
			if tt.wantNewValue != "" && string(journal.records[0].NewValue) != tt.wantNewValue {
				t.Fatalf("journal %s, want %s", journal.records[0].NewValue, tt.wantNewValue)
			}
			if tt.wantStatus != http.StatusOK {
				return
			}
			previews, _ := got["challenges"].([]any)
			if preview := tt.wantJournal == 0; len(previews) != 1 || got["dry_run"] != preview || log.rolledBack != preview {
				t.Fatalf("body %v, rolled back %v: want the challenge, dry_run %v", got, log.rolledBack, preview)
			}
		})
	}
}
