//go:build integration

package main

import (
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/damchi/sport-challenge-api/internal/activity"
	"github.com/damchi/sport-challenge-api/internal/challenge"
	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/platform/buildinfo"
	"github.com/damchi/sport-challenge-api/internal/platform/clock"
	"github.com/damchi/sport-challenge-api/internal/platform/db"
	"github.com/damchi/sport-challenge-api/internal/platform/db/testdb"
	"github.com/damchi/sport-challenge-api/internal/user"
)

// TestNewAccountNeedsADivision: a new account without a division neither
// creates nor joins a challenge, nor records an activity (profile_incomplete),
// until it chooses one; an account from before SC-API-285 is exempt
// (README §2.8).
func TestNewAccountNeedsADivision(t *testing.T) {
	pool := testdb.New(t)
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	gdb, err := db.NewGorm(pool, logger)
	if err != nil {
		t.Fatal(err)
	}
	svc := wire(gdb, clock.NewFake(recordNow), logger, deletedAtAuth0{}, 24*time.Hour, buildinfo.Get())
	users, challenges, activities := svc.users, svc.challenges, svc.activities

	// An existing account: names, no division, exempt.
	var existing string
	if err := pool.QueryRow(t.Context(), `INSERT INTO users (auth_subject, first_name, last_name, division_required)
		VALUES ('email|existing', 'Ana', 'Lee', false) RETURNING id`).Scan(&existing); err != nil {
		t.Fatal(err)
	}
	newcomer, err := users.GetOrCreateBySubject(t.Context(), "email|newcomer", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := users.UpdateProfile(t.Context(), newcomer.ID, user.ProfileChanges{FirstName: new("Bo"), LastName: new("Ng")}); err != nil {
		t.Fatal(err)
	}

	// recordNow is Thursday 2026-06-11 in Toronto: the challenge starts today.
	draft := challenge.Draft{Title: "Division", Visibility: "public", Timezone: "America/Toronto", StartDate: "2026-06-11", Weeks: 2}
	distance := 5000
	run := activity.Draft{SportCode: "run", StartedAt: toronto(t, 2026, 6, 11, 7), DurationSeconds: 1500, DistanceMeters: &distance}

	c, err := challenges.Create(t.Context(), existing, draft)
	if err != nil {
		t.Fatalf("Create() by an exempt account without a division: %v", err)
	}
	if _, err := activities.Record(t.Context(), existing, nil, run); err != nil {
		t.Fatalf("Record() by an exempt account without a division: %v", err)
	}

	for id, want := range map[string]bool{existing: true, newcomer.ID: false} {
		if me, err := users.Profile(t.Context(), id); err != nil || me.ProfileComplete() != want {
			t.Fatalf("Profile(%s) = %+v, %v, want profile_complete %v", id, me, err, want)
		}
	}
	incomplete := apperr.New(apperr.CodeProfileIncomplete, nil)
	if _, err := challenges.Create(t.Context(), newcomer.ID, draft); !errors.Is(err, incomplete) {
		t.Fatalf("Create() without a division: %v, want profile_incomplete", err)
	}
	if _, err := challenges.Join(t.Context(), newcomer.ID, c.ID); !errors.Is(err, incomplete) {
		t.Fatalf("Join() without a division: %v, want profile_incomplete", err)
	}
	if _, err := activities.Record(t.Context(), newcomer.ID, nil, run); !errors.Is(err, incomplete) {
		t.Fatalf("Record() without a division: %v, want profile_incomplete", err)
	}

	if _, err := users.UpdateProfile(t.Context(), newcomer.ID, user.ProfileChanges{Division: new("men")}); err != nil {
		t.Fatal(err)
	}
	if _, err := challenges.Create(t.Context(), newcomer.ID, draft); err != nil {
		t.Fatalf("Create() with a division: %v", err)
	}
	if _, err := challenges.Join(t.Context(), newcomer.ID, c.ID); err != nil {
		t.Fatalf("Join() with a division: %v", err)
	}
	other, err := challenges.Create(t.Context(), newcomer.ID, draft)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := challenges.Join(t.Context(), existing, other.ID); err != nil {
		t.Fatalf("Join() by an exempt account without a division: %v", err)
	}
	if _, err := activities.Record(t.Context(), newcomer.ID, nil, run); err != nil {
		t.Fatalf("Record() with a division: %v", err)
	}
}
