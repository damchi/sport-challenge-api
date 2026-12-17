package exercise

import (
	"context"

	"github.com/damchi/sport-challenge-api/internal/api"
)

// cacheControl lets clients reuse the catalogue for 5 minutes. Private: the
// request is authenticated, so shared caches must not keep the response.
const cacheControl = "private, max-age=300"

// Handler implements the /exercises operations of the API contract.
type Handler struct{}

// NewHandler returns a Handler.
func NewHandler() *Handler {
	return &Handler{}
}

// GetExercises answers the base catalogue.
func (*Handler) GetExercises(context.Context, api.GetExercisesRequestObject) (api.GetExercisesResponseObject, error) {
	catalogue := Catalogue()
	list := api.ExerciseList{Exercises: make([]api.Exercise, 0, len(catalogue))}
	for _, exercise := range catalogue {
		units := make([]api.ExerciseUnit, 0, len(exercise.Units))
		for _, unit := range exercise.Units {
			units = append(units, api.ExerciseUnit(unit))
		}
		list.Exercises = append(list.Exercises, api.Exercise{
			Code:        exercise.Code,
			Units:       units,
			TakesLoad:   exercise.TakesLoad,
			TakesHeight: exercise.TakesHeight,
		})
	}
	return api.GetExercises200JSONResponse{
		Body:    list,
		Headers: api.GetExercises200ResponseHeaders{CacheControl: cacheControl},
	}, nil
}
