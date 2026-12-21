package wod

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/damchi/sport-challenge-api/internal/api"
	"github.com/damchi/sport-challenge-api/internal/challenge"
	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/platform/auth"
)

// Handler implements the WOD operations of the API contract.
type Handler struct {
	service *Service
}

// NewHandler returns a Handler on service.
func NewHandler(service *Service) *Handler {
	return &Handler{service: service}
}

// CreateWod publishes a WOD in a challenge on behalf of the authenticated
// user. The contract requires the body: the validator refuses a request
// without one before this handler runs.
func (h *Handler) CreateWod(ctx context.Context, req api.CreateWodRequestObject) (api.CreateWodResponseObject, error) {
	actorID, ok := auth.UserID(ctx)
	if !ok {
		return nil, apperr.New(apperr.CodeUnauthenticated, nil)
	}
	w, err := h.service.Create(ctx, actorID, req.ChallengeId.String(), DraftOf(*req.Body))
	if err != nil {
		return nil, err
	}
	out, err := toAPI(w)
	if err != nil {
		return nil, err
	}
	return api.CreateWod201JSONResponse(out), nil
}

// UpdateWod replaces a WOD of a challenge on behalf of the authenticated
// user. The contract requires the body, as for CreateWod.
func (h *Handler) UpdateWod(ctx context.Context, req api.UpdateWodRequestObject) (api.UpdateWodResponseObject, error) {
	actorID, ok := auth.UserID(ctx)
	if !ok {
		return nil, apperr.New(apperr.CodeUnauthenticated, nil)
	}
	updated, err := h.service.Update(ctx, actorID, req.ChallengeId.String(), req.WodId.String(), DraftOf(*req.Body))
	if err != nil {
		return nil, err
	}
	out, err := toAPI(updated)
	if err != nil {
		return nil, err
	}
	return api.UpdateWod200JSONResponse(out), nil
}

// DeleteWod deletes a WOD of a challenge on behalf of the authenticated user.
func (h *Handler) DeleteWod(ctx context.Context, req api.DeleteWodRequestObject) (api.DeleteWodResponseObject, error) {
	actorID, ok := auth.UserID(ctx)
	if !ok {
		return nil, apperr.New(apperr.CodeUnauthenticated, nil)
	}
	if err := h.service.Delete(ctx, actorID, req.ChallengeId.String(), req.WodId.String()); err != nil {
		return nil, err
	}
	return api.DeleteWod204Response{}, nil
}

// ListWods lists the WODs of a challenge the authenticated user sees.
func (h *Handler) ListWods(ctx context.Context, req api.ListWodsRequestObject) (api.ListWodsResponseObject, error) {
	actor, ok := auth.ActorFrom(ctx)
	if !ok {
		return nil, apperr.New(apperr.CodeUnauthenticated, nil)
	}
	wods, err := h.service.List(ctx, actor, req.ChallengeId.String())
	if err != nil {
		return nil, err
	}
	out := api.WODList{Wods: make([]api.WOD, 0, len(wods))}
	for _, w := range wods {
		a, err := toAPI(w)
		if err != nil {
			return nil, err
		}
		out.Wods = append(out.Wods, a)
	}
	return api.ListWods200JSONResponse(out), nil
}

// DraftOf converts the body of a creation or a change to a Draft, not
// validated yet, as a WOD created with its challenge is.
func DraftOf(body api.WODCreate) Draft {
	return Draft(challenge.WODDraftOf(body))
}

// toAPI gives w in the shape of the contract.
func toAPI(w WOD) (api.WOD, error) {
	id, err := uuid.Parse(w.ID)
	if err != nil {
		return api.WOD{}, fmt.Errorf("wod id %q: %w", w.ID, err)
	}
	day, err := time.Parse(time.DateOnly, w.Day)
	if err != nil {
		return api.WOD{}, fmt.Errorf("wod day %q: %w", w.Day, err)
	}
	out := api.WOD{
		Id: id, Day: openapi_types.Date{Time: day}, Title: w.Title, CoachNote: w.CoachNote, Editable: w.Editable, HasCountingResult: w.HasCountingResult,
		Format: api.WODFormat(w.Format), Variant: (*api.WODVariant)(w.Variant), DurationSeconds: w.DurationSeconds, TimeCapSeconds: w.TimeCapSeconds,
		MaxUnit: (*api.WODMaxUnit)(w.MaxUnit), Parts: partsToAPI(w.Parts), StartIntervalSeconds: w.StartIntervalSeconds, Scoring: api.WODScoring(Scoring(w.Format, valueOf(w.Variant), w.StartIntervalSeconds)),
	}
	if out.Scoring == "" {
		return api.WOD{}, fmt.Errorf("wod %s: no way of counting for format %q, variant %q", w.ID, w.Format, valueOf(w.Variant))
	}
	if w.MyResultActivityID != nil {
		activityID, err := uuid.Parse(*w.MyResultActivityID)
		if err != nil {
			return api.WOD{}, fmt.Errorf("wod %s: result activity id %q: %w", w.ID, *w.MyResultActivityID, err)
		}
		out.MyResultActivityId = &activityID
	}
	return out, nil
}

// partsToAPI gives parts in the shape of the contract, [] for none.
func partsToAPI(parts Parts) []api.WODPart {
	out := make([]api.WODPart, len(parts))
	for partIndex, part := range parts {
		out[partIndex].Rounds = part.Rounds
		if part.RepsScheme != nil {
			out[partIndex].RepsScheme = &part.RepsScheme
		}
		out[partIndex].Exercises = make([]api.WODExercise, len(part.Exercises))
		for index, item := range part.Exercises {
			out[partIndex].Exercises[index] = api.WODExercise{
				Code: item.Code, Name: item.Name, Unit: api.ExerciseUnit(item.Unit),
				Quantity: (*api.WODQuantity)(item.Quantity), Load: loadToAPI(item.Load), Height: heightToAPI(item.Height),
			}
			if scaled := item.Scaled; scaled != nil {
				out[partIndex].Exercises[index].Scaled = &api.WODScaledExercise{
					Code: scaled.Code, Name: scaled.Name, Quantity: (*api.WODQuantity)(scaled.Quantity),
					Load: loadToAPI(scaled.Load), Height: heightToAPI(scaled.Height),
				}
			}
		}
	}
	return out
}

// loadToAPI gives a load in the shape of the contract, nil without one.
func loadToAPI(load *Measure) *api.WODLoad {
	if load == nil {
		return nil
	}
	return &api.WODLoad{Men: load.Men, Women: load.Women, Unit: api.WODLoadUnit(load.Unit)}
}

// heightToAPI gives a height in the shape of the contract, nil without one.
func heightToAPI(height *Measure) *api.WODHeight {
	if height == nil {
		return nil
	}
	return &api.WODHeight{Men: height.Men, Women: height.Women, Unit: api.WODHeightUnit(height.Unit)}
}

// valueOf is the value pointer points to, its zero value for nil.
func valueOf[T any](pointer *T) (zero T) {
	if pointer == nil {
		return zero
	}
	return *pointer
}
