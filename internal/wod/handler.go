package wod

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/damchi/sport-challenge-api/internal/api"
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
	updated, err := h.service.Update(ctx, actorID, req.ChallengeId.String(), req.WodId.String(), ChangeDraftOf(*req.Body))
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

// DraftOf converts a request body to a Draft, not validated yet.
func DraftOf(body api.WODCreate) Draft {
	draft := Draft{Day: body.Day.String(), Title: body.Title, Description: body.Description}
	for _, part := range body.Parts {
		draft.Parts = append(draft.Parts, PartDraft{
			Description: part.Description, ScoreType: string(valueOf(part.ScoreType)), TimeCapSeconds: part.TimeCapSeconds, LoadUnit: (*string)(part.LoadUnit),
			FixedDurationSeconds: part.FixedDurationSeconds, RepsCounted: repsCounted(part.RepsCounted, part.FixedDurationSeconds), TargetReps: part.TargetReps,
		})
	}
	return draft
}

// ChangeDraftOf converts the body of a change to a Draft, not validated yet,
// each part with the id of the stored part it is, empty for a new one.
func ChangeDraftOf(body api.WODUpdate) Draft {
	draft := DraftOf(api.WODCreate{Day: body.Day, Title: body.Title, Description: body.Description})
	for _, part := range body.Parts {
		changed := PartDraft{
			Description: part.Description, ScoreType: string(valueOf(part.ScoreType)), TimeCapSeconds: part.TimeCapSeconds, LoadUnit: (*string)(part.LoadUnit),
			FixedDurationSeconds: part.FixedDurationSeconds, RepsCounted: repsCounted(part.RepsCounted, part.FixedDurationSeconds), TargetReps: part.TargetReps,
		}
		if part.Id != nil {
			changed.ID = part.Id.String()
		}
		draft.Parts = append(draft.Parts, changed)
	}
	return draft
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
	out := api.WOD{Id: id, Day: openapi_types.Date{Time: day}, Title: w.Title, Description: w.Description, Parts: []api.WODPart{}}
	for _, p := range w.Parts {
		partID, err := uuid.Parse(p.ID)
		if err != nil {
			return api.WOD{}, fmt.Errorf("wod part id %q: %w", p.ID, err)
		}
		var typed *api.ScoreType
		if p.ScoreType != "" {
			scoreType := api.ScoreType(p.ScoreType)
			typed = &scoreType
		}
		out.Parts = append(out.Parts, api.WODPart{
			Id: partID, Position: p.Position, Description: p.Description, ScoreType: typed, TimeCapSeconds: p.TimeCapSeconds, LoadUnit: (*api.LoadUnit)(p.LoadUnit),
			FixedDurationSeconds: p.FixedDurationSeconds, RepsCounted: p.RepsCounted, TargetReps: p.TargetReps, Editable: p.Editable,
		})
	}
	return out, nil
}

// repsCounted is whether a part counts its reps: as sent, else true for a
// part of a fixed duration, the box checked by default (README §2.5, Q-B).
func repsCounted(sent *bool, fixedDuration *int) bool {
	if sent == nil {
		return fixedDuration != nil
	}
	return *sent
}

// valueOf is the value pointer points to, its zero value for nil.
func valueOf[T any](pointer *T) (zero T) {
	if pointer == nil {
		return zero
	}
	return *pointer
}
