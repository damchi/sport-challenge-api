package auth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/damchi/sport-challenge-api/internal/platform/clock"
)

const (
	testClientID     = "mgmt-client"
	testClientSecret = "mgmt-s3cr3t"
)

// fakeAuth0 answers the token and user deletion endpoints of the Management
// API. tokenStatus and deleteStatus set the answers; deleted records the
// escaped path of the deleted user.
type fakeAuth0 struct {
	tokenStatus  int
	deleteStatus int
	deleted      string
	auth         string
}

func (f *fakeAuth0) serve(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/oauth/token":
			if err := r.ParseForm(); err != nil {
				t.Errorf("token form: %v", err)
			}
			want := map[string]string{
				"grant_type": "client_credentials", "client_id": testClientID,
				"client_secret": testClientSecret, "audience": "http://" + r.Host + "/api/v2/",
			}
			for k, v := range want {
				if got := r.PostForm.Get(k); got != v {
					t.Errorf("token form %s = %q, want %q", k, got, v)
				}
			}
			w.WriteHeader(f.tokenStatus)
			_, _ = w.Write([]byte(`{"access_token":"mgmt-token","token_type":"Bearer"}`))
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.EscapedPath(), "/api/v2/users/"):
			f.deleted = strings.TrimPrefix(r.URL.EscapedPath(), "/api/v2/users/")
			f.auth = r.Header.Get("Authorization")
			w.WriteHeader(f.deleteStatus)
		default:
			t.Errorf("unexpected call %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusTeapot)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestNewAuth0ManagementUsesTheTenantDomain: the address, and so the
// audience (base URL + /api/v2/, checked by fakeAuth0), come from the domain
// given, the tenant's (config AUTH0_MGMT_DOMAIN), never the custom domain
// that issues the tokens.
func TestNewAuth0ManagementUsesTheTenantDomain(t *testing.T) {
	m := NewAuth0Management("tenant.ca.auth0.com", testClientID, testClientSecret, clock.Real{})
	if m.baseURL != "https://tenant.ca.auth0.com" {
		t.Fatalf("baseURL = %q, want https://tenant.ca.auth0.com", m.baseURL)
	}
}

func TestDeleteUser(t *testing.T) {
	tests := []struct {
		name         string
		tokenStatus  int
		deleteStatus int
		wantErr      bool
		// wantDeleteErr: the error is a *DeleteError (Auth0 answered the
		// deletion), final or not.
		wantDeleteErr bool
		wantFinal     bool
	}{
		{name: "deleted", tokenStatus: http.StatusOK, deleteStatus: http.StatusNoContent},
		{name: "unknown at Auth0: already deleted", tokenStatus: http.StatusOK, deleteStatus: http.StatusNotFound},
		{name: "deletion refused", tokenStatus: http.StatusOK, deleteStatus: http.StatusBadRequest, wantErr: true, wantDeleteErr: true, wantFinal: true},
		{name: "permission taken away", tokenStatus: http.StatusOK, deleteStatus: http.StatusForbidden, wantErr: true, wantDeleteErr: true},
		{name: "deletion failure", tokenStatus: http.StatusOK, deleteStatus: http.StatusServiceUnavailable, wantErr: true, wantDeleteErr: true},
		{name: "token refused", tokenStatus: http.StatusUnauthorized, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := &fakeAuth0{tokenStatus: tt.tokenStatus, deleteStatus: tt.deleteStatus}
			srv := fake.serve(t)
			err := newManagement(srv.URL, testClientID, testClientSecret, clock.Real{}).DeleteUser(t.Context(), "email|65f0c2a1")
			if (err != nil) != tt.wantErr {
				t.Fatalf("DeleteUser() error = %v, want error %v", err, tt.wantErr)
			}
			if err != nil && strings.Contains(err.Error(), testClientSecret) {
				t.Fatalf("error leaks the client secret: %v", err)
			}
			var deleteErr *DeleteError
			if errors.As(err, &deleteErr) != tt.wantDeleteErr {
				t.Fatalf("DeleteUser() error = %v, want a DeleteError %v", err, tt.wantDeleteErr)
			}
			if deleteErr != nil && (deleteErr.Status != tt.deleteStatus || deleteErr.Final() != tt.wantFinal) {
				t.Fatalf("DeleteError = %+v (final %v), want status %d, final %v", deleteErr, deleteErr.Final(), tt.deleteStatus, tt.wantFinal)
			}
			if tt.tokenStatus != http.StatusOK {
				if fake.deleted != "" {
					t.Fatal("user deleted without a token")
				}
				return
			}
			// The subject is escaped in the path: "|" would otherwise be sent raw.
			if fake.deleted != "email%7C65f0c2a1" || fake.auth != "Bearer mgmt-token" {
				t.Fatalf("deleted %q with %q, want the escaped subject and the token", fake.deleted, fake.auth)
			}
		})
	}
}

func TestDeleteErrorFinal(t *testing.T) {
	tests := []struct {
		status    int
		wantFinal bool
		wantCode  string
	}{
		{status: http.StatusBadRequest, wantFinal: true, wantCode: "auth0_status_400"},
		{status: http.StatusUnprocessableEntity, wantFinal: true, wantCode: "auth0_status_422"},
		// The token or the permission taken away: every deletion fails,
		// the run must fail too.
		{status: http.StatusUnauthorized, wantCode: "auth0_status_401"},
		{status: http.StatusForbidden, wantCode: "auth0_status_403"},
		{status: http.StatusRequestTimeout, wantCode: "auth0_status_408"},
		{status: http.StatusTooManyRequests, wantCode: "auth0_status_429"},
		{status: http.StatusInternalServerError, wantCode: "auth0_status_500"},
		{status: http.StatusServiceUnavailable, wantCode: "auth0_status_503"},
		// A 3xx (a redirect, never followed) is not a refusal: replayed.
		{status: http.StatusTemporaryRedirect, wantCode: "auth0_status_307"},
	}
	for _, tt := range tests {
		t.Run(http.StatusText(tt.status), func(t *testing.T) {
			e := &DeleteError{Status: tt.status}
			if e.Final() != tt.wantFinal || e.Code() != tt.wantCode {
				t.Fatalf("status %d: final %v, code %q, want %v, %q", tt.status, e.Final(), e.Code(), tt.wantFinal, tt.wantCode)
			}
		})
	}
}

func TestDeleteUserUnreachable(t *testing.T) {
	// The token works, then the deletion's connection breaks: the error must
	// not carry the URL, which holds the subject.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth/token" {
			_, _ = w.Write([]byte(`{"access_token":"mgmt-token"}`))
			return
		}
		conn, _, err := http.NewResponseController(w).Hijack()
		if err == nil {
			_ = conn.Close()
		}
	}))
	t.Cleanup(srv.Close)
	err := newManagement(srv.URL, testClientID, testClientSecret, clock.Real{}).DeleteUser(t.Context(), "email|65f0c2a1")
	if err == nil || strings.Contains(err.Error(), "65f0c2a1") || strings.Contains(err.Error(), testClientSecret) {
		t.Fatalf("DeleteUser() error = %v, want an error without the subject or the secret", err)
	}
}

func TestDeleteUserNeverFollowsARedirect(t *testing.T) {
	var elsewhere bool
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { elsewhere = true }))
	t.Cleanup(other.Close)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// A 307 would resend the form, client secret included.
		http.Redirect(w, r, other.URL+"/oauth/token", http.StatusTemporaryRedirect)
	}))
	t.Cleanup(srv.Close)
	if err := newManagement(srv.URL, testClientID, testClientSecret, clock.Real{}).DeleteUser(t.Context(), "email|1"); err == nil {
		t.Fatal("DeleteUser() error = nil, want the redirect refused")
	}
	if elsewhere {
		t.Fatal("the redirect was followed: the secret left for another host")
	}
}

func TestDeleteUserHonoursTheContext(t *testing.T) {
	block := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-block }))
	t.Cleanup(func() { close(block); srv.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if err := newManagement(srv.URL, testClientID, testClientSecret, clock.Real{}).DeleteUser(ctx, "email|1"); err == nil {
		t.Fatal("DeleteUser() error = nil, want the deadline")
	}
}

// TestDeleteUserWaitsForTheTokenWithinItsContext: Auth0 does not answer the
// token of a first call, without a deadline; the calls made meanwhile give up
// at theirs instead of waiting for it.
func TestDeleteUserWaitsForTheTokenWithinItsContext(t *testing.T) {
	asked, block := make(chan struct{}, 1), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		asked <- struct{}{}
		<-block
	}))
	t.Cleanup(srv.Close)
	m := newManagement(srv.URL, testClientID, testClientSecret, clock.Real{})
	var calls sync.WaitGroup
	calls.Go(func() { _ = m.DeleteUser(t.Context(), "email|1") })
	defer calls.Wait()
	defer close(block)
	<-asked

	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	failures := make(chan error, 3)
	for range cap(failures) {
		calls.Go(func() { failures <- m.DeleteUser(ctx, "email|2") })
	}
	giveUp := time.After(5 * time.Second)
	for range cap(failures) {
		select {
		case err := <-failures:
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("DeleteUser() = %v, want the deadline", err)
			}
		case <-giveUp:
			t.Fatal("a call waits for the token beyond its deadline")
		}
	}
}

// TestDeleteUserSharesTheTokenAskedFor: deletions made at the same time ask
// for one token.
func TestDeleteUserSharesTheTokenAskedFor(t *testing.T) {
	var tokens atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth/token" {
			tokens.Add(1)
			_, _ = w.Write([]byte(`{"access_token":"token","expires_in":3600}`))
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(srv.Close)
	m := newManagement(srv.URL, testClientID, testClientSecret, clock.Real{})
	var calls sync.WaitGroup
	for range 5 {
		calls.Go(func() {
			if err := m.DeleteUser(t.Context(), "email|1"); err != nil {
				t.Error(err)
			}
		})
	}
	calls.Wait()
	if got := tokens.Load(); got != 1 {
		t.Fatalf("%d tokens for 5 deletions at the same time, want 1", got)
	}
}

// tokenCounter is an Auth0 that counts the tokens it gives (tokenN, valid
// for an hour) and answers the deletions from deleteStatuses, in turn, the
// last one then always.
type tokenCounter struct {
	tokens         int
	deleteStatuses []int
	deletions      int
	auths          []string
}

func (f *tokenCounter) serve(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth/token" {
			f.tokens++
			_, _ = w.Write([]byte(`{"access_token":"token` + strconv.Itoa(f.tokens) + `","expires_in":3600}`))
			return
		}
		f.auths = append(f.auths, r.Header.Get("Authorization"))
		w.WriteHeader(f.deleteStatuses[min(f.deletions, len(f.deleteStatuses)-1)])
		f.deletions++
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestDeleteUserReusesTheToken: the deletions made while a token is valid
// share it; one made after its expiry, a minute of margin included, gets a
// new one.
func TestDeleteUserReusesTheToken(t *testing.T) {
	fake := &tokenCounter{deleteStatuses: []int{http.StatusNoContent}}
	clk := clock.NewFake(time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC))
	m := newManagement(fake.serve(t).URL, testClientID, testClientSecret, clk)
	for range 3 {
		if err := m.DeleteUser(t.Context(), "email|1"); err != nil {
			t.Fatal(err)
		}
		clk.Advance(10 * time.Minute)
	}
	if fake.tokens != 1 {
		t.Fatalf("%d tokens for 3 deletions within an hour, want 1", fake.tokens)
	}
	clk.Advance(29 * time.Minute) // 59 minutes: within the margin of its expiry
	if err := m.DeleteUser(t.Context(), "email|1"); err != nil {
		t.Fatal(err)
	}
	if fake.tokens != 2 || fake.auths[3] != "Bearer token2" {
		t.Fatalf("%d tokens, last deletion with %q; want a new token near the expiry", fake.tokens, fake.auths[3])
	}
}

// TestDeleteUserRenewsARefusedToken: a token kept but refused (revoked,
// keys rotated, without the permission) is renewed once; one refused when
// new is a DeleteError, never asked again (TestDeleteUserKeepsNoRefusedNewToken).
func TestDeleteUserRenewsARefusedToken(t *testing.T) {
	tests := []struct {
		name           string
		deleteStatuses []int
		wantStatus     int
		wantTokens     int
	}{
		{name: "renewed, then accepted", deleteStatuses: []int{http.StatusNoContent, http.StatusUnauthorized, http.StatusNoContent}, wantTokens: 2},
		{name: "new token refused", deleteStatuses: []int{http.StatusNoContent, http.StatusUnauthorized}, wantStatus: http.StatusUnauthorized, wantTokens: 2},
		{name: "permission given back", deleteStatuses: []int{http.StatusNoContent, http.StatusForbidden, http.StatusNoContent}, wantTokens: 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := &tokenCounter{deleteStatuses: tt.deleteStatuses}
			m := newManagement(fake.serve(t).URL, testClientID, testClientSecret, clock.NewFake(time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)))
			if err := m.DeleteUser(t.Context(), "email|1"); err != nil {
				t.Fatal(err)
			}
			err := m.DeleteUser(t.Context(), "email|2")
			var deleteErr *DeleteError
			if tt.wantStatus == 0 && err != nil || tt.wantStatus != 0 && (!errors.As(err, &deleteErr) || deleteErr.Status != tt.wantStatus) {
				t.Fatalf("DeleteUser() = %v, want status %d", err, tt.wantStatus)
			}
			if fake.tokens != tt.wantTokens {
				t.Fatalf("%d tokens, want %d", fake.tokens, tt.wantTokens)
			}
		})
	}
}

// TestDeleteUserKeepsNoRefusedNewToken: a new token refused is not renewed
// in a loop: one token, a DeleteError.
func TestDeleteUserKeepsNoRefusedNewToken(t *testing.T) {
	fake := &tokenCounter{deleteStatuses: []int{http.StatusUnauthorized}}
	m := newManagement(fake.serve(t).URL, testClientID, testClientSecret, clock.NewFake(time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)))
	var deleteErr *DeleteError
	if err := m.DeleteUser(t.Context(), "email|1"); !errors.As(err, &deleteErr) || deleteErr.Status != http.StatusUnauthorized || fake.tokens != 1 {
		t.Fatalf("DeleteUser() = %v with %d tokens, want a 401 DeleteError and one token", err, fake.tokens)
	}
}
