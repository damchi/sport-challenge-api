package wod

// WOD is a row of the wods table, with its parts in order. Day is the local
// day of the challenge, YYYY-MM-DD.
type WOD struct {
	ID          string `gorm:"->"`
	ChallengeID string
	Day         string `gorm:"type:date"`
	Title       *string
	Description *string
	// Format is nil for a WOD of the model before typed WODs, until it gets
	// one; Variant, DurationSeconds and TimeCapSeconds are nil without one.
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

// Part is a row of the wod_parts table; Position starts at 1. It only
// describes exercises of its WOD: its score type, time cap and unit, of the
// model before typed WODs, are never read, and a change sets them to NULL
// (Repository.Update).
type Part struct {
	ID          string `gorm:"->"`
	WODID       string `gorm:"column:wod_id"`
	Position    int
	Description string
	// Name, Kind and CoachNote are displayed only, nil without one.
	Name      *string
	Kind      *string
	CoachNote *string
	// Editable tells whether its creators may still change it (ChangeRefusal:
	// its week not locked), set by the service.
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

// TableName maps WOD to its table: GORM would name it w_o_ds.
func (WOD) TableName() string { return "wods" }

// TableName maps Part to its table.
func (Part) TableName() string { return "wod_parts" }

// TableName maps StoredResult to its table.
func (StoredResult) TableName() string { return "wod_results" }
