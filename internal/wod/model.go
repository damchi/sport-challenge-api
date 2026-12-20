package wod

import "time"

// WOD is a row of the wods table. Day is the local
// day of the challenge, YYYY-MM-DD.
type WOD struct {
	ID          string `gorm:"->"`
	ChallengeID string
	Day         string `gorm:"type:date"`
	Title       *string
	// CoachNote is displayed only, nil without one (README §2.5).
	CoachNote *string
	// Format is always set (README §5.4); Variant, DurationSeconds,
	// TimeCapSeconds and MaxUnit are nil without one.
	Format          string
	Variant         *string
	DurationSeconds *int
	TimeCapSeconds  *int
	MaxUnit         *string
	// Parts are its exercises (README §2.5, Q-AB), nil without any. The type
	// keeps GORM from taking them for a relation.
	Parts Parts `gorm:"type:jsonb"`
	// StartIntervalSeconds starts each of its sets, nil without one (Q-AF).
	StartIntervalSeconds *int
	CreatedBy            string
	// Editable tells whether its creators may still change it (ChangeRefusal:
	// its week not locked), set by the service.
	Editable bool `gorm:"-"`
	// Authors are those of its results, read by Repository.List.
	Authors ResultAuthors `gorm:"-"`
	// HasCountingResult tells whether one of its results counts
	// (countingResult), set by the service.
	HasCountingResult bool `gorm:"-"`
	// MyResultActivityID is the activity carrying the result of the reader
	// of Repository.List, nil without one; always nil from Repository.ByID.
	MyResultActivityID *string `gorm:"-"`
}

// ResultAuthors sums up the authors of the results of a WOD: whether one is
// an active participant, and when the last of the others left, nil for none.
type ResultAuthors struct {
	Active     bool
	LastLeftAt *time.Time
}

// ResultEntry is a result a participant enters for WOD WODID; Rx unchecked
// is Scaled (Q5, Q-E), nil when not entered: always for a Max (Q-T).
type ResultEntry struct {
	WODID string
	Rx    *bool
	ResultDraft
}

// StoredResult is a row of the wod_results table: a valid result of a WOD,
// carried by an activity of its user.
type StoredResult struct {
	ActivityID  string
	UserID      string
	WODID       string `gorm:"column:wod_id"`
	Rx          bool
	ResultDraft `gorm:"embedded"`
}

// TableName maps WOD to its table: GORM would name it w_o_ds.
func (WOD) TableName() string { return "wods" }

// TableName maps StoredResult to its table.
func (StoredResult) TableName() string { return "wod_results" }
