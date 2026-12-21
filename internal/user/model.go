// Package user manages the local users: one per identity at the auth
// provider, created on first login.
package user

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"time"
)

// User is a row of the users table. id, created_at and updated_at are
// read-only for GORM: the database fills them (default values and trigger),
// so the application never writes the time itself.
type User struct {
	ID          string `gorm:"->"`
	AuthSubject string
	Pseudo      *string
	FirstName   *string
	LastName    *string
	// Email comes from the access token; only its owner ever sees it.
	Email        *string
	AvatarKey    *string
	Language     *string
	CreatedAt    time.Time `gorm:"->"`
	UpdatedAt    time.Time `gorm:"->"`
	AnonymizedAt *time.Time
	// BlockedAt is when an admin blocked the account, nil while it is not:
	// every request of a blocked account but DELETE /me answers
	// account_blocked (blockedRefusal).
	BlockedAt *time.Time
	// Division is men or women (README §2.8), nil until chosen.
	Division *string
	// DivisionRequired is whether a complete profile needs the division:
	// true for every new account, false for the accounts that existed
	// before SC-API-285. Read-only for GORM, so the database default fills
	// it on insert.
	DivisionRequired bool `gorm:"->"`
}

// ProfileChanges are the profile fields to change; nil leaves a field as is.
// RemovePseudo clears the pseudo, which is optional, and is never set with
// Pseudo; the names, the language and the division can only be changed.
type ProfileChanges struct {
	Pseudo       *string
	RemovePseudo bool
	FirstName    *string
	LastName     *string
	Language     *string
	Division     *string
}

// PendingDeletion is a deletion at Auth0 still to do. UserID is the local
// account, empty for a deletion recorded before the link (SC-API-158).
type PendingDeletion struct {
	Subject string
	UserID  string
}

// PublicName is what the other users see of a user: never the e-mail. A
// name the user has not set yet is nil.
type PublicName struct {
	Pseudo    *string
	FirstName *string
	LastName  *string
}

// ProfileComplete reports whether the user set a first name, a last name
// and, unless the account is exempt, a division: required to create or join
// a challenge and to record an activity. The pseudo is optional.
func (u User) ProfileComplete() bool {
	return len(u.MissingProfileFields()) == 0
}

// MissingProfileFields lists what the profile lacks to be complete
// (ProfileComplete), by the names of the contract, in this order:
// first_name, last_name, and division unless the account is exempt. It is
// empty for a complete profile.
func (u User) MissingProfileFields() []string {
	var missing []string
	if u.FirstName == nil {
		missing = append(missing, "first_name")
	}
	if u.LastName == nil {
		missing = append(missing, "last_name")
	}
	if u.Division == nil && u.DivisionRequired {
		missing = append(missing, "division")
	}
	return missing
}

// subjectFingerprint is what is kept of the auth subject of a deleted
// account (table deleted_subjects): its HMAC-SHA256 under key, never the
// subject itself, in hexadecimal (the queries decode it). Without the key,
// reading the table cannot confirm that a known subject was deleted.
func subjectFingerprint(key []byte, subject string) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(subject))
	return hex.EncodeToString(mac.Sum(nil))
}
