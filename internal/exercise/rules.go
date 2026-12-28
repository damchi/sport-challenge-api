package exercise

import (
	"strings"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/platform/textx"
)

// Bounds of an exercise a user creates (README §2.5).
const (
	minName = 2
	maxName = 60
	// maxExercises is the number of exercises a user may create.
	maxExercises = 200
)

// Draft is an exercise as a user writes it.
type Draft struct {
	Name        string
	Unit        Unit
	TakesLoad   bool
	TakesHeight bool
}

// CleanName returns name with its surrounding spaces removed, its inner runs
// of spaces made one and its accents composed (NFC: two names that look the
// same are the same), and whether it is a valid name of a created
// exercise: 2 to 60 characters once cleaned, 2 of them visible
// (textx.VisibleLen), without a hidden character (textx). A WOD keeps the
// name of such an exercise under the same rule (module wod).
func CleanName(name string) (string, bool) {
	// Checked before cleaning, which would remove a line break.
	hidden := textx.HasHidden(name, "")
	cleaned := norm.NFC.String(strings.Join(strings.Fields(name), " "))
	return cleaned, !hidden && textx.VisibleLen(cleaned) >= minName && utf8.RuneCountInString(cleaned) <= maxName
}

// validateDraft returns draft with its name cleaned (surrounding spaces
// removed, inner runs of spaces made one), or validation_failed listing the
// invalid fields: a name of 2 to 60 characters once cleaned, 2 of them
// visible (textx.VisibleLen), without a hidden character (textx); a known
// unit; a load or a height, never both. The name is shown as plain text,
// never interpreted.
func validateDraft(draft Draft) (Draft, error) {
	var fields []string
	name, ok := CleanName(draft.Name)
	if !ok {
		fields = append(fields, "name")
	}
	draft.Name = name
	switch draft.Unit {
	case Reps, Meters, Calories:
	default:
		fields = append(fields, "unit")
	}
	if draft.TakesLoad && draft.TakesHeight {
		fields = append(fields, "takes_height")
	}
	if len(fields) > 0 {
		return Draft{}, apperr.InvalidFields(nil, fields...)
	}
	return draft, nil
}
