package challenge

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"testing"
	"time"

	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/platform/auth"
	"github.com/damchi/sport-challenge-api/internal/platform/clock"
	"github.com/damchi/sport-challenge-api/internal/scoring"
)

func (f *fakeRepository) UpdateSettings(_ context.Context, _, _ string, _ time.Time, decide func(Challenge, []Category, int) (Challenge, error)) error {
	if f.challenge == nil {
		return errChallengeNotFound
	}
	next, err := decide(*f.challenge, f.challenge.Categories, f.creators())
	if err != nil {
		return err
	}
	f.settings = &next
	return nil
}

// finished is a challenge of 4 weeks in Toronto, from Monday 2026-02-02,
// over at now (2026-03-04), with the cumulative distance (the factors of
// the catalogue, ride changed to 0.5) and the elimination.
func finished(t *testing.T) *Challenge {
	t.Helper()
	toronto, err := time.LoadLocation("America/Toronto")
	if err != nil {
		t.Fatal(err)
	}
	return &Challenge{
		ID: "c1", Title: "Winter run", Visibility: VisibilityPrivate, Timezone: "America/Toronto", ReferenceSport: "run",
		StartsAt: time.Date(2026, 2, 2, 0, 0, 0, 0, toronto).UTC(), EndsAt: time.Date(2026, 3, 2, 0, 0, 0, 0, toronto).UTC(),
		Categories: []Category{
			{ID: "k1", Type: CategoryCumulativeTime, Position: positionTime},
			{ID: "k2", Type: CategoryCumulativeDistance, Position: positionDistance, Params: Params{Factors: map[string]float64{"run": 1, "walk": 1, "ride": 0.5, "other": 1}}},
			{ID: "k3", Type: CategoryElimination, Position: positionElimination, Params: Params{Sport: "run", StepMeters: 2000}},
		},
	}
}

// finishedCrossFit is finished(t) as a CrossFit challenge, with its two
// fixed categories.
func finishedCrossFit(t *testing.T) *Challenge {
	c := finished(t)
	c.ReferenceSport = crossFitSport
	c.Categories = []Category{{ID: "k6", Type: CategoryAttendance, Position: positionAttendance}, {ID: "k7", Type: CategoryWOD, Position: positionWOD}}
	return c
}

func adminActor() auth.Actor { return auth.Actor{ID: actor, Admin: true} }

func TestServiceAdminUpdate(t *testing.T) {
	toronto, err := time.LoadLocation("America/Toronto")
	if err != nil {
		t.Fatal(err)
	}
	weeks := func(n int) *int { return &n }
	text := func(s string) *string { return &s }
	tests := []struct {
		name     string
		crossfit bool // finishedCrossFit
		// firstWeekMinimum is the minimum of week 1 frozen on the stored
		// challenge, 0 when its week 1 is not judged.
		firstWeekMinimum int
		changes          SettingsChanges
		// check looks at what was written and the change returned.
		check func(t *testing.T, written Challenge, change SettingsChange)
	}{
		{
			name:    "a finished challenge made longer ends later, its first week as it was",
			changes: SettingsChanges{Weeks: weeks(6)},
			check: func(t *testing.T, written Challenge, change SettingsChange) {
				if want := time.Date(2026, 3, 16, 0, 0, 0, 0, toronto); !written.EndsAt.Equal(want) {
					t.Fatalf("ends at %v, want %v", written.EndsAt, want)
				}
				if !reflect.DeepEqual(change.Old, map[string]any{"weeks": 4}) || !reflect.DeepEqual(change.New, map[string]any{"weeks": 6}) {
					t.Fatalf("change %v -> %v, want the weeks only", change.Old, change.New)
				}
				if change.Deadline != nil {
					t.Fatalf("deadline %v, want none: week 1 did not move", change.Deadline)
				}
				if !reflect.DeepEqual(written.Categories, categoriesOf(Draft{Distance: true, Elimination: &EliminationDraft{StepMeters: 2000}},
					map[string]float64{"run": 1, "walk": 1, "ride": 0.5, "other": 1})) {
					t.Fatalf("categories %+v, want them as they were", written.Categories)
				}
			},
		},
		{
			name:    "the first day moved into the past moves the end of week 1",
			changes: SettingsChanges{StartDate: text("2026-01-26")},
			check: func(t *testing.T, written Challenge, change SettingsChange) {
				if want := time.Date(2026, 1, 26, 0, 0, 0, 0, toronto); !written.StartsAt.Equal(want) {
					t.Fatalf("starts at %v, want %v", written.StartsAt, want)
				}
				if want := time.Date(2026, 2, 2, 0, 0, 0, 0, toronto); change.Deadline == nil || !change.Deadline.Equal(want) {
					t.Fatalf("deadline %v, want %v", change.Deadline, want)
				}
			},
		},
		{
			name:    "a new time zone keeps the local first day",
			changes: SettingsChanges{Timezone: text("Europe/Paris")},
			check: func(t *testing.T, written Challenge, change SettingsChange) {
				paris, err := time.LoadLocation("Europe/Paris")
				if err != nil {
					t.Fatal(err)
				}
				if want := time.Date(2026, 2, 2, 0, 0, 0, 0, paris); !written.StartsAt.Equal(want) {
					t.Fatalf("starts at %v, want %v", written.StartsAt, want)
				}
				if change.Deadline == nil {
					t.Fatal("no deadline, want the end of week 1 in Paris")
				}
			},
		},
		{
			name:    "a new reference starts again from the suggested factors",
			changes: SettingsChanges{ReferenceSport: text("ride")},
			check: func(t *testing.T, written Challenge, _ SettingsChange) {
				want := map[string]float64{"run": 1, "walk": 1, "ride": 1, "other": 1}
				if got := written.Categories[1].Params.Factors; !reflect.DeepEqual(got, want) {
					t.Fatalf("factors %v, want %v", got, want)
				}
				if written.ReferenceSport != "ride" || written.Categories[2].Params.Sport != "ride" {
					t.Fatalf("reference %q, elimination in %q, want ride", written.ReferenceSport, written.Categories[2].Params.Sport)
				}
			},
		},
		{
			name:    "run to strength without the categories that need a distance",
			changes: SettingsChanges{ReferenceSport: text("strength"), Categories: &CategoryChoice{}},
			check: func(t *testing.T, written Challenge, _ SettingsChange) {
				if written.ReferenceSport != "strength" || len(written.Categories) != 1 || written.Categories[0].Params.Factors != nil {
					t.Fatalf("reference %q, categories %+v, want strength with the cumulative time only, no factor", written.ReferenceSport, written.Categories)
				}
			},
		},
		{
			name:    "factors sent replace those they name, the others kept",
			changes: SettingsChanges{DistanceFactors: map[string]float64{"walk": 0.8}},
			check: func(t *testing.T, written Challenge, change SettingsChange) {
				want := map[string]float64{"run": 1, "walk": 0.8, "ride": 0.5, "other": 1}
				if got := written.Categories[1].Params.Factors; !reflect.DeepEqual(got, want) {
					t.Fatalf("factors %v, want %v", got, want)
				}
				if _, ok := change.New["categories"]; !ok || len(change.New) != 1 {
					t.Fatalf("new value %v, want the categories only", change.New)
				}
			},
		},
		{
			name: "categories replace the optional ones, the cumulative time kept",
			changes: SettingsChanges{Categories: &CategoryChoice{
				Points: &PointsDraft{Criteria: []string{"session_count"}, Podium: 10}, Elevation: true,
			}},
			check: func(t *testing.T, written Challenge, _ SettingsChange) {
				var types []string
				for _, c := range written.Categories {
					types = append(types, c.Type)
				}
				if want := []string{CategoryCumulativeTime, CategoryPoints, CategoryElevation}; !reflect.DeepEqual(types, want) {
					t.Fatalf("categories %v, want %v", types, want)
				}
				if p := written.Categories[1].Params; p.MinSessionSeconds != 20*60 || p.Factors != nil {
					t.Fatalf("points %+v, want the default minimum session and no factors", p)
				}
			},
		},
		{
			name:    "title trimmed, empty description removed, visibility and invitations",
			changes: SettingsChanges{Title: text("  Spring run  "), Description: text(""), Visibility: text(VisibilityPublic), MembersCanInvite: new(true)},
			check: func(t *testing.T, written Challenge, change SettingsChange) {
				if written.Title != "Spring run" || written.Description != nil || written.Visibility != VisibilityPublic || !written.MembersCanInvite {
					t.Fatalf("written %+v", written)
				}
				if change.New["title"] != "Spring run" || change.Old["title"] != "Winter run" {
					t.Fatalf("change %v -> %v", change.Old, change.New)
				}
				if _, ok := change.New["description"]; ok {
					t.Fatalf("description in the change %v, want it left out (none before, none after)", change.New)
				}
			},
		},
		{
			name: "the distance removed, the points by distance keep the factors of the challenge",
			changes: SettingsChanges{Categories: &CategoryChoice{
				Points: &PointsDraft{Criteria: []string{"longest_distance"}, Podium: 5},
			}},
			check: func(t *testing.T, written Challenge, _ SettingsChange) {
				want := map[string]float64{"run": 1, "walk": 1, "ride": 0.5, "other": 1}
				if got := written.Categories[1]; got.Type != CategoryPoints || !reflect.DeepEqual(got.Params.Factors, want) {
					t.Fatalf("points %+v, want the factors %v", got, want)
				}
			},
		},
		{
			name:    "a new reference with factors: suggested ones brought back to it, then those sent",
			changes: SettingsChanges{ReferenceSport: text("ride"), DistanceFactors: map[string]float64{"walk": 0.4}},
			check: func(t *testing.T, written Challenge, _ SettingsChange) {
				want := map[string]float64{"run": 1, "walk": 0.4, "ride": 1, "other": 1}
				if got := written.Categories[1].Params.Factors; !reflect.DeepEqual(got, want) {
					t.Fatalf("factors %v, want %v", got, want)
				}
			},
		},
		{
			// Its sport, categories and time zone stay (README §2.12, SC-API-275).
			name: "a crossfit challenge renamed", crossfit: true,
			changes: SettingsChanges{Title: text("WOD"), ReferenceSport: text("crossfit"), Timezone: text("America/Toronto"), Categories: &CategoryChoice{}},
			check: func(t *testing.T, written Challenge, change SettingsChange) {
				if !reflect.DeepEqual(change.New, map[string]any{"title": "WOD"}) {
					t.Fatalf("journal %v, want the title only", change.New)
				}
				if written.Title != "WOD" || written.ReferenceSport != crossFitSport || len(written.Categories) != 2 || written.Categories[0].Type != CategoryAttendance || written.Categories[1].Type != CategoryWOD {
					t.Fatalf("written %+v, want WOD, still crossfit with the attendance and the WOD", written)
				}
			},
		},
		{
			name: "a run challenge moved to another time zone", changes: SettingsChanges{Timezone: text("Europe/Paris")},
			check: func(t *testing.T, written Challenge, _ SettingsChange) {
				if written.Timezone != "Europe/Paris" {
					t.Fatalf("time zone %q, want Europe/Paris", written.Timezone)
				}
			},
		},
		{
			name:    "one week with the elimination removed in the same change (README 2.1)",
			changes: SettingsChanges{Weeks: weeks(1), Categories: &CategoryChoice{Distance: true}},
			check: func(t *testing.T, written Challenge, _ SettingsChange) {
				for _, c := range written.Categories {
					if c.Type == CategoryElimination {
						t.Fatalf("categories %+v, want no elimination", written.Categories)
					}
				}
				if want := written.StartsAt.In(toronto).AddDate(0, 0, 7); !written.EndsAt.Equal(want) {
					t.Fatalf("end %v, want %v", written.EndsAt, want)
				}
			},
		},
		{
			name:             "one week with an elimination when week 1 is judged, its minimum kept (SC-API-447)",
			firstWeekMinimum: 1000,
			changes:          SettingsChanges{Weeks: weeks(1), Categories: &CategoryChoice{Elimination: &EliminationDraft{StepMeters: 3000}}},
			check: func(t *testing.T, written Challenge, _ SettingsChange) {
				if written.EliminationFirstWeekMinMeters != 1000 || written.Categories[1].Type != CategoryElimination {
					t.Fatalf("minimum of week 1 = %d m, categories %+v, want 1000 with the elimination", written.EliminationFirstWeekMinMeters, written.Categories)
				}
			},
		},
		{
			name:    "the elimination removed then chosen again: week 1 stays not judged (SC-API-447)",
			changes: SettingsChanges{Categories: &CategoryChoice{Elimination: &EliminationDraft{StepMeters: 3000}}},
			check: func(t *testing.T, written Challenge, _ SettingsChange) {
				if written.EliminationFirstWeekMinMeters != 0 {
					t.Fatalf("minimum of week 1 = %d m, want 0 as before the change", written.EliminationFirstWeekMinMeters)
				}
			},
		},
		{
			name:    "52 weeks is the longest accepted duration (README §2.1)",
			changes: SettingsChanges{Weeks: weeks(52)},
			check: func(t *testing.T, written Challenge, _ SettingsChange) {
				if want := written.StartsAt.In(toronto).AddDate(0, 0, 7*52); !written.EndsAt.Equal(want) {
					t.Fatalf("end %v, want %v", written.EndsAt, want)
				}
			},
		},
		{
			name:    "nothing changed: nothing in the journal values",
			changes: SettingsChanges{Weeks: weeks(4)},
			check: func(t *testing.T, _ Challenge, change SettingsChange) {
				if len(change.Old) != 0 || len(change.New) != 0 || change.Deadline != nil {
					t.Fatalf("change %+v, want none", change)
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := &fakeRepository{challenge: finished(t)}
			repo.challenge.EliminationFirstWeekMinMeters = tt.firstWeekMinimum
			if tt.crossfit {
				repo.challenge = finishedCrossFit(t)
			}
			svc := NewService(repo, fakeProfiles{}, fakeCatalogue{factors: suggested()}, fakeStandings{}, clock.NewFake(now)).WithWODs(fakeWODs{})
			change, err := svc.AdminUpdate(t.Context(), adminActor(), "c1", tt.changes)
			if err != nil {
				t.Fatal(err)
			}
			if repo.settings == nil {
				t.Fatal("nothing written")
			}
			tt.check(t, *repo.settings, change)
		})
	}
}

// TestServiceAdminUpdateAddsFactors: a challenge without a category that
// uses factors gets, with the cumulative distance, the suggested ones, as
// at creation.
func TestServiceAdminUpdateAddsFactors(t *testing.T) {
	c := finished(t)
	c.Categories = c.Categories[:1]
	repo := &fakeRepository{challenge: c}
	svc := NewService(repo, fakeProfiles{}, fakeCatalogue{factors: suggested()}, fakeStandings{}, clock.NewFake(now))
	if _, err := svc.AdminUpdate(t.Context(), adminActor(), "c1", SettingsChanges{Categories: &CategoryChoice{Distance: true}}); err != nil {
		t.Fatal(err)
	}
	if got := repo.settings.Categories[1].Params.Factors; !reflect.DeepEqual(got, suggested()) {
		t.Fatalf("factors %v, want the suggested ones %v", got, suggested())
	}
}

// TestServiceAdminUpdateRefusals: the rules of the creation, the admin
// permission and a missing challenge refuse the change, nothing written.
func TestServiceAdminUpdateRefusals(t *testing.T) {
	weeks := func(n int) *int { return &n }
	text := func(s string) *string { return &s }
	tests := []struct {
		name       string
		actor      auth.Actor
		missing    bool
		crossfit   bool // finishedCrossFit
		changes    SettingsChanges
		wantCode   apperr.Code
		wantStatus int
		wantFields string
	}{
		{name: "not an admin", actor: auth.Actor{ID: actor}, changes: SettingsChanges{Weeks: weeks(6)}, wantCode: apperr.CodeNotFound, wantStatus: http.StatusNotFound},
		{name: "missing challenge", actor: adminActor(), missing: true, changes: SettingsChanges{Weeks: weeks(6)}, wantCode: apperr.CodeChallengeNotFound, wantStatus: http.StatusNotFound},
		// One week is allowed, not with an elimination (README §2.1).
		{name: "one week with an elimination", actor: adminActor(), changes: SettingsChanges{Weeks: weeks(1)}, wantCode: apperr.CodeValidationFailed, wantStatus: http.StatusBadRequest, wantFields: "categories.elimination"},
		{name: "53 weeks", actor: adminActor(), changes: SettingsChanges{Weeks: weeks(53)}, wantCode: apperr.CodeValidationFailed, wantStatus: http.StatusBadRequest, wantFields: "weeks"},
		{name: "more than a year ahead", actor: adminActor(), changes: SettingsChanges{StartDate: text("2027-03-05")}, wantCode: apperr.CodeValidationFailed, wantStatus: http.StatusBadRequest, wantFields: "start_date"},
		{name: "unknown time zone", actor: adminActor(), changes: SettingsChanges{Timezone: text("Mars/Olympus")}, wantCode: apperr.CodeValidationFailed, wantStatus: http.StatusBadRequest, wantFields: "timezone"},
		{name: "reference with an optional distance", actor: adminActor(), changes: SettingsChanges{ReferenceSport: text("other")}, wantCode: apperr.CodeValidationFailed, wantStatus: http.StatusBadRequest, wantFields: "reference_sport"},
		// SC-API-212: the categories kept must still be allowed without distance.
		{
			name: "run to strength with the cumulative distance", actor: adminActor(),
			changes:  SettingsChanges{ReferenceSport: text("strength"), Categories: &CategoryChoice{Distance: true}},
			wantCode: apperr.CodeValidationFailed, wantStatus: http.StatusBadRequest, wantFields: "categories.cumulative_distance",
		},
		{
			name: "run to strength keeping the categories", actor: adminActor(),
			changes:  SettingsChanges{ReferenceSport: text("strength")},
			wantCode: apperr.CodeValidationFailed, wantStatus: http.StatusBadRequest, wantFields: "categories.cumulative_distance,categories.elimination",
		},
		{
			// No elimination without a distance (README §2.1, SC-API-246).
			name: "run to yoga with an elimination", actor: adminActor(),
			changes: SettingsChanges{ReferenceSport: text("yoga"), Categories: &CategoryChoice{
				Elimination: &EliminationDraft{StepMeters: 2000},
			}},
			wantCode: apperr.CodeValidationFailed, wantStatus: http.StatusBadRequest, wantFields: "categories.elimination",
		},
		// A challenge does not enter CrossFit nor leave it; a CrossFit one
		// keeps its categories and time zone (README §2.12, SC-API-275).
		{name: "run to crossfit", actor: adminActor(), changes: SettingsChanges{ReferenceSport: text("crossfit"), Categories: &CategoryChoice{}}, wantCode: apperr.CodeValidationFailed, wantStatus: http.StatusBadRequest, wantFields: "reference_sport"},
		{name: "crossfit to yoga", actor: adminActor(), crossfit: true, changes: SettingsChanges{ReferenceSport: text("yoga")}, wantCode: apperr.CodeValidationFailed, wantStatus: http.StatusBadRequest, wantFields: "reference_sport"},
		{name: "crossfit to run with categories", actor: adminActor(), crossfit: true, changes: SettingsChanges{ReferenceSport: text("run"), Categories: &CategoryChoice{Distance: true}}, wantCode: apperr.CodeValidationFailed, wantStatus: http.StatusBadRequest, wantFields: "categories,reference_sport"},
		{name: "crossfit with an elevation gain", actor: adminActor(), crossfit: true, changes: SettingsChanges{Categories: &CategoryChoice{Elevation: true}}, wantCode: apperr.CodeValidationFailed, wantStatus: http.StatusBadRequest, wantFields: "categories"},
		{name: "crossfit with points", actor: adminActor(), crossfit: true, changes: SettingsChanges{Categories: &CategoryChoice{Points: &PointsDraft{Criteria: []string{scoring.CriterionSessionCount}, Podium: 5}}}, wantCode: apperr.CodeValidationFailed, wantStatus: http.StatusBadRequest, wantFields: "categories"},
		{name: "crossfit sport, categories and time zone together", actor: adminActor(), crossfit: true, changes: SettingsChanges{ReferenceSport: text("run"), Categories: &CategoryChoice{Distance: true}, Timezone: text("Europe/Paris")}, wantCode: apperr.CodeValidationFailed, wantStatus: http.StatusBadRequest, wantFields: "categories,reference_sport,timezone"},
		{name: "crossfit with factors", actor: adminActor(), crossfit: true, changes: SettingsChanges{DistanceFactors: map[string]float64{"ride": 0.25}}, wantCode: apperr.CodeValidationFailed, wantStatus: http.StatusBadRequest, wantFields: "distance_factors"},
		{name: "crossfit to another time zone", actor: adminActor(), crossfit: true, changes: SettingsChanges{Timezone: text("Europe/Paris")}, wantCode: apperr.CodeValidationFailed, wantStatus: http.StatusBadRequest, wantFields: "timezone"},
		{name: "factor of the reference", actor: adminActor(), changes: SettingsChanges{DistanceFactors: map[string]float64{"run": 1}}, wantCode: apperr.CodeValidationFailed, wantStatus: http.StatusBadRequest, wantFields: "distance_factors.run"},
		{name: "factor of the new reference", actor: adminActor(), changes: SettingsChanges{ReferenceSport: text("ride"), DistanceFactors: map[string]float64{"ride": 0.5}}, wantCode: apperr.CodeValidationFailed, wantStatus: http.StatusBadRequest, wantFields: "distance_factors.ride"},
		{name: "factor over 2", actor: adminActor(), changes: SettingsChanges{DistanceFactors: map[string]float64{"ride": 2.5}}, wantCode: apperr.CodeValidationFailed, wantStatus: http.StatusBadRequest, wantFields: "distance_factors.ride"},
		{
			name: "factors without a category that uses them", actor: adminActor(),
			changes:  SettingsChanges{Categories: &CategoryChoice{Elevation: true}, DistanceFactors: map[string]float64{"ride": 0.5}},
			wantCode: apperr.CodeValidationFailed, wantStatus: http.StatusBadRequest, wantFields: "distance_factors",
		},
		{
			name: "one week with an elimination added in the same change", actor: adminActor(),
			changes:  SettingsChanges{Weeks: weeks(1), Categories: &CategoryChoice{Elimination: &EliminationDraft{StepMeters: 1000}}},
			wantCode: apperr.CodeValidationFailed, wantStatus: http.StatusBadRequest, wantFields: "categories.elimination",
		},
		{
			name: "step of the elimination out of bounds", actor: adminActor(),
			changes:  SettingsChanges{Categories: &CategoryChoice{Elimination: &EliminationDraft{StepMeters: 100_001}}},
			wantCode: apperr.CodeValidationFailed, wantStatus: http.StatusBadRequest, wantFields: "categories.elimination.step_meters",
		},
		{
			name: "points without criteria", actor: adminActor(),
			changes:  SettingsChanges{Categories: &CategoryChoice{Points: &PointsDraft{Podium: 5}}},
			wantCode: apperr.CodeValidationFailed, wantStatus: http.StatusBadRequest, wantFields: "categories.points.criteria",
		},
		{name: "title too short", actor: adminActor(), changes: SettingsChanges{Title: text("ab")}, wantCode: apperr.CodeValidationFailed, wantStatus: http.StatusBadRequest, wantFields: "title"},
		{name: "unknown visibility", actor: adminActor(), changes: SettingsChanges{Visibility: text("unlisted")}, wantCode: apperr.CodeValidationFailed, wantStatus: http.StatusBadRequest, wantFields: "visibility"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := &fakeRepository{challenge: finished(t)}
			if tt.missing {
				repo.challenge = nil
			}
			if tt.crossfit {
				repo.challenge = finishedCrossFit(t)
			}
			svc := NewService(repo, fakeProfiles{}, fakeCatalogue{factors: suggested()}, fakeStandings{}, clock.NewFake(now))
			_, err := svc.AdminUpdate(t.Context(), tt.actor, "c1", tt.changes)
			var appErr *apperr.Error
			if !errors.As(err, &appErr) || appErr.Code != tt.wantCode || appErr.Status != tt.wantStatus {
				t.Fatalf("AdminUpdate() = %v, want %d %s", err, tt.wantStatus, tt.wantCode)
			}
			if got := appErr.Params[apperr.FieldsParam]; got != tt.wantFields {
				t.Fatalf("fields %q, want %q", got, tt.wantFields)
			}
			if repo.settings != nil {
				t.Fatalf("written %+v, want nothing", repo.settings)
			}
		})
	}
}

// TestServiceAdminUpdateWithoutCreator: a challenge always keeps a creator
// (README §2.12): a change that brings a finished challenge without any
// creator back ongoing, or upcoming, is refused, nothing written; the same
// challenge changed but left finished goes through, as one with a creator
// made ongoing again.
func TestServiceAdminUpdateWithoutCreator(t *testing.T) {
	weeks := func(n int) *int { return &n }
	text := func(s string) *string { return &s }
	tests := []struct {
		name        string
		creatorless bool
		changes     SettingsChanges
		want        apperr.Code
	}{
		{name: "made longer, ongoing again", creatorless: true, changes: SettingsChanges{Weeks: weeks(6)}, want: apperr.CodeNoCreator},
		{name: "moved ahead, upcoming", creatorless: true, changes: SettingsChanges{StartDate: text("2026-04-06")}, want: apperr.CodeNoCreator},
		{name: "made shorter, still finished", creatorless: true, changes: SettingsChanges{Weeks: weeks(3)}},
		{name: "title only, still finished", creatorless: true, changes: SettingsChanges{Title: text("Winter run again")}},
		{name: "with a creator, ongoing again", changes: SettingsChanges{Weeks: weeks(6)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := &fakeRepository{challenge: finished(t), creatorless: tt.creatorless}
			svc := NewService(repo, fakeProfiles{}, fakeCatalogue{factors: suggested()}, fakeStandings{}, clock.NewFake(now))
			_, err := svc.AdminUpdate(t.Context(), adminActor(), "c1", tt.changes)
			if tt.want != "" {
				var appErr *apperr.Error
				if !errors.As(err, &appErr) || appErr.Code != tt.want || appErr.Status != http.StatusUnprocessableEntity || repo.settings != nil {
					t.Fatalf("AdminUpdate() = %v, written %v, want 422 %s and nothing written", err, repo.settings != nil, tt.want)
				}
				return
			}
			if err != nil || repo.settings == nil {
				t.Fatalf("AdminUpdate() = %v, written %v, want the change written", err, repo.settings != nil)
			}
		})
	}
}

// fakeWODs are the local days of the WODs of a challenge.
type fakeWODs []string

func (f fakeWODs) Days(context.Context, string) ([]string, error) { return f, nil }

func (f fakeWODs) Sessions(context.Context, string) ([]WODSession, error) { return nil, nil }

// TestServiceAdminUpdateKeepsWODs: a duration or a first day that leaves a
// WOD outside a CrossFit challenge (README §2.12, Q12), of 4 weeks from
// 2026-02-02, is refused, nothing written; the other challenges, which have
// no WOD, do not read them.
func TestServiceAdminUpdateKeepsWODs(t *testing.T) {
	weeks := func(count int) *int { return &count }
	text := func(value string) *string { return &value }
	tests := []struct {
		name    string
		run     bool // finished, its WODs left aside
		days    fakeWODs
		changes SettingsChanges
		refused bool
	}{
		{name: "shorter, a wod on the first day cut", days: fakeWODs{"2026-02-03", "2026-02-16"}, changes: SettingsChanges{Weeks: weeks(2)}, refused: true},
		{name: "shorter, a wod on the last day kept", days: fakeWODs{"2026-02-03", "2026-02-15"}, changes: SettingsChanges{Weeks: weeks(2)}},
		{name: "shorter, no wod", changes: SettingsChanges{Weeks: weeks(2)}},
		{name: "later, a wod on the last day before", days: fakeWODs{"2026-02-08"}, changes: SettingsChanges{StartDate: text("2026-02-09")}, refused: true},
		{name: "later, a wod on the new first day", days: fakeWODs{"2026-02-09"}, changes: SettingsChanges{StartDate: text("2026-02-09")}},
		{name: "earlier, a wod in the last week", days: fakeWODs{"2026-02-23"}, changes: SettingsChanges{StartDate: text("2026-01-26")}, refused: true},
		{name: "earlier and longer, the same wod", days: fakeWODs{"2026-02-23"}, changes: SettingsChanges{StartDate: text("2026-01-26"), Weeks: weeks(5)}},
		{name: "longer, past the time change of March 8, a wod on the last day", days: fakeWODs{"2026-03-15"}, changes: SettingsChanges{Weeks: weeks(6)}},
		{name: "the same, a wod the day after", days: fakeWODs{"2026-03-16"}, changes: SettingsChanges{Weeks: weeks(6)}, refused: true},
		{name: "a run challenge", run: true, days: fakeWODs{"2026-02-16"}, changes: SettingsChanges{Weeks: weeks(2)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := &fakeRepository{challenge: finishedCrossFit(t)}
			if tt.run {
				repo.challenge = finished(t)
			}
			svc := NewService(repo, fakeProfiles{}, fakeCatalogue{factors: suggested()}, fakeStandings{}, clock.NewFake(now)).WithWODs(tt.days)
			_, err := svc.AdminUpdate(t.Context(), adminActor(), "c1", tt.changes)
			appErr, _ := errors.AsType[*apperr.Error](err)
			if refused := appErr != nil && appErr.Code == apperr.CodeWODOutsideChallenge; refused != tt.refused || (repo.settings == nil) != tt.refused {
				t.Fatalf("AdminUpdate() = %v, written %v, want refused %v", err, repo.settings != nil, tt.refused)
			}
		})
	}
}

// fakeSessions are fakeWODs with the sessions that carry their scores, or the
// failure of their reading, and tell whether they were read.
type fakeSessions struct {
	fakeWODs
	sessions []WODSession
	err      error
	read     bool
}

func (f *fakeSessions) Sessions(context.Context, string) ([]WODSession, error) {
	f.read = true
	return f.sessions, f.err
}

// TestServiceAdminUpdateKeepsSessions: a first day that separates the WOD of
// Tuesday 2026-02-10 from its session of Friday 13 (README §2.12) is refused,
// nothing written. The sessions are only read for a CrossFit challenge whose
// first day moves.
func TestServiceAdminUpdateKeepsSessions(t *testing.T) {
	storage := errors.New("connection refused")
	separated := apperr.New(apperr.CodeWODSessionSeparated, nil)
	tests := []struct {
		name      string
		run       bool // finished, not a CrossFit challenge
		startDate string
		readErr   error
		wantRead  bool
		want      error
	}{
		{name: "3 days later, another week", startDate: "2026-02-05", wantRead: true, want: separated},
		{name: "7 days later, the same week", startDate: "2026-02-09", wantRead: true},
		{name: "the sessions cannot be read", startDate: "2026-02-09", readErr: storage, wantRead: true, want: storage},
		{name: "the same first day", startDate: "2026-02-02"},
		{name: "a run challenge, 3 days later", run: true, startDate: "2026-02-05"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := &fakeRepository{challenge: finishedCrossFit(t)}
			if tt.run {
				repo.challenge = finished(t)
			}
			wods := &fakeSessions{
				fakeWODs: fakeWODs{"2026-02-10"},
				sessions: []WODSession{{Day: "2026-02-10", StartedAt: time.Date(2026, 2, 13, 17, 0, 0, 0, time.UTC), Active: true}},
				err:      tt.readErr,
			}
			svc := NewService(repo, fakeProfiles{}, fakeCatalogue{factors: suggested()}, fakeStandings{}, clock.NewFake(now)).WithWODs(wods)
			_, err := svc.AdminUpdate(t.Context(), adminActor(), "c1", SettingsChanges{StartDate: &tt.startDate})
			if !errors.Is(err, tt.want) || (repo.settings == nil) != (tt.want != nil) {
				t.Errorf("AdminUpdate() = %v, written %v, want %v", err, repo.settings != nil, tt.want)
			}
			if wods.read != tt.wantRead {
				t.Errorf("sessions read %v, want %v", wods.read, tt.wantRead)
			}
		})
	}
}

// TestServiceAdminUpdateWithoutEffect: the categories as the database gives
// them (decoded from JSON), the points among them, show no false change
// when nothing changes: the journal values stay empty.
func TestServiceAdminUpdateWithoutEffect(t *testing.T) {
	c := finished(t)
	for i, raw := range []string{
		`{}`,
		`{"factors": {"run": 1, "walk": 1, "ride": 0.5, "other": 1}}`,
		`{"sport": "run", "step_meters": 2000}`,
	} {
		var p Params
		if err := p.Scan(raw); err != nil {
			t.Fatal(err)
		}
		c.Categories[i].Params = p
	}
	var points, elevation Params
	if err := points.Scan(`{"criteria": ["longest_duration", "longest_distance"], "podium": 10, "min_session_seconds": 1800,
		"factors": {"run": 1, "walk": 1, "ride": 0.5, "other": 1}}`); err != nil {
		t.Fatal(err)
	}
	if err := elevation.Scan(`{}`); err != nil {
		t.Fatal(err)
	}
	c.Categories = append(c.Categories,
		Category{ID: "k4", Type: CategoryPoints, Position: positionPoints, Params: points},
		Category{ID: "k5", Type: CategoryElevation, Position: positionElevation, Params: elevation})
	repo := &fakeRepository{challenge: c}
	svc := NewService(repo, fakeProfiles{}, fakeCatalogue{factors: suggested()}, fakeStandings{}, clock.NewFake(now))
	four := 4
	change, err := svc.AdminUpdate(t.Context(), adminActor(), "c1", SettingsChanges{Weeks: &four})
	if err != nil {
		t.Fatal(err)
	}
	if len(change.Old) != 0 || len(change.New) != 0 {
		t.Fatalf("change %v -> %v, want none", change.Old, change.New)
	}
}
