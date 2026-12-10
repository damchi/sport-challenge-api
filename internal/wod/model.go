package wod

import "database/sql/driver"

// WOD is a row of the wods table, with its parts in order. Day is the local
// day of the challenge, YYYY-MM-DD.
type WOD struct {
	ID          string `gorm:"->"`
	ChallengeID string
	Day         string `gorm:"type:date"`
	Title       *string
	Description *string
	// Format, Variant, DurationSeconds and TimeCapSeconds are nil for a WOD
	// of the model before typed WODs, its parts with a score type.
	Format          *string
	Variant         *string
	DurationSeconds *int
	TimeCapSeconds  *int
	CreatedBy       string
	// Parts are rows of the wod_parts table, written with the WOD.
	Parts []Part `gorm:"-"`
	// Editable tells whether its creators may still change it (ChangeRefusal:
	// its week not locked), set by the service.
	Editable bool `gorm:"-"`
}

// Part is a row of the wod_parts table; Position starts at 1.
type Part struct {
	ID             string `gorm:"->"`
	WODID          string `gorm:"column:wod_id"`
	Position       int
	Description    string
	ScoreType      scoreType
	TimeCapSeconds *int
	LoadUnit       *string
	// Counted tells whether a score of the part counts (StoredPart), read
	// by Repository.List.
	Counted bool `gorm:"-"`
	// Editable tells whether its creators may still change its score type,
	// time cap and unit (ChangeRefusal), set by the service.
	Editable bool `gorm:"-"`
}

// ResultEntry is a result a participant enters for WOD WODID; Rx unchecked
// is Scaled (Q5, Q-E).
type ResultEntry struct {
	WODID string
	Rx    bool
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

// scoreType is the score type of a part, "" for a part without one (PartDraft),
// stored as NULL.
type scoreType string

// Value writes t, NULL when "".
func (t scoreType) Value() (driver.Value, error) {
	if t == "" {
		return nil, nil
	}
	return string(t), nil
}

// TableName maps WOD to its table: GORM would name it w_o_ds.
func (WOD) TableName() string { return "wods" }

// TableName maps Part to its table.
func (Part) TableName() string { return "wod_parts" }

// TableName maps StoredResult to its table.
func (StoredResult) TableName() string { return "wod_results" }
