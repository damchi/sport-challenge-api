package exercise

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/damchi/sport-challenge-api/internal/api"
	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/platform/auth"
)

// cacheControl lets clients reuse the catalogue for 5 minutes. Private: the
// request is authenticated, so shared caches must not keep the response.
const cacheControl = "private, max-age=300"

// Handler implements the /exercises and /me/exercises operations of the API
// contract.
type Handler struct {
	service *Service
}

// NewHandler returns a Handler on service.
func NewHandler(service *Service) *Handler {
	return &Handler{service: service}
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

// ListMyExercises answers the exercises of the authenticated user.
func (h *Handler) ListMyExercises(ctx context.Context, _ api.ListMyExercisesRequestObject) (api.ListMyExercisesResponseObject, error) {
	actorID, ok := auth.UserID(ctx)
	if !ok {
		return nil, apperr.New(apperr.CodeUnauthenticated, nil)
	}
	exercises, err := h.service.List(ctx, actorID)
	if err != nil {
		return nil, err
	}
	list := api.MyExerciseList{Exercises: make([]api.MyExercise, 0, len(exercises))}
	for _, exercise := range exercises {
		out, err := toAPI(exercise)
		if err != nil {
			return nil, err
		}
		list.Exercises = append(list.Exercises, out)
	}
	return api.ListMyExercises200JSONResponse(list), nil
}

// CreateMyExercise adds an exercise to the list of the authenticated user.
// The contract requires the body: the validator refuses a request without
// one before this handler runs.
func (h *Handler) CreateMyExercise(ctx context.Context, req api.CreateMyExerciseRequestObject) (api.CreateMyExerciseResponseObject, error) {
	actorID, ok := auth.UserID(ctx)
	if !ok {
		return nil, apperr.New(apperr.CodeUnauthenticated, nil)
	}
	body := req.Body
	created, err := h.service.Create(ctx, actorID, Draft{
		Name:        body.Name,
		Unit:        Unit(body.Unit),
		TakesLoad:   body.TakesLoad != nil && *body.TakesLoad,
		TakesHeight: body.TakesHeight != nil && *body.TakesHeight,
	})
	if err != nil {
		return nil, err
	}
	out, err := toAPI(created)
	if err != nil {
		return nil, err
	}
	return api.CreateMyExercise201JSONResponse(out), nil
}

// toAPI gives exercise in the form of the contract.
func toAPI(exercise CreatorExercise) (api.MyExercise, error) {
	id, err := uuid.Parse(exercise.ID)
	if err != nil {
		return api.MyExercise{}, fmt.Errorf("exercise id %q: %w", exercise.ID, err)
	}
	return api.MyExercise{
		Id:          id,
		Name:        exercise.Name,
		Unit:        api.ExerciseUnit(exercise.Unit),
		TakesLoad:   exercise.TakesLoad,
		TakesHeight: exercise.TakesHeight,
		CreatedAt:   exercise.CreatedAt,
	}, nil
}
