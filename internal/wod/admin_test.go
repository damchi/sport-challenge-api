package wod

import (
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/damchi/sport-challenge-api/internal/challenge"
	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/platform/auth"
	"github.com/damchi/sport-challenge-api/internal/platform/clock"
)

// An admin change gives the journal the fields changed only, none without
// effect, and no field of a refusal.
func TestAdminUpdateChangedFields(t *testing.T) {
	week := window(t, time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC))
	crossFit := challenge.Challenge{ID: "c1", ReferenceSport: "crossfit", Timezone: "America/Toronto", StartsAt: week.Start, EndsAt: week.End}
	stored := newWOD("c1", "creator", valid())
	stored.ID = "w1"
	for index := range stored.Parts { // the ids fakeRepository gives
		stored.Parts[index].ID = fmt.Sprintf("c81e728d-9d4c-4f63-ae5b-0c0b6b9b6c0%d", index)
	}
	repo := fakeRepository{day: stored.Day, wods: func() []WOD { return []WOD{stored} }}
	svc := NewService(fakeChallenges{c: crossFit}, repo, clock.NewFake(week.Now))
	part := func(unit string) []map[string]any {
		return []map[string]any{
			{"description": "21-15-9", "score_type": "time", "time_cap_seconds": ptr(600), "load_unit": (*string)(nil)},
			{"description": "Back squat\n5 x 3", "score_type": "load", "time_cap_seconds": (*int)(nil), "load_unit": ptr(unit)},
		}
	}
	for _, tt := range []struct {
		name, wodID     string
		change          func(*Draft)
		former, updated map[string]any
		want            apperr.Code
	}{
		{"without effect", "w1", func(*Draft) {}, map[string]any{}, map[string]any{}, ""},
		{"the title", "w1", func(d *Draft) { d.Title = ptr("Fran") }, map[string]any{"title": (*string)(nil)}, map[string]any{"title": ptr("Fran")}, ""},
		{"the unit", "w1", func(d *Draft) { d.Parts[1].LoadUnit = ptr("lbs") }, map[string]any{"parts": part("kg")}, map[string]any{"parts": part("lbs")}, ""},
		{"an unknown wod", "w2", func(*Draft) {}, nil, nil, apperr.CodeWODNotFound},
	} {
		t.Run(tt.name, func(t *testing.T) {
			draft := valid()
			tt.change(&draft)
			former, updated, err := svc.AdminUpdate(t.Context(), auth.Actor{ID: "admin", Admin: true}, "c1", tt.wodID, draft)
			if code(err) != tt.want || !reflect.DeepEqual(former, tt.former) || !reflect.DeepEqual(updated, tt.updated) {
				t.Errorf("AdminUpdate() = %v, %v, %v, want %v, %v, %q", former, updated, err, tt.former, tt.updated, tt.want)
			}
		})
	}
}
