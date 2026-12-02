package apperr

import (
	"errors"
	"fmt"
	"net/http"
	"testing"
)

func TestNew(t *testing.T) {
	tests := []struct {
		code       Code
		wantStatus int
	}{
		{CodeUnauthenticated, http.StatusUnauthorized},
		{CodeInvalidToken, http.StatusUnauthorized},
		{CodeTokenExpired, http.StatusUnauthorized},
		{CodeAccountDeleted, http.StatusUnauthorized},
		{CodeAccountBlocked, http.StatusForbidden},
		{CodeProfileIncomplete, http.StatusUnprocessableEntity},
		{CodeNotFound, http.StatusNotFound},
		{CodeChallengeNotFound, http.StatusNotFound},
		{CodeActivityNotFound, http.StatusNotFound},
		{CodeUserNotFound, http.StatusNotFound},
		{CodeInvitationInvalid, http.StatusNotFound},
		{CodeForbidden, http.StatusForbidden},
		{CodeFieldNotEditable, http.StatusUnprocessableEntity},
		{CodeRegistrationClosed, http.StatusUnprocessableEntity},
		{CodeChallengeEnded, http.StatusUnprocessableEntity},
		{CodeCannotExcludeCreator, http.StatusUnprocessableEntity},
		{CodeLastCreator, http.StatusUnprocessableEntity},
		{CodeNoCreator, http.StatusUnprocessableEntity},
		{CodeWODOutsideChallenge, http.StatusUnprocessableEntity},
		{CodeWODSessionSeparated, http.StatusUnprocessableEntity},
		{CodeActivityOverlap, http.StatusUnprocessableEntity},
		{CodeNotActiveParticipant, http.StatusUnprocessableEntity},
		{CodeDistanceRequired, http.StatusUnprocessableEntity},
		{CodeDistanceNotAllowed, http.StatusUnprocessableEntity},
		{CodeElevationNotAllowed, http.StatusUnprocessableEntity},
		{CodeWeekLocked, http.StatusUnprocessableEntity},
		{CodeNotCrossFitChallenge, http.StatusUnprocessableEntity},
		{CodeWODScored, http.StatusUnprocessableEntity},
		{CodeWODPartScored, http.StatusUnprocessableEntity},
		{CodeWODDayTaken, http.StatusConflict},
		{CodeWODNotFound, http.StatusNotFound},
		{CodeScoresNotAllowed, http.StatusUnprocessableEntity},
		{CodeWODPartUnavailable, http.StatusUnprocessableEntity},
		{CodeWODOtherWeek, http.StatusUnprocessableEntity},
		{CodeScoreAlreadyEntered, http.StatusConflict},
		{CodeWODAlreadyEntered, http.StatusUnprocessableEntity},
		{CodeWODDayAlreadyEntered, http.StatusUnprocessableEntity},
		{CodeAlreadyParticipant, http.StatusConflict},
		{CodeParticipationAbandoned, http.StatusUnprocessableEntity},
		{CodeValidationFailed, http.StatusBadRequest},
		{CodeCursorInvalid, http.StatusBadRequest},
		{CodeBusy, http.StatusServiceUnavailable},
		{CodeInternal, http.StatusInternalServerError},
	}
	for _, tt := range tests {
		t.Run(string(tt.code), func(t *testing.T) {
			e := New(tt.code, nil)
			if e.Code != tt.code || e.Status != tt.wantStatus || e.Message == "" {
				t.Fatalf("New(%s) = %+v, want status %d and a message", tt.code, e, tt.wantStatus)
			}
		})
	}
}

func TestInvalidFields(t *testing.T) {
	cause := errors.New("pattern mismatch")
	e := InvalidFields(cause, "language", "pseudo")
	if e.Code != CodeValidationFailed || e.Status != http.StatusBadRequest || e.Params[FieldsParam] != "language,pseudo" || !errors.Is(e, cause) {
		t.Fatalf("InvalidFields() = %+v, want validation_failed with fields language,pseudo", e)
	}
	if e := InvalidFields(cause); e.Params != nil {
		t.Fatalf("InvalidFields() without fields has params %v", e.Params)
	}
}

func TestNewUnknownCodeIsInternal(t *testing.T) {
	e := New("no_such_code", nil)
	if e.Code != CodeInternal || e.Status != http.StatusInternalServerError {
		t.Fatalf("New(unknown) = %+v, want internal_error", e)
	}
}

func TestChaining(t *testing.T) {
	cause := errors.New("signature is invalid")
	err := fmt.Errorf("authenticate: %w", New(CodeInvalidToken, cause))

	if !errors.Is(err, cause) {
		t.Error("errors.Is(err, cause) = false: the cause is not chained")
	}
	if !errors.Is(err, New(CodeInvalidToken, nil)) {
		t.Error("errors.Is(err, invalid_token) = false")
	}
	if errors.Is(err, New(CodeTokenExpired, nil)) {
		t.Error("errors.Is(err, token_expired) = true for an invalid_token error")
	}

	var appErr *Error
	if !errors.As(err, &appErr) {
		t.Fatal("errors.As(err, *Error) = false")
	}
	if appErr.Code != CodeInvalidToken || appErr.Status != http.StatusUnauthorized {
		t.Fatalf("errors.As gave %+v", appErr)
	}
}

func TestErrorKeepsTheCauseOutOfTheClientFields(t *testing.T) {
	e := New(CodeInvalidToken, errors.New("kid \"attacker\" not found"))
	if e.Message != "Invalid access token" {
		t.Fatalf("Message = %q: it must be the fixed fallback text", e.Message)
	}
	if e.Error() != `invalid_token: kid "attacker" not found` {
		t.Fatalf("Error() = %q, want the code and the cause (for logs)", e.Error())
	}
}
