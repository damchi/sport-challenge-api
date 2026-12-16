//go:build integration

package challenge

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/platform/auth"
	"github.com/damchi/sport-challenge-api/internal/platform/clock"
	"github.com/damchi/sport-challenge-api/internal/platform/db"
	"github.com/damchi/sport-challenge-api/internal/platform/db/testdb"
	"github.com/damchi/sport-challenge-api/internal/scoring"
)

// The modules user and sport are read through SQL here: a module never
// imports another module's repository.
type sqlProfiles struct{ pool *pgxpool.Pool }

// ProfileComplete answers as user.Service does: an anonymized account is
// deleted, not incomplete.
func (p sqlProfiles) ProfileComplete(ctx context.Context, id string) (bool, error) {
	var complete, anonymized bool
	err := p.pool.QueryRow(ctx, "SELECT pseudo IS NOT NULL, anonymized_at IS NOT NULL FROM users WHERE id = $1", id).Scan(&complete, &anonymized)
	if err != nil {
		return false, err
	}
	if anonymized {
		return false, apperr.New(apperr.CodeAccountDeleted, nil)
	}
	return complete, nil
}

// MissingProfileFields answers as ProfileComplete, naming the names when
// the profile is incomplete.
func (p sqlProfiles) MissingProfileFields(ctx context.Context, id string) ([]string, error) {
	complete, err := p.ProfileComplete(ctx, id)
	if err != nil || complete {
		return nil, err
	}
	return []string{"first_name", "last_name"}, nil
}

func (p sqlProfiles) Names(ctx context.Context, ids []string) (map[string]Name, error) {
	rows, err := p.pool.Query(ctx, "SELECT id::text, pseudo, first_name, last_name FROM users WHERE id = ANY($1::uuid[]) AND anonymized_at IS NULL", ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	names := map[string]Name{}
	for rows.Next() {
		var id string
		var n Name
		if err := rows.Scan(&id, &n.Pseudo, &n.FirstName, &n.LastName); err != nil {
			return nil, err
		}
		names[id] = n
	}
	return names, rows.Err()
}

type sqlCatalogue struct{ pool *pgxpool.Pool }

func (c sqlCatalogue) DistanceMode(ctx context.Context, code string) (string, bool, error) {
	var mode string
	err := c.pool.QueryRow(ctx, "SELECT distance_mode FROM sports WHERE code = $1", code).Scan(&mode)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	return mode, err == nil, err
}

func setup(t *testing.T, pseudo *string) (*Service, *pgxpool.Pool, string) {
	t.Helper()
	pool := testdb.New(t)
	gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	var userID string
	if err := pool.QueryRow(t.Context(), "INSERT INTO users (auth_subject, pseudo) VALUES ('email|creator', $1) RETURNING id", pseudo).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	svc := NewService(NewRepository(gdb), sqlProfiles{pool}, sqlCatalogue{pool}, fakeStandings{}, clock.NewFake(now))
	return svc, pool, userID
}

func count(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(t.Context(), sql, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestCreateStoresEverything(t *testing.T) {
	pseudo := "marie_92"
	svc, pool, userID := setup(t, &pseudo)

	c, err := svc.Create(t.Context(), userID, with(func(d *Draft) {
		d.Title = " Spring run "
	}))
	if err != nil {
		t.Fatal(err)
	}
	if c.ID == "" || c.CreatedAt.IsZero() || !c.EliminationProgressRanking || len(c.Categories) != 3 || c.Categories[0].ID == "" {
		t.Fatalf("challenge %+v, want the ids, timestamps and ranking rule set by the database", c)
	}

	var title, visibility, timezone string
	if err := pool.QueryRow(t.Context(), "SELECT title, visibility, timezone FROM challenges WHERE id = $1 AND created_by = $2", c.ID, userID).Scan(&title, &visibility, &timezone); err != nil {
		t.Fatal(err)
	}
	if title != "Spring run" || visibility != "public" || timezone != "America/Toronto" {
		t.Fatalf("stored %q %s %s, want the trimmed title and the draft", title, visibility, timezone)
	}
	if n := count(t, pool, "SELECT count(*) FROM challenge_creators WHERE challenge_id = $1 AND user_id = $2", c.ID, userID); n != 1 {
		t.Fatalf("%d creator rows, want 1", n)
	}
	if n := count(t, pool, "SELECT count(*) FROM participants WHERE challenge_id = $1 AND user_id = $2 AND status = 'active' AND joined_at = $3", c.ID, userID, now); n != 1 {
		t.Fatalf("%d active participations joined at the clock's now, want 1", n)
	}

	var distance, sport string
	var step float64
	if err := pool.QueryRow(t.Context(), `SELECT
		(SELECT params::text FROM categories WHERE challenge_id = $1 AND type = 'cumulative_distance'),
		(SELECT params->>'sport' FROM categories WHERE challenge_id = $1 AND type = 'elimination'),
		(SELECT (params->>'step_meters')::float8 FROM categories WHERE challenge_id = $1 AND type = 'elimination')`, c.ID).Scan(&distance, &sport, &step); err != nil {
		t.Fatal(err)
	}
	if distance != "{}" || sport != "run" || step != 2000 {
		t.Fatalf("frozen params distance %s sport %s step %v, want no distance factor, run and 2000", distance, sport, step)
	}
}

// TestCreateStoresTheReferenceSport: with the catalogue of the migrations,
// the elimination is run in the reference, no factor is frozen for it, and
// the reference is stored and read back; run when none is given.
func TestCreateStoresTheReferenceSport(t *testing.T) {
	pseudo := "marie_92"
	svc, pool, userID := setup(t, &pseudo)
	tests := []struct {
		reference string
		want      string
	}{
		{reference: "", want: "run"},
		{reference: "ride", want: "ride"},
		{reference: "rowing", want: "rowing"},
		// SC-API-174: paragliding may be the reference.
		{reference: "paragliding", want: "paragliding"},
	}
	for _, tt := range tests {
		t.Run(tt.want, func(t *testing.T) {
			c, err := svc.Create(t.Context(), userID, with(func(d *Draft) {
				if tt.reference != "" {
					d.ReferenceSport = sportCode(tt.reference)
				}
			}))
			if err != nil {
				t.Fatal(err)
			}
			var stored, sport string
			if err := pool.QueryRow(t.Context(), `SELECT c.reference_sport, cat.params->>'sport'
				FROM challenges c JOIN categories cat ON cat.challenge_id = c.id AND cat.type = 'elimination'
				WHERE c.id = $1`, c.ID).Scan(&stored, &sport); err != nil {
				t.Fatal(err)
			}
			if stored != tt.want || sport != tt.want {
				t.Fatalf("stored reference %s, elimination in %s, want %s", stored, sport, tt.want)
			}
			if n := count(t, pool, "SELECT count(*) FROM categories WHERE challenge_id = $1 AND params ? 'factors'", c.ID); n != 0 {
				t.Fatalf("%d categories with factors, want none", n)
			}
			d, err := svc.Get(t.Context(), auth.Actor{ID: userID}, c.ID)
			if err != nil {
				t.Fatal(err)
			}
			if d.ReferenceSport != tt.want {
				t.Fatalf("reference read back %q, want %s", d.ReferenceSport, tt.want)
			}
		})
	}
}

// TestCreateStoresAReferenceWithoutDistance: with the catalogue of the
// migrations, a yoga challenge (no distance, SC-API-212) is created and
// read back with points but no factor frozen anywhere.
func TestCreateStoresAReferenceWithoutDistance(t *testing.T) {
	pseudo := "marie_92"
	svc, pool, userID := setup(t, &pseudo)
	c, err := svc.Create(t.Context(), userID, noDistance("yoga", func(d *Draft) {
		d.Points = points(scoring.CriterionLongestDuration, scoring.CriterionSessionCount)
	}))
	if err != nil {
		t.Fatal(err)
	}
	d, err := svc.Get(t.Context(), auth.Actor{ID: userID}, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if d.ReferenceSport != "yoga" {
		t.Fatalf("reference read back %q, want yoga", d.ReferenceSport)
	}
	if n := count(t, pool, "SELECT count(*) FROM categories WHERE challenge_id = $1", c.ID); n != 2 {
		t.Fatalf("%d categories, want the cumulative time and the points", n)
	}
	if n := count(t, pool, "SELECT count(*) FROM categories WHERE challenge_id = $1 AND params ? 'factors'", c.ID); n != 0 {
		t.Fatalf("%d categories with factors, want none", n)
	}
}

// TestCreateRefusesAReferenceWithoutRequiredDistance: with the catalogue of
// the migrations, other (optional) and an unknown code.
func TestCreateRefusesAReferenceWithoutRequiredDistance(t *testing.T) {
	pseudo := "marie_92"
	svc, pool, userID := setup(t, &pseudo)
	// SC-API-446: the distance of hyrox is optional, as the one of other.
	for _, reference := range []string{"other", "hyrox", "quidditch"} {
		t.Run(reference, func(t *testing.T) {
			_, err := svc.Create(t.Context(), userID, with(func(d *Draft) { d.ReferenceSport = sportCode(reference) }))
			var appErr *apperr.Error
			if !errors.As(err, &appErr) || appErr.Code != apperr.CodeValidationFailed || appErr.Params[apperr.FieldsParam] != "reference_sport" {
				t.Fatalf("error %v, want 400 validation_failed on reference_sport", err)
			}
		})
	}
	if n := count(t, pool, "SELECT count(*) FROM challenges"); n != 0 {
		t.Fatalf("%d challenges stored, want none", n)
	}
}

func TestCreateStoresAPrivateChallenge(t *testing.T) {
	pseudo := "marie_92"
	svc, pool, userID := setup(t, &pseudo)
	desc := "Line 1\nLine 2"
	c, err := svc.Create(t.Context(), userID, with(func(d *Draft) {
		d.Visibility = VisibilityPrivate
		d.MembersCanInvite = true
		d.Description = &desc
	}))
	if err != nil {
		t.Fatal(err)
	}

	var visibility, description string
	var canInvite bool
	var startsAt, endsAt time.Time
	if err := pool.QueryRow(t.Context(), "SELECT visibility, members_can_invite, description, starts_at, ends_at FROM challenges WHERE id = $1", c.ID).
		Scan(&visibility, &canInvite, &description, &startsAt, &endsAt); err != nil {
		t.Fatal(err)
	}
	if visibility != "private" || !canInvite || description != desc {
		t.Fatalf("stored %s, can invite %v, %q, want the private draft", visibility, canInvite, description)
	}
	// The window read back from timestamptz: local midnights of Toronto.
	if !startsAt.Equal(time.Date(2026, 3, 4, 5, 0, 0, 0, time.UTC)) || !endsAt.Equal(time.Date(2026, 4, 15, 4, 0, 0, 0, time.UTC)) {
		t.Fatalf("stored window [%s, %s), want 6 local weeks from 2026-03-04", startsAt, endsAt)
	}

	// The 3 categories, in order, with their frozen params.
	rows, err := pool.Query(t.Context(), "SELECT type, position, params::text FROM categories WHERE challenge_id = $1 ORDER BY position", c.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var typ, params string
		var pos int
		if err := rows.Scan(&typ, &pos, &params); err != nil {
			t.Fatal(err)
		}
		got = append(got, fmt.Sprintf("%d %s", pos, typ))
		if (typ == CategoryCumulativeTime || typ == CategoryCumulativeDistance) && params != "{}" {
			t.Errorf("%s params %s, want {}", typ, params)
		}
	}
	if want := []string{"1 cumulative_time", "2 cumulative_distance", "3 elimination"}; !slices.Equal(got, want) {
		t.Fatalf("categories %v, want %v", got, want)
	}
}

func TestCreateRefusalsStoreNothing(t *testing.T) {
	tests := []struct {
		name     string
		pseudo   *string
		draft    Draft
		wantCode apperr.Code
	}{
		{name: "incomplete profile", draft: valid(), wantCode: apperr.CodeProfileIncomplete},
		{name: "invalid draft", pseudo: new("marie_92"), draft: with(func(d *Draft) { d.Weeks = 0 }), wantCode: apperr.CodeValidationFailed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc, pool, userID := setup(t, tt.pseudo)
			_, err := svc.Create(t.Context(), userID, tt.draft)
			if !errors.Is(err, apperr.New(tt.wantCode, nil)) {
				t.Fatalf("error = %v, want %s", err, tt.wantCode)
			}
			if n := count(t, pool, "SELECT count(*) FROM challenges"); n != 0 {
				t.Fatalf("%d challenges stored, want none", n)
			}
		})
	}
}

// TestCreateIsAtomic makes the last write of the transaction fail (two
// categories of the same type, which the schema refuses), once the
// challenge, its creator and its participation are written: nothing may
// remain.
func TestCreateIsAtomic(t *testing.T) {
	pool := testdb.New(t)
	gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	var userID string
	if err := pool.QueryRow(t.Context(), "INSERT INTO users (auth_subject, pseudo) VALUES ('email|atomic', 'atomic') RETURNING id").Scan(&userID); err != nil {
		t.Fatal(err)
	}

	_, err = NewRepository(gdb).Create(t.Context(), Challenge{
		Title: "Atomic", Visibility: VisibilityPublic, Timezone: "UTC", ReferenceSport: "run",
		StartsAt: now, EndsAt: now.AddDate(0, 0, 14), CreatedBy: userID,
		Categories: []Category{{Type: CategoryCumulativeTime, Position: 1}, {Type: CategoryCumulativeTime, Position: 2}},
	}, now, func(context.Context, Challenge) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "insert categories") {
		t.Fatalf("Create() = %v, want the insert of the categories to fail", err)
	}
	for _, table := range []string{"challenges", "challenge_creators", "participants", "categories"} {
		if n := count(t, pool, "SELECT count(*) FROM "+table); n != 0 {
			t.Errorf("%d rows left in %s after the failed transaction, want 0", n, table)
		}
	}
}

func TestMembershipsListsTheChallengesJoined(t *testing.T) {
	pseudo := "marie_92"
	svc, pool, creatorID := setup(t, &pseudo)
	created, err := svc.Create(t.Context(), creatorID, valid())
	if err != nil {
		t.Fatal(err)
	}
	other := insertTestUser(t, pool, "email|other")
	if _, err := pool.Exec(t.Context(), "UPDATE users SET pseudo = 'other' WHERE id = $1", other); err != nil {
		t.Fatal(err)
	}
	joined, err := svc.Create(t.Context(), other, valid())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), "INSERT INTO participants VALUES ($1, $2, 'abandoned', $3, $3)", joined.ID, creatorID, now); err != nil {
		t.Fatal(err)
	}
	deleted, err := svc.Create(t.Context(), creatorID, valid())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), "UPDATE challenges SET deleted_at = now() WHERE id = $1", deleted.ID); err != nil {
		t.Fatal(err)
	}
	// Not joined: left out.
	if _, err := svc.Create(t.Context(), other, valid()); err != nil {
		t.Fatal(err)
	}

	got, err := svc.Memberships(t.Context(), creatorID)
	if err != nil {
		t.Fatal(err)
	}
	abandonedAt := now
	want := map[string]Membership{
		created.ID: {Creator: true, Participant: ParticipantActive},
		joined.ID:  {Participant: ParticipantAbandoned, AbandonedAt: &abandonedAt},
	}
	if len(got) != len(want) {
		t.Fatalf("Memberships() = %+v, want %d challenges", got, len(want))
	}
	for _, m := range got {
		if w, ok := want[m.ID]; !ok || withoutAbandonedAt(m.Membership) != withoutAbandonedAt(w) || !sameInstant(m.AbandonedAt, w.AbandonedAt) ||
			m.Timezone != created.Timezone || !m.StartsAt.Equal(created.StartsAt) || !m.EndsAt.Equal(created.EndsAt) {
			t.Fatalf("membership %+v, want %+v with the window of the challenge", m, w)
		}
		// The title, the reference sport and the distance category.
		if m.Title != created.Title || m.ReferenceSport != created.ReferenceSport || !m.CumulativeDistance {
			t.Fatalf("membership %+v, want the title %q, the sport %q and the cumulative distance", m, created.Title, created.ReferenceSport)
		}
	}

	// Without a distance category (optional at creation, README §2.1), a
	// challenge is still listed, without the cumulative distance: the week
	// lock reads every challenge joined.
	if _, err := pool.Exec(t.Context(), "DELETE FROM categories WHERE challenge_id = $1 AND type = $2", joined.ID, CategoryCumulativeDistance); err != nil {
		t.Fatal(err)
	}
	got, err = svc.Memberships(t.Context(), creatorID)
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, 0, len(got))
	for _, m := range got {
		ids = append(ids, m.ID)
		if m.ID == joined.ID && m.CumulativeDistance {
			t.Fatalf("membership %+v, want no cumulative distance without its category", m)
		}
	}
	if !slices.Contains(ids, joined.ID) || len(got) != len(want) {
		t.Fatalf("Memberships() = %v, want every challenge joined, %s included", ids, joined.ID)
	}
}

// TestCategoriesSkipTheAttendanceLeft: a CrossFit challenge created before
// SC-API-704 keeps its attendance row until SC-API-672; it is read with its
// WOD alone (README §5.4, Q-U).
func TestCategoriesSkipTheAttendanceLeft(t *testing.T) {
	pseudo := "marie_92"
	_, pool, userID := setup(t, &pseudo)
	gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	var id string
	if err := pool.QueryRow(t.Context(), `INSERT INTO challenges (title, visibility, timezone, reference_sport, starts_at, ends_at, created_by)
		VALUES ('WOD', 'public', 'America/Toronto', 'crossfit', $1, $2, $3) RETURNING id`, now, now.AddDate(0, 0, 14), userID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO categories (challenge_id, type, position) VALUES ($1, 'attendance', 6), ($1, 'wod', 7)`, id); err != nil {
		t.Fatal(err)
	}
	repo := NewRepository(gdb)
	cats, err := repo.Categories(t.Context(), id)
	if err != nil || len(cats) != 1 || cats[0].Type != CategoryWOD {
		t.Fatalf("Categories() = %+v, %v; want the WOD alone", cats, err)
	}
	byID, err := repo.CategoriesOf(t.Context(), []string{id})
	if err != nil || len(byID[id]) != 1 || byID[id][0].Type != CategoryWOD {
		t.Fatalf("CategoriesOf() = %+v, %v; want the WOD alone", byID, err)
	}
}

// withoutAbandonedAt is m without its instant of abandon, compared apart
// (sameInstant): a pointer to a time read back has another location.
func withoutAbandonedAt(m Membership) Membership {
	m.AbandonedAt = nil
	return m
}

// sameInstant reports whether a and b are both nil or the same instant.
func sameInstant(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Equal(*b)
}
