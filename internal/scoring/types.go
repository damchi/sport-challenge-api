package scoring

import "time"

// Activity is an activity as the scorers see it, its start in UTC.
// DistanceMeters is nil without distance.
type Activity struct {
	UserID          string
	SportCode       string
	StartedAt       time.Time
	DurationSeconds int
	DistanceMeters  *int
	// ElevationMeters is the elevation gain, nil without one (summed by
	// the repository, nil when none of the sum has one).
	ElevationMeters *int
	// For the points category, an Activity is a group of sessions of a
	// participant, week and sport, as the repository sums them (a single
	// session in tests), StartedAt an instant of its week (the start of
	// the week, as the repository gives it). LongestSeconds and
	// LongestMeters are its longest session by duration and by distance (nil
	// without distance); Sessions counts those lasting at least the
	// category's minimum. Zero outside
	// the points category.
	LongestSeconds int
	LongestMeters  *int
	Sessions       int
	// FastestSeconds and FastestMeters are the duration and the distance
	// of its session of the lowest pace (not the shortest) among those with
	// a distance (nil without one), for the fastest run criterion.
	FastestSeconds int
	FastestMeters  *int
}

// Scorer ranks the participants of a category from the raw activities.
// Only the activities started in the window count; those of users who are
// not participants are ignored.
type Scorer interface {
	Score(w Window, participants []Participant, activities []Activity) []Entry
}

// Participant is a member of a challenge as the scorers see it. An
// abandoned participant (who left or was excluded) is listed but not ranked.
// AbandonedAt is when they left (nil otherwise): the points and WOD
// categories keep them in the weeks locked by then. Division is that of the
// participation in a CrossFit challenge, empty without one. JoinedAt is when
// they joined: the elimination does not judge in week 1 one who joined after
// the start of the challenge and after its creation.
type Participant struct {
	UserID      string
	JoinedAt    time.Time
	Abandoned   bool
	AbandonedAt *time.Time
	Division    string
}

// Entry is the line of a participant in the ranking of a category. Value is
// in the unit of the category (seconds, meters, points). Rank starts at 1,
// equal values share it (1, 1, 3). An abandoned participant has rank and
// value 0.
type Entry struct {
	UserID    string
	Rank      int
	Value     int
	Abandoned bool
	// Progress is the live situation in the elimination category; nil for
	// the other categories and for an abandoned participant.
	Progress *Progress
	// Provisional is, in the points and WOD categories only, the points of
	// the weeks started but not locked yet; nil for the other categories, for
	// an abandoned participant, and when every started week is locked.
	Provisional *int
}

// Eliminated tells whether the line is that of a participant eliminated in
// the elimination category: never on a podium, never a medal (README §2.6).
func (e Entry) Eliminated() bool {
	return e.Progress != nil && e.Progress.Status == StatusEliminated
}

// Live statuses of a participant in the elimination category.
const (
	StatusReached    = "reached"
	StatusAtRisk     = "at_risk"
	StatusInProgress = "in_progress"
	StatusEliminated = "eliminated"
)

// Progress is where a participant stands in the elimination category at the
// instant of the window. An eliminated participant has the status
// eliminated and the week of the elimination, nothing else. The others have
// the numbers of the current week: the distance already covered and the
// instant it ends, the minimum and a status; in week 1, no minimum and no
// status for one who is not judged in it. Outside the weeks of the challenge there is nothing but the elimination.
type Progress struct {
	Status         string
	EliminatedWeek int
	MinimumMeters  *int
	DistanceMeters int
	WeekEndsAt     time.Time
	// ProgressMeters is the total progress that ranks a survivor
	// (Elimination.ProgressRanking), never below 0, the final one after the
	// end; nil when eliminated, before the start, or ranked by cumulative
	// distance.
	ProgressMeters *int
	// DoubleOrNothing is true from the lock of a missed week to the lock of
	// the double-or-nothing week that follows it (README §2.3).
	DoubleOrNothing bool
}
