//go:build integration

package invitation

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/damchi/sport-challenge-api/internal/platform/db"
	"github.com/damchi/sport-challenge-api/internal/platform/db/testdb"
)

// setup gives a repository, its pool, a creator and their private challenge,
// where members may invite.
func setup(t *testing.T) (*Repository, *pgxpool.Pool, string, string) {
	t.Helper()
	pool := testdb.New(t)
	gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	creator := insertUser(t, pool, "email|creator")
	var challenge string
	if err := pool.QueryRow(t.Context(), `INSERT INTO challenges (title, visibility, timezone, starts_at, ends_at, created_by)
		VALUES ('Spring', 'private', 'America/Toronto', '2026-03-02 05:00Z', '2026-03-23 04:00Z', $1) RETURNING id`, creator).Scan(&challenge); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), "UPDATE challenges SET members_can_invite = true WHERE id = $1", challenge); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), "INSERT INTO challenge_creators (challenge_id, user_id) VALUES ($1, $2)", challenge, creator); err != nil {
		t.Fatal(err)
	}
	join(t, pool, challenge, creator, "active")
	return NewRepository(gdb), pool, creator, challenge
}

func insertUser(t *testing.T, pool *pgxpool.Pool, subject string) string {
	t.Helper()
	var id string
	if err := pool.QueryRow(t.Context(), "INSERT INTO users (auth_subject) VALUES ($1) RETURNING id", subject).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// join makes user a participant of challenge with status, joined before now.
func join(t *testing.T, pool *pgxpool.Pool, challenge, user, status string) {
	t.Helper()
	var abandonedAt *time.Time
	if status == "abandoned" {
		abandonedAt = &now
	}
	if _, err := pool.Exec(t.Context(), "INSERT INTO participants VALUES ($1, $2, $3, $4, $5)", challenge, user, status, now.Add(-time.Hour), abandonedAt); err != nil {
		t.Fatal(err)
	}
}

func hashOf(token string) []byte {
	h := sha256.Sum256([]byte(token))
	return h[:]
}

func TestRepositoryCreate(t *testing.T) {
	repo, pool, creator, challenge := setup(t)
	inv, err := repo.Create(t.Context(), Invitation{ChallengeID: challenge, InvitedBy: creator, TokenHash: hashOf("t1"), ExpiresAt: deadline, CreatedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	if inv.ID == "" {
		t.Fatal("no id returned")
	}
	var stored []byte
	var expiresAt, createdAt time.Time
	var revoked bool
	if err := pool.QueryRow(t.Context(), "SELECT token_hash, expires_at, created_at, revoked_at IS NOT NULL FROM invitations WHERE id = $1 AND challenge_id = $2 AND invited_by = $3", inv.ID, challenge, creator).
		Scan(&stored, &expiresAt, &createdAt, &revoked); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(stored, hashOf("t1")) || !expiresAt.Equal(deadline) || !createdAt.Equal(now) || revoked {
		t.Fatalf("stored %x, expiring %s, created %s, revoked %v", stored, expiresAt, createdAt, revoked)
	}
}

// TestRepositoryLink links a user to a valid invitation only: unknown,
// expired from the exact expiry, revoked, or to a deleted challenge, it is
// invalid and nothing is linked.
func TestRepositoryLink(t *testing.T) {
	repo, pool, creator, challenge := setup(t)
	guest := insertUser(t, pool, "email|guest")
	for token, revokedAt := range map[string]*time.Time{"valid": nil, "revoked": &now} {
		inv, err := repo.Create(t.Context(), Invitation{ChallengeID: challenge, InvitedBy: creator, TokenHash: hashOf(token), ExpiresAt: deadline, CreatedAt: now.Add(-time.Hour)})
		if err != nil {
			t.Fatal(err)
		}
		if revokedAt != nil {
			if _, err := pool.Exec(t.Context(), "UPDATE invitations SET revoked_at = $1 WHERE id = $2", *revokedAt, inv.ID); err != nil {
				t.Fatal(err)
			}
		}
	}

	invalid := map[string]struct {
		token string
		at    time.Time
	}{
		"unknown":                {token: "nope", at: now},
		"revoked":                {token: "revoked", at: now},
		"at the exact expiry":    {token: "valid", at: deadline},
		"after the expiry":       {token: "valid", at: deadline.Add(time.Hour)},
		"the hash of a hash":     {token: string(hashOf("valid")), at: now},
		"hash of an empty token": {token: "", at: now},
	}
	for name, tc := range invalid {
		if _, err := repo.Link(t.Context(), hashOf(tc.token), guest, tc.at); !errors.Is(err, errInvalid) {
			t.Fatalf("%s: error = %v, want errInvalid", name, err)
		}
	}
	if n := countLinks(t, pool, guest); n != 0 {
		t.Fatalf("%d links after invalid tokens, want none", n)
	}

	for range 2 {
		got, err := repo.Link(t.Context(), hashOf("valid"), guest, deadline.Add(-time.Second))
		if err != nil || got != challenge {
			t.Fatalf("Link() = %q, %v, want %s", got, err, challenge)
		}
	}
	if n := countLinks(t, pool, guest); n != 1 {
		t.Fatalf("%d links after linking twice, want one", n)
	}

	// A deleted challenge invalidates its invitations.
	if _, err := pool.Exec(t.Context(), "UPDATE challenges SET deleted_at = $1 WHERE id = $2", now, challenge); err != nil {
		t.Fatal(err)
	}
	other := insertUser(t, pool, "email|other")
	if _, err := repo.Link(t.Context(), hashOf("valid"), other, now); !errors.Is(err, errInvalid) {
		t.Fatalf("deleted challenge: error = %v, want errInvalid", err)
	}
}

// TestRepositoryLinkAuthorMayStillInvite: an invitation is valid only while
// its author may still invite (README §5.7): a creator, even after
// abandoning; an active participant while members may invite. The links of
// an excluded or abandoned participant give nothing.
func TestRepositoryLinkAuthorMayStillInvite(t *testing.T) {
	tests := []struct {
		name             string
		creator          bool
		status           string // empty: never joined
		membersCanInvite bool
		deleted          bool // the author's account is deleted (anonymized)
		valid            bool
	}{
		{name: "creator", creator: true, status: "active", valid: true},
		{name: "creator who abandoned", creator: true, status: "abandoned", valid: true},
		{name: "active participant, members may invite", status: "active", membersCanInvite: true, valid: true},
		{name: "active participant, members may not invite", status: "active"},
		{name: "abandoned or excluded participant", status: "abandoned", membersCanInvite: true},
		{name: "never joined", membersCanInvite: true},
		// README §2.2: the links of a deleted account are cancelled.
		{name: "creator whose account is deleted", creator: true, status: "active", deleted: true},
		{name: "participant whose account is deleted, members may invite", status: "abandoned", membersCanInvite: true, deleted: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo, pool, _, challenge := setup(t)
			author := insertUser(t, pool, "email|author")
			if tt.creator {
				if _, err := pool.Exec(t.Context(), "INSERT INTO challenge_creators (challenge_id, user_id) VALUES ($1, $2)", challenge, author); err != nil {
					t.Fatal(err)
				}
			}
			if tt.status != "" {
				join(t, pool, challenge, author, tt.status)
			}
			if _, err := pool.Exec(t.Context(), "UPDATE challenges SET members_can_invite = $1 WHERE id = $2", tt.membersCanInvite, challenge); err != nil {
				t.Fatal(err)
			}
			if _, err := repo.Create(t.Context(), Invitation{ChallengeID: challenge, InvitedBy: author, TokenHash: hashOf("t"), ExpiresAt: deadline, CreatedAt: now.Add(-time.Hour)}); err != nil {
				t.Fatal(err)
			}
			// Deleted after creating it: a deleted account creates nothing.
			if tt.deleted {
				if _, err := pool.Exec(t.Context(), "UPDATE users SET anonymized_at = now() WHERE id = $1", author); err != nil {
					t.Fatal(err)
				}
			}
			guest := insertUser(t, pool, "email|guest")
			_, err := repo.Link(t.Context(), hashOf("t"), guest, now)
			if tt.valid && err != nil {
				t.Fatalf("Link() = %v, want linked", err)
			}
			if !tt.valid && !errors.Is(err, errInvalid) {
				t.Fatalf("Link() = %v, want errInvalid", err)
			}
		})
	}
}

func countLinks(t *testing.T, pool *pgxpool.Pool, user string) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(t.Context(), "SELECT count(*) FROM invitation_recipients WHERE user_id = $1", user).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestRepositoryWritesOfADeletedAccount: an account deleted (anonymized)
// before the write, its deletion having erased its invitations and links,
// creates no invitation and opens no link: nothing of it is left behind.
func TestRepositoryWritesOfADeletedAccount(t *testing.T) {
	repo, pool, creator, challenge := setup(t)
	if _, err := repo.Create(t.Context(), Invitation{ChallengeID: challenge, InvitedBy: creator, TokenHash: hashOf("t"), ExpiresAt: deadline, CreatedAt: now.Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	gone := insertUser(t, pool, "email|gone")
	if _, err := pool.Exec(t.Context(), "UPDATE users SET anonymized_at = now() WHERE id = $1", gone); err != nil {
		t.Fatal(err)
	}

	if _, err := repo.Create(t.Context(), Invitation{ChallengeID: challenge, InvitedBy: gone, TokenHash: hashOf("g"), ExpiresAt: deadline, CreatedAt: now}); !errors.Is(err, errAccountDeleted) {
		t.Fatalf("Create() = %v, want errAccountDeleted", err)
	}
	if _, err := repo.Link(t.Context(), hashOf("t"), gone, now); !errors.Is(err, errAccountDeleted) {
		t.Fatalf("Link() = %v, want errAccountDeleted", err)
	}
	var invitations int
	if err := pool.QueryRow(t.Context(), "SELECT count(*) FROM invitations WHERE invited_by = $1", gone).Scan(&invitations); err != nil {
		t.Fatal(err)
	}
	if n := countLinks(t, pool, gone); invitations != 0 || n != 0 {
		t.Fatalf("%d invitations, %d links of the deleted account, want none", invitations, n)
	}
}

// TestRepositoryLinkDuringTheDeletionOfItsAuthor: a link opened while the
// account of its author is deleted waits for the deletion, then is refused;
// one opened just before is waited for, then erased with the rest.
func TestRepositoryLinkDuringTheDeletionOfItsAuthor(t *testing.T) {
	for _, tt := range []struct {
		name        string
		linkFirst   bool
		wantLinkErr error
	}{
		{"the deletion comes first", false, errInvalid},
		{"the link comes first", true, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			repo, pool, creator, challenge := setup(t)
			if _, err := repo.Create(t.Context(), Invitation{ChallengeID: challenge, InvitedBy: creator, TokenHash: hashOf("t"), ExpiresAt: deadline, CreatedAt: now.Add(-time.Hour)}); err != nil {
				t.Fatal(err)
			}
			guest := insertUser(t, pool, "email|guest")
			var linkErr, eraseErr error
			link := func(ctx context.Context) { _, linkErr = repo.Link(ctx, hashOf("t"), guest, now) }
			erase := func(ctx context.Context) { eraseErr = repo.EraseUser(ctx, creator) }
			first, second := erase, link
			if tt.linkFirst {
				first, second = link, erase
			}

			done := make(chan struct{})
			if err := db.InTx(t.Context(), repo.db, func(ctx context.Context) error {
				first(ctx)
				go func() {
					defer close(done)
					second(t.Context())
				}()
				awaitLockWaiter(t, pool)
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			<-done
			if !errors.Is(linkErr, tt.wantLinkErr) || eraseErr != nil {
				t.Fatalf("Link() = %v, want %v; EraseUser() = %v, want nil", linkErr, tt.wantLinkErr, eraseErr)
			}
			var invitations int
			if err := pool.QueryRow(t.Context(), "SELECT count(*) FROM invitations").Scan(&invitations); err != nil {
				t.Fatal(err)
			}
			if links := countLinks(t, pool, guest); invitations != 0 || links != 0 {
				t.Fatalf("%d invitations, %d links left, want none", invitations, links)
			}
		})
	}
}

// awaitLockWaiter waits until a transaction of the database of the test
// waits for a lock.
func awaitLockWaiter(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	giveUp := time.Now().Add(10 * time.Second)
	for {
		var waiting int
		if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting >= 1 {
			return
		}
		if time.Now().After(giveUp) {
			t.Fatal("no transaction waits for a lock")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestRepositoryReschedule: every invitation not revoked takes the new
// expiry, but one created at or after it expires a microsecond after its
// creation, so at once, instead of breaking the check of the table
// (README §2.12, SC-API-588).
func TestRepositoryReschedule(t *testing.T) {
	repo, pool, creator, challenge := setup(t)
	earlier, err := repo.Create(t.Context(), Invitation{ChallengeID: challenge, InvitedBy: creator, TokenHash: hashOf("earlier"), ExpiresAt: deadline, CreatedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	later, err := repo.Create(t.Context(), Invitation{ChallengeID: challenge, InvitedBy: creator, TokenHash: hashOf("later"), ExpiresAt: deadline, CreatedAt: now.Add(2 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	newExpiry := now.Add(time.Hour)
	// Created exactly at the new expiry; and one revoked, left as it is.
	atExpiry, err := repo.Create(t.Context(), Invitation{ChallengeID: challenge, InvitedBy: creator, TokenHash: hashOf("at expiry"), ExpiresAt: deadline, CreatedAt: newExpiry})
	if err != nil {
		t.Fatal(err)
	}
	revoked, err := repo.Create(t.Context(), Invitation{ChallengeID: challenge, InvitedBy: creator, TokenHash: hashOf("revoked"), ExpiresAt: deadline, CreatedAt: now.Add(3 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), "UPDATE invitations SET revoked_at = created_at WHERE id = $1", revoked.ID); err != nil {
		t.Fatal(err)
	}
	if err := repo.Reschedule(t.Context(), challenge, newExpiry); err != nil {
		t.Fatal(err)
	}
	expiryOf := func(id string) time.Time {
		t.Helper()
		var expiresAt time.Time
		if err := pool.QueryRow(t.Context(), "SELECT expires_at FROM invitations WHERE id = $1", id).Scan(&expiresAt); err != nil {
			t.Fatal(err)
		}
		return expiresAt
	}
	if got := expiryOf(earlier.ID); !got.Equal(newExpiry) {
		t.Fatalf("invitation created before the new expiry expires at %s, want %s", got, newExpiry)
	}
	if got, want := expiryOf(later.ID), now.Add(2*time.Hour+time.Microsecond); !got.Equal(want) {
		t.Fatalf("invitation created after the new expiry expires at %s, want %s, at once", got, want)
	}
	if got, want := expiryOf(atExpiry.ID), newExpiry.Add(time.Microsecond); !got.Equal(want) {
		t.Fatalf("invitation created at the new expiry expires at %s, want %s, at once", got, want)
	}
	if got := expiryOf(revoked.ID); !got.Equal(deadline) {
		t.Fatalf("revoked invitation expires at %s, want %s, untouched", got, deadline)
	}
}
