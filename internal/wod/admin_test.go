package wod

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/damchi/sport-challenge-api/internal/challenge"
	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/platform/auth"
	"github.com/damchi/sport-challenge-api/internal/platform/clock"
)

// An admin adds a WOD at any time, in a locked week too, as its author, its
// fields going to the journal without any score; a refusal stores nothing.
func TestAdminCreate(t *testing.T) {
	week := window(t, time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)) // after the end: every week is locked
	crossFit := challenge.Challenge{ID: "c1", ReferenceSport: "crossfit", Timezone: "America/Toronto", StartsAt: week.Start, EndsAt: week.End}
	running := crossFit
	running.ReferenceSport = "run"
	admin := auth.Actor{ID: "admin", Admin: true}
	for _, tt := range []struct {
		name       string
		actor      auth.Actor
		challenges fakeChallenges
		stored     error // what the storage answers
		change     func(*Draft)
		want       apperr.Code
	}{
		{"a day of a locked week", admin, fakeChallenges{c: crossFit}, nil, func(*Draft) {}, ""},
		{"a creator, not an admin", auth.Actor{ID: "creator"}, fakeChallenges{c: crossFit, m: challenge.Membership{Creator: true}}, nil, func(*Draft) {}, apperr.CodeNotFound},
		{"not a crossfit challenge", admin, fakeChallenges{c: running}, nil, func(*Draft) {}, apperr.CodeNotCrossFitChallenge},
		{"an unknown challenge", admin, fakeChallenges{err: apperr.New(apperr.CodeChallengeNotFound, nil)}, nil, func(*Draft) {}, apperr.CodeChallengeNotFound},
		{"an invalid wod", admin, fakeChallenges{c: crossFit}, nil, func(draft *Draft) { draft.Parts = nil }, apperr.CodeValidationFailed},
		{"a wod without a format", admin, fakeChallenges{c: crossFit}, nil, func(draft *Draft) { draft.Format, draft.TimeCapSeconds = "", nil }, apperr.CodeValidationFailed},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var created WOD
			svc := NewService(tt.challenges, fakeRepository{err: tt.stored, created: &created}, clock.NewFake(week.Now))
			draft := valid()
			tt.change(&draft)
			id, journal, err := svc.AdminCreate(t.Context(), tt.actor, "c1", draft)
			if code(err) != tt.want {
				t.Fatalf("AdminCreate() error = %v, want %q", err, tt.want)
			}
			if tt.want != "" {
				if id != "" || journal != nil || !reflect.DeepEqual(created, WOD{}) {
					t.Errorf("AdminCreate() = %q, %v, stored %+v, want nothing", id, journal, created)
				}
				return
			}
			if id == "" || id != created.ID || created.ChallengeID != "c1" || created.CreatedBy != "admin" {
				t.Errorf("AdminCreate() = %q, stored %+v, want the wod of c1 by the admin", id, created)
			}
			want := map[string]any{
				"day": "2026-03-10", "title": (*string)(nil), "description": ptr("Fran, then a heavy squat"), "kind": (*string)(nil), "coach_note": (*string)(nil),
				"format": FormatForTime, "variant": (*string)(nil), "duration_seconds": (*int)(nil), "time_cap_seconds": ptr(600), "parts": []map[string]any{
					partFields("21-15-9", nil, nil, nil), partFields("Back squat\n5 x 3", nil, nil, nil),
				},
			}
			if !reflect.DeepEqual(journal, want) {
				t.Errorf("AdminCreate() journal = %v, want %v", journal, want)
			}
		})
	}
}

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
	parts := func(squat string, name, kind, coachNote *string) []map[string]any {
		return []map[string]any{partFields("21-15-9", nil, nil, nil), partFields(squat, name, kind, coachNote)}
	}
	for _, tt := range []struct {
		name, wodID     string
		change          func(*Draft)
		former, updated map[string]any
		want            apperr.Code
	}{
		{"without effect", "w1", func(*Draft) {}, map[string]any{}, map[string]any{}, ""},
		{"the title", "w1", func(d *Draft) { d.Title = ptr("Fran") }, map[string]any{"title": (*string)(nil)}, map[string]any{"title": ptr("Fran")}, ""},
		{"the description removed (Q-K)", "w1", func(d *Draft) { d.Description = nil }, map[string]any{"description": ptr("Fran, then a heavy squat")}, map[string]any{"description": (*string)(nil)}, ""},
		{"the kind and coach note of the WOD (Q-N)", "w1", func(d *Draft) { d.Kind, d.CoachNote = ptr("metcon"), ptr("Heavy") }, map[string]any{"kind": (*string)(nil), "coach_note": (*string)(nil)}, map[string]any{"kind": ptr("metcon"), "coach_note": ptr("Heavy")}, ""},
		{"a part", "w1", func(draft *Draft) { draft.Parts[1].Description = "Front squat" }, map[string]any{"parts": parts("Back squat\n5 x 3", nil, nil, nil)}, map[string]any{"parts": parts("Front squat", nil, nil, nil)}, ""},
		{"the name, kind and coach note of a part, its week locked", "w1", func(draft *Draft) {
			draft.Parts[1].Name, draft.Parts[1].Kind, draft.Parts[1].CoachNote = ptr(" Partie B "), ptr("strength_skill"), ptr("Heavy")
		}, map[string]any{"parts": parts("Back squat\n5 x 3", nil, nil, nil)}, map[string]any{"parts": parts("Back squat\n5 x 3", ptr("Partie B"), ptr("strength_skill"), ptr("Heavy"))}, ""},
		{"without a format: a typed WOD stays typed", "w1", func(d *Draft) { d.Format, d.TimeCapSeconds = "", nil }, nil, nil, apperr.CodeValidationFailed},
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

// partFields are the fields of a part the journal keeps.
func partFields(description string, name, kind, coachNote *string) map[string]any {
	return map[string]any{"description": description, "name": name, "kind": kind, "coach_note": coachNote}
}

// vanishingRepository reads the WOD of wods, then lost it to Delete and
// Update, as a WOD deleted between the read and the change would be.
type vanishingRepository struct{ fakeRepository }

func (vanishingRepository) Delete(context.Context, string, string, func(context.Context) error, func(StoredWOD) error) error {
	return errWODNotFound
}

func (vanishingRepository) Update(context.Context, string, string, *time.Time, func(context.Context) error, func(StoredWOD, []PartDraft) (WOD, bool, error)) (WOD, error) {
	return WOD{}, errWODNotFound
}

// A WOD gone between its read and the change of an admin answers 404
// wod_not_found, as for a creator, never 500.
func TestAdminChangeOfAVanishedWOD(t *testing.T) {
	week := window(t, time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC))
	crossFit := challenge.Challenge{ID: "c1", ReferenceSport: "crossfit", Timezone: "America/Toronto", StartsAt: week.Start, EndsAt: week.End}
	stored := newWOD("c1", "creator", valid())
	stored.ID = "w1"
	repo := vanishingRepository{fakeRepository{day: stored.Day, wods: func() []WOD { return []WOD{stored} }}}
	svc := NewService(fakeChallenges{c: crossFit}, repo, clock.NewFake(week.Now))
	admin := auth.Actor{ID: "admin", Admin: true}
	for _, tt := range []struct {
		name   string
		change func() error
	}{
		{"delete", func() error { _, err := svc.AdminDelete(t.Context(), admin, "c1", "w1"); return err }},
		{"update", func() error { _, _, err := svc.AdminUpdate(t.Context(), admin, "c1", "w1", valid()); return err }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.change(); code(err) != apperr.CodeWODNotFound {
				t.Errorf("Admin %s error = %v, want %q", tt.name, err, apperr.CodeWODNotFound)
			}
		})
	}
}

// A WOD read on another day than the one Update locks is never judged on the
// week of the first read: the change fails, nothing written.
func TestAdminChangeOfAMovedWOD(t *testing.T) {
	week := window(t, time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC))
	crossFit := challenge.Challenge{ID: "c1", ReferenceSport: "crossfit", Timezone: "America/Toronto", StartsAt: week.Start, EndsAt: week.End}
	stored := newWOD("c1", "creator", valid())
	stored.ID = "w1"
	repo := fakeRepository{day: "2026-03-11", wods: func() []WOD { return []WOD{stored} }}
	svc := NewService(fakeChallenges{c: crossFit}, repo, clock.NewFake(week.Now))
	_, _, err := svc.AdminUpdate(t.Context(), auth.Actor{ID: "admin", Admin: true}, "c1", "w1", valid())
	var refusal *apperr.Error
	if err == nil || errors.As(err, &refusal) {
		t.Errorf("AdminUpdate() of a WOD moved since its read = %v, want an internal error, no refusal", err)
	}
}
