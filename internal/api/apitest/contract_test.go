package apitest

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
)

// recorder is a testing.TB that records the failure of the test: only
// Fatalf, the one ValidateResponse calls.
type recorder struct {
	testing.TB
	failure string
}

func (r *recorder) Helper() {}

func (r *recorder) Fatalf(format string, args ...any) {
	r.failure = fmt.Sprintf(format, args...)
	runtime.Goexit()
}

// failureOf runs ValidateResponse and returns how it fails the test, empty
// when it does not.
func failureOf(t *testing.T, req *http.Request, rec *httptest.ResponseRecorder) string {
	t.Helper()
	contract := &recorder{TB: t}
	done := make(chan struct{})
	go func() {
		defer close(done)
		ValidateResponse(contract, req, rec)
	}()
	<-done
	return contract.failure
}

// TestValidateResponseRefusals: a status, a property or a route the contract
// does not document fails the test of the route.
func TestValidateResponseRefusals(t *testing.T) {
	const health = `{"status": "ok", "version": "dev", "commit": "unknown"}`
	tests := []struct {
		name, path, body string
		status           int
		want             string
	}{
		{name: "documented", path: "/health", status: http.StatusOK, body: health},
		{name: "status not documented", path: "/health", status: http.StatusTeapot, body: health, want: "status is not supported"},
		{name: "property in excess", path: "/health", status: http.StatusOK, body: strings.Replace(health, "{", `{"extra": 1, `, 1), want: `"extra" is unsupported`},
		{name: "route not in the contract", path: "/nowhere", status: http.StatusOK, body: `{}`, want: "is not in the contract"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			rec.Header().Set("Content-Type", "application/json")
			rec.WriteHeader(tt.status)
			_, _ = rec.WriteString(tt.body)
			failure := failureOf(t, httptest.NewRequest(http.MethodGet, tt.path, nil), rec)
			if (failure != "") != (tt.want != "") || !strings.Contains(failure, tt.want) {
				t.Fatalf("failure %q, want %q", failure, tt.want)
			}
		})
	}
}

// TestValidateResponseUUID: a response whose id is not a uuid in its
// canonical form fails the contract.
func TestValidateResponseUUID(t *testing.T) {
	tests := []struct {
		name       string
		id         string
		wantFailed bool
	}{
		{name: "uuid", id: "8a1f2b3c-4d5e-4f60-8a71-92b3c4d5e6f7"},
		{name: "empty", id: "", wantFailed: true},
		{name: "not a uuid", id: "x", wantFailed: true},
		{name: "without dashes", id: "8a1f2b3c4d5e4f608a7192b3c4d5e6f7", wantFailed: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
			rec := httptest.NewRecorder()
			rec.Header().Set("Content-Type", "application/json")
			rec.WriteHeader(http.StatusOK)
			_, _ = rec.WriteString(`{"id": "` + tt.id + `", "pseudo": null, "first_name": null, "last_name": null, "email": null,
				"avatar": null, "language": null, "division": null, "profile_complete": false, "is_admin": false}`)
			failure := failureOf(t, req, rec)
			if (failure != "") != tt.wantFailed || (tt.wantFailed && !strings.Contains(failure, `"uuid"`)) {
				t.Fatalf("failure %q, want failed = %v on the uuid format", failure, tt.wantFailed)
			}
		})
	}
}
