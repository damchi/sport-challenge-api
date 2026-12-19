package httpx

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/gin-gonic/gin"

	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
)

// itemsContract has one operation, GET /items?limit= (1 to 10).
const itemsContract = `
openapi: 3.0.3
info: {title: test, version: "1"}
paths:
  /items:
    get:
      parameters:
        - {name: limit, in: query, schema: {type: integer, minimum: 1, maximum: 10}}
      responses:
        "204": {description: ok}
`

// usersContract has one operation, POST /users/{id} with a body whose
// user_id is a uuid.
const usersContract = `
openapi: 3.0.3
info: {title: test, version: "1"}
paths:
  /users/{id}:
    post:
      parameters:
        - {name: id, in: path, required: true, schema: {type: string, format: uuid}}
      requestBody:
        required: true
        content:
          application/json:
            schema:
              type: object
              properties: {user_id: {type: string, format: uuid}}
      responses:
        "204": {description: ok}
`

// TestRequestValidatorUUID: a uuid in its canonical form only, in the path
// as in the body; any other answers validation_failed with its field.
func TestRequestValidatorUUID(t *testing.T) {
	doc, err := openapi3.NewLoader().LoadFromData([]byte(usersContract))
	if err != nil {
		t.Fatal(err)
	}
	const valid = "8a1f2b3c-4d5e-4f60-8a71-92b3c4d5e6f7"
	tests := []struct {
		name       string
		id, userID string
		wantFields string
	}{
		{name: "valid", id: valid, userID: valid},
		{name: "upper case", id: strings.ToUpper(valid), userID: strings.ToUpper(valid)},
		{name: "body, not a uuid", id: valid, userID: "x", wantFields: "user_id"},
		{name: "body, empty", id: valid, userID: "", wantFields: "user_id"},
		{name: "body, without dashes", id: valid, userID: strings.ReplaceAll(valid, "-", ""), wantFields: "user_id"},
		{name: "body, in braces", id: valid, userID: "{" + valid + "}", wantFields: "user_id"},
		{name: "body, as a urn", id: valid, userID: "urn:uuid:" + valid, wantFields: "user_id"},
		{name: "body, then a new line", id: valid, userID: valid + `\n`, wantFields: "user_id"},
		{name: "path, not a uuid", id: "x", userID: valid, wantFields: "id"},
		{name: "path, without dashes", id: strings.ReplaceAll(valid, "-", ""), userID: valid, wantFields: "id"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			validate, err := RequestValidator(doc, discard(), nil)
			if err != nil {
				t.Fatal(err)
			}
			router := gin.New()
			router.POST("/users/:id", validate, func(c *gin.Context) { c.Status(http.StatusNoContent) })
			req := httptest.NewRequest(http.MethodPost, "/users/"+tt.id, strings.NewReader(`{"user_id": "`+tt.userID+`"}`))
			req.Header.Set("Content-Type", "application/json")
			rec := serve(router, req)
			if tt.wantFields == "" {
				if rec.Code != http.StatusNoContent {
					t.Fatalf("got %d %s, want 204", rec.Code, rec.Body)
				}
				return
			}
			got := decodeError(t, rec)
			if rec.Code != http.StatusBadRequest || got.Code != apperr.CodeValidationFailed || got.Params["fields"] != tt.wantFields {
				t.Fatalf("got %d %s fields %q, want 400 validation_failed fields %q", rec.Code, got.Code, got.Params["fields"], tt.wantFields)
			}
			if tt.userID != "" && tt.userID != valid && strings.Contains(rec.Body.String(), tt.userID) {
				t.Fatalf("response echoes the value: %s", rec.Body)
			}
		})
	}
}

// notesContract has two operations with a body {"note": "..."}: POST /notes,
// bounded by maxRequestBody, and POST /long-notes, by its x-max-body-bytes.
const notesContract = `
openapi: 3.0.3
info: {title: test, version: "1"}
paths:
  /notes:
    post:
      requestBody: {required: true, content: {application/json: {schema: {type: object, properties: {note: {type: string}}}}}}
      responses: {"204": {description: ok}}
  /long-notes:
    post:
      x-max-body-bytes: 131072
      requestBody: {required: true, content: {application/json: {schema: {type: object, properties: {note: {type: string}}}}}}
      responses: {"204": {description: ok}}
`

// countingReader counts the bytes read from it.
type countingReader struct {
	reader io.Reader
	read   int
}

func (r *countingReader) Read(buffer []byte) (int, error) {
	count, err := r.reader.Read(buffer)
	r.read += count
	return count, err
}

// TestRequestValidatorBodyLimit: a body is bounded by the x-max-body-bytes of
// its operation, else by maxRequestBody; one over it answers 400
// validation_failed, read no further than its limit.
func TestRequestValidatorBodyLimit(t *testing.T) {
	doc, err := openapi3.NewLoader().LoadFromData([]byte(notesContract))
	if err != nil {
		t.Fatal(err)
	}
	validate, err := RequestValidator(doc, discard(), nil)
	if err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	for _, path := range []string{"/notes", "/long-notes"} {
		router.POST(path, validate, func(c *gin.Context) { c.Status(http.StatusNoContent) })
	}
	const envelope = len(`{"note": ""}`)
	for _, tt := range []struct {
		name     string
		path     string
		size     int
		wantCode int
	}{
		{"default limit, at it", "/notes", maxRequestBody, http.StatusNoContent},
		{"default limit, a byte over", "/notes", maxRequestBody + 1, http.StatusBadRequest},
		{"its own limit, above the default", "/long-notes", 131072, http.StatusNoContent},
		{"its own limit, a byte over", "/long-notes", 131072 + 1, http.StatusBadRequest},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// Twice the size: a body refused is not read to its end.
			body := &countingReader{reader: strings.NewReader(`{"note": "` + strings.Repeat("a", 2*tt.size-envelope) + `"}`)}
			if tt.wantCode == http.StatusNoContent {
				body.reader = strings.NewReader(`{"note": "` + strings.Repeat("a", tt.size-envelope) + `"}`)
			}
			req := httptest.NewRequest(http.MethodPost, tt.path, body)
			req.Header.Set("Content-Type", "application/json")
			rec := serve(router, req)
			if rec.Code != tt.wantCode {
				t.Fatalf("got %d %s, want %d", rec.Code, rec.Body, tt.wantCode)
			}
			if tt.wantCode == http.StatusBadRequest {
				if got := decodeError(t, rec); got.Code != apperr.CodeValidationFailed {
					t.Errorf("code %s, want validation_failed", got.Code)
				}
				if body.read > tt.size+1 {
					t.Errorf("read %d bytes of %d, want at most the limit and a byte, %d", body.read, 2*tt.size, tt.size+1)
				}
			}
		})
	}
}

// TestRequestValidatorBodyLimitChecked: a bound of the contract that is not
// whole bytes from maxRequestBody to maxBodyLimit stops the start.
func TestRequestValidatorBodyLimitChecked(t *testing.T) {
	for _, value := range []string{`"262144"`, "1024", "131072.5", "1e20"} {
		doc, err := openapi3.NewLoader().LoadFromData([]byte(strings.Replace(notesContract, "131072", value, 1)))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := RequestValidator(doc, discard(), nil); err == nil {
			t.Errorf("x-max-body-bytes %s: no error, want one", value)
		}
	}
}

// TestRequestValidatorGate: an invalid request answers its validation error,
// with its fields, unless the gate refuses it first; then nothing about what
// was invalid is sent back. A valid request is never stopped by the gate.
func TestRequestValidatorGate(t *testing.T) {
	doc, err := openapi3.NewLoader().LoadFromData([]byte(itemsContract))
	if err != nil {
		t.Fatal(err)
	}
	if err := doc.Validate(context.Background()); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name       string
		gate       Gate
		target     string
		wantStatus int
		wantCode   apperr.Code
		wantFields string
	}{
		{name: "invalid, no gate", target: "/items?limit=0", wantStatus: http.StatusBadRequest, wantCode: apperr.CodeValidationFailed, wantFields: "limit"},
		{name: "invalid, gate lets through", gate: passingGate, target: "/items?limit=0", wantStatus: http.StatusBadRequest, wantCode: apperr.CodeValidationFailed, wantFields: "limit"},
		{name: "invalid, gate refuses", gate: hidingGate, target: "/items?limit=0", wantStatus: http.StatusNotFound, wantCode: apperr.CodeNotFound},
		{name: "valid, gate refuses", gate: hidingGate, target: "/items?limit=5", wantStatus: http.StatusNoContent},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			validate, err := RequestValidator(doc, discard(), tt.gate)
			if err != nil {
				t.Fatal(err)
			}
			r := gin.New()
			r.GET("/items", validate, func(c *gin.Context) { c.Status(http.StatusNoContent) })
			rec := serve(r, httptest.NewRequest(http.MethodGet, tt.target, nil))

			if rec.Code != tt.wantStatus {
				t.Fatalf("got %d %s, want %d", rec.Code, rec.Body, tt.wantStatus)
			}
			if tt.wantCode == "" {
				return
			}
			got := decodeError(t, rec)
			if got.Code != tt.wantCode || got.Params["fields"] != tt.wantFields {
				t.Fatalf("got %s fields %q, want %s fields %q", got.Code, got.Params["fields"], tt.wantCode, tt.wantFields)
			}
			if tt.wantFields == "" && strings.Contains(rec.Body.String(), "limit") {
				t.Fatalf("response names the invalid field: %s", rec.Body)
			}
		})
	}
}

// schemaError returns the schema of the value at path and the error
// kin-openapi gives for it. A "*" segment is a free-form key of a map
// (additionalProperties), "0" an array index.
func schemaError(t *testing.T, path ...string) (*openapi3.Schema, error) {
	t.Helper()
	schema := openapi3.NewStringSchema()
	value := any(42)
	for i := len(path) - 1; i >= 0; i-- {
		switch path[i] {
		case "0":
			schema = openapi3.NewArraySchema().WithItems(schema)
			value = []any{value}
		case "*":
			schema = openapi3.NewObjectSchema().WithAdditionalProperties(schema)
			value = map[string]any{"<chosen by the client>": value}
		default:
			schema = openapi3.NewObjectSchema().WithProperty(path[i], schema)
			value = map[string]any{path[i]: value}
		}
	}
	err := schema.VisitJSON(value, openapi3.MultiErrors())
	if err == nil {
		t.Fatalf("no error for %v", path)
	}
	return schema, err
}

func TestFieldsOf(t *testing.T) {
	pseudo, pseudoErr := schemaError(t, "pseudo")
	nested, nestedErr := schemaError(t, "items", "0", "distance")
	labels, labelsErr := schemaError(t, "labels", "*")
	deep, deepErr := schemaError(t, "params", "*", "value")
	tests := []struct {
		name string
		err  error
		body *openapi3.Schema
		want []string
	}{
		{name: "top-level property", err: pseudoErr, body: pseudo, want: []string{"pseudo"}},
		{name: "nested property", err: nestedErr, body: nested, want: []string{"items.0.distance"}},
		{name: "free-form key: stops at the map", err: labelsErr, body: labels, want: []string{"labels"}},
		{name: "free-form key in the middle", err: deepErr, body: deep, want: []string{"params"}},
		{name: "no body schema: nothing", err: pseudoErr, body: nil, want: nil},
		{
			name: "several, sorted and once each",
			err:  openapi3.MultiError{pseudoErr, labelsErr, pseudoErr},
			body: openapi3.NewObjectSchema().WithProperty("pseudo", openapi3.NewStringSchema()).WithProperty("labels", openapi3.NewObjectSchema().WithAdditionalProperties(openapi3.NewStringSchema())),
			want: []string{"labels", "pseudo"},
		},
		{
			name: "parameter with several broken bounds",
			err:  openapi3.MultiError{&openapi3filter.RequestError{Parameter: &openapi3.Parameter{Name: "limit", In: "query"}, Err: openapi3.MultiError{pseudoErr}}},
			body: pseudo,
			want: []string{"limit"},
		},
		{
			name: "body error wrapped in a request error",
			err:  &openapi3filter.RequestError{Err: openapi3.MultiError{pseudoErr}},
			body: pseudo,
			want: []string{"pseudo"},
		},
		{
			name: "parameter",
			err:  &openapi3filter.RequestError{Parameter: &openapi3.Parameter{Name: "cursor", In: "query"}, Err: errors.New("invalid")},
			want: []string{"cursor"},
		},
		{name: "root of the body (not JSON, unknown field)", err: openapi3.NewObjectSchema().VisitJSON("text"), body: pseudo, want: nil},
		{name: "other error", err: errors.New("http: request body too large"), want: nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := fieldsOf(tt.err, tt.body); !slices.Equal(got, tt.want) {
				t.Fatalf("fieldsOf() = %q, want %q", got, tt.want)
			}
		})
	}
}
