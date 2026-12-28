package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/damchi/sport-challenge-api/internal/platform/clock"
)

// managementHTTPTimeout bounds each call to the Auth0 Management API.
const managementHTTPTimeout = 10 * time.Second

// tokenMargin is how long before its expiry a token is renewed, so that it
// never expires on its way.
const tokenMargin = time.Minute

// Auth0Management deletes users at Auth0 through the Management API, as the
// machine to machine application of the tenant (client credentials grant,
// permission delete:users only). The client secret never appears in an
// error or a log.
type Auth0Management struct {
	baseURL      string
	clientID     string
	clientSecret string
	http         *http.Client
	clock        clock.Clock

	// lock, held by who fills it, guards the token kept until expiresAt, its
	// expiry less tokenMargin. A channel, unlike a mutex, is waited for no
	// longer than a context allows.
	lock      chan struct{}
	token     string
	expiresAt time.Time
}

// NewAuth0Management returns the Management API client of the tenant domain
// (host name only).
func NewAuth0Management(domain, clientID, clientSecret string, clk clock.Clock) *Auth0Management {
	return newManagement("https://"+domain, clientID, clientSecret, clk)
}

// newManagement takes the base URL, so that tests can use a local server.
func newManagement(baseURL, clientID, clientSecret string, clk clock.Clock) *Auth0Management {
	return &Auth0Management{
		baseURL:      baseURL,
		clientID:     clientID,
		clientSecret: clientSecret,
		clock:        clk,
		lock:         make(chan struct{}, 1),
		http: &http.Client{
			Timeout: managementHTTPTimeout,
			// Never followed: a redirect would send the client secret (body
			// of a 307) or the token to another host.
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

// DeleteError is the answer of Auth0 to a user deletion that did not
// succeed. It never carries the subject.
type DeleteError struct {
	Status int
}

func (e *DeleteError) Error() string {
	return fmt.Sprintf("auth0 delete user: status %d", e.Status)
}

// Final reports whether Auth0 refused the deletion of this user for good: a
// 4xx other than 404 (a success), 408 and 429 (a timeout, a rate limit),
// and 401 and 403. Replaying it as is cannot succeed (a malformed subject)
// until someone fixes the cause. A 401 or 403 (the token or the permission
// delete:users taken away) refuses every deletion, not this one: it stays
// transient, so that it fails the run and raises the alert of the task.
func (e *DeleteError) Final() bool {
	switch e.Status {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusRequestTimeout, http.StatusTooManyRequests:
		return false
	}
	return e.Status >= 400 && e.Status < 500
}

// Code names the failure with a stable code, kept with the pending deletion.
func (e *DeleteError) Code() string {
	return "auth0_status_" + strconv.Itoa(e.Status)
}

// DeleteUser deletes the Auth0 user of subject (the "sub" of its tokens). A
// user Auth0 no longer knows counts as deleted; any other answer than a
// success gives a *DeleteError. The token is kept until its expiry, so that
// a replay of many deletions (retry-auth0-deletions) asks for one; a token
// kept but refused (401: revoked, keys rotated; 403: taken without the
// permission, given back since) is renewed once.
func (m *Auth0Management) DeleteUser(ctx context.Context, subject string) error {
	kept, err := m.deleteUser(ctx, subject, false)
	var deleteErr *DeleteError
	if kept && errors.As(err, &deleteErr) && (deleteErr.Status == http.StatusUnauthorized || deleteErr.Status == http.StatusForbidden) {
		_, err = m.deleteUser(ctx, subject, true)
	}
	return err
}

// deleteUser is one attempt of DeleteUser, with a new token when renew; kept
// tells whether it used the token kept from an earlier call.
func (m *Auth0Management) deleteUser(ctx context.Context, subject string, renew bool) (kept bool, err error) {
	token, kept, err := m.accessToken(ctx, renew)
	if err != nil {
		return false, fmt.Errorf("auth0 delete user: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, m.baseURL+"/api/v2/users/"+url.PathEscape(subject), nil)
	if err != nil {
		return kept, fmt.Errorf("auth0 delete user: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := m.http.Do(req)
	if err != nil {
		return kept, fmt.Errorf("auth0 delete user: %w", withoutURL(err))
	}
	defer drain(resp)
	switch resp.StatusCode {
	case http.StatusNoContent, http.StatusOK, http.StatusNotFound:
		return kept, nil
	default:
		return kept, &DeleteError{Status: resp.StatusCode}
	}
}

// accessToken returns the token kept, unless renew or it is about to
// expire, and then a new one (requestToken); kept tells which. Calls at the
// same time ask for one token: the others wait for it, until their ctx ends.
func (m *Auth0Management) accessToken(ctx context.Context, renew bool) (token string, kept bool, err error) {
	select {
	case m.lock <- struct{}{}:
		defer func() { <-m.lock }()
	case <-ctx.Done():
		return "", false, fmt.Errorf("wait for the token: %w", ctx.Err())
	}
	now := m.clock.Now()
	if !renew && m.token != "" && now.Before(m.expiresAt) {
		return m.token, true, nil
	}
	token, expiresIn, err := m.requestToken(ctx)
	if err != nil {
		return "", false, err
	}
	m.token, m.expiresAt = token, now.Add(expiresIn-tokenMargin)
	return token, false, nil
}

// requestToken asks for an access token of the Management API (client
// credentials) and how long it is valid.
func (m *Auth0Management) requestToken(ctx context.Context) (string, time.Duration, error) {
	form := url.Values{
		"grant_type":    {"client_credentials"},
		"client_id":     {m.clientID},
		"client_secret": {m.clientSecret},
		"audience":      {m.baseURL + "/api/v2/"},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.baseURL+"/oauth/token", strings.NewReader(form.Encode()))
	if err != nil {
		return "", 0, fmt.Errorf("token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := m.http.Do(req)
	if err != nil {
		// *url.Error names the URL only: the secret is in the body.
		return "", 0, fmt.Errorf("token request: %w", err)
	}
	defer drain(resp)
	if resp.StatusCode != http.StatusOK {
		return "", 0, fmt.Errorf("token request: status %d", resp.StatusCode)
	}
	var body struct {
		AccessToken string `json:"access_token"`
		// ExpiresIn is in seconds; without it, the token is not kept.
		ExpiresIn int `json:"expires_in"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&body); err != nil {
		return "", 0, fmt.Errorf("token response: %w", err)
	}
	if body.AccessToken == "" {
		return "", 0, errors.New("token response: no access token")
	}
	return body.AccessToken, time.Duration(body.ExpiresIn) * time.Second, nil
}

// withoutURL drops the URL from an error of http.Client.Do: the URL of a
// user carries its subject, which never goes to a log.
func withoutURL(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return urlErr.Err
	}
	return err
}

// drain reads what is left of a response body, bounded, and closes it, so
// the connection can be reused.
func drain(resp *http.Response) {
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	_ = resp.Body.Close()
}
