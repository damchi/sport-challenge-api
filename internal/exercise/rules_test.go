package exercise

import (
	"errors"
	"strings"
	"testing"

	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
)

func TestValidateDraft(t *testing.T) {
	tests := []struct {
		name       string
		draft      Draft
		wantName   string
		wantFields string
	}{
		{name: "valid", draft: Draft{Name: "Sled push", Unit: Meters, TakesLoad: true}, wantName: "Sled push"},
		{name: "cleaned name", draft: Draft{Name: "  Sled   push ", Unit: Meters}, wantName: "Sled push"},
		{name: "2 characters", draft: Draft{Name: "Ab", Unit: Reps}, wantName: "Ab"},
		{name: "60 characters", draft: Draft{Name: strings.Repeat("é", 60), Unit: Calories}, wantName: strings.Repeat("é", 60)},
		{name: "accents composed", draft: Draft{Name: "E\u0301le\u0301vations", Unit: Reps}, wantName: "\u00c9l\u00e9vations"},
		{name: "60 characters once composed", draft: Draft{Name: strings.Repeat("e\u0301", 60), Unit: Reps}, wantName: strings.Repeat("\u00e9", 60)},
		{name: "61 characters once composed", draft: Draft{Name: strings.Repeat("e\u0301", 61), Unit: Reps}, wantFields: "name"},
		{name: "a height", draft: Draft{Name: "Box step-up", Unit: Reps, TakesHeight: true}, wantName: "Box step-up"},
		{name: "empty name", draft: Draft{Unit: Reps}, wantFields: "name"},
		{name: "1 character", draft: Draft{Name: " A ", Unit: Reps}, wantFields: "name"},
		{name: "1 visible character", draft: Draft{Name: "A\u3164", Unit: Reps}, wantFields: "name"},
		{name: "61 characters", draft: Draft{Name: strings.Repeat("a", 61), Unit: Reps}, wantFields: "name"},
		{name: "hidden character", draft: Draft{Name: "Sled\u200bpush", Unit: Reps}, wantFields: "name"},
		{name: "line break", draft: Draft{Name: "Sled\npush", Unit: Reps}, wantFields: "name"},
		{name: "unknown unit", draft: Draft{Name: "Sled push", Unit: "kilograms"}, wantFields: "unit"},
		{name: "a load and a height", draft: Draft{Name: "Weighted box jump", Unit: Reps, TakesLoad: true, TakesHeight: true}, wantFields: "takes_height"},
		{name: "every field", draft: Draft{Unit: "", TakesLoad: true, TakesHeight: true}, wantFields: "name,unit,takes_height"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := validateDraft(tt.draft)
			if tt.wantFields == "" {
				if err != nil || got.Name != tt.wantName {
					t.Fatalf("got %q, %v, want %q", got.Name, err, tt.wantName)
				}
				return
			}
			var appErr *apperr.Error
			if !errors.As(err, &appErr) || appErr.Code != apperr.CodeValidationFailed || appErr.Params[apperr.FieldsParam] != tt.wantFields {
				t.Fatalf("error = %v, want validation_failed on %s", err, tt.wantFields)
			}
		})
	}
}
