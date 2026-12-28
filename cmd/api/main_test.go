package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/damchi/sport-challenge-api/internal/activity"
	"github.com/damchi/sport-challenge-api/internal/admin"
	"github.com/damchi/sport-challenge-api/internal/api"
	"github.com/damchi/sport-challenge-api/internal/challenge"
	"github.com/damchi/sport-challenge-api/internal/health"
	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/platform/auth"
	"github.com/damchi/sport-challenge-api/internal/platform/buildinfo"
	"github.com/damchi/sport-challenge-api/internal/platform/clock"
	"github.com/damchi/sport-challenge-api/internal/platform/config"
	"github.com/damchi/sport-challenge-api/internal/platform/httpx"
	"github.com/damchi/sport-challenge-api/internal/platform/logging"
	"github.com/damchi/sport-challenge-api/internal/sport"
	"github.com/damchi/sport-challenge-api/internal/user"
)

func TestLogRoutesAtDebugLevel(t *testing.T) {
	routes := gin.RoutesInfo{{Method: "GET", Path: "/health"}}

	var out bytes.Buffer
	logRoutes(logging.New(&out, slog.LevelDebug, "api"), routes)
	var line map[string]any
	if err := json.Unmarshal(out.Bytes(), &line); err != nil {
		t.Fatalf("not JSON: %q", out.String())
	}
	got, _ := line["routes"].([]any)
	if line["message"] != "routes registered" || len(got) != 1 || got[0] != "GET /health" {
		t.Fatalf("line = %v, want the GET /health route", line)
	}

	out.Reset()
	logRoutes(logging.New(&out, slog.LevelInfo, "api"), routes)
	if out.Len() != 0 {
		t.Fatalf("routes logged at info level: %q", out.String())
	}
}

func TestPingDatabase(t *testing.T) {
	tests := []struct {
		name         string
		pingErr      error
		wantSeverity string
		wantMessage  string
	}{
		{name: "available", wantSeverity: "INFO", wantMessage: "database connected"},
		{name: "unavailable", pingErr: errors.New("connection refused"), wantSeverity: "WARNING", wantMessage: "database unavailable at startup"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			pingDatabase(t.Context(), logging.New(&out, slog.LevelDebug, "api"), func(ctx context.Context) error {
				if _, ok := ctx.Deadline(); !ok {
					t.Error("ping context has no deadline")
				}
				return tt.pingErr
			})

			var line map[string]any
			if err := json.Unmarshal(out.Bytes(), &line); err != nil {
				t.Fatalf("not JSON: %q", out.String())
			}
			if line["severity"] != tt.wantSeverity || line["message"] != tt.wantMessage {
				t.Fatalf("line = %v, want %s %q", line, tt.wantSeverity, tt.wantMessage)
			}
		})
	}
}

// rejectingVerifier fails the test if a token reaches it: the guard only sends
// requests without a token.
type rejectingVerifier struct{ t *testing.T }

func (v rejectingVerifier) Verify(context.Context, string) (auth.Claims, error) {
	v.t.Error("verifier called for a request without a token")
	return auth.Claims{}, auth.ErrInvalidToken
}

type pingerFunc func(context.Context) error

func (f pingerFunc) Ping(ctx context.Context) error { return f(ctx) }

const webOrigin = "https://app.example.com"

// testHandlers are the handlers of the tests of the router. No request in
// these tests reaches a business handler: their services stay nil, except
// those of module admin, whose policy refuses a non-admin before their
// storage and dependencies (nil too) are reached.
func testHandlers() server {
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	return server{
		Handler:          health.NewHandler(pingerFunc(func(context.Context) error { return nil }), logger, buildinfo.Get()),
		userHandler:      user.NewHandler(nil),
		sportHandler:     sport.NewHandler(nil),
		challengeHandler: challenge.NewHandler(nil),
		activityHandler:  activity.NewHandler(nil),
		adminHandler: admin.NewHandler(admin.NewService(nil, nil, clock.Real{}, buildinfo.Get()),
			admin.NewChallengeCorrections(admin.NewCorrections(nil, nil, nil, nil), nil, nil),
			admin.NewMemberCorrections(admin.NewCorrections(nil, nil, nil, nil), nil),
			admin.NewActivityCorrections(admin.NewCorrections(nil, nil, nil, nil), nil),
			admin.NewAccountCorrections(admin.NewCorrections(nil, nil, nil, nil), nil, nil),
			admin.NewWODCorrections(admin.NewCorrections(nil, nil, nil, nil), nil)),
	}
}

// testLimiter is a rate limiter of burst requests per key, never refilled
// (the clock does not move).
func testLimiter(burst int) *httpx.RateLimiter {
	return httpx.NewRateLimiter(1, burst, clock.NewFake(time.Date(2026, 3, 4, 15, 0, 0, 0, time.UTC)))
}

// newTestRouter returns the router of the API with rate limits no test reaches.
func newTestRouter(t *testing.T, verifier auth.TokenVerifier, resolve auth.UserIDResolver) *gin.Engine {
	t.Helper()
	opts := routerOptions{allowedOrigins: []string{webOrigin}, ipLimiter: testLimiter(1000), userLimiter: testLimiter(1000)}
	return newTestRouterWith(t, opts, testHandlers(), verifier, resolve)
}

func newTestRouterWith(t *testing.T, opts routerOptions, handlers api.StrictServerInterface, verifier auth.TokenVerifier, resolve auth.UserIDResolver) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r, err := newRouter(slog.New(slog.NewJSONHandler(io.Discard, nil)), opts, handlers, verifier, resolve)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func serve(t *testing.T, r *gin.Engine, req *http.Request) (int, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec.Code, errorCodeOf(t, rec)
}

// errorCodeOf is the code of the error rec answered, empty for none.
func errorCodeOf(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	return body.Error.Code
}

// pathParam matches the ":name" and "*name" segments of a Gin route.
var pathParam = regexp.MustCompile(`(/)[:*][^/]+`)

// publicOperations are the operations the contract serves without a token
// ("security: []"), as "METHOD /path".
func publicOperations(t *testing.T) map[string]bool {
	t.Helper()
	spec, err := api.GetSpec()
	if err != nil {
		t.Fatal(err)
	}
	public := make(map[string]bool)
	for path, item := range spec.Paths.Map() {
		for method, operation := range item.Operations() {
			if operation.Security != nil && len(*operation.Security) == 0 {
				public[method+" "+path] = true
			}
		}
	}
	// The list is written here too: a route opened by mistake in the contract
	// must not pass for a public one.
	if want := map[string]bool{"GET /health": true, "GET /ready": true}; !maps.Equal(public, want) {
		t.Fatalf("public operations of the contract: %v, want %v", public, want)
	}
	return public
}

// TestEveryRouteIsProtectedByDefault walks the registered routes: each one
// not public in the contract must answer 401 unauthenticated without a token. A
// route registered after newRouter, absent from the contract, is covered too.
func TestEveryRouteIsProtectedByDefault(t *testing.T) {
	public := publicOperations(t)
	r := newTestRouter(t, rejectingVerifier{t}, func(context.Context, auth.Claims, string) (string, error) {
		t.Error("user resolved for a request without a token")
		return "", nil
	})
	r.GET("/api/v1/test-only/:itemId", func(c *gin.Context) { c.Status(http.StatusNoContent) })

	var protected int
	for _, route := range r.Routes() {
		name := route.Method + " " + route.Path
		t.Run(name, func(t *testing.T) {
			path := pathParam.ReplaceAllString(route.Path, "${1}x")
			status, code := serve(t, r, httptest.NewRequest(route.Method, path, nil))
			if public[name] {
				if status == http.StatusUnauthorized {
					t.Fatalf("public route answers 401")
				}
				return
			}
			protected++
			if status != http.StatusUnauthorized || code != "unauthenticated" {
				t.Fatalf("got %d %q without a token, want 401 unauthenticated", status, code)
			}
		})
	}
	if protected == 0 {
		t.Fatal("no protected route checked")
	}
	// A trailing slash is not redirected before the middlewares.
	if status, code := serve(t, r, httptest.NewRequest(http.MethodGet, "/api/v1/test-only/x/", nil)); status != http.StatusUnauthorized || code != "unauthenticated" {
		t.Errorf("trailing slash got %d %q without a token, want 401 unauthenticated", status, code)
	}
	// The probes were /healthz and /readyz (Cloud Run answers /healthz itself):
	// the old paths are no route anymore, so they fall to the protected default.
	for _, path := range []string{"/healthz", "/readyz"} {
		if status, code := serve(t, r, httptest.NewRequest(http.MethodGet, path, nil)); status != http.StatusUnauthorized || code != "unauthenticated" {
			t.Errorf("GET %s got %d %q without a token, want 401 unauthenticated", path, status, code)
		}
	}
	// The token of an invitation was in the path (SC-API-086): those routes
	// are gone, and an old client falls to the protected default too.
	const oldPathToken = "CAgICAgICAgICAgICAgICAgICAgICAgICAgICAgICAg" // #nosec G101 -- a fake token for a test
	for method, path := range map[string]string{http.MethodGet: "/api/v1/invitations/" + oldPathToken, http.MethodPost: "/api/v1/invitations/" + oldPathToken + "/accept"} {
		if status, code := serve(t, r, httptest.NewRequest(method, path, nil)); status != http.StatusUnauthorized || code != "unauthenticated" {
			t.Errorf("%s %s got %d %q without a token, want 401 unauthenticated", method, path, status, code)
		}
	}
	for name := range public {
		if !slices.ContainsFunc(r.Routes(), func(ri gin.RouteInfo) bool { return ri.Method+" "+ri.Path == name }) {
			t.Errorf("public route %s is not registered", name)
		}
	}
}

// TestEveryAdminRouteIsHiddenWithoutThePermission walks the registered
// /admin routes: called with a valid access token without the admin
// permission, each one must answer 404 not_found, as an unknown path does
// (README §5.7), and never reach a handler that reads anything. Each route is
// called without body nor parameter, with a body {"x": 1}, with a body over
// the size limit, with a body that is not JSON, with a path id that is not a
// UUID, and with a valid id and a query parameter out of its bounds (the id
// is checked first: alone, it would hide the bound).
// An admin route whose contract refused a request (400) before the policy ran
// would reveal that it exists.
func TestEveryAdminRouteIsHiddenWithoutThePermission(t *testing.T) {
	r := newTestRouter(t, acceptingVerifier{}, func(context.Context, auth.Claims, string) (string, error) {
		return "0b9d4a5e-6a43-4c8e-9d1f-7a2b3c4d5e6f", nil
	})

	const id = "0b9d4a5e-6a43-4c8e-9d1f-7a2b3c4d5e6f"
	requests := []struct {
		name, id, query, body, contentType string
	}{
		{name: "bare", id: id},
		{name: "unknown field", id: id, body: `{"x": 1}`},
		{name: "body too large", id: id, body: `{"x": "` + strings.Repeat("a", 65<<10) + `"}`},
		{name: "not JSON", id: id, body: "x", contentType: "text/plain"},
		{name: "id not a UUID", id: "not-a-uuid"},
		{name: "query out of bounds", id: id, query: "?limit=0"},
	}
	var checked int
	for _, route := range r.Routes() {
		if !strings.HasPrefix(route.Path, "/api/v1/admin/") {
			continue
		}
		checked++
		for _, rq := range requests {
			t.Run(route.Method+" "+route.Path+" "+rq.name, func(t *testing.T) {
				path := pathParam.ReplaceAllString(route.Path, "${1}"+rq.id) + rq.query
				var body io.Reader
				if rq.body != "" {
					body = strings.NewReader(rq.body)
				}
				req := httptest.NewRequest(route.Method, path, body)
				req.Header.Set("Authorization", "Bearer some.access.token")
				if rq.body != "" {
					req.Header.Set("Content-Type", cmp.Or(rq.contentType, "application/json"))
				}
				rec := httptest.NewRecorder()
				r.ServeHTTP(rec, req)
				var got struct {
					Error struct {
						Code   string            `json:"code"`
						Params map[string]string `json:"params"`
					} `json:"error"`
				}
				_ = json.Unmarshal(rec.Body.Bytes(), &got)
				if rec.Code != http.StatusNotFound || got.Error.Code != "not_found" || got.Error.Params != nil {
					t.Fatalf("got %d %s without the admin permission, want 404 not_found without params", rec.Code, rec.Body)
				}
			})
		}
	}
	if checked == 0 {
		t.Fatal("no admin route checked")
	}
}

// TestInvalidRequestOutsideAdminRoutesStaysAValidationError: hiding the
// /admin routes changes no other route, whose malformed request still
// answers 400 validation_failed.
func TestInvalidRequestOutsideAdminRoutesStaysAValidationError(t *testing.T) {
	r := newTestRouter(t, acceptingVerifier{}, func(context.Context, auth.Claims, string) (string, error) {
		return "0b9d4a5e-6a43-4c8e-9d1f-7a2b3c4d5e6f", nil
	})
	req := httptest.NewRequest(http.MethodGet, "/api/v1/challenges/not-a-uuid", nil)
	req.Header.Set("Authorization", "Bearer some.access.token")
	if status, code := serve(t, r, req); status != http.StatusBadRequest || code != "validation_failed" {
		t.Fatalf("got %d %q, want 400 validation_failed", status, code)
	}
}

func TestProtectedRouteResolvesTheCurrentUser(t *testing.T) {
	const userID = "0b9d4a5e-6a43-4c8e-9d1f-7a2b3c4d5e6f"
	tests := []struct {
		name       string
		resolveErr error
		wantStatus int
		wantCode   string
	}{
		{name: "valid token", wantStatus: http.StatusNoContent},
		{name: "deleted account", resolveErr: apperr.New(apperr.CodeAccountDeleted, nil), wantStatus: http.StatusUnauthorized, wantCode: "account_deleted"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newTestRouter(t, acceptingVerifier{}, func(_ context.Context, claims auth.Claims, _ string) (string, error) {
				if claims.Subject != "email|123" {
					t.Errorf("subject = %q, want email|123", claims.Subject)
				}
				return userID, tt.resolveErr
			})
			r.GET("/api/v1/probe", func(c *gin.Context) {
				if id, _ := auth.UserID(c); id != userID {
					t.Errorf("user ID = %q, want %q", id, userID)
				}
				c.Status(http.StatusNoContent)
			})

			req := httptest.NewRequest(http.MethodGet, "/api/v1/probe", nil)
			req.Header.Set("Authorization", "Bearer some.access.token")
			if status, code := serve(t, r, req); status != tt.wantStatus || code != tt.wantCode {
				t.Fatalf("got %d %q, want %d %q", status, code, tt.wantStatus, tt.wantCode)
			}
		})
	}
}

// sportCatalogue is the storage of the sport catalogue in the tests of the
// router.
type sportCatalogue []sport.Sport

func (s sportCatalogue) List(context.Context) ([]sport.Sport, error) { return s, nil }

func TestSecurityHeaders(t *testing.T) {
	handlers := testHandlers()
	handlers.sportHandler = sport.NewHandler(sport.NewService(sportCatalogue{{Code: "run", DistanceMode: "required"}}))
	opts := routerOptions{allowedOrigins: []string{webOrigin}, ipLimiter: testLimiter(1000), userLimiter: testLimiter(1000)}
	r := newTestRouterWith(t, opts, handlers, acceptingVerifier{}, func(context.Context, auth.Claims, string) (string, error) {
		return "0b9d4a5e-6a43-4c8e-9d1f-7a2b3c4d5e6f", nil
	})
	r.GET("/api/v1/probe", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"pseudo": "runner"}) })
	r.GET("/api/v1/panic", func(*gin.Context) { panic("boom") })

	tests := []struct {
		name         string
		path         string
		token        bool
		wantStatus   int
		wantCacheCtl string
	}{
		{name: "protected route", path: "/api/v1/probe", token: true, wantStatus: http.StatusOK, wantCacheCtl: "no-store"},
		{name: "refused without a token", path: "/api/v1/probe", wantStatus: http.StatusUnauthorized, wantCacheCtl: "no-store"},
		{name: "recovered panic", path: "/api/v1/panic", token: true, wantStatus: http.StatusInternalServerError, wantCacheCtl: "no-store"},
		{name: "unknown route", path: "/api/v1/unknown", token: true, wantStatus: http.StatusNotFound, wantCacheCtl: "no-store"},
		{name: "sports keep their own cache", path: "/api/v1/sports", token: true, wantStatus: http.StatusOK, wantCacheCtl: "private, max-age=300"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tt.path, nil)
			if tt.token {
				req.Header.Set("Authorization", "Bearer some.access.token")
			}
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tt.wantStatus, rec.Body)
			}
			if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
				t.Errorf("X-Content-Type-Options = %q, want nosniff", got)
			}
			if got := rec.Header().Values("Cache-Control"); len(got) != 1 || got[0] != tt.wantCacheCtl {
				t.Errorf("Cache-Control = %q, want %q", got, tt.wantCacheCtl)
			}
		})
	}
}

// TestRequestTimeout checks that every request, the authentication included,
// runs under the deadline of requestTimeout.
func TestRequestTimeout(t *testing.T) {
	var remaining time.Duration
	r := newTestRouter(t, acceptingVerifier{}, func(ctx context.Context, _ auth.Claims, _ string) (string, error) {
		if deadline, ok := ctx.Deadline(); ok {
			remaining = time.Until(deadline)
		}
		return "0b9d4a5e-6a43-4c8e-9d1f-7a2b3c4d5e6f", nil
	})
	r.GET("/api/v1/probe", func(c *gin.Context) { c.Status(http.StatusNoContent) })

	req := httptest.NewRequest(http.MethodGet, "/api/v1/probe", nil)
	req.Header.Set("Authorization", "Bearer some.access.token")
	r.ServeHTTP(httptest.NewRecorder(), req)

	if remaining <= 0 || remaining > requestTimeout {
		t.Fatalf("deadline in %v, want within %v", remaining, requestTimeout)
	}
}

// TestSecurityHeadersBeforeEarlyAnswers checks the answers given before
// authentication: a preflight and a refused flood carry the headers too.
func TestSecurityHeadersBeforeEarlyAnswers(t *testing.T) {
	preflight := httptest.NewRequest(http.MethodOptions, "/api/v1/me", nil)
	preflight.Header.Set("Origin", webOrigin)
	preflight.Header.Set("Access-Control-Request-Method", http.MethodGet)
	flooded := routerOptions{allowedOrigins: []string{webOrigin}, ipLimiter: testLimiter(0), userLimiter: testLimiter(1000)}
	tests := []struct {
		name       string
		router     *gin.Engine
		req        *http.Request
		wantStatus int
	}{
		{name: "preflight", router: newTestRouter(t, rejectingVerifier{t}, nil), req: preflight, wantStatus: http.StatusNoContent},
		{name: "rate limited", router: newTestRouterWith(t, flooded, testHandlers(), rejectingVerifier{t}, nil), req: httptest.NewRequest(http.MethodGet, "/api/v1/me", nil), wantStatus: http.StatusTooManyRequests},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			tt.router.ServeHTTP(rec, tt.req)
			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
			if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
				t.Errorf("X-Content-Type-Options = %q, want nosniff", got)
			}
			if got := rec.Header().Get("Cache-Control"); got != "no-store" {
				t.Errorf("Cache-Control = %q, want no-store", got)
			}
		})
	}
}

func TestPreflightSkipsAuthentication(t *testing.T) {
	r := newTestRouter(t, rejectingVerifier{t}, func(context.Context, auth.Claims, string) (string, error) {
		t.Error("user resolved for a preflight")
		return "", nil
	})
	// A browser sends no token with a preflight.
	req := httptest.NewRequest(http.MethodOptions, "/api/v1/me", nil)
	req.Header.Set("Origin", webOrigin)
	req.Header.Set("Access-Control-Request-Method", http.MethodGet)
	req.Header.Set("Access-Control-Request-Headers", "authorization")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent || rec.Header().Get("Access-Control-Allow-Origin") != webOrigin {
		t.Fatalf("preflight got %d, Access-Control-Allow-Origin %q, want 204 for %s",
			rec.Code, rec.Header().Get("Access-Control-Allow-Origin"), webOrigin)
	}
}

// TestRateLimitIPComesBeforeAuthentication: beyond the limit of its address,
// a request is refused before its token is verified, probes included.
func TestRateLimitIPComesBeforeAuthentication(t *testing.T) {
	var verified int
	opts := routerOptions{ipLimiter: testLimiter(2), userLimiter: testLimiter(1000)}
	r := newTestRouterWith(t, opts, testHandlers(), countingVerifier{&verified}, func(context.Context, auth.Claims, string) (string, error) {
		return "0b9d4a5e-6a43-4c8e-9d1f-7a2b3c4d5e6f", nil
	})
	r.GET("/api/v1/probe", func(c *gin.Context) { c.Status(http.StatusNoContent) })

	request := func(path string) *http.Request {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer some.access.token")
		// No proxy is trusted: the header does not give another bucket.
		req.Header.Set("X-Forwarded-For", "203.0.113."+strconv.Itoa(verified+1))
		return req
	}
	for range 2 {
		if status, code := serve(t, r, request("/api/v1/probe")); status != http.StatusNoContent {
			t.Fatalf("within the limit got %d %q, want 204", status, code)
		}
	}
	for _, path := range []string{"/api/v1/probe", "/health", "/ready", "/unknown"} {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, request(path))
		if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" {
			t.Fatalf("%s beyond the limit got %d, Retry-After %q, want 429", path, rec.Code, rec.Header().Get("Retry-After"))
		}
	}
	if verified != 2 {
		t.Fatalf("%d tokens verified, want 2: a refused request must not reach Authenticate", verified)
	}
}

// TestTrustedProxyGivesTheClientIP: behind a declared proxy, each client has
// its own bucket, found in the entry the proxy appended to X-Forwarded-For.
func TestTrustedProxyGivesTheClientIP(t *testing.T) {
	// 192.0.2.1 is the peer address of httptest requests.
	opts := routerOptions{trustedProxies: []string{"192.0.2.1"}, ipLimiter: testLimiter(1), userLimiter: testLimiter(1000)}
	r := newTestRouterWith(t, opts, testHandlers(), rejectingVerifier{t}, nil)
	get := func(forwardedFor string) int {
		req := httptest.NewRequest(http.MethodGet, "/health", nil)
		req.Header.Set("X-Forwarded-For", forwardedFor)
		status, _ := serve(t, r, req)
		return status
	}
	if status := get("198.51.100.7"); status != http.StatusOK {
		t.Fatalf("first client got %d, want 200", status)
	}
	if status := get("198.51.100.8"); status != http.StatusOK {
		t.Fatalf("second client got %d, want 200", status)
	}
	if status := get("203.0.113.9, 198.51.100.7"); status != http.StatusTooManyRequests {
		t.Fatalf("first client with a forged entry got %d, want 429", status)
	}
}

func TestCheckTrustedProxies(t *testing.T) {
	tests := []struct {
		name    string
		env     config.Environment
		proxies []string
		wantErr bool
	}{
		{name: "local without proxy", env: config.EnvLocal},
		{name: "local with a proxy", env: config.EnvLocal, proxies: []string{"10.0.0.1"}},
		{name: "production without proxy", env: config.EnvProduction, wantErr: true},
		{name: "production with a proxy", env: config.EnvProduction, proxies: []string{"169.254.0.0/16"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := checkTrustedProxies(tt.env, tt.proxies); (err != nil) != tt.wantErr {
				t.Fatalf("checkTrustedProxies() error = %v, want an error: %v", err, tt.wantErr)
			}
		})
	}
}

func TestInvalidTrustedProxyFailsAtStartup(t *testing.T) {
	opts := routerOptions{trustedProxies: []string{"not-an-address"}, ipLimiter: testLimiter(1), userLimiter: testLimiter(1)}
	if _, err := newRouter(slog.New(slog.NewJSONHandler(io.Discard, nil)), opts, testHandlers(), rejectingVerifier{t}, nil); err == nil {
		t.Fatal("newRouter() error = nil, want an error for an invalid proxy")
	}
}

// takenPseudo answers every PATCH /me as the user service does for a pseudo
// already taken.
type takenPseudo struct {
	server
	calls *int
}

func (h takenPseudo) PatchMe(context.Context, api.PatchMeRequestObject) (api.PatchMeResponseObject, error) {
	*h.calls++
	e := apperr.InvalidFields(nil, "pseudo")
	e.Status = http.StatusConflict
	return nil, e
}

// TestRateLimitUserComesBeforeTheHandler: beyond the limit of the user,
// PATCH /me answers 429 before any 409, which would otherwise tell which
// pseudos are taken, one guess after another. Another user and the reads of
// the same user are not affected.
func TestRateLimitUserComesBeforeTheHandler(t *testing.T) {
	var calls int
	opts := routerOptions{ipLimiter: testLimiter(1000), userLimiter: testLimiter(2)}
	// The token stands for the subject, the subject for the user.
	r := newTestRouterWith(t, opts, takenPseudo{testHandlers(), &calls}, subjectVerifier{}, func(_ context.Context, claims auth.Claims, _ string) (string, error) {
		return claims.Subject, nil
	})
	r.GET("/api/v1/probe", func(c *gin.Context) { c.Status(http.StatusNoContent) })
	patchMe := func(user string) (int, string) {
		req := httptest.NewRequest(http.MethodPatch, "/api/v1/me", strings.NewReader(`{"pseudo":"taken"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+user)
		return serve(t, r, req)
	}

	for range 2 {
		if status, code := patchMe("user-1"); status != http.StatusConflict {
			t.Fatalf("within the limit got %d %q, want 409", status, code)
		}
	}
	for range 3 {
		if status, code := patchMe("user-1"); status != http.StatusTooManyRequests || code != "rate_limited" {
			t.Fatalf("beyond the limit got %d %q, want 429 rate_limited", status, code)
		}
	}
	if calls != 2 {
		t.Fatalf("handler called %d times, want 2", calls)
	}

	if status, code := patchMe("user-2"); status != http.StatusConflict {
		t.Fatalf("another user got %d %q, want 409", status, code)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/probe", nil)
	req.Header.Set("Authorization", "Bearer user-1")
	if status, code := serve(t, r, req); status != http.StatusNoContent {
		t.Fatalf("read of the limited user got %d %q, want 204", status, code)
	}
}

// countingVerifier accepts every token and counts them.
type countingVerifier struct{ verified *int }

func (v countingVerifier) Verify(context.Context, string) (auth.Claims, error) {
	*v.verified++
	return auth.Claims{Subject: "email|123"}, nil
}

// subjectVerifier accepts every token and takes it as the subject.
type subjectVerifier struct{}

func (subjectVerifier) Verify(_ context.Context, token string) (auth.Claims, error) {
	return auth.Claims{Subject: token}, nil
}

type acceptingVerifier struct{}

func (acceptingVerifier) Verify(context.Context, string) (auth.Claims, error) {
	return auth.Claims{Subject: "email|123"}, nil
}

type membershipsFunc func(ctx context.Context, userID string) ([]challenge.UserChallenge, error)

func (f membershipsFunc) Memberships(ctx context.Context, userID string) ([]challenge.UserChallenge, error) {
	return f(ctx, userID)
}

// TestParticipationsActiveComesFromTheStatus: only an active participation
// competes, whatever the role.
func TestParticipationsActiveComesFromTheStatus(t *testing.T) {
	start := time.Date(2026, 6, 1, 4, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 0, 21)
	tests := []struct {
		name       string
		membership challenge.Membership
		want       bool
	}{
		{name: "active participant", membership: challenge.Membership{Participant: challenge.ParticipantActive}, want: true},
		{name: "active creator", membership: challenge.Membership{Creator: true, Participant: challenge.ParticipantActive}, want: true},
		{name: "creator who abandoned", membership: challenge.Membership{Creator: true, Participant: challenge.ParticipantAbandoned}},
		{name: "abandoned participant", membership: challenge.Membership{Participant: challenge.ParticipantAbandoned}},
		{name: "invited", membership: challenge.Membership{Invited: true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := participations{membershipsFunc(func(_ context.Context, userID string) ([]challenge.UserChallenge, error) {
				if userID != "u1" {
					t.Errorf("memberships of %q, want u1", userID)
				}
				return []challenge.UserChallenge{{ID: "c1", Timezone: "America/Toronto", StartsAt: start, EndsAt: end, Membership: tt.membership}}, nil
			}), sportsCatalogue, clock.NewZones()}
			got, err := p.Participations(t.Context(), "u1")
			if err != nil || len(got) != 1 {
				t.Fatalf("Participations() = %+v, %v", got, err)
			}
			g := got[0]
			if g.Active != tt.want || g.ChallengeID != "c1" || !g.StartsAt.Equal(start) || !g.EndsAt.Equal(end) || g.Location == nil || g.Location.String() != "America/Toronto" {
				t.Fatalf("participation %+v, want active %v on c1 in Toronto", g, tt.want)
			}
		})
	}
}

func TestParticipationsUnknownZoneAndFailure(t *testing.T) {
	p := participations{membershipsFunc(func(context.Context, string) ([]challenge.UserChallenge, error) {
		return []challenge.UserChallenge{{ID: "c1", Timezone: "Mars/Olympus"}}, nil
	}), sportsCatalogue, clock.NewZones()}
	if got, err := p.Participations(t.Context(), "u1"); err == nil {
		t.Fatalf("Participations() = %+v, want an error for an unknown time zone", got)
	}

	storage := errors.New("connection refused")
	p = participations{membershipsFunc(func(context.Context, string) ([]challenge.UserChallenge, error) { return nil, storage }), sportsCatalogue, clock.NewZones()}
	if _, err := p.Participations(t.Context(), "u1"); !errors.Is(err, storage) {
		t.Fatalf("error = %v, want %v", err, storage)
	}

	p = participations{membershipsFunc(func(context.Context, string) ([]challenge.UserChallenge, error) { return nil, nil }), failingSports{storage}, clock.NewZones()}
	if _, err := p.Participations(t.Context(), "u1"); !errors.Is(err, storage) {
		t.Fatalf("error = %v, want %v from the catalogue", err, storage)
	}
}

// sportsCatalogue is a sportList of the distance factors and the pace caps
// of the catalogue.
var sportsCatalogue = fixedSports{{Code: "ride", DistanceFactor: 0.3}, {Code: "run", DistanceFactor: 1}, {Code: "walk", DistanceFactor: 1, MaxPaceSecondsPerKm: new(900)}}

// fixedSports is a sportList of fixed sports.
type fixedSports []sport.Sport

func (f fixedSports) List(context.Context) ([]sport.Sport, error) { return f, nil }

// failingSports is a sportList whose reading fails with err.
type failingSports struct{ err error }

func (f failingSports) List(context.Context) ([]sport.Sport, error) { return nil, f.err }

// TestParticipationsCarryTheDistanceFactors: a run challenge weighs the ride
// (0.3, in hundredths) and caps the walk (900 s/km), a ride challenge weighs
// nothing and a walk challenge caps nothing (README §2.4, §2.4 bis).
func TestParticipationsCarryTheDistanceFactors(t *testing.T) {
	start := time.Date(2026, 6, 1, 4, 0, 0, 0, time.UTC)
	active := challenge.Membership{Participant: challenge.ParticipantActive}
	p := participations{membershipsFunc(func(context.Context, string) ([]challenge.UserChallenge, error) {
		return []challenge.UserChallenge{
			{ID: "run", Timezone: "America/Toronto", StartsAt: start, EndsAt: start.AddDate(0, 0, 21), ReferenceSport: "run", Membership: active},
			{ID: "ride", Timezone: "America/Toronto", StartsAt: start, EndsAt: start.AddDate(0, 0, 21), ReferenceSport: "ride", Membership: active},
			{ID: "walk", Timezone: "America/Toronto", StartsAt: start, EndsAt: start.AddDate(0, 0, 21), ReferenceSport: "walk", Membership: active},
		}, nil
	}), sportsCatalogue, clock.NewZones()}
	got, err := p.Participations(t.Context(), "u1")
	if err != nil || len(got) != 3 {
		t.Fatalf("Participations() = %+v, %v", got, err)
	}
	if want := map[string]int{"ride": 30, "run": 100, "walk": 100}; !maps.Equal(got[0].DistanceFactors, want) || got[1].DistanceFactors != nil {
		t.Fatalf("distance factors = %v and %v, want %v and none", got[0].DistanceFactors, got[1].DistanceFactors, want)
	}
	if want := map[string]int{"walk": 900}; !maps.Equal(got[0].PaceCaps, want) || !maps.Equal(got[1].PaceCaps, want) || got[2].PaceCaps != nil {
		t.Fatalf("pace caps = %v, %v and %v, want %v, %v and none", got[0].PaceCaps, got[1].PaceCaps, got[2].PaceCaps, want, want)
	}
}

// allScopesFunc is a scopes that serves AllActivitiesScope alone.
type allScopesFunc func(ctx context.Context, actor auth.Actor, id string) (challenge.UserChallenge, map[string]challenge.Membership, error)

func (f allScopesFunc) ActivitiesScope(context.Context, auth.Actor, string, string) (challenge.UserChallenge, error) {
	return challenge.UserChallenge{}, errors.New("not used")
}

func (f allScopesFunc) AllActivitiesScope(ctx context.Context, actor auth.Actor, id string) (challenge.UserChallenge, map[string]challenge.Membership, error) {
	return f(ctx, actor, id)
}

// TestAllActivitiesScopeSharesTheChallenge: every member gets the challenge
// of the reader, its time zone loaded once, with their own Active and
// AbandonedAt.
func TestAllActivitiesScopeSharesTheChallenge(t *testing.T) {
	start := time.Date(2026, 6, 1, 4, 0, 0, 0, time.UTC)
	left := start.AddDate(0, 0, 9)
	members := map[string]challenge.Membership{
		"active":  {Participant: challenge.ParticipantActive},
		"left":    {Participant: challenge.ParticipantAbandoned, AbandonedAt: &left},
		"creator": {Creator: true, Participant: challenge.ParticipantAbandoned, AbandonedAt: &left},
	}
	a := activityScopes{allScopesFunc(func(context.Context, auth.Actor, string) (challenge.UserChallenge, map[string]challenge.Membership, error) {
		return challenge.UserChallenge{ID: "c1", Timezone: "America/Toronto", StartsAt: start, EndsAt: start.AddDate(0, 0, 21), Membership: members["active"]}, members, nil
	}), sportsCatalogue, clock.NewZones()}
	out, byUser, err := a.AllActivitiesScope(t.Context(), auth.Actor{}, "c1")
	if err != nil || len(byUser) != len(members) {
		t.Fatalf("AllActivitiesScope() = %+v, %v", byUser, err)
	}
	for id, m := range members {
		got := byUser[id]
		// One time.LoadLocation: every member shares the location of the challenge.
		if got.Location != out.Location || got.ChallengeID != "c1" || !got.StartsAt.Equal(start) || got.AbandonedAt != m.AbandonedAt || !maps.Equal(got.DistanceFactors, map[string]int{"ride": 30, "run": 100, "walk": 100}) || !maps.Equal(got.PaceCaps, map[string]int{"walk": 900}) {
			t.Errorf("member %s = %+v, want the challenge of %+v abandoned at %v", id, got, out, m.AbandonedAt)
		}
	}
	if !byUser["active"].Active || byUser["left"].Active || byUser["creator"].Active {
		t.Errorf("Active = %v %v %v, want true false false", byUser["active"].Active, byUser["left"].Active, byUser["creator"].Active)
	}
}

// detailsFunc is a details.
type detailsFunc func(ctx context.Context, actor auth.Actor, id string) (challenge.Detail, error)

func (f detailsFunc) Get(ctx context.Context, actor auth.Actor, id string) (challenge.Detail, error) {
	return f(ctx, actor, id)
}

// TestLeaderboardChallengesTellWhoReadsTheActivities: the leaderboard
// shows the values behind the points to the readers of the activities
// alone (challenge.ReadsActivities), the admin permission of the token
// included.
func TestLeaderboardChallengesTellWhoReadsTheActivities(t *testing.T) {
	tests := []struct {
		name  string
		role  challenge.Role
		admin bool
		want  bool
	}{
		{name: "creator", role: challenge.RoleCreator, want: true},
		{name: "participant", role: challenge.RoleParticipant, want: true},
		{name: "abandoned", role: challenge.RoleAbandoned, want: true},
		{name: "invited", role: challenge.RoleInvited, want: false},
		{name: "outsider of a public challenge", role: challenge.RoleOutsider, want: false},
		{name: "admin, not a member", role: challenge.RoleOutsider, admin: true, want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			l := leaderboardChallenges{challenges: detailsFunc(func(context.Context, auth.Actor, string) (challenge.Detail, error) {
				return challenge.Detail{Challenge: challenge.Challenge{ID: "c1", Timezone: "America/Toronto"}, Role: tt.role}, nil
			})}
			c, err := l.Challenge(t.Context(), auth.Actor{ID: "u1", Admin: tt.admin}, "c1")
			if err != nil {
				t.Fatal(err)
			}
			if c.ReadsActivities != tt.want {
				t.Fatalf("ReadsActivities = %v, want %v", c.ReadsActivities, tt.want)
			}
		})
	}
}
