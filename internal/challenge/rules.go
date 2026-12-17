// Package challenge manages the challenges: creation, listing, participation.
package challenge

import (
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/platform/textx"
	"github.com/damchi/sport-challenge-api/internal/scoring"
)

var errInvalidTimezone = errors.New("invalid time zone")

// Limits of README §2.1 and of decisions D2 and D3.
const (
	minTitle           = 3
	maxTitle           = 80
	maxDescription     = 2000
	minWeeks           = 1
	maxWeeks           = 52
	maxEliminationStep = 100_000 // meters
	startDateLayout    = time.DateOnly
	// defaultReferenceSport is the reference sport of a challenge whose
	// creator chose none.
	defaultReferenceSport = "run"
	// crossFitSport is the reference sport of a CrossFit challenge (README
	// §2.1).
	crossFitSport = scoring.CrossFitSport
	// distanceRequired and distanceNone are the distance modes a reference
	// sport may have (README §2.1).
	distanceRequired = "required"
	distanceNone     = "none"
	// defaultMinSessionMinutes is the minimum session of the points
	// category when the creator gives none.
	defaultMinSessionMinutes = 20
	minSessionMinutes        = 1
	maxSessionMinutes        = 180
)

// pointsPodiums are the sizes of the top that scores in the points
// category, those scoring.Points has a scale for.
var pointsPodiums = []int{5, 10}

// distanceCriteria are the criteria of the points category that need a
// reference sport with a distance (README §2.1).
var distanceCriteria = []string{
	scoring.CriterionLongestDistance, scoring.CriterionWeeklyElevation, scoring.CriterionFastestRun,
}

// pointsCriteria are the criteria of the points category.
var pointsCriteria = []string{
	scoring.CriterionLongestDuration, scoring.CriterionLongestDistance,
	scoring.CriterionSessionCount, scoring.CriterionWeeklyElevation,
	scoring.CriterionFastestRun,
}

// Draft is a challenge as its creator describes it.
type Draft struct {
	Title       string
	Description *string
	// Visibility is "public" or "private".
	Visibility       string
	MembersCanInvite bool
	// Timezone is the IANA name of the place the challenge is run from; the
	// weeks are cut in it.
	Timezone string
	// StartDate is the first local day, as YYYY-MM-DD: today or later, at
	// most a year ahead.
	StartDate string
	Weeks     int
	// Distance is whether the challenge has the cumulative distance
	// category; the cumulative time is always there.
	Distance bool
	// Elimination is the elimination category, nil when not chosen.
	Elimination *EliminationDraft
	// FirstWeekMinMeters is the minimum of week 1 of the elimination frozen
	// on the challenge, 0 when its week 1 is not judged. The service sets
	// it, never the client.
	FirstWeekMinMeters int
	// Points is the points category, nil when not chosen.
	Points *PointsDraft
	// Elevation is whether the challenge has the cumulative elevation gain
	// category; it has no settings.
	Elevation bool
	// ReferenceSport is the sport the elimination is run in; nil for run
	// (an empty code is refused).
	ReferenceSport *string
	// WODs are those of a CrossFit challenge, created with it (README §2.1,
	// Q-AA), checked by the module wod.
	WODs []WODDraft
}

// WODDraft is a WOD as its creator describes it, the fields of wod.Draft
// (module wod), which converts it: declared here, as the module wod reads
// the challenges.
type WODDraft struct {
	Day                  string
	Title                *string
	Description          *string
	CoachNote            *string
	Format               string
	Variant              *string
	DurationSeconds      *int
	TimeCapSeconds       *int
	MaxUnit              *string
	Parts                []WODPart
	StartIntervalSeconds *int
}

// WODPart is a part of a WOD, its exercises in order (README §2.5, Q-AB),
// in the shape wods.parts stores too (module wod).
type WODPart struct {
	Exercises []WODExercise `json:"exercises"`
	// Rounds are its sets, nil for 1; RepsScheme the reps of each set,
	// nil when they do not change (Q-AF).
	Rounds     *int  `json:"rounds,omitempty"`
	RepsScheme []int `json:"reps_scheme,omitempty"`
}

// WODExercise is an exercise of a WOD: Code, one of the base catalogue, or
// Name, that of an exercise a user created, one of the two (Q-AC); its unit,
// its quantity, its load, its height (Q-AD) and its scaled version (Q-AE),
// each nil without one. The WOD keeps a copy, never a link.
type WODExercise struct {
	Code     *string            `json:"code,omitempty"`
	Name     *string            `json:"name,omitempty"`
	Unit     string             `json:"unit"`
	Quantity *WODQuantity       `json:"quantity,omitempty"`
	Load     *WODMeasure        `json:"load,omitempty"`
	Height   *WODMeasure        `json:"height,omitempty"`
	Scaled   *WODScaledExercise `json:"scaled,omitempty"`
}

// WODScaledExercise is the scaled version of an exercise (Q-AE): only what
// changes, nil for what stays that of the exercise.
type WODScaledExercise struct {
	Code     *string      `json:"code,omitempty"`
	Name     *string      `json:"name,omitempty"`
	Quantity *WODQuantity `json:"quantity,omitempty"`
	Load     *WODMeasure  `json:"load,omitempty"`
	Height   *WODMeasure  `json:"height,omitempty"`
}

// WODMeasure is a load or a height of an exercise for the men and the women,
// in Unit (Q-AD), Women nil when they do as the men.
type WODMeasure struct {
	Men   float64  `json:"men"`
	Women *float64 `json:"women,omitempty"`
	Unit  string   `json:"unit"`
}

// WODQuantity is the quantity of an exercise for the men and the women,
// Women nil when they do as the men.
type WODQuantity struct {
	Men   int  `json:"men"`
	Women *int `json:"women,omitempty"`
}

// eliminationFirstWeekMinMeters is the minimum of week 1 of the elimination
// frozen on a challenge at its creation: 1 km (README §2.3, SC-API-447).
const eliminationFirstWeekMinMeters = 1000

// EliminationDraft is the setting of the elimination category.
type EliminationDraft struct {
	// StepMeters is the increment X, in meters.
	StepMeters int
}

// PointsDraft is the setting of the points category.
type PointsDraft struct {
	// Criteria are those chosen, at least one, each once.
	Criteria []string
	// Podium is the size of the top that scores: 5 or 10.
	Podium int
	// MinSessionMinutes is the minimum duration of a session counted by
	// the session count, 1 to 180 minutes; nil for the default, 20.
	MinSessionMinutes *int
}

// minSessionMinutes is the minimum session chosen, or the default.
func (p PointsDraft) minSessionMinutes() int {
	if p.MinSessionMinutes == nil {
		return defaultMinSessionMinutes
	}
	return *p.MinSessionMinutes
}

// reference is the reference sport of the draft, run when none is given.
func (d Draft) reference() string {
	if d.ReferenceSport == nil {
		return defaultReferenceSport
	}
	return *d.ReferenceSport
}

// Window is the period of a challenge, [StartsAt, EndsAt) in UTC.
type Window struct {
	StartsAt time.Time
	EndsAt   time.Time
}

// Validate checks draft against the challenge rules, at the instant now
// (from platform/clock), with referenceMode the distance mode of the
// reference sport (empty when the catalogue has no such sport): required or
// none. Without distance, the categories and criteria that need one are
// refused (README §2.1); in CrossFit, every chosen category
// (crossFitChoices).
// It returns the window of the challenge: from the first instant of the
// first local day (midnight, or the end of the skipped hour where a time
// change skips midnight: scoring.StartOfDay), for a whole number of weeks
// counted in local days (a week across a time change lasts 167 or 169
// hours). A broken rule gives 400 validation_failed listing the fields,
// sorted.
func Validate(draft Draft, now time.Time, referenceMode string) (Window, error) {
	return validate(draft, now, referenceMode, false)
}

// ValidateSettings checks the settings an admin gives a challenge (README
// §2.12) with the rules of the creation (Validate), but the first day, which
// may be in the past: the admin moves a challenge in progress or finished.
// It is still at most a year ahead.
func ValidateSettings(draft Draft, now time.Time, referenceMode string) (Window, error) {
	return validate(draft, now, referenceMode, true)
}

// validate is Validate, the first day allowed in the past with pastAllowed.
func validate(draft Draft, now time.Time, referenceMode string, pastAllowed bool) (Window, error) {
	var fields []string

	if !validTitle(draft.Title) {
		fields = append(fields, "title")
	}
	if d := draft.Description; d != nil && !validDescription(*d) {
		fields = append(fields, "description")
	}
	if draft.Visibility != VisibilityPublic && draft.Visibility != VisibilityPrivate {
		fields = append(fields, "visibility")
	}
	if draft.Weeks < minWeeks || draft.Weeks > maxWeeks {
		fields = append(fields, "weeks")
	}
	if e := draft.Elimination; e != nil && (e.StepMeters <= 0 || e.StepMeters > maxEliminationStep) {
		fields = append(fields, "categories.elimination.step_meters")
	}
	if p := draft.Points; p != nil {
		fields = append(fields, invalidPoints(*p)...)
	}
	if referenceMode != distanceRequired && referenceMode != distanceNone {
		fields = append(fields, "reference_sport")
	}
	if len(draft.WODs) > 0 && draft.reference() != crossFitSport {
		fields = append(fields, "wods")
	}
	noDistance := referenceMode == distanceNone
	switch {
	case noDistance && draft.reference() == crossFitSport:
		fields = append(fields, crossFitChoices(draft)...)
	case noDistance:
		fields = append(fields, withoutDistance(draft)...)
	case draft.Elimination != nil && draft.Weeks == 1 && draft.FirstWeekMinMeters == 0:
		// Week 1 is not judged and there is no week s+1 to compare week s
		// with: no one could be eliminated.
		fields = append(fields, "categories.elimination")
	}

	loc, locErr := location(draft.Timezone)
	if locErr != nil {
		fields = append(fields, "timezone")
	}
	day, dayErr := time.Parse(startDateLayout, draft.StartDate)
	if dayErr != nil {
		fields = append(fields, "start_date")
	}

	var window Window
	// "Today or later" needs both the day and the time zone.
	if locErr == nil && dayErr == nil {
		start := scoring.StartOfDay(day.Year(), day.Month(), day.Day(), loc)
		y, m, d := now.In(loc).Date()
		today := scoring.StartOfDay(y, m, d, loc)
		// At most a year ahead: the same day next year, in local days.
		if (!pastAllowed && start.Before(today)) || start.After(scoring.StartOfDay(y+1, m, d, loc)) {
			fields = append(fields, "start_date")
		}
		window = Window{
			StartsAt: start,
			EndsAt:   scoring.StartOfDay(day.Year(), day.Month(), day.Day()+7*draft.Weeks, loc),
		}
	}

	if len(fields) > 0 {
		slices.Sort(fields)
		// A field two rules refuse (the points criteria) is named once.
		return Window{}, apperr.InvalidFields(nil, slices.Compact(fields)...)
	}
	return window, nil
}

// validTitle checks a title, at creation and on edit: 3 to 80 characters
// once surrounding spaces are removed, 3 of them visible (textx.VisibleLen),
// no hidden character (textx).
func validTitle(title string) bool {
	trimmed := strings.TrimSpace(title)
	return textx.VisibleLen(trimmed) >= minTitle && utf8.RuneCountInString(trimmed) <= maxTitle &&
		!textx.HasHidden(title, "")
}

// validDescription checks a description: 2000 characters at most, no
// hidden character (textx) but line breaks and tabs.
func validDescription(d string) bool {
	return utf8.RuneCountInString(d) <= maxDescription && !textx.HasHidden(d, "\n\r\t\u2028\u2029")
}

// TextChanges are the fields of a challenge its creators may edit at any
// time; nil leaves a field as is, and an empty description removes it.
type TextChanges struct {
	Title       *string
	Description *string
}

// ValidateText checks changes with the rules of the creation and returns
// them normalized (title trimmed).
func ValidateText(changes TextChanges) (TextChanges, error) {
	var fields []string
	if t := changes.Title; t != nil {
		if !validTitle(*t) {
			fields = append(fields, "title")
		} else {
			trimmed := strings.TrimSpace(*t)
			changes.Title = &trimmed
		}
	}
	if d := changes.Description; d != nil && !validDescription(*d) {
		fields = append(fields, "description")
	}
	if len(fields) > 0 {
		slices.Sort(fields)
		return TextChanges{}, apperr.InvalidFields(nil, fields...)
	}
	return changes, nil
}

// location loads an IANA time zone. It refuses the empty name and "Local",
// which time.LoadLocation turns into UTC and the server's zone.
func location(name string) (*time.Location, error) {
	if name == "" || name == "Local" {
		return nil, errInvalidTimezone
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, errInvalidTimezone
	}
	return loc, nil
}

// withoutDistance returns the fields of the choices of draft a reference
// sport without distance does not allow (README §2.1).
func withoutDistance(draft Draft) []string {
	var fields []string
	if draft.Distance {
		fields = append(fields, "categories.cumulative_distance")
	}
	if draft.Elevation {
		fields = append(fields, "categories.cumulative_elevation")
	}
	// The elimination needs a distance too (README §2.1, SC-API-246).
	if draft.Elimination != nil {
		fields = append(fields, "categories.elimination")
	}
	if p := draft.Points; p != nil && slices.ContainsFunc(p.Criteria, func(c string) bool {
		return slices.Contains(distanceCriteria, c)
	}) {
		fields = append(fields, "categories.points.criteria")
	}
	return fields
}

// crossFitChoices returns the fields of the categories chosen in draft, all
// refused in a CrossFit challenge: it has the WOD only (README §2.1,
// SC-API-274, Q-U).
func crossFitChoices(draft Draft) []string {
	var fields []string
	// In any order: validate sorts the fields.
	for field, chosen := range map[string]bool{
		"categories.cumulative_distance": draft.Distance, "categories.cumulative_elevation": draft.Elevation,
		"categories.elimination": draft.Elimination != nil, "categories.points": draft.Points != nil,
	} {
		if chosen {
			fields = append(fields, field)
		}
	}
	return fields
}

// crossFitLocks returns the fields of changes to c an admin may not make
// (README §2.12, SC-API-275): a challenge does not enter CrossFit nor leave
// it (reference_sport), and a CrossFit one keeps its categories: none is
// chosen (categories), and its time zone (timezone). A value that changes
// nothing passes.
func crossFitLocks(c Challenge, changes SettingsChanges) []string {
	var fields []string
	crossFit := c.ReferenceSport == crossFitSport
	if cc := changes.Categories; crossFit && cc != nil && *cc != (CategoryChoice{}) {
		fields = append(fields, "categories")
	}
	if r := changes.ReferenceSport; r != nil && (*r == crossFitSport) != crossFit {
		fields = append(fields, "reference_sport")
	}
	if tz := changes.Timezone; crossFit && tz != nil && *tz != c.Timezone {
		fields = append(fields, "timezone")
	}
	return fields
}

// invalidPoints returns the fields of the points settings that break the
// rules.
func invalidPoints(p PointsDraft) []string {
	var fields []string
	seen := make(map[string]bool, len(p.Criteria))
	ok := len(p.Criteria) > 0
	for _, c := range p.Criteria {
		if seen[c] || !slices.Contains(pointsCriteria, c) {
			ok = false
		}
		seen[c] = true
	}
	if !ok {
		fields = append(fields, "categories.points.criteria")
	}
	if !slices.Contains(pointsPodiums, p.Podium) {
		fields = append(fields, "categories.points.podium")
	}
	if m := p.minSessionMinutes(); m < minSessionMinutes || m > maxSessionMinutes {
		fields = append(fields, "categories.points.min_session_minutes")
	}
	return fields
}

// BestResult is the best ranked line of rankings, in category order: the
// lowest rank, the first category of the challenge between equal ranks; nil
// when the participant is ranked in none.
func BestResult(rankings []Ranking) *Ranking {
	var best *Ranking
	for i := range rankings {
		r := &rankings[i]
		if r.Rank > 0 && (best == nil || r.Rank < best.Rank) {
			best = r
		}
	}
	if best == nil {
		return nil
	}
	out := *best
	return &out
}

// copiesDivision tells whether joining c copies the division of the account
// onto the participation: only in a CrossFit challenge (README §2.2).
func copiesDivision(c Challenge) bool {
	return c.ReferenceSport == crossFitSport
}

// hasOverall tells whether c has an overall ranking, by the types of its
// categories as the leaderboard decides it (scoring.HasOverall).
func hasOverall(c Challenge) bool {
	categoryTypes := make([]string, len(c.Categories))
	for index, category := range c.Categories {
		categoryTypes[index] = category.Type
	}
	return scoring.HasOverall(categoryTypes)
}
