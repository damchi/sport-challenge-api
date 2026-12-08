package challenge

import (
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/scoring"
)

func TestRoleOf(t *testing.T) {
	tests := []struct {
		name string
		m    Membership
		want Role
	}{
		{name: "nothing: outsider", m: Membership{}, want: RoleOutsider},
		{name: "invited", m: Membership{Invited: true}, want: RoleInvited},
		{name: "active participant", m: Membership{Participant: ParticipantActive}, want: RoleParticipant},
		{name: "abandoned participant", m: Membership{Participant: ParticipantAbandoned}, want: RoleAbandoned},
		{name: "creator", m: Membership{Creator: true, Participant: ParticipantActive}, want: RoleCreator},
		// A creator stays a creator even after abandoning: they can still
		// delete the challenge.
		{name: "creator who abandoned", m: Membership{Creator: true, Participant: ParticipantAbandoned}, want: RoleCreator},
		// An invitation does not outrank a participation.
		{name: "invited and participant", m: Membership{Invited: true, Participant: ParticipantActive}, want: RoleParticipant},
		{name: "invited after abandoning", m: Membership{Invited: true, Participant: ParticipantAbandoned}, want: RoleAbandoned},
		// A status the policy does not know grants nothing (the database
		// CHECK only allows active and abandoned).
		{name: "unknown status", m: Membership{Participant: "excluded"}, want: RoleOutsider},
		{name: "unknown status and invited", m: Membership{Participant: "bogus", Invited: true}, want: RoleInvited},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := RoleOf(tt.m); got != tt.want {
				t.Fatalf("RoleOf(%+v) = %v, want %v", tt.m, got, tt.want)
			}
		})
	}
}

// TestReaderRole: an admin reads as a creator does (RoleAdmin) whatever
// their membership, a creator they are excepted; anyone else reads with the
// role of their membership.
func TestReaderRole(t *testing.T) {
	tests := []struct {
		name  string
		m     Membership
		admin bool
		want  Role
	}{
		{name: "outsider", m: outsider, want: RoleOutsider},
		{name: "invited", m: invited, want: RoleInvited},
		{name: "creator", m: creatorActive, want: RoleCreator},
		{name: "admin outsider", m: outsider, admin: true, want: RoleAdmin},
		{name: "admin invited", m: invited, admin: true, want: RoleAdmin},
		{name: "admin participant", m: active, admin: true, want: RoleAdmin},
		{name: "admin abandoned", m: abandoned, admin: true, want: RoleAdmin},
		{name: "admin creator", m: creatorActive, admin: true, want: RoleCreator},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ReaderRole(tt.m, tt.admin); got != tt.want {
				t.Fatalf("ReaderRole(%+v, %v) = %v, want %v", tt.m, tt.admin, got, tt.want)
			}
		})
	}
}

// TestRoleAdminWritesNothing: the admin role reads only; every write of the
// existing routes stays refused to it (README §2.12).
func TestRoleAdminWritesNothing(t *testing.T) {
	if CanEdit(RoleAdmin) || CanExclude(RoleAdmin) || CanAddCreator(RoleAdmin) || CanDelete(RoleAdmin) {
		t.Fatal("RoleAdmin may edit, exclude, add a creator or delete")
	}
	if CanInvite(RoleAdmin, true) {
		t.Fatal("RoleAdmin may invite")
	}
	if err := RequireEdit(RoleAdmin); !errors.Is(err, apperr.New(apperr.CodeForbidden, nil)) {
		t.Fatalf("RequireEdit(RoleAdmin) = %v, want forbidden", err)
	}
}

// TestCanView follows the rights matrix of README §5.7: a public challenge
// is visible to every logged-in user; a private one to its creators,
// participants (abandoned included) and invited users only.
func TestCanView(t *testing.T) {
	tests := []struct {
		name       string
		role       Role
		visibility string
		want       bool
	}{
		{name: "creator, public", role: RoleCreator, visibility: VisibilityPublic, want: true},
		{name: "participant, public", role: RoleParticipant, visibility: VisibilityPublic, want: true},
		{name: "abandoned, public", role: RoleAbandoned, visibility: VisibilityPublic, want: true},
		{name: "invited, public", role: RoleInvited, visibility: VisibilityPublic, want: true},
		{name: "outsider, public", role: RoleOutsider, visibility: VisibilityPublic, want: true},
		{name: "creator, private", role: RoleCreator, visibility: VisibilityPrivate, want: true},
		{name: "participant, private", role: RoleParticipant, visibility: VisibilityPrivate, want: true},
		{name: "abandoned, private", role: RoleAbandoned, visibility: VisibilityPrivate, want: true},
		{name: "invited, private", role: RoleInvited, visibility: VisibilityPrivate, want: true},
		{name: "outsider, private", role: RoleOutsider, visibility: VisibilityPrivate, want: false},
		{name: "creator, unlisted", role: RoleCreator, visibility: "unlisted", want: false},
		{name: "participant, unlisted", role: RoleParticipant, visibility: "unlisted", want: false},
		{name: "abandoned, unlisted", role: RoleAbandoned, visibility: "unlisted", want: false},
		{name: "invited, unlisted", role: RoleInvited, visibility: "unlisted", want: false},
		{name: "outsider, unlisted", role: RoleOutsider, visibility: "unlisted", want: false},
		{name: "creator, empty", role: RoleCreator, visibility: "", want: false},
		{name: "outsider, empty", role: RoleOutsider, visibility: "", want: false},
		// An admin reads every challenge (README §2.12), but only of a known
		// visibility.
		{name: "admin, public", role: RoleAdmin, visibility: VisibilityPublic, want: true},
		{name: "admin, private", role: RoleAdmin, visibility: VisibilityPrivate, want: true},
		{name: "admin, unlisted", role: RoleAdmin, visibility: "unlisted", want: false},
		{name: "role 99, private", role: Role(99), visibility: VisibilityPrivate, want: false},
		{name: "role -1, private", role: Role(-1), visibility: VisibilityPrivate, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := CanView(tt.role, tt.visibility); got != tt.want {
				t.Fatalf("CanView(%v, %q) = %v, want %v", tt.role, tt.visibility, got, tt.want)
			}
		})
	}
}

func TestRequireView(t *testing.T) {
	tests := []struct {
		name       string
		role       Role
		visibility string
		wantFound  bool
	}{
		{name: "outsider, public", role: RoleOutsider, visibility: VisibilityPublic, wantFound: true},
		{name: "invited, private", role: RoleInvited, visibility: VisibilityPrivate, wantFound: true},
		{name: "creator, private", role: RoleCreator, visibility: VisibilityPrivate, wantFound: true},
		{name: "abandoned, private (still reads it)", role: RoleAbandoned, visibility: VisibilityPrivate, wantFound: true},
		// Forbidden: not found, never forbidden, so the existence of the
		// challenge is not revealed.
		{name: "outsider, private", role: RoleOutsider, visibility: VisibilityPrivate},
		{name: "creator, unknown visibility", role: RoleCreator, visibility: "unlisted"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := RequireView(tt.role, tt.visibility)
			if tt.wantFound {
				if err != nil {
					t.Fatalf("RequireView() = %v, want nil", err)
				}
				return
			}
			var appErr *apperr.Error
			if !errors.As(err, &appErr) || appErr.Code != apperr.CodeChallengeNotFound || appErr.Status != http.StatusNotFound {
				t.Fatalf("RequireView() = %v, want 404 challenge_not_found", err)
			}
		})
	}
}

// TestCanEdit: creators only (README §5.7), every other role forbidden.
func TestCanEdit(t *testing.T) {
	for role, want := range map[Role]bool{
		RoleCreator:     true,
		RoleParticipant: false,
		RoleAbandoned:   false,
		RoleInvited:     false,
		RoleOutsider:    false,
		Role(99):        false,
	} {
		if got := CanEdit(role); got != want {
			t.Errorf("CanEdit(%d) = %v, want %v", role, got, want)
		}
	}
}

func TestAdminRefusal(t *testing.T) {
	if err := AdminRefusal(true); err != nil {
		t.Fatalf("admin refused: %v", err)
	}
	err := AdminRefusal(false)
	var appErr *apperr.Error
	if !errors.As(err, &appErr) || appErr.Code != apperr.CodeNotFound || appErr.Status != http.StatusNotFound {
		t.Fatalf("AdminRefusal(false) = %v, want 404 not_found", err)
	}
}

func TestRequireEdit(t *testing.T) {
	if err := RequireEdit(RoleCreator); err != nil {
		t.Fatalf("creator refused: %v", err)
	}
	err := RequireEdit(RoleParticipant)
	var appErr *apperr.Error
	if !errors.As(err, &appErr) || appErr.Code != apperr.CodeForbidden || appErr.Status != http.StatusForbidden {
		t.Fatalf("RequireEdit(participant) = %v, want 403 forbidden", err)
	}
}

var (
	outsider         = Membership{}
	invited          = Membership{Invited: true}
	active           = Membership{Participant: ParticipantActive}
	abandoned        = Membership{Participant: ParticipantAbandoned}
	creatorActive    = Membership{Creator: true, Participant: ParticipantActive}
	creatorAbandoned = Membership{Creator: true, Participant: ParticipantAbandoned}
	creatorNotJoined = Membership{Creator: true}
	unknownStatus    = Membership{Participant: "bogus"}
)

// TestJoinRefusal gives the reason of every refusal, in order: not visible
// (404), already in (409), abandoned for good (422), closed from the exact
// end of week 1 (422). CanJoin is the same rule without the reason.
func TestJoinRefusal(t *testing.T) {
	deadline := time.Date(2026, 3, 9, 4, 0, 0, 0, time.UTC)
	before, at := deadline.Add(-time.Second), deadline
	tests := []struct {
		name       string
		m          Membership
		visibility string
		now        time.Time
		want       apperr.Code // empty: may join
	}{
		{name: "outsider, public, one second before", m: outsider, visibility: VisibilityPublic, now: before},
		{name: "invited, public", m: invited, visibility: VisibilityPublic, now: before},
		{name: "invited, private", m: invited, visibility: VisibilityPrivate, now: before},
		{name: "unknown status counts as outsider", m: unknownStatus, visibility: VisibilityPublic, now: before},
		{name: "outsider, private: not found", m: outsider, visibility: VisibilityPrivate, now: before, want: apperr.CodeChallengeNotFound},
		{name: "outsider, private, after the deadline: still not found", m: outsider, visibility: VisibilityPrivate, now: at, want: apperr.CodeChallengeNotFound},
		{name: "unknown visibility", m: outsider, visibility: "unlisted", now: before, want: apperr.CodeChallengeNotFound},
		{name: "active participant", m: active, visibility: VisibilityPublic, now: before, want: apperr.CodeAlreadyParticipant},
		{name: "active, after the deadline", m: active, visibility: VisibilityPublic, now: at, want: apperr.CodeAlreadyParticipant},
		{name: "active creator", m: creatorActive, visibility: VisibilityPrivate, now: before, want: apperr.CodeAlreadyParticipant},
		{name: "creator without participation", m: creatorNotJoined, visibility: VisibilityPublic, now: before, want: apperr.CodeAlreadyParticipant},
		{name: "abandoned: final", m: abandoned, visibility: VisibilityPublic, now: before, want: apperr.CodeParticipationAbandoned},
		{name: "abandoned, private, after the deadline", m: abandoned, visibility: VisibilityPrivate, now: at, want: apperr.CodeParticipationAbandoned},
		{name: "creator who abandoned: final too", m: creatorAbandoned, visibility: VisibilityPublic, now: before, want: apperr.CodeParticipationAbandoned},
		{name: "at the exact deadline", m: outsider, visibility: VisibilityPublic, now: at, want: apperr.CodeRegistrationClosed},
		{name: "invited, private, at the deadline", m: invited, visibility: VisibilityPrivate, now: at, want: apperr.CodeRegistrationClosed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := JoinRefusal(tt.m, tt.visibility, tt.now, deadline)
			if can := CanJoin(tt.m, tt.visibility, tt.now, deadline); can != (tt.want == "") {
				t.Fatalf("CanJoin() = %v, want %v", can, tt.want == "")
			}
			if tt.want == "" {
				if err != nil {
					t.Fatalf("JoinRefusal() = %v, want nil", err)
				}
				return
			}
			if !errors.Is(err, apperr.New(tt.want, nil)) {
				t.Fatalf("JoinRefusal() = %v, want %s", err, tt.want)
			}
		})
	}
}

// TestAbandonRefusal: an active participant may abandon until the end of
// the challenge; abandoning again changes nothing; a hidden challenge is not
// found, a visible one without participation has nothing to abandon.
func TestAbandonRefusal(t *testing.T) {
	endsAt := time.Date(2026, 3, 23, 4, 0, 0, 0, time.UTC)
	before, at := endsAt.Add(-time.Second), endsAt
	tests := []struct {
		name       string
		m          Membership
		visibility string
		now        time.Time
		wantNoop   bool
		want       apperr.Code // empty: abandon
	}{
		{name: "active, one second before the end", m: active, visibility: VisibilityPublic, now: before},
		{name: "active creator: keeps the creator role", m: creatorActive, visibility: VisibilityPrivate, now: before},
		{name: "already abandoned: nothing to do", m: abandoned, visibility: VisibilityPublic, now: before, wantNoop: true},
		{name: "already abandoned, after the end", m: abandoned, visibility: VisibilityPublic, now: at, wantNoop: true},
		{name: "already abandoned a private challenge: still visible, nothing to do", m: abandoned, visibility: VisibilityPrivate, now: before, wantNoop: true},
		{name: "creator who abandoned: nothing to do", m: creatorAbandoned, visibility: VisibilityPublic, now: before, wantNoop: true},
		{name: "at the exact end", m: active, visibility: VisibilityPublic, now: at, want: apperr.CodeChallengeEnded},
		{name: "outsider of a public challenge", m: outsider, visibility: VisibilityPublic, now: before, want: apperr.CodeNotFound},
		{name: "invited, never joined", m: invited, visibility: VisibilityPrivate, now: before, want: apperr.CodeNotFound},
		{name: "creator without participation", m: creatorNotJoined, visibility: VisibilityPublic, now: before, want: apperr.CodeNotFound},
		{name: "outsider of a private challenge: hidden", m: outsider, visibility: VisibilityPrivate, now: before, want: apperr.CodeChallengeNotFound},
		{name: "unknown status: no participation", m: unknownStatus, visibility: VisibilityPublic, now: before, want: apperr.CodeNotFound},
		{name: "unknown visibility: hidden", m: active, visibility: "unlisted", now: before, want: apperr.CodeChallengeNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			noop, err := AbandonRefusal(tt.m, tt.visibility, tt.now, endsAt)
			if noop != tt.wantNoop {
				t.Fatalf("noop = %v, want %v", noop, tt.wantNoop)
			}
			if tt.want == "" {
				if err != nil {
					t.Fatalf("AbandonRefusal() = %v, want nil", err)
				}
				return
			}
			if !errors.Is(err, apperr.New(tt.want, nil)) {
				t.Fatalf("AbandonRefusal() = %v, want %s", err, tt.want)
			}
		})
	}
}

// TestCanExclude: creators only (README §5.7), every other role forbidden.
func TestCanExclude(t *testing.T) {
	for role, want := range map[Role]bool{
		RoleCreator: true, RoleParticipant: false, RoleAbandoned: false,
		RoleInvited: false, RoleOutsider: false, Role(99): false,
	} {
		if got := CanExclude(role); got != want {
			t.Errorf("CanExclude(%d) = %v, want %v", role, got, want)
		}
	}
}

// TestExcludeRefusal checks the actor, then the target: hidden challenge
// (404), not a creator (403), creator target (422), no participation (404),
// already out (nothing to do), finished (422).
func TestExcludeRefusal(t *testing.T) {
	endsAt := time.Date(2026, 3, 23, 4, 0, 0, 0, time.UTC)
	before, at := endsAt.Add(-time.Second), endsAt
	tests := []struct {
		name       string
		actor      Membership
		target     Membership
		visibility string
		now        time.Time
		wantNoop   bool
		want       apperr.Code // empty: exclude
	}{
		{name: "creator excludes an active participant", actor: creatorActive, target: active, visibility: VisibilityPublic, now: before},
		{name: "creator who abandoned keeps the right", actor: creatorAbandoned, target: active, visibility: VisibilityPrivate, now: before},
		{name: "target already abandoned: nothing to do", actor: creatorActive, target: abandoned, visibility: VisibilityPublic, now: before, wantNoop: true},
		{name: "target already abandoned, after the end", actor: creatorActive, target: abandoned, visibility: VisibilityPublic, now: at, wantNoop: true},
		{name: "at the exact end", actor: creatorActive, target: active, visibility: VisibilityPublic, now: at, want: apperr.CodeChallengeEnded},
		{name: "target is a creator", actor: creatorActive, target: creatorActive, visibility: VisibilityPublic, now: before, want: apperr.CodeCannotExcludeCreator},
		{name: "target is a creator who abandoned", actor: creatorActive, target: creatorAbandoned, visibility: VisibilityPublic, now: before, want: apperr.CodeCannotExcludeCreator},
		{name: "target never joined", actor: creatorActive, target: outsider, visibility: VisibilityPublic, now: before, want: apperr.CodeNotFound},
		{name: "target account deleted: as if it never joined", actor: creatorActive, target: Membership{Participant: ParticipantAbandoned, AccountDeleted: true}, visibility: VisibilityPublic, now: before, want: apperr.CodeNotFound},
		{name: "target account deleted, still active after the end", actor: creatorActive, target: Membership{Participant: ParticipantActive, AccountDeleted: true}, visibility: VisibilityPublic, now: at, want: apperr.CodeNotFound},
		{name: "target account deleted, a creator", actor: creatorActive, target: Membership{Creator: true, Participant: ParticipantActive, AccountDeleted: true}, visibility: VisibilityPublic, now: at, want: apperr.CodeNotFound},
		{name: "participant: forbidden", actor: active, target: active, visibility: VisibilityPublic, now: before, want: apperr.CodeForbidden},
		{name: "outsider of a public challenge: forbidden", actor: outsider, target: active, visibility: VisibilityPublic, now: before, want: apperr.CodeForbidden},
		{name: "outsider of a private challenge: hidden", actor: outsider, target: active, visibility: VisibilityPrivate, now: before, want: apperr.CodeChallengeNotFound},
		{name: "abandoned participant: forbidden", actor: abandoned, target: active, visibility: VisibilityPublic, now: before, want: apperr.CodeForbidden},
		{name: "invited, private: forbidden", actor: invited, target: active, visibility: VisibilityPrivate, now: before, want: apperr.CodeForbidden},
		{name: "participant, private: forbidden", actor: active, target: active, visibility: VisibilityPrivate, now: before, want: apperr.CodeForbidden},
		{name: "target only invited", actor: creatorActive, target: invited, visibility: VisibilityPrivate, now: before, want: apperr.CodeNotFound},
		{name: "target with an unknown status", actor: creatorActive, target: unknownStatus, visibility: VisibilityPublic, now: before, want: apperr.CodeNotFound},
		{name: "unknown visibility: hidden", actor: creatorActive, target: active, visibility: "unlisted", now: before, want: apperr.CodeChallengeNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			noop, err := ExcludeRefusal(tt.actor, tt.target, tt.visibility, tt.now, endsAt)
			if noop != tt.wantNoop {
				t.Fatalf("noop = %v, want %v", noop, tt.wantNoop)
			}
			if tt.want == "" {
				if err != nil {
					t.Fatalf("ExcludeRefusal() = %v, want nil", err)
				}
				return
			}
			if !errors.Is(err, apperr.New(tt.want, nil)) {
				t.Fatalf("ExcludeRefusal() = %v, want %s", err, tt.want)
			}
		})
	}
}

// TestCanAddCreator: creators only (README §5.7), every other role forbidden.
func TestCanAddCreator(t *testing.T) {
	for role, want := range map[Role]bool{
		RoleCreator: true, RoleParticipant: false, RoleAbandoned: false,
		RoleInvited: false, RoleOutsider: false, Role(99): false,
	} {
		if got := CanAddCreator(role); got != want {
			t.Errorf("CanAddCreator(%d) = %v, want %v", role, got, want)
		}
	}
}

// TestAddCreatorRefusal checks the actor, then the target: hidden (404), not
// a creator (403), already a creator (nothing to do), not an active
// participant (422), finished (422).
func TestAddCreatorRefusal(t *testing.T) {
	endsAt := time.Date(2026, 3, 23, 4, 0, 0, 0, time.UTC)
	before, at := endsAt.Add(-time.Second), endsAt
	tests := []struct {
		name       string
		actor      Membership
		target     Membership
		visibility string
		now        time.Time
		wantNoop   bool
		want       apperr.Code // empty: add
	}{
		{name: "creator adds an active participant", actor: creatorActive, target: active, visibility: VisibilityPublic, now: before},
		{name: "creator who abandoned keeps the right", actor: creatorAbandoned, target: active, visibility: VisibilityPrivate, now: before},
		{name: "already a creator: nothing to do", actor: creatorActive, target: creatorActive, visibility: VisibilityPublic, now: before, wantNoop: true},
		{name: "already a creator, after the end", actor: creatorActive, target: creatorAbandoned, visibility: VisibilityPublic, now: at, wantNoop: true},
		{name: "target abandoned", actor: creatorActive, target: abandoned, visibility: VisibilityPublic, now: before, want: apperr.CodeNotActiveParticipant},
		{name: "target never joined", actor: creatorActive, target: outsider, visibility: VisibilityPublic, now: before, want: apperr.CodeNotActiveParticipant},
		{name: "target account deleted, still active: as if it never joined", actor: creatorActive, target: Membership{Participant: ParticipantActive, AccountDeleted: true}, visibility: VisibilityPublic, now: before, want: apperr.CodeNotActiveParticipant},
		{name: "target account deleted, a creator: as if it never joined", actor: creatorActive, target: Membership{Creator: true, Participant: ParticipantActive, AccountDeleted: true}, visibility: VisibilityPublic, now: at, want: apperr.CodeNotActiveParticipant},
		{name: "target only invited", actor: creatorActive, target: invited, visibility: VisibilityPrivate, now: before, want: apperr.CodeNotActiveParticipant},
		{name: "at the exact end", actor: creatorActive, target: active, visibility: VisibilityPublic, now: at, want: apperr.CodeChallengeEnded},
		{name: "participant: forbidden", actor: active, target: active, visibility: VisibilityPublic, now: before, want: apperr.CodeForbidden},
		{name: "abandoned: forbidden", actor: abandoned, target: active, visibility: VisibilityPrivate, now: before, want: apperr.CodeForbidden},
		{name: "outsider of a public challenge: forbidden", actor: outsider, target: active, visibility: VisibilityPublic, now: before, want: apperr.CodeForbidden},
		{name: "outsider of a private challenge: hidden", actor: outsider, target: active, visibility: VisibilityPrivate, now: before, want: apperr.CodeChallengeNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			noop, err := AddCreatorRefusal(tt.actor, tt.target, tt.visibility, tt.now, endsAt)
			if noop != tt.wantNoop {
				t.Fatalf("noop = %v, want %v", noop, tt.wantNoop)
			}
			if tt.want == "" {
				if err != nil {
					t.Fatalf("AddCreatorRefusal() = %v, want nil", err)
				}
				return
			}
			if !errors.Is(err, apperr.New(tt.want, nil)) {
				t.Fatalf("AddCreatorRefusal() = %v, want %s", err, tt.want)
			}
		})
	}
}

// TestDeleteRefusal: any creator may delete, at any time (README §2.1),
// even after abandoning; a visible non-creator is forbidden, a hidden
// challenge not found.
func TestDeleteRefusal(t *testing.T) {
	tests := []struct {
		name       string
		m          Membership
		visibility string
		want       apperr.Code // empty: delete
	}{
		{name: "creator", m: creatorActive, visibility: VisibilityPublic},
		{name: "creator who abandoned", m: creatorAbandoned, visibility: VisibilityPrivate},
		{name: "participant: forbidden", m: active, visibility: VisibilityPublic, want: apperr.CodeForbidden},
		{name: "abandoned: forbidden", m: abandoned, visibility: VisibilityPrivate, want: apperr.CodeForbidden},
		{name: "invited: forbidden", m: invited, visibility: VisibilityPrivate, want: apperr.CodeForbidden},
		{name: "outsider of a public challenge: forbidden", m: outsider, visibility: VisibilityPublic, want: apperr.CodeForbidden},
		{name: "outsider of a private challenge: hidden", m: outsider, visibility: VisibilityPrivate, want: apperr.CodeChallengeNotFound},
		{name: "unknown visibility: hidden", m: creatorActive, visibility: "unlisted", want: apperr.CodeChallengeNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := DeleteRefusal(tt.m, tt.visibility)
			can := CanDelete(RoleOf(tt.m))
			if tt.want == "" && !can {
				t.Fatal("CanDelete() = false for an allowed delete")
			}
			if tt.want == apperr.CodeForbidden && can {
				t.Fatal("CanDelete() = true for a forbidden delete")
			}
			if tt.want == "" {
				if err != nil {
					t.Fatalf("DeleteRefusal() = %v, want nil", err)
				}
				return
			}
			if !errors.Is(err, apperr.New(tt.want, nil)) {
				t.Fatalf("DeleteRefusal() = %v, want %s", err, tt.want)
			}
		})
	}
}

// TestCanInvite follows the rights matrix of README §5.7: creators, even
// after abandoning; active participants only when members may invite.
func TestCanInvite(t *testing.T) {
	tests := []struct {
		role             Role
		membersCanInvite bool
		want             bool
	}{
		{role: RoleCreator, want: true},
		{role: RoleCreator, membersCanInvite: true, want: true},
		{role: RoleParticipant, membersCanInvite: true, want: true},
		{role: RoleParticipant},
		{role: RoleAbandoned, membersCanInvite: true},
		{role: RoleInvited, membersCanInvite: true},
		{role: RoleOutsider, membersCanInvite: true},
		{role: Role(99), membersCanInvite: true},
	}
	for _, tt := range tests {
		if got := CanInvite(tt.role, tt.membersCanInvite); got != tt.want {
			t.Errorf("CanInvite(%v, %v) = %v, want %v", tt.role, tt.membersCanInvite, got, tt.want)
		}
	}
}

// TestInviteRefusal gives the reason of every refusal, in order: not visible
// (404), not allowed to invite (403), registration closed from the exact end
// of week 1, when an invitation would already be expired (422).
func TestInviteRefusal(t *testing.T) {
	deadline := time.Date(2026, 3, 9, 4, 0, 0, 0, time.UTC)
	before, at := deadline.Add(-time.Second), deadline
	tests := []struct {
		name             string
		m                Membership
		visibility       string
		membersCanInvite bool
		now              time.Time
		want             apperr.Code // empty: may invite
	}{
		{name: "creator, private", m: creatorActive, visibility: VisibilityPrivate, now: before},
		{name: "creator who abandoned", m: creatorAbandoned, visibility: VisibilityPrivate, now: before},
		{name: "creator, public", m: creatorActive, visibility: VisibilityPublic, now: before},
		{name: "participant when members may invite", m: active, visibility: VisibilityPrivate, membersCanInvite: true, now: before},
		{name: "participant: forbidden", m: active, visibility: VisibilityPrivate, now: before, want: apperr.CodeForbidden},
		{name: "abandoned participant: forbidden", m: abandoned, visibility: VisibilityPrivate, membersCanInvite: true, now: before, want: apperr.CodeForbidden},
		{name: "invited: forbidden", m: invited, visibility: VisibilityPrivate, membersCanInvite: true, now: before, want: apperr.CodeForbidden},
		{name: "outsider of a public challenge: forbidden", m: outsider, visibility: VisibilityPublic, membersCanInvite: true, now: before, want: apperr.CodeForbidden},
		{name: "outsider of a private challenge: hidden", m: outsider, visibility: VisibilityPrivate, membersCanInvite: true, now: before, want: apperr.CodeChallengeNotFound},
		{name: "unknown visibility: hidden", m: creatorActive, visibility: "unlisted", now: before, want: apperr.CodeChallengeNotFound},
		{name: "creator at the exact deadline", m: creatorActive, visibility: VisibilityPrivate, now: at, want: apperr.CodeRegistrationClosed},
		{name: "forbidden before closed", m: active, visibility: VisibilityPrivate, now: at, want: apperr.CodeForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := InviteRefusal(tt.m, tt.visibility, tt.membersCanInvite, tt.now, deadline)
			if tt.want == "" {
				if err != nil {
					t.Fatalf("InviteRefusal() = %v, want nil", err)
				}
				return
			}
			if !errors.Is(err, apperr.New(tt.want, nil)) {
				t.Fatalf("InviteRefusal() = %v, want %s", err, tt.want)
			}
		})
	}
}

func TestParticipantsRefusal(t *testing.T) {
	tests := []struct {
		name       string
		m          Membership
		admin      bool
		visibility string
		want       apperr.Code // empty: listed
	}{
		{name: "admin outsider of a private challenge", m: outsider, admin: true, visibility: VisibilityPrivate},
		{name: "admin invited to a private challenge", m: invited, admin: true, visibility: VisibilityPrivate},
		{name: "admin, unknown visibility: hidden", m: outsider, admin: true, visibility: "unlisted", want: apperr.CodeChallengeNotFound},
		{name: "outsider of a public challenge", m: outsider, visibility: VisibilityPublic},
		{name: "creator of a private challenge", m: creatorActive, visibility: VisibilityPrivate},
		{name: "creator who abandoned", m: creatorAbandoned, visibility: VisibilityPrivate},
		{name: "participant of a private challenge", m: active, visibility: VisibilityPrivate},
		{name: "abandoned participant of a private challenge", m: abandoned, visibility: VisibilityPrivate},
		{name: "invited to a private challenge", m: invited, visibility: VisibilityPrivate},
		{name: "outsider of a private challenge: hidden", m: outsider, visibility: VisibilityPrivate, want: apperr.CodeChallengeNotFound},
		{name: "unknown visibility: hidden", m: creatorActive, visibility: "unlisted", want: apperr.CodeChallengeNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ParticipantsRefusal(tt.m, tt.admin, tt.visibility)
			if tt.want == "" {
				if err != nil {
					t.Fatalf("ParticipantsRefusal() = %v, want nil", err)
				}
				return
			}
			if !errors.Is(err, apperr.New(tt.want, nil)) {
				t.Fatalf("ParticipantsRefusal() = %v, want %s", err, tt.want)
			}
		})
	}
}

// TestCanViewActivities follows the rights matrix of README §5.7: the
// activities of a participant are shown to the participants of the challenge
// (abandoned included) and its creators, never to an invited user nor an
// outsider.
func TestCanViewActivities(t *testing.T) {
	tests := []struct {
		role Role
		want bool
	}{
		{role: RoleCreator, want: true},
		{role: RoleParticipant, want: true},
		{role: RoleAbandoned, want: true},
		{role: RoleInvited},
		{role: RoleOutsider},
		{role: RoleAdmin, want: true},
		{role: Role(99)},
	}
	for _, tt := range tests {
		if got := CanViewActivities(tt.role); got != tt.want {
			t.Errorf("CanViewActivities(%v) = %v, want %v", tt.role, got, tt.want)
		}
	}
}

func TestActivitiesRefusal(t *testing.T) {
	tests := []struct {
		name       string
		actor      Membership
		admin      bool
		target     Membership
		visibility string
		want       apperr.Code // empty: visible
	}{
		{name: "admin outsider, private", actor: outsider, admin: true, target: active, visibility: VisibilityPrivate},
		{name: "admin outsider, public", actor: outsider, admin: true, target: abandoned, visibility: VisibilityPublic},
		{name: "admin invited, private", actor: invited, admin: true, target: active, visibility: VisibilityPrivate},
		{name: "admin, target who never joined", actor: outsider, admin: true, target: outsider, visibility: VisibilityPrivate, want: apperr.CodeNotFound},
		{name: "admin, target account deleted", actor: outsider, admin: true, target: Membership{Participant: ParticipantActive, AccountDeleted: true}, visibility: VisibilityPrivate, want: apperr.CodeNotFound},
		{name: "admin, unknown visibility: hidden", actor: outsider, admin: true, target: active, visibility: "unlisted", want: apperr.CodeChallengeNotFound},
		{name: "participant, public", actor: active, target: active, visibility: VisibilityPublic},
		{name: "participant, private", actor: active, target: active, visibility: VisibilityPrivate},
		{name: "abandoned participant, private", actor: abandoned, target: active, visibility: VisibilityPrivate},
		{name: "creator, private", actor: creatorActive, target: active, visibility: VisibilityPrivate},
		{name: "creator who abandoned", actor: creatorAbandoned, target: active, visibility: VisibilityPrivate},
		{name: "target who abandoned (or was excluded)", actor: active, target: abandoned, visibility: VisibilityPrivate},
		{name: "target creator", actor: active, target: creatorActive, visibility: VisibilityPublic},
		{name: "own activities", actor: active, target: active, visibility: VisibilityPublic},
		{name: "outsider of a public challenge: leaderboard only", actor: outsider, target: active, visibility: VisibilityPublic, want: apperr.CodeNotFound},
		{name: "invited to a private challenge: leaderboard only", actor: invited, target: active, visibility: VisibilityPrivate, want: apperr.CodeNotFound},
		{name: "outsider of a private challenge: hidden", actor: outsider, target: active, visibility: VisibilityPrivate, want: apperr.CodeChallengeNotFound},
		{name: "unknown visibility: hidden", actor: creatorActive, target: active, visibility: "unlisted", want: apperr.CodeChallengeNotFound},
		{name: "target who never joined", actor: active, target: outsider, visibility: VisibilityPublic, want: apperr.CodeNotFound},
		{name: "target only invited", actor: creatorActive, target: invited, visibility: VisibilityPrivate, want: apperr.CodeNotFound},
		{name: "target with an unknown status", actor: active, target: Membership{Participant: "excluded"}, visibility: VisibilityPublic, want: apperr.CodeNotFound},
		{name: "target account deleted, still active (finished challenge)", actor: creatorActive, target: Membership{Participant: ParticipantActive, AccountDeleted: true}, visibility: VisibilityPublic, want: apperr.CodeNotFound},
		{name: "target account deleted, abandoned", actor: active, target: Membership{Participant: ParticipantAbandoned, AccountDeleted: true}, visibility: VisibilityPrivate, want: apperr.CodeNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ActivitiesRefusal(tt.actor, tt.admin, tt.target, tt.visibility)
			if tt.want == "" {
				if err != nil {
					t.Fatalf("ActivitiesRefusal() = %v, want nil", err)
				}
				return
			}
			if !errors.Is(err, apperr.New(tt.want, nil)) {
				t.Fatalf("ActivitiesRefusal() = %v, want %s", err, tt.want)
			}
		})
	}
}

func TestAllActivitiesRefusal(t *testing.T) {
	tests := []struct {
		name       string
		actor      Membership
		admin      bool
		visibility string
		want       apperr.Code // empty: visible
	}{
		{name: "admin outsider, private", actor: outsider, admin: true, visibility: VisibilityPrivate},
		{name: "admin outsider, public", actor: outsider, admin: true, visibility: VisibilityPublic},
		{name: "admin, unknown visibility: hidden", actor: outsider, admin: true, visibility: "unlisted", want: apperr.CodeChallengeNotFound},
		{name: "participant, private", actor: active, visibility: VisibilityPrivate},
		{name: "abandoned participant, private", actor: abandoned, visibility: VisibilityPrivate},
		{name: "creator, public", actor: creatorActive, visibility: VisibilityPublic},
		{name: "creator who abandoned", actor: creatorAbandoned, visibility: VisibilityPrivate},
		{name: "outsider of a public challenge: leaderboard only", actor: outsider, visibility: VisibilityPublic, want: apperr.CodeNotFound},
		{name: "invited to a private challenge: leaderboard only", actor: invited, visibility: VisibilityPrivate, want: apperr.CodeNotFound},
		{name: "outsider of a private challenge: hidden", actor: outsider, visibility: VisibilityPrivate, want: apperr.CodeChallengeNotFound},
		{name: "unknown visibility: hidden", actor: creatorActive, visibility: "unlisted", want: apperr.CodeChallengeNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := AllActivitiesRefusal(tt.actor, tt.admin, tt.visibility)
			if tt.want == "" {
				if err != nil {
					t.Fatalf("AllActivitiesRefusal() = %v, want nil", err)
				}
				return
			}
			if !errors.Is(err, apperr.New(tt.want, nil)) {
				t.Fatalf("AllActivitiesRefusal() = %v, want %s", err, tt.want)
			}
		})
	}
}

// TestAbandonInstant: an abandon is stored at now, never before the join,
// which may come from a clock running ahead.
func TestAbandonInstant(t *testing.T) {
	at := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name     string
		joinedAt *time.Time
		want     time.Time
	}{
		{name: "no join known", want: at},
		{name: "joined before", joinedAt: new(at.Add(-time.Hour)), want: at},
		{name: "joined at now, on the bound", joinedAt: new(at), want: at},
		{name: "joined a nanosecond after now", joinedAt: new(at.Add(time.Nanosecond)), want: at.Add(time.Nanosecond)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := AbandonInstant(Membership{Participant: ParticipantActive, JoinedAt: tt.joinedAt}, at)
			if !got.Equal(tt.want) {
				t.Fatalf("AbandonInstant() = %s, want %s", got, tt.want)
			}
		})
	}
}

func TestDeletionRefusal(t *testing.T) {
	if err := DeletionRefusal(nil); err != nil {
		t.Fatalf("no challenge: DeletionRefusal() = %v, want nil", err)
	}
	err := DeletionRefusal([]string{"b-challenge", "a-challenge"})
	var appErr *apperr.Error
	if !errors.As(err, &appErr) || appErr.Code != apperr.CodeLastCreator {
		t.Fatalf("last creator: DeletionRefusal() = %v, want last_creator", err)
	}
	if got := appErr.Params[apperr.ChallengesParam]; got != "a-challenge,b-challenge" {
		t.Fatalf("challenges = %q, want the ids sorted", got)
	}
}

func TestReadsActivities(t *testing.T) {
	tests := []struct {
		role  Role
		admin bool
		want  bool
	}{
		{RoleCreator, false, true},
		{RoleParticipant, false, true},
		{RoleAbandoned, false, true},
		{RoleInvited, false, false},
		{RoleOutsider, false, false},
		{RoleOutsider, true, true},
		{RoleInvited, true, true},
	}
	for _, tt := range tests {
		if got := ReadsActivities(tt.role, tt.admin); got != tt.want {
			t.Errorf("ReadsActivities(%v, %v) = %v, want %v", tt.role, tt.admin, got, tt.want)
		}
	}
}

// TestAdminMemberRefusals: the admin rules on the members of a challenge
// leave every time and role lock aside, never the data (README §2.12).
func TestAdminMemberRefusals(t *testing.T) {
	deleted := Membership{Participant: ParticipantActive, AccountDeleted: true}
	deletedCreator := Membership{Creator: true, Participant: ParticipantActive, AccountDeleted: true}
	type rule func(target Membership) (noop bool, err error)
	add := func(complete bool) rule {
		return func(target Membership) (bool, error) { return false, AdminAddParticipantRefusal(target, complete) }
	}
	removeCreator := func(others int) rule {
		return func(target Membership) (bool, error) { return AdminRemoveCreatorRefusal(target, others, "c1") }
	}
	setDivision := func(sport string) rule {
		return func(target Membership) (bool, error) {
			return false, AdminDivisionRefusal(Challenge{ReferenceSport: sport}, target)
		}
	}
	tests := []struct {
		name     string
		rule     rule
		target   Membership
		wantNoop bool
		want     apperr.Code // empty: allowed
	}{
		{name: "add: someone outside, registration closed or not", rule: add(true), target: outsider},
		{name: "add: someone invited", rule: add(true), target: invited},
		{name: "add: an incomplete profile", rule: add(false), target: outsider, want: apperr.CodeProfileIncomplete},
		{name: "add: an active participant", rule: add(true), target: active, want: apperr.CodeAlreadyParticipant},
		{name: "add: a creator", rule: add(true), target: creatorActive, want: apperr.CodeAlreadyParticipant},
		{name: "add: someone who abandoned: reinstate", rule: add(true), target: abandoned, want: apperr.CodeParticipationAbandoned},
		{name: "add: a creator who abandoned: reinstate", rule: add(true), target: creatorAbandoned, want: apperr.CodeParticipationAbandoned},
		{name: "add: a deleted account", rule: add(true), target: Membership{AccountDeleted: true}, want: apperr.CodeUserNotFound},

		{name: "reinstate: someone who abandoned", rule: AdminReinstateRefusal, target: abandoned},
		{name: "reinstate: a creator who abandoned", rule: AdminReinstateRefusal, target: creatorAbandoned},
		{name: "reinstate: an active participant: nothing to do", rule: AdminReinstateRefusal, target: active, wantNoop: true},
		{name: "reinstate: someone who never joined", rule: AdminReinstateRefusal, target: invited, want: apperr.CodeNotFound},
		{name: "reinstate: a deleted account", rule: AdminReinstateRefusal, target: deleted, want: apperr.CodeNotFound},

		{name: "exclude: an active participant", rule: AdminExcludeRefusal, target: active},
		{name: "exclude: a creator", rule: AdminExcludeRefusal, target: creatorActive},
		{name: "exclude: someone already out: nothing to do", rule: AdminExcludeRefusal, target: creatorAbandoned, wantNoop: true},
		{name: "exclude: someone who never joined", rule: AdminExcludeRefusal, target: outsider, want: apperr.CodeNotFound},
		{name: "exclude: a deleted account", rule: AdminExcludeRefusal, target: deleted, want: apperr.CodeNotFound},

		{name: "name a creator: an active participant", rule: AdminAddCreatorRefusal, target: active},
		{name: "name a creator: someone who abandoned", rule: AdminAddCreatorRefusal, target: abandoned},
		{name: "name a creator: a creator already: nothing to do", rule: AdminAddCreatorRefusal, target: creatorAbandoned, wantNoop: true},
		{name: "name a creator: someone who never joined", rule: AdminAddCreatorRefusal, target: invited, want: apperr.CodeNotActiveParticipant},
		{name: "name a creator: a deleted creator", rule: AdminAddCreatorRefusal, target: deletedCreator, want: apperr.CodeNotActiveParticipant},

		{name: "remove a creator: another one stays", rule: removeCreator(1), target: creatorActive},
		{name: "remove a creator who abandoned: another one stays", rule: removeCreator(1), target: creatorAbandoned},
		{name: "remove the last creator", rule: removeCreator(0), target: creatorActive, want: apperr.CodeLastCreator},
		{name: "remove a creator: a participant who is none: nothing to do", rule: removeCreator(0), target: abandoned, wantNoop: true},
		{name: "remove a creator: someone who never joined", rule: removeCreator(1), target: outsider, want: apperr.CodeNotFound},
		{name: "remove a creator: a deleted creator", rule: removeCreator(1), target: deletedCreator, want: apperr.CodeNotFound},

		{name: "set a division: an active participant", rule: setDivision(crossFitSport), target: active},
		{name: "set a division: someone who abandoned", rule: setDivision(crossFitSport), target: abandoned},
		{name: "set a division: not a CrossFit challenge", rule: setDivision("run"), target: active, want: apperr.CodeNotCrossFitChallenge},
		{name: "set a division: someone who never joined", rule: setDivision(crossFitSport), target: invited, want: apperr.CodeNotFound},
		{name: "set a division: a deleted account", rule: setDivision(crossFitSport), target: deleted, want: apperr.CodeNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			noop, err := tt.rule(tt.target)
			if noop != tt.wantNoop {
				t.Fatalf("noop = %v, want %v", noop, tt.wantNoop)
			}
			if tt.want == "" {
				if err != nil {
					t.Fatalf("rule = %v, want nil", err)
				}
				return
			}
			if !errors.Is(err, apperr.New(tt.want, nil)) {
				t.Fatalf("rule = %v, want %s", err, tt.want)
			}
		})
	}
}

// TestAdminRemoveCreatorRefusalNamesTheChallenge: the last creator is
// refused with the challenge in params, as for an account deletion.
func TestAdminRemoveCreatorRefusalNamesTheChallenge(t *testing.T) {
	_, err := AdminRemoveCreatorRefusal(creatorActive, 0, "c1")
	var appErr *apperr.Error
	if !errors.As(err, &appErr) || appErr.Params[apperr.ChallengesParam] != "c1" {
		t.Fatalf("AdminRemoveCreatorRefusal() = %v, want last_creator naming c1", err)
	}
}

// TestAdminNoCreatorRefusal: a challenge always keeps a creator (README
// §2.12): one without any left is refused upcoming or ongoing, allowed
// finished (README §2.2).
func TestAdminNoCreatorRefusal(t *testing.T) {
	tests := []struct {
		status   string
		creators int
		want     apperr.Code
	}{
		{status: StatusUpcoming, creators: 0, want: apperr.CodeNoCreator},
		{status: StatusOngoing, creators: 0, want: apperr.CodeNoCreator},
		{status: StatusFinished, creators: 0},
		{status: StatusUpcoming, creators: 1},
		{status: StatusOngoing, creators: 2},
	}
	for _, tt := range tests {
		t.Run(tt.status, func(t *testing.T) {
			err := AdminNoCreatorRefusal(tt.status, tt.creators)
			if tt.want == "" {
				if err != nil {
					t.Fatalf("AdminNoCreatorRefusal(%s, %d) = %v, want nil", tt.status, tt.creators, err)
				}
				return
			}
			if !errors.Is(err, apperr.New(tt.want, nil)) {
				t.Fatalf("AdminNoCreatorRefusal(%s, %d) = %v, want %s", tt.status, tt.creators, err, tt.want)
			}
		})
	}
}

// A scored WOD and its sessions stay in one week of the challenge, here of
// Thursday to Wednesday in Toronto (README §2.12). Only a session that counts
// is judged: in the week of its WOD before the change, its author ranked in
// the week of that WOD before or after it, active or gone at its lock or later
// (SC-API-463).
func TestAdminSessionsRefusal(t *testing.T) {
	toronto, err := time.LoadLocation("America/Toronto")
	if err != nil {
		t.Fatal(err)
	}
	// current is a window of 9 weeks from the local date first.
	current := func(first string) scoring.Window {
		day, err := time.Parse(time.DateOnly, first)
		if err != nil {
			t.Fatal(err)
		}
		start := scoring.StartOfDay(day.Year(), day.Month(), day.Day(), toronto)
		return scoring.Window{Start: start, End: scoring.StartOfDay(day.Year(), day.Month(), day.Day()+63, toronto), Location: toronto}
	}
	next := scoring.Window{Start: scoring.StartOfDay(2026, 2, 5, toronto), End: scoring.StartOfDay(2026, 4, 2, toronto), Location: toronto}
	// Week 2 of the window from Wednesday 2026-02-04 locks at 7 am on
	// Wednesday 2026-02-18, 12:00Z, a day before that of next. Week 1 of the
	// window from Friday 2026-02-06 locks at 12:00Z on 2026-02-13, a day after.
	leftAt := func(at string) *time.Time {
		instant, err := time.Parse(time.RFC3339, at)
		if err != nil {
			t.Fatal(err)
		}
		return &instant
	}
	for _, tt := range []struct {
		name, first, day, startedAt string
		inactive                    bool
		leftAt                      *time.Time
		refused                     bool
	}{
		{name: "the day of the wod", first: "2026-02-05", day: "2026-02-10", startedAt: "2026-02-10T17:00:00Z"},
		{name: "the first instant of the challenge", first: "2026-02-05", day: "2026-02-05", startedAt: "2026-02-05T05:00:00Z"},
		{name: "the session before the day of the wod, same week", first: "2026-02-05", day: "2026-02-10", startedAt: "2026-02-06T17:00:00Z"},
		{name: "the last second of the week", first: "2026-02-05", day: "2026-02-05", startedAt: "2026-02-12T04:59:59Z"},
		{name: "the first instant of the next week", first: "2026-02-06", day: "2026-02-06", startedAt: "2026-02-12T05:00:00Z", refused: true},
		{name: "the week before", first: "2026-02-04", day: "2026-02-12", startedAt: "2026-02-12T04:59:59Z", refused: true},
		{name: "before the challenge", first: "2026-02-04", day: "2026-02-05", startedAt: "2026-02-05T04:59:59Z", refused: true},
		{name: "after the challenge", first: "2026-02-04", day: "2026-04-01", startedAt: "2026-04-02T04:00:00Z", refused: true},
		{name: "the last second of the week of the time change", first: "2026-02-05", day: "2026-03-05", startedAt: "2026-03-12T03:59:59Z"},
		{name: "the first instant of the week after the time change", first: "2026-02-06", day: "2026-03-06", startedAt: "2026-03-12T04:00:00Z", refused: true},
		{name: "already in another week before the change", first: "2026-02-05", day: "2026-02-06", startedAt: "2026-02-12T05:00:00Z"},
		{name: "already outside the challenge before the change", first: "2026-02-05", day: "2026-02-05", startedAt: "2026-02-05T04:59:59Z"},
		{name: "an active author", first: "2026-02-04", day: "2026-02-12", startedAt: "2026-02-12T04:59:59Z", refused: true},
		{name: "gone a second before the lock of the week of the wod", first: "2026-02-04", day: "2026-02-12", startedAt: "2026-02-12T04:59:59Z", inactive: true, leftAt: leftAt("2026-02-18T11:59:59Z")},
		{name: "gone at the lock of the week of the wod", first: "2026-02-04", day: "2026-02-12", startedAt: "2026-02-12T04:59:59Z", inactive: true, leftAt: leftAt("2026-02-18T12:00:00Z"), refused: true},
		{name: "gone after the lock of the week of the wod", first: "2026-02-04", day: "2026-02-12", startedAt: "2026-02-12T04:59:59Z", inactive: true, leftAt: leftAt("2026-02-18T13:00:00Z"), refused: true},
		{name: "gone before the locks of the week of the wod before and after the change", first: "2026-02-06", day: "2026-02-06", startedAt: "2026-02-12T05:00:00Z", inactive: true, leftAt: leftAt("2026-02-12T11:59:59Z")},
		{name: "gone at the lock of the week of the wod after the change, before the one before", first: "2026-02-06", day: "2026-02-06", startedAt: "2026-02-12T05:00:00Z", inactive: true, leftAt: leftAt("2026-02-12T12:00:00Z"), refused: true},
		{name: "no longer a participant", first: "2026-02-04", day: "2026-02-12", startedAt: "2026-02-12T04:59:59Z", inactive: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			startedAt, err := time.Parse(time.RFC3339, tt.startedAt)
			if err != nil {
				t.Fatal(err)
			}
			sessions := []WODSession{
				{Day: "2026-02-06", StartedAt: next.Start.Add(24 * time.Hour), Active: true},
				{Day: tt.day, StartedAt: startedAt, Active: !tt.inactive, LeftAt: tt.leftAt},
			}
			err = AdminSessionsRefusal(current(tt.first), next, sessions)
			if refused := errors.Is(err, apperr.New(apperr.CodeWODSessionSeparated, nil)); refused != tt.refused || (err != nil) != tt.refused {
				t.Errorf("AdminSessionsRefusal() = %v, want refused %v", err, tt.refused)
			}
		})
	}
}

// A day of a WOD that cannot be read is a failure, not a refusal the admin
// could act on; a challenge without any session has nothing to separate.
func TestAdminSessionsRefusalWithoutReadableSession(t *testing.T) {
	window := scoring.Window{Start: scoring.StartOfDay(2026, 2, 5, time.UTC), End: scoring.StartOfDay(2026, 4, 2, time.UTC), Location: time.UTC}
	err := AdminSessionsRefusal(window, window, []WODSession{{Day: "05/02/2026", StartedAt: window.Start, Active: true}})
	if _, refused := errors.AsType[*apperr.Error](err); err == nil || refused {
		t.Errorf("AdminSessionsRefusal() of an unreadable day = %v, want an error that is no refusal", err)
	}
	if err := AdminSessionsRefusal(window, window, nil); err != nil {
		t.Errorf("AdminSessionsRefusal() without any session = %v, want nil", err)
	}
}
