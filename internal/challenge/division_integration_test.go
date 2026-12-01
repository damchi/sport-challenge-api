//go:build integration

package challenge

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/damchi/sport-challenge-api/internal/platform/auth"
	"github.com/damchi/sport-challenge-api/internal/platform/db"
)

// divisionOf is the division of the participation of userID in challenge
// id, "" when it has none.
func divisionOf(t *testing.T, pool *pgxpool.Pool, id, userID string) string {
	t.Helper()
	var division *string
	if err := pool.QueryRow(t.Context(), "SELECT division FROM participants WHERE challenge_id = $1 AND user_id = $2", id, userID).Scan(&division); err != nil {
		t.Fatal(err)
	}
	if division == nil {
		return ""
	}
	return *division
}

// profileWithDivision is a complete profile of the given division, none
// when division is "".
func profileWithDivision(t *testing.T, pool *pgxpool.Pool, subject, division string) string {
	t.Helper()
	id := insertProfile(t, pool, subject)
	if division != "" {
		if _, err := pool.Exec(t.Context(), "UPDATE users SET division = $1 WHERE id = $2", division, id); err != nil {
			t.Fatal(err)
		}
	}
	return id
}

// asAdmin runs fn in a transaction, as admin.Corrections does.
func asAdmin(t *testing.T, pool *pgxpool.Pool, fn func(ctx context.Context) error) {
	t.Helper()
	gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.InTx(t.Context(), gdb, fn); err != nil {
		t.Fatal(err)
	}
}

func TestEveryEntryInACrossFitChallengeCopiesTheDivision(t *testing.T) {
	svc, _, pool, id := joinFixture(t)
	if _, err := pool.Exec(t.Context(), "UPDATE challenges SET reference_sport = $1 WHERE id = $2", crossFitSport, id); err != nil {
		t.Fatal(err)
	}
	admin := auth.Actor{ID: insertProfile(t, pool, "email|admin"), Admin: true}

	joined := profileWithDivision(t, pool, "email|joined", "men")
	if _, err := svc.Join(t.Context(), joined, id); err != nil {
		t.Fatal(err)
	}
	none := profileWithDivision(t, pool, "email|none", "")
	if _, err := svc.Join(t.Context(), none, id); err != nil {
		t.Fatal(err)
	}
	added := profileWithDivision(t, pool, "email|added", "women")
	asAdmin(t, pool, func(ctx context.Context) error {
		_, err := svc.AdminAddParticipant(ctx, admin, id, added)
		return err
	})
	named := profileWithDivision(t, pool, "email|named", "women")
	if _, err := pool.Exec(t.Context(), "UPDATE challenges SET deleted_at = '2026-03-04Z' WHERE id = $1", id); err != nil {
		t.Fatal(err)
	}
	asAdmin(t, pool, func(ctx context.Context) error {
		_, err := svc.AdminRestore(ctx, admin, id, &named)
		return err
	})

	// A later change of the profile leaves the participations as they are.
	if _, err := pool.Exec(t.Context(), "UPDATE users SET division = 'women' WHERE id = $1", joined); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), "UPDATE users SET division = 'men' WHERE id = ANY($1::uuid[])", []string{none, added, named}); err != nil {
		t.Fatal(err)
	}
	for user, want := range map[string]string{joined: "men", none: "", added: "women", named: "women"} {
		if got := divisionOf(t, pool, id, user); got != want {
			t.Errorf("division of %s = %q, want %q", user, got, want)
		}
	}
}

func TestCreatingACrossFitChallengeCopiesTheDivision(t *testing.T) {
	pseudo := "marie_92"
	svc, pool, creator := setup(t, &pseudo)
	if _, err := pool.Exec(t.Context(), "UPDATE users SET division = 'women' WHERE id = $1", creator); err != nil {
		t.Fatal(err)
	}
	// The service still refuses a CrossFit challenge (SC-API-245): the
	// repository is called as the service would.
	gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	c, err := NewRepository(gdb).Create(t.Context(), Challenge{
		Title: "WOD", Visibility: "public", Timezone: "America/Toronto", ReferenceSport: crossFitSport,
		StartsAt: now, EndsAt: now.AddDate(0, 0, 42), CreatedBy: creator,
		Categories: []Category{{Type: CategoryCumulativeTime, Position: positionTime}},
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if got := divisionOf(t, pool, c.ID, creator); got != "women" {
		t.Fatalf("division = %q, want women", got)
	}

	// Any other challenge copies none, by creation or by a join.
	run, err := svc.Create(t.Context(), creator, valid())
	if err != nil {
		t.Fatal(err)
	}
	member := profileWithDivision(t, pool, "email|member", "men")
	if _, err := svc.Join(t.Context(), member, run.ID); err != nil {
		t.Fatal(err)
	}
	for _, user := range []string{creator, member} {
		if got := divisionOf(t, pool, run.ID, user); got != "" {
			t.Errorf("division of %s in a run challenge = %q, want none", user, got)
		}
	}
}
