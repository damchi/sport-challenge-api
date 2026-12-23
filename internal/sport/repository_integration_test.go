//go:build integration

package sport

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"reflect"
	"slices"
	"testing"

	"github.com/damchi/sport-challenge-api/internal/platform/db"
	"github.com/damchi/sport-challenge-api/internal/platform/db/testdb"
)

// TestListReturnsTheReferenceData reads the catalogue seeded by the
// migrations (README §5.4).
func TestListReturnsTheReferenceData(t *testing.T) {
	gdb, err := db.NewGorm(testdb.New(t), slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}

	sports, err := NewRepository(gdb).List(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	type row struct {
		mode      string
		elevation bool // SC-API-149
	}
	want := map[string]row{
		"climbing": {"none", false}, "hike": {"required", true}, "other": {"optional", true},
		"ride": {"required", true}, "roller": {"required", true}, "rowing": {"required", false},
		"run": {"required", true}, "strength": {"none", false}, "swim": {"required", false},
		"walk": {"required", true}, "xc_ski": {"required", true}, "yoga": {"none", false},
		// SC-API-174; the distance of hyrox is optional since SC-API-446.
		"crossfit": {"none", false}, "hyrox": {"optional", false}, "paragliding": {"required", false},
	}
	if len(sports) != len(want) {
		t.Fatalf("%d sports, want %d", len(sports), len(want))
	}
	codes := make([]string, 0, len(sports))
	for _, sport := range sports {
		codes = append(codes, sport.Code)
		expected, ok := want[sport.Code]
		if !ok {
			t.Fatalf("unexpected sport %q", sport.Code)
		}
		if sport.DistanceMode != expected.mode || sport.ElevationAllowed != expected.elevation {
			t.Errorf("%s = %s %v, want %s %v", sport.Code, sport.DistanceMode, sport.ElevationAllowed, expected.mode, expected.elevation)
		}
		// Ride counts 0.3 km per km, every other sport 1 (SC-API-783).
		wantFactor := 1.0
		if sport.Code == "ride" {
			wantFactor = 0.3
		}
		if sport.DistanceFactor != wantFactor {
			t.Errorf("%s distance factor = %v, want %v", sport.Code, sport.DistanceFactor, wantFactor)
		}
		// Walk counts at most 4 km/h (900 s/km), no other sport is capped
		// (SC-API-788).
		var wantPace *int
		if sport.Code == "walk" {
			wantPace = new(900)
		}
		if !reflect.DeepEqual(sport.MaxPaceSecondsPerKm, wantPace) {
			t.Errorf("%s pace cap = %v, want %v", sport.Code, sport.MaxPaceSecondsPerKm, wantPace)
		}
	}
	if !slices.IsSorted(codes) {
		t.Fatalf("codes %v, want them sorted", codes)
	}
}

// TestGetSportsServesTheCatalogue: GET /sports on the catalogue of the
// migrations gives the sports added by SC-API-174, as the contract says.
func TestGetSportsServesTheCatalogue(t *testing.T) {
	gdb, err := db.NewGorm(testdb.New(t), slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	rec := getSports(t, NewRepository(gdb))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body)
	}
	var body struct {
		Sports []map[string]any `json:"sports"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	want := map[string]map[string]any{
		"crossfit":    {"distance_mode": "none", "elevation_allowed": false},
		"hyrox":       {"distance_mode": "optional", "elevation_allowed": false},
		"paragliding": {"distance_mode": "required", "elevation_allowed": false},
		"ride":        {"distance_factor": 0.3}, // SC-API-783
		"run":         {"distance_factor": 1.0},
		"walk":        {"max_pace_seconds_per_km": 900.0}, // SC-API-788
		"hike":        {"max_pace_seconds_per_km": nil},
	}
	for _, s := range body.Sports {
		code, _ := s["code"].(string)
		w, ok := want[code]
		if !ok {
			continue
		}
		for k, v := range w {
			if got, ok := s[k]; !ok || got != v {
				t.Errorf("%s.%s = %v, want %v", code, k, got, v)
			}
		}
		delete(want, code)
	}
	if len(want) > 0 {
		t.Fatalf("sports %v missing from %v", want, body.Sports)
	}
}
