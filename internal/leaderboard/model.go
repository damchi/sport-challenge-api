package leaderboard

import (
	"time"

	"github.com/damchi/sport-challenge-api/internal/scoring"
)

// Category types, as the challenge module stores them (categories.type).
const (
	CategoryCumulativeTime     = "cumulative_time"
	CategoryCumulativeDistance = "cumulative_distance"
	CategoryElimination        = "elimination"
	CategoryPoints             = "points"
	CategoryElevation          = "cumulative_elevation"
	CategoryAttendance         = scoring.CategoryAttendance
	CategoryWOD                = scoring.CategoryWOD
)

// CategoryOverall asks a Page for the overall ranking alone, and names it in
// its cursor: not a category of a challenge.
const CategoryOverall = "overall"

// Challenge is a challenge as the leaderboard needs it: its window and its
// categories, with the settings frozen at creation.
type Challenge struct {
	ID         string
	Timezone   string
	StartsAt   time.Time
	EndsAt     time.Time
	Categories []Category
	// ReadsActivities tells the reader may see the activities of the
	// participants (rule challenge.ReadsActivities): the values behind the
	// points of a breakdown are shown to them alone.
	ReadsActivities bool
}

// Category is a category of a challenge, in position order.
type Category struct {
	Type string
	// Sport and StepMeters are the elimination settings, and
	// FirstWeekMinMeters the minimum of its week 1 frozen on the challenge,
	// 0 when week 1 is not judged, and ChallengeCreatedAt when the challenge
	// was created (who joined by then was there at its start).
	Sport              string
	StepMeters         int
	FirstWeekMinMeters int
	ChallengeCreatedAt time.Time
	// Criteria, Podium and MinSessionSeconds are the points settings.
	Criteria          []string
	Podium            int
	MinSessionSeconds int
}

// Ranked is a line of a ranking with the public name of the participant
// (never a deleted account: it is not ranked).
type Ranked struct {
	scoring.Entry
	Name Name
	// Score is, in the ranking of a WOD or of one of its parts only
	// (WODPage, PartPage, where Value is the points), the result or the
	// score ranked; nil for a reader who may not see the values.
	Score *Score
	// Medals is, in the overall ranking of a Page only (where Value is their
	// count), the medals of the line.
	Medals *Medals
}

// Score is the score of a participant on a part of a WOD as it was entered:
// the values the score type of the part takes, the others nil, the load in
// the unit of the part and the height or distance in meters.
type Score struct {
	Rx                                  bool
	TimeSeconds, Rounds, Reps, Calories *int
	Load, HeightDistance                *float64
}

// TypedWOD is a WOD of a challenge as its ranking needs it: its day, as its
// first instant in the time zone of the challenge, its format and variant
// (each empty when it has none), and its results that count, at most one per
// user, by user.
type TypedWOD struct {
	Day     time.Time
	Format  string
	Variant string
	Results []scoring.PartScore
}

// PartSettings is what the scores of a part of a WOD are given back with:
// its score type, and for a load its unit, kg or lbs (empty otherwise).
type PartSettings struct {
	ScoreType, LoadUnit string
}

// Medals is the medals of a participant over the categories of a challenge:
// their counts, and each one in Won, from gold to bronze, then in category
// order.
type Medals struct {
	Gold   int
	Silver int
	Bronze int
	Won    []Medal
}

// Medal is a medal of the overall ranking: Place 1 (gold), 2 (silver) or 3
// (bronze) on the podium of the category of type Category.
type Medal struct {
	Category string
	Place    int
}

// Name is what a user shows the others: never the e-mail. Each field is nil
// when the account was deleted between the read of the list and that of the
// names, and for a name not set yet.
type Name struct {
	Pseudo    *string
	FirstName *string
	LastName  *string
}

// CategoryRanking is the ranking of one category, with how many
// participants are ranked in it (abandoned ones are not, deleted accounts
// are not listed).
type CategoryRanking struct {
	Type        string
	RankedCount int
	Entries     []Ranked
	// Division names a ranking of the WOD category, which has three:
	// scoring.DivisionMen, scoring.DivisionWomen and scoring.RankingScratch,
	// in that order; empty in the other categories.
	Division string
}

// Leaderboard is the rankings of a challenge, in category order, computed
// at ComputedAt. Overall is its overall ranking, by the medals of the
// categories; nil for a CrossFit challenge, which has none.
type Leaderboard struct {
	ComputedAt time.Time
	Categories []CategoryRanking
	Overall    []OverallRanked
}

// OverallRanked is a line of the overall ranking, with its medals and the
// public name of the participant. The Category of each of its medals is an
// index of Leaderboard.Categories.
type OverallRanked struct {
	scoring.OverallEntry
	Name Name
}

// Standing is where a participant stands in a challenge during its weeks:
// the current week, and their line in each category, in category order.
type Standing struct {
	Week       int
	WeekEndsAt time.Time
	Categories []Place
}

// Place is the line of a participant in the ranking of a category, with how
// many participants are ranked in it (abandoned ones are not). Division
// names a ranking of the WOD category, as in CategoryRanking.
type Place struct {
	Type        string
	Division    string
	Entry       scoring.Entry
	RankedCount int
}

// PageRequest is the part of the leaderboard asked for: Category alone when
// set, the ranking Division of the WOD category alone when set too, the
// rankings of Week of the WOD category instead of the general ones when set
// (0 for the general ones), and with Limit > 0, the podium then Limit lines
// after it, from After (nil for the first page). Limit 0 is every line,
// without podium.
type PageRequest struct {
	Category string
	Division string
	Week     int
	Limit    int
	After    *Position
}

// Position is where the next page of a category starts in its lines after
// the podium, and the state of the ranking it was given in (Version): a
// ranking that has changed since refuses it. WOD is the WOD (WODPage) and
// Part the part of a WOD (PartPage) whose ranking gave it, each empty in
// the other rankings.
type Position struct {
	Category string `json:"c"`
	Division string `json:"d,omitempty"`
	WOD      string `json:"x,omitempty"`
	Part     string `json:"p,omitempty"`
	Week     int    `json:"w,omitempty"`
	Offset   int    `json:"o"`
	Version  string `json:"v"`
}

// Page is the part of a leaderboard asked for, in category order, computed
// at ComputedAt. Week is the week ranked, for the rankings of a week of the
// WOD category (PageRequest.Week); nil for the general rankings. Overall is
// the overall ranking, cut as a category: given with every category or alone
// (CategoryOverall), nil with another category and in a CrossFit challenge.
type Page struct {
	ComputedAt time.Time
	Week       *PageWeek
	Categories []CategoryPage
	Overall    *CategoryPage
	// WOD is, in the rankings of a WOD alone (WODPage), the WOD ranked;
	// nil in the others.
	WOD *PageWOD
}

// PageWOD is the WOD of the rankings of a Page: its format, its variant
// (empty without one) and the way its results count (scoring.RankWOD).
type PageWOD struct {
	Format   string
	Variant  string
	Counting string
}

// PageWeek is the week of the rankings of a Page: its number, and whether
// it is locked; the points of a week not locked yet are provisional.
type PageWeek struct {
	Number int
	Locked bool
}

// CategoryPage is a category of a Page: its podium (nil without a limit)
// and its Entries, the page after it or every line, the line of the actor
// (Me, nil when not a participant), and Next, the position of the next page
// (nil at the end and without a limit).
type CategoryPage struct {
	Type        string
	Division    string
	RankedCount int
	Podium      []Ranked
	Entries     []Ranked
	Me          *Ranked
	Next        *Position
	// Unscored is, in a ranking of a WOD or of one of its parts only
	// (WODPage, PartPage), the participants without a result in it, whole,
	// by display name; nil in the other rankings.
	Unscored []Named
}

// Named is a participant with their public name.
type Named struct {
	UserID string
	Name   Name
}

// Breakdown is where the points of a participant come from in the points
// category of a challenge, computed at ComputedAt.
type Breakdown struct {
	UserID     string
	ComputedAt time.Time
	Abandoned  bool
	// Frozen tells the breakdown is that of the frozen results.
	Frozen bool
	// ValuesHidden tells the reader may not see the activities of the
	// participants: the value of each criterion is left out (zero), the
	// ranks and points stay.
	ValuesHidden bool
	// Acquired is the points of the locked weeks; Provisional those of the
	// weeks started but not locked yet, nil when there is none, for a
	// participant who abandoned and once frozen.
	Acquired    int
	Provisional *int
	Weeks       []BreakdownWeek
}

// BreakdownWeek is a week of a Breakdown: its bounds, whether it is locked,
// its points and the line of each criterion, in the order of the category.
type BreakdownWeek struct {
	Number   int
	StartsAt time.Time
	EndsAt   time.Time
	Locked   bool
	Points   int
	Criteria []scoring.CriterionPoints
}
