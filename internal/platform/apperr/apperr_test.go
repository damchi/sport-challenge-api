package apperr

import (
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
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
		{CodeWODDayTaken, http.StatusConflict},
		{CodeWODNotFound, http.StatusNotFound},
		{CodeScoresNotAllowed, http.StatusUnprocessableEntity},
		{CodeWODPartUnavailable, http.StatusUnprocessableEntity},
		{CodeWODOtherWeek, http.StatusUnprocessableEntity},
		{CodeWODAlreadyEntered, http.StatusUnprocessableEntity},
		{CodeWODDayAlreadyEntered, http.StatusUnprocessableEntity},
		{CodeAlreadyParticipant, http.StatusConflict},
		{CodeParticipationAbandoned, http.StatusUnprocessableEntity},
		{CodeValidationFailed, http.StatusBadRequest},
		{CodeCursorInvalid, http.StatusBadRequest},
		{CodeBusy, http.StatusServiceUnavailable},
		{CodeRateLimited, http.StatusTooManyRequests},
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

// TestEveryContractCodeIsDefined: each code of the ErrorCode enum of the
// contract has its definition, so that none falls back to internal_error.
func TestEveryContractCodeIsDefined(t *testing.T) {
	doc, err := openapi3.NewLoader().LoadFromFile("../../../api/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	schema, ok := doc.Components.Schemas["ErrorCode"]
	if !ok || schema.Value == nil || len(schema.Value.Enum) == 0 {
		t.Fatal("no ErrorCode enum in the contract")
	}
	for _, value := range schema.Value.Enum {
		code, ok := value.(string)
		if !ok {
			t.Fatalf("code %v of the contract is not a string", value)
		}
		if definition, ok := definitionOf(Code(code)); !ok || definition.status == 0 || definition.message == "" {
			t.Errorf("code %q of the contract has no definition", code)
		}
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
	cause := errors.New("connection refused")
	tests := []struct {
		name        string
		cause       error
		wantMessage string
	}{
		{name: "without a cause", wantMessage: `internal_error: unknown error code "no_such_code"`},
		{name: "with a cause", cause: cause, wantMessage: `internal_error: unknown error code "no_such_code": connection refused`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := New("no_such_code", tt.cause)
			if e.Code != CodeInternal || e.Status != http.StatusInternalServerError || e.Error() != tt.wantMessage {
				t.Fatalf("New(unknown) = %+v (%q), want internal_error %q", e, e.Error(), tt.wantMessage)
			}
			if tt.cause != nil && !errors.Is(e, tt.cause) {
				t.Fatal("the cause is not chained")
			}
		})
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
