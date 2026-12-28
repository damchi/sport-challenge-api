package httpx

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/platform/logging"
)

func TestMain(m *testing.M) {
	gin.SetMode(gin.TestMode)
	os.Exit(m.Run())
}

// newTestRouter returns a router whose logs are captured as JSON lines.
func newTestRouter(t *testing.T) (*gin.Engine, *bytes.Buffer) {
	t.Helper()
	var logs bytes.Buffer
	r := NewRouter(slog.New(slog.NewJSONHandler(&logs, nil)))
	r.GET("/items/:id", func(c *gin.Context) { c.String(http.StatusOK, "ok") })
	r.GET("/panic", func(*gin.Context) { panic("boom") })
	r.GET("/abort", func(*gin.Context) { panic(http.ErrAbortHandler) })
	r.GET("/fail-late", func(c *gin.Context) {
		c.String(http.StatusOK, "partial")
		ErrorHandler(slog.New(slog.NewJSONHandler(&logs, nil)))(c, errors.New("encode failed"))
	})
	r.GET("/fail", func(c *gin.Context) {
		ErrorHandler(slog.New(slog.NewJSONHandler(&logs, nil)))(c, errors.New("db is down"))
	})
	return r, &logs
}

func discard() *slog.Logger { return slog.New(slog.NewJSONHandler(io.Discard, nil)) }

func serve(r http.Handler, req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

// logLines decodes every JSON log line.
func logLines(t *testing.T, logs *bytes.Buffer) []map[string]any {
	t.Helper()
	var lines []map[string]any
	for _, raw := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
		var line map[string]any
		if err := json.Unmarshal([]byte(raw), &line); err != nil {
			t.Fatalf("log line is not JSON: %q", raw)
		}
		lines = append(lines, line)
	}
	return lines
}

func decodeError(t *testing.T, rec *httptest.ResponseRecorder) errorBody {
	t.Helper()
	var body errorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("body is not the error format: %q", rec.Body.String())
	}
	return body.Error
}

func TestRequestID(t *testing.T) {
	tests := []struct {
		name     string
		incoming string
		reused   bool
	}{
		{name: "valid id is reused", incoming: "abc-123_DEF.4", reused: true},
		{name: "missing id is generated", incoming: ""},
		{name: "id with forbidden characters is replaced", incoming: "abc\" injected=1"},
		{name: "too long id is replaced", incoming: strings.Repeat("a", maxRequestIDLength+1)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, _ := newTestRouter(t)
			var logs bytes.Buffer
			r.GET("/logged", func(c *gin.Context) {
				logging.New(&logs, slog.LevelInfo, "api").InfoContext(c.Request.Context(), "from the handler")
			})
			req := httptest.NewRequest(http.MethodGet, "/logged", nil)
			if tt.incoming != "" {
				req.Header.Set(RequestIDHeader, tt.incoming)
			}
			got := serve(r, req).Header().Get(RequestIDHeader)
			// The context of the request carries it to the lines of the handlers.
			if want := fmt.Sprintf(`"request_id":%q`, got); !strings.Contains(logs.String(), want) {
				t.Errorf("line logged with the context of the request: %s, want %s", logs.String(), want)
			}
			if tt.reused {
				if got != tt.incoming {
					t.Fatalf("request id = %q, want %q", got, tt.incoming)
				}
				return
			}
			if got == tt.incoming || !validRequestID(got) {
				t.Fatalf("request id = %q, want a new valid id", got)
			}
		})
	}
}

func TestLoggerWritesOneLinePerRequest(t *testing.T) {
	r, logs := newTestRouter(t)
	req := httptest.NewRequest(http.MethodGet, "/items/42?email=someone@example.com", nil)
	req.Header.Set("Authorization", "Bearer secret-token")
	req.Header.Set(RequestIDHeader, "req-1")
	serve(r, req)

	lines := logLines(t, logs)
	if len(lines) != 1 {
		t.Fatalf("got %d log lines, want 1", len(lines))
	}
	line := lines[0]
	want := map[string]any{"msg": "request", "method": "GET", "route": "/items/:id", "status": float64(200), "request_id": "req-1"}
	for key, value := range want {
		if line[key] != value {
			t.Errorf("log %s = %v, want %v", key, line[key], value)
		}
	}
	if _, ok := line["duration_ms"].(float64); !ok {
		t.Errorf("log duration_ms = %v, want a number", line["duration_ms"])
	}
	for _, leak := range []string{"secret-token", "someone@example.com", "/items/42"} {
		if strings.Contains(logs.String(), leak) {
			t.Errorf("log leaks %q: %s", leak, logs)
		}
	}
}

func TestRecoveryAnswersGenericInternalError(t *testing.T) {
	r, logs := newTestRouter(t)
	req := httptest.NewRequest(http.MethodGet, "/panic", nil)
	req.Header.Set(RequestIDHeader, "req-panic")
	rec := serve(r, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	body := decodeError(t, rec)
	if body.Code != "internal_error" || body.RequestID != "req-panic" {
		t.Fatalf("error = %+v, want internal_error with the request id", body)
	}
	if strings.Contains(rec.Body.String(), "boom") {
		t.Fatalf("response leaks the panic value: %s", rec.Body)
	}

	lines := logLines(t, logs)
	if len(lines) != 2 {
		t.Fatalf("got %d log lines, want the panic and the request", len(lines))
	}
	if lines[0]["panic"] != "boom" || !strings.Contains(lines[0]["stack"].(string), "goroutine") {
		t.Errorf("panic log = %v, want the value and the stack", lines[0])
	}
	if lines[1]["status"] != float64(500) || lines[1]["level"] != "ERROR" {
		t.Errorf("request log = %v, want status 500 at ERROR", lines[1])
	}
}

func TestRecoveryAbortHandlerIsNotAnError(t *testing.T) {
	r, logs := newTestRouter(t)
	serve(r, httptest.NewRequest(http.MethodGet, "/abort", nil))

	for _, line := range logLines(t, logs) {
		if line["msg"] == "panic recovered" {
			t.Fatalf("ErrAbortHandler logged as a panic: %v", line)
		}
	}
}

func TestErrorHandlerKeepsAStartedResponse(t *testing.T) {
	r, logs := newTestRouter(t)
	rec := serve(r, httptest.NewRequest(http.MethodGet, "/fail-late", nil))

	if rec.Body.String() != "partial" {
		t.Fatalf("body = %q, want the started response untouched", rec.Body)
	}
	if !strings.Contains(logs.String(), "encode failed") {
		t.Fatalf("the cause is not logged: %s", logs)
	}
}

func TestUnknownErrorHidesTheCause(t *testing.T) {
	r, logs := newTestRouter(t)
	rec := serve(r, httptest.NewRequest(http.MethodGet, "/fail", nil))

	if rec.Code != http.StatusInternalServerError || decodeError(t, rec).Code != "internal_error" {
		t.Fatalf("got %d %s, want 500 internal_error", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "db is down") {
		t.Fatalf("response leaks the cause: %s", rec.Body)
	}
	if !strings.Contains(logs.String(), "db is down") {
		t.Fatalf("the cause is not logged: %s", logs)
	}
}

func TestUnknownRouteAnswersNotFound(t *testing.T) {
	r, _ := newTestRouter(t)
	rec := serve(r, httptest.NewRequest(http.MethodGet, "/nope", nil))

	if rec.Code != http.StatusNotFound || decodeError(t, rec).Code != "not_found" {
		t.Fatalf("got %d %s, want 404 not_found", rec.Code, rec.Body)
	}
}

// hidingGate refuses every request with 404 not_found, as a route hidden
// from the actor does.
func hidingGate(*gin.Context) error { return apperr.New(apperr.CodeNotFound, nil) }

// passingGate refuses nothing.
func passingGate(*gin.Context) error { return nil }

func TestInvalidParamHandler(t *testing.T) {
	tests := []struct {
		name       string
		gate       Gate
		wantStatus int
		wantCode   apperr.Code
	}{
		{name: "no gate", wantStatus: http.StatusBadRequest, wantCode: apperr.CodeValidationFailed},
		{name: "gate lets through", gate: passingGate, wantStatus: http.StatusBadRequest, wantCode: apperr.CodeValidationFailed},
		{name: "gate refuses", gate: hidingGate, wantStatus: http.StatusNotFound, wantCode: apperr.CodeNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := gin.New()
			r.GET("/", func(c *gin.Context) {
				InvalidParamHandler(discard(), tt.gate)(c, errors.New("invalid value someone@example.com for id"), http.StatusBadRequest)
			})
			rec := serve(r, httptest.NewRequest(http.MethodGet, "/", nil))

			if rec.Code != tt.wantStatus || decodeError(t, rec).Code != tt.wantCode {
				t.Fatalf("got %d %s, want %d %s", rec.Code, rec.Body, tt.wantStatus, tt.wantCode)
			}
			if strings.Contains(rec.Body.String(), "someone@example.com") {
				t.Fatalf("response leaks the binding error: %s", rec.Body)
			}
		})
	}
}

func TestBadRequestHandler(t *testing.T) {
	tests := []struct {
		name       string
		gate       Gate
		wantStatus int
		wantCode   apperr.Code
	}{
		{name: "no gate", wantStatus: http.StatusBadRequest, wantCode: apperr.CodeValidationFailed},
		{name: "gate lets through", gate: passingGate, wantStatus: http.StatusBadRequest, wantCode: apperr.CodeValidationFailed},
		{name: "gate refuses", gate: hidingGate, wantStatus: http.StatusNotFound, wantCode: apperr.CodeNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := gin.New()
			r.GET("/", func(c *gin.Context) { BadRequestHandler(discard(), tt.gate)(c, errors.New("json: cannot unmarshal")) })
			rec := serve(r, httptest.NewRequest(http.MethodGet, "/", nil))

			if rec.Code != tt.wantStatus || decodeError(t, rec).Code != tt.wantCode {
				t.Fatalf("got %d %s, want %d %s", rec.Code, rec.Body, tt.wantStatus, tt.wantCode)
			}
			if strings.Contains(rec.Body.String(), "unmarshal") {
				t.Fatalf("response leaks the decoding error: %s", rec.Body)
			}
		})
	}
}

func TestRespondErrorWithAnApplicationError(t *testing.T) {
	var logs bytes.Buffer
	r := NewRouter(slog.New(slog.NewJSONHandler(&logs, nil)))
	r.GET("/", func(c *gin.Context) {
		e := apperr.New(apperr.CodeTokenExpired, errors.New("exp 2026-11-01 is in the past"))
		e.Params = map[string]string{"retry": "refresh"}
		RespondError(c, slog.New(slog.NewJSONHandler(&logs, nil)), fmt.Errorf("authenticate: %w", e))
	})
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set(RequestIDHeader, "req-42")
	rec := serve(r, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
	var got map[string]map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	body := got["error"]
	if body["code"] != "token_expired" || body["message"] != "Access token expired" || body["request_id"] != "req-42" {
		t.Fatalf("error = %v", body)
	}
	if params, _ := body["params"].(map[string]any); params["retry"] != "refresh" {
		t.Fatalf("params = %v, want retry=refresh", body["params"])
	}
	if strings.Contains(rec.Body.String(), "2026-11-01") {
		t.Fatalf("response leaks the cause: %s", rec.Body)
	}
	if strings.Contains(logs.String(), "request failed") {
		t.Fatalf("a known application error is logged as a failure: %s", logs.String())
	}
}

func TestRespondErrorOmitsEmptyParams(t *testing.T) {
	r, _ := newTestRouter(t)
	rec := serve(r, httptest.NewRequest(http.MethodGet, "/nope", nil))
	if strings.Contains(rec.Body.String(), "params") {
		t.Fatalf("body = %s, want no params field", rec.Body)
	}
}

func TestRespondErrorLogsServerErrorsOnly(t *testing.T) {
	tests := []struct {
		name    string
		err     error
		wantLog bool
	}{
		{name: "internal application error", err: apperr.New(apperr.CodeInternal, errors.New("db: connection reset")), wantLog: true},
		{name: "unknown error", err: errors.New("db: connection reset"), wantLog: true},
		{name: "client error", err: apperr.New(apperr.CodeValidationFailed, errors.New("db: connection reset"))},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var logs bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&logs, nil))
			r := gin.New()
			r.GET("/", func(c *gin.Context) { RespondError(c, logger, tt.err) })
			serve(r, httptest.NewRequest(http.MethodGet, "/", nil))

			if got := strings.Contains(logs.String(), "connection reset"); got != tt.wantLog {
				t.Fatalf("cause logged = %v, want %v: %s", got, tt.wantLog, logs.String())
			}
		})
	}
}

// TestRespondErrorClientGone: a request whose client left (its context
// cancelled) answers 499 without body nor any line at ERROR; a cancellation
// from the server, the client still there, and the timeout of a request
// stay a 500.
func TestRespondErrorClientGone(t *testing.T) {
	cancelled := fmt.Errorf("list challenges: %w", context.Canceled)
	tests := []struct {
		name       string
		err        error
		clientGone bool
		timedOut   bool
		wantStatus int
		wantError  bool
	}{
		{name: "client gone", err: cancelled, clientGone: true, wantStatus: StatusClientClosedRequest},
		{name: "cancelled by the server", err: cancelled, wantStatus: http.StatusInternalServerError, wantError: true},
		{
			name: "timed out", err: fmt.Errorf("list challenges: %w", context.DeadlineExceeded), timedOut: true,
			wantStatus: http.StatusInternalServerError, wantError: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var logs bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&logs, nil))
			router := NewRouter(logger)
			router.GET("/", func(c *gin.Context) { RespondError(c, logger, tt.err) })
			ctx, cancel := context.WithCancel(t.Context())
			if tt.timedOut {
				cancel()
				ctx, cancel = context.WithTimeout(t.Context(), 0)
			}
			if tt.clientGone {
				cancel()
			} else {
				defer cancel()
			}
			rec := serve(router, httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil))
			if rec.Code != tt.wantStatus || (!tt.wantError && rec.Body.Len() != 0) {
				t.Fatalf("got %d %q, want %d", rec.Code, rec.Body.String(), tt.wantStatus)
			}
			if got := strings.Contains(logs.String(), `"level":"ERROR"`); got != tt.wantError {
				t.Fatalf("ERROR logged = %v, want %v: %s", got, tt.wantError, logs.String())
			}
		})
	}
}

// TestRespondErrorClientGoneAfterTheAnswerStarted: an answer already started
// stays as it is when its client leaves: no 499 written over it, no second
// document, no line at ERROR.
func TestRespondErrorClientGoneAfterTheAnswerStarted(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	router := NewRouter(logger)
	router.GET("/", func(c *gin.Context) {
		c.String(http.StatusOK, "partial")
		RespondError(c, logger, fmt.Errorf("encode: %w", context.Canceled))
	})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	rec := serve(router, httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != "partial" || strings.Contains(logs.String(), `"level":"ERROR"`) {
		t.Fatalf("got %d %q, logs %s; want the started answer untouched and no ERROR", rec.Code, rec.Body.String(), logs.String())
	}
}
