package closure

import (
	"encoding/json"
	"time"

	"github.com/damchi/sport-challenge-api/internal/scoring"
)

// Challenge is a challenge whose weeks can be closed: not deleted and
// started, with its elimination category and the settings frozen at
// creation.
type Challenge struct {
	ID       string
	Timezone string
	StartsAt time.Time
	EndsAt   time.Time
	// ReferenceSport decides the distance factors and the pace caps of the
	// challenge (scoring.DistanceFactors, scoring.PaceCaps).
	ReferenceSport string
	// CategoryID is the elimination category, the one weeks are judged in.
	CategoryID string
	Sport      string
	StepMeters int
	// FirstWeekMinMeters is the minimum of week 1 frozen on the challenge,
	// 0 when week 1 is not judged; CreatedAt is when the challenge was
	// created (who joined by then was there at its start).
	FirstWeekMinMeters int
	CreatedAt          time.Time
}

// Listed is a challenge as close-weeks lists it, before any lock: its window
// and the weeks it has closed, enough to skip one with no week to close
// without opening its transaction.
type Listed struct {
	ID       string
	Timezone string
	StartsAt time.Time
	EndsAt   time.Time
	// Closed holds the numbers of its weeks closed, in order.
	Closed []int
}

// Result counts what a run of the task did, for the log.
type Result struct {
	// Challenges is the number of challenges that had weeks to close.
	Challenges int
	// Weeks is the number of weeks closed.
	Weeks int
	// Eliminations is the number of eliminations recorded.
	Eliminations int
}

// ChallengeWithCategories is a challenge not deleted, whatever its status,
// with the settings of its categories frozen at creation. The closure reads
// it under the lock of the weeks (Repository.Challenge): to close weeks, to
// freeze results and to recompute.
type ChallengeWithCategories struct {
	ID       string
	Timezone string
	StartsAt time.Time
	EndsAt   time.Time
	// ReferenceSport decides the distance factors and the pace caps of the
	// challenge (scoring.DistanceFactors, scoring.PaceCaps).
	ReferenceSport string
	Categories     []Category
}

// Category is a category of a challenge, in position order.
type Category struct {
	ID   string
	Type string
	// Sport and StepMeters are the elimination settings, and
	// FirstWeekMinMeters the minimum of its week 1 frozen on the challenge,
	// 0 when week 1 is not judged, and ChallengeCreatedAt when the challenge
	// was created (who joined by then was there at its start);
	// ProgressRanking ranks the survivors by total progress, frozen on the
	// challenge.
	Sport              string
	StepMeters         int
	FirstWeekMinMeters int
	ProgressRanking    bool
	ChallengeCreatedAt time.Time
	// Criteria, Podium and MinSessionSeconds are the points settings.
	Criteria          []string
	Podium            int
	MinSessionSeconds int
}

// Snapshot is the final ranking of a category, as JSON.
type Snapshot struct {
	CategoryID string
	Type       string
	Payload    json.RawMessage
}

// LastWeek is the closure of the last week of a challenge, recorded with its
// snapshots: the week ends with the challenge, so close-weeks leaves it to
// the finalization. Eliminated are the eliminations judged that week in
// category CategoryID, the elimination one.
type LastWeek struct {
	Number     int
	CategoryID string
	Eliminated []scoring.Eliminated
}

// FinalizeResult counts what a run of the finalization did, for the log.
type FinalizeResult struct {
	// Challenges is the number of challenges whose results were frozen.
	Challenges int
}
