package activity

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/scoring"
)

// CanChange reports whether actorID may modify or delete an activity of
// authorID: its author only (README §5.7). Creating needs no such check: an
// activity is always recorded for the actor.
func CanChange(actorID, authorID string) bool {
	return actorID != "" && actorID == authorID
}

// AdminRefusal lets an actor with the admin permission of their access
// token record, change or delete the activity of anyone, in any week
// (README §2.12); anyone else gets 404 not_found, as on every admin route.
func AdminRefusal(admin bool) error {
	if !admin {
		return apperr.New(apperr.CodeNotFound, nil)
	}
	return nil
}

// Participation is a challenge of the author of an activity, as the lock
// reads it: its window [StartsAt, EndsAt) in UTC, cut into weeks in its time
// zone (required: loaded from the challenge's). A deleted challenge is never
// one: the memberships are read without them.
type Participation struct {
	ChallengeID string
	Title       string
	StartsAt    time.Time
	EndsAt      time.Time
	Location    *time.Location
	// ReferenceSport is the reference sport of the challenge: a CrossFit
	// challenge counts CrossFit sessions only (README §2.3).
	ReferenceSport string
	// CumulativeDistance is true when the challenge has the cumulative
	// distance category.
	CumulativeDistance bool
	// Active is true when the author is an active participant: read from the
	// participation status, never the role (a creator who abandoned no
	// longer competes).
	Active bool
	// AbandonedAt is when the author left the challenge (abandoned or
	// excluded), nil while active. The weeks locked by then stay locked: the
	// points category keeps the author in them, and their points no longer
	// move (README §2.3).
	AbandonedAt *time.Time
}

// Contribution is what an activity brings to a challenge where it counts:
// its duration to the cumulative time, and its real distance to the
// cumulative distance, whatever its sport (README §2.4), nil when it brings
// none.
type Contribution struct {
	ChallengeID     string
	ChallengeTitle  string
	DistanceMeters  *int
	DurationSeconds int
}

// Contributions returns what a brings to each challenge, in the order of
// challenges, where it counts (ADR 0001): finished ones included, whose
// window holds its start and where the author is an active participant, a
// CrossFit challenge only for a CrossFit session (sportCounts).
// Never a reason to refuse an activity: it may count nowhere.
func Contributions(a Activity, challenges []Participation) []Contribution {
	var out []Contribution
	for _, c := range challenges {
		if !counts(c, a) {
			continue
		}
		var distance *int
		if c.CumulativeDistance {
			distance = a.DistanceMeters
		}
		out = append(out, Contribution{
			ChallengeID:     c.ChallengeID,
			ChallengeTitle:  c.Title,
			DistanceMeters:  distance,
			DurationSeconds: a.DurationSeconds,
		})
	}
	return out
}

// IsLocked reports whether activity a is locked at now
// (from platform/clock, never the worker): its week is locked in at least
// one challenge where it counts (Contributions), from 7 am, local time of
// that challenge, on the first day of the next week (scoring.Window.WeekLocksAt),
// or in a challenge the author left once that week was locked (AbandonedAt,
// the bound scoring.Points keeps them in a week by). An activity across the
// end of a week belongs to the week it starts in. A CrossFit challenge never
// locks an activity of another sport (sportCounts).
func IsLocked(now time.Time, a Activity, challenges []Participation) bool {
	for _, c := range challenges {
		if locksAt, ok := lockOf(c, a); ok && !now.Before(locksAt) {
			return true
		}
	}
	return false
}

// Lock is the instant At an activity gets locked and the time zone of the challenge locking it.
type Lock struct {
	At       time.Time
	Location *time.Location
}

// FirstLock returns the first instant activity a is locked at (IsLocked), with the zone of
// a challenge locking it then (none: no zone), false when none ever does. It may be past.
func FirstLock(a Activity, challenges []Participation) (Lock, bool) {
	var first Lock
	found := false
	for _, c := range challenges {
		if locksAt, ok := lockOf(c, a); ok && (!found || locksAt.Before(first.At)) {
			first, found = Lock{At: locksAt, Location: c.Location}, true
		}
	}
	return first, found
}

// lockOf returns the instant from which c locks activity a (IsLocked), and
// false when it never does.
func lockOf(c Participation, a Activity) (time.Time, bool) {
	// A participation abandoned always has its instant (schema check).
	w := window(c)
	if (!c.Active && c.AbandonedAt == nil) || !sportCounts(c, a.SportCode) || !w.Contains(a.StartedAt) {
		return time.Time{}, false
	}
	// A challenge whose weeks cannot be cut locks rather than lets an
	// activity move: the time zone is validated at creation.
	if c.Location == nil {
		return time.Time{}, true
	}
	week := w.WeekOf(a.StartedAt)
	// Left once that week was locked (never after now): it stays locked.
	if c.Active || scoring.RankedAfterLeaving(w, week, c.AbandonedAt) {
		return w.WeekLocksAt(week), true
	}
	return time.Time{}, false
}

// Touched returns the ids of the challenges, in the order of challenges,
// whose rankings any of activities, all of one author, is part of: those
// where it counts (Contributions), and those the author left once its week
// was locked, where the points category and the elimination still judge them
// (README §2.3). An admin change of an activity, from the first of activities
// to the second maybe, recomputes each of them (README §2.12). A challenge
// left whose weeks cannot be cut is touched rather than missed.
func Touched(challenges []Participation, activities ...Activity) []string {
	var out []string
	for _, c := range challenges {
		for _, a := range activities {
			if ranked(c, a) {
				out = append(out, c.ChallengeID)
				break
			}
		}
	}
	return out
}

// ranked reports whether a is part of the rankings of c: it counts there
// (counts), or its author left c once its week was locked, where the points
// category, the elimination and the WOD still judge it (keptAfterLeaving).
func ranked(c Participation, a Activity) bool {
	return counts(c, a) || (sportCounts(c, a.SportCode) && keptAfterLeaving(c, a.StartedAt))
}

// keptAfterLeaving reports whether the author left c once the week of an
// activity started at startedAt was locked: the points category and the
// elimination still judge them in that week (README §2.3).
func keptAfterLeaving(c Participation, startedAt time.Time) bool {
	w := window(c)
	if c.Active || c.AbandonedAt == nil || !w.Contains(startedAt) {
		return false
	}
	if c.Location == nil {
		return true
	}
	return scoring.RankedAfterLeaving(w, w.WeekOf(startedAt), c.AbandonedAt)
}

// ScoreTarget is the WOD a result targets, as module wod reads it: its
// challenge and its local day there, YYYY-MM-DD.
type ScoreTarget struct {
	ChallengeID string
	Day         string
}

// ScoresRefusal tells why activity a, its author having challenges, may not
// carry a result for each of targets (README §2.5); it returns nil if it
// may. targets has one entry per result entered, in their order, an absent
// one for a WOD not found, and wodIDs as many, the WODs they entered, as sent. Only a
// CrossFit activity carries results (422 scores_not_allowed, without
// params); otherwise each WOD is judged (wodRefusal), the refusal has the
// code of the first refused and names every one refused in params.wods.
func ScoresRefusal(a Activity, wodIDs []string, targets []*ScoreTarget, challenges []Participation) error {
	if len(targets) == 0 {
		return nil
	}
	if a.SportCode != scoring.CrossFitSport {
		return apperr.New(apperr.CodeScoresNotAllowed, nil)
	}
	if len(wodIDs) != len(targets) {
		return fmt.Errorf("judge results: %d wod ids for %d targets", len(wodIDs), len(targets))
	}
	var code apperr.Code
	var refused []string
	for index, target := range targets {
		refusal := wodRefusal(a, target, challenges)
		if refusal == "" {
			continue
		}
		if code == "" {
			code = refusal
		}
		refused = append(refused, wodIDs[index])
	}
	if code == "" {
		return nil
	}
	refusal := apperr.New(code, nil)
	refusal.Params = map[string]string{apperr.WODsParam: strings.Join(refused, ",")}
	return refusal
}

// wodRefusal is the code refusing a result of CrossFit activity a for target,
// empty if none: a WOD not found and one of a challenge where a is not
// ranked (ranked) answer alike (wod_part_unavailable), revealing nothing: a
// challenge its author left once the week of a was locked takes results from
// an admin only, the week being locked to its author (IsLocked); the day of
// the WOD is in the week of that challenge a starts in (wod_other_week), any
// day of it.
func wodRefusal(a Activity, target *ScoreTarget, challenges []Participation) apperr.Code {
	index := -1
	if target != nil {
		index = slices.IndexFunc(challenges, func(c Participation) bool {
			return c.ChallengeID == target.ChallengeID && ranked(c, a)
		})
	}
	// A challenge whose weeks cannot be cut holds no WOD that counts.
	if index < 0 || challenges[index].Location == nil {
		return apperr.CodeWODPartUnavailable
	}
	weeks := window(challenges[index])
	day, err := time.Parse(time.DateOnly, target.Day)
	if err != nil || weeks.WeekOf(scoring.StartOfDay(day.Year(), day.Month(), day.Day(), weeks.Location)) != weeks.WeekOf(a.StartedAt) {
		return apperr.CodeWODOtherWeek
	}
	return ""
}

// CarriedWOD is a WOD, of local day Day (YYYY-MM-DD, at most one a day in its
// challenge), that an activity started at StartedAt carries.
type CarriedWOD struct {
	ChallengeID string
	Day         string
	StartedAt   time.Time
}

// WODDayRefusal tells why candidate may not carry a result for each of targets,
// all accepted by ScoresRefusal, carried being the WODs of the other activities
// of its author: one WOD a day in each challenge, the local day candidate starts
// on there (README §2.5, Q3; 422 wod_day_already_entered). Module wod refuses the
// same WOD on two activities.
func WODDayRefusal(candidate Activity, targets []*ScoreTarget, challenges []Participation, carried []CarriedWOD) error {
	for index, target := range targets {
		refused := slices.ContainsFunc(targets[:index], func(other *ScoreTarget) bool {
			return other.ChallengeID == target.ChallengeID && other.Day != target.Day
		}) || slices.ContainsFunc(carried, func(other CarriedWOD) bool {
			return other.ChallengeID == target.ChallengeID && other.Day != target.Day && sameLocalDay(candidate.StartedAt, other.StartedAt, target.ChallengeID, challenges)
		})
		if refused {
			return apperr.New(apperr.CodeWODDayAlreadyEntered, nil)
		}
	}
	return nil
}

// sameLocalDay reports whether both are one day in challengeID, which ScoresRefusal found.
func sameLocalDay(first, second time.Time, challengeID string, challenges []Participation) bool {
	index := slices.IndexFunc(challenges, func(participation Participation) bool { return participation.ChallengeID == challengeID })
	if index < 0 || challenges[index].Location == nil {
		return false
	}
	location := challenges[index].Location
	return first.In(location).Format(time.DateOnly) == second.In(location).Format(time.DateOnly)
}

// counts reports whether activity a counts in c.
func counts(c Participation, a Activity) bool {
	return c.Active && sportCounts(c, a.SportCode) && window(c).Contains(a.StartedAt)
}

// sportCounts reports whether an activity of sportCode may count in c: a
// CrossFit challenge has the presence and the WOD only, which count CrossFit
// sessions alone (README §2.3); any other counts every sport.
func sportCounts(c Participation, sportCode string) bool {
	return c.ReferenceSport != scoring.CrossFitSport || sportCode == scoring.CrossFitSport
}

func window(c Participation) scoring.Window {
	return scoring.Window{Start: c.StartsAt, End: c.EndsAt, Location: c.Location}
}
