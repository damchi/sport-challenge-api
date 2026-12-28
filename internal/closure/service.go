// Package closure runs the work done when a week or a challenge ends: it
// judges the weeks that ended in the elimination category and records
// the eliminations, and it freezes the final ranking of every category when
// the challenge is over, once. Rankings never read the eliminations (they are
// computed from the raw activities); only a result snapshot is the stored
// result of a finished challenge.
package closure

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/platform/clock"
	"github.com/damchi/sport-challenge-api/internal/scoring"
)

// repository is what the service needs from the storage.
type repository interface {
	// AwaitActivityWrites waits for the end of every activity write that
	// checked the lock of its weeks before it was called (db.AwaitWeekWrites).
	AwaitActivityWrites(ctx context.Context) error
	// ClosableChallenges lists the challenges not deleted and started at now
	// that still have a week to close before the last one, with the weeks
	// they closed.
	ClosableChallenges(ctx context.Context, now time.Time) ([]Listed, error)
	// ClosedWeeks gives the numbers of the weeks of the challenge already closed.
	ClosedWeeks(ctx context.Context, challengeID string) ([]int, error)
	// CloseWeek records, in one transaction, the closure of a week and the
	// eliminations of that week, and returns how many it wrote (none for a
	// participation erased since). It reports false, and records nothing,
	// when the week was already closed (by a run at the same time).
	CloseWeek(ctx context.Context, c Challenge, week int, closedAt time.Time, eliminated []scoring.Eliminated) (recorded bool, written int, err error)
	// EndedChallenges lists the ids of the challenges not deleted that are
	// over at now and have no result snapshot.
	EndedChallenges(ctx context.Context, now time.Time) ([]string, error)
	// SaveSnapshots records the snapshots of a challenge and the closure of
	// its last week in one transaction. It reports false, and records
	// nothing, when they were already taken (by a run at the same time). It
	// fails with errRankedAccountDeleted, and records nothing, when an
	// account ranked in them was deleted since.
	SaveSnapshots(ctx context.Context, challengeID string, createdAt time.Time, snapshots []Snapshot, last LastWeek) (bool, error)
	// Challenge reads a challenge not deleted with its categories, whatever
	// its status; false when there is none.
	Challenge(ctx context.Context, id string) (ChallengeWithCategories, bool, error)
	// WithWeeksShared runs fn in a transaction holding the week lock shared.
	WithWeeksShared(ctx context.Context, fn func(ctx context.Context) error) error
	// LockWeeks takes the week lock alone in the transaction ctx carries.
	LockWeeks(ctx context.Context) error
	// ClearResults erases the eliminations, closures and result snapshots
	// of a challenge.
	ClearResults(ctx context.Context, id string) error
}

// errRankedAccountDeleted is an account deleted between the ranking of a
// challenge and the writing of its snapshots: the results are not frozen
// yet, so the deletion counts, and the challenge is ranked again without it.
var errRankedAccountDeleted = errors.New("an account ranked was deleted since the ranking")

// freezeAttempts is how many times a challenge is ranked in one run when an
// account ranked is deleted meanwhile; the next run tries again.
const freezeAttempts = 2

// Category types, as the challenge module stores them (categories.type).
const (
	categoryCumulativeTime     = "cumulative_time"
	categoryCumulativeDistance = "cumulative_distance"
	categoryElimination        = "elimination"
	categoryPoints             = "points"
	categoryElevation          = "cumulative_elevation"
	categoryWOD                = "wod"
)

// Activities gives the participants of a challenge and, in one query, the
// totals of the activities of its active participants started in the window,
// their distances weighed by the factors of referenceSport (README §2.4) and
// their durations capped by its pace caps (README §2.4 bis),
// per participant and week for weeklySport (abandoned participants included,
// judged in the weeks locked before they left), per participant and sport
// for the others; with minSessionSeconds > 0, the groups of a points category whose
// minimum session it is: every sport per participant, week and sport,
// abandoned participants included; with elevation, the sum of the elevation
// gains of each total; with everyWeek, every sport per participant, week and
// sport, abandoned participants included, for the weekly podiums of the
// overall ranking (module leaderboard, which ranks from the same data).
type Activities interface {
	Participants(ctx context.Context, challengeID string) ([]scoring.Participant, error)
	Activities(ctx context.Context, challengeID string, w scoring.Window, referenceSport, weeklySport string, minSessionSeconds int, elevation, everyWeek bool) ([]scoring.Activity, error)
	// Workouts gives the WODs of a challenge, by day, with the scores that
	// count.
	Workouts(ctx context.Context, challengeID string, w scoring.Window) ([]scoring.Workout, error)
}

// Service holds the use cases of the closure.
type Service struct {
	repo   repository
	data   Activities
	clock  clock.Clock
	logger *slog.Logger
}

// NewService returns a Service.
func NewService(repo repository, data Activities, c clock.Clock, logger *slog.Logger) *Service {
	return &Service{repo: repo, data: data, clock: c, logger: logger}
}

// CloseWeeks closes every week that is locked (7 am, local time, on the
// first day of the next week: scoring.Window.WeekLocksAt), in every
// challenge, and has no closure yet: the eliminations of the week are those
// of the scorer, recorded with the closure in one transaction. A week that ended but is not
// locked yet is left for a later run. It can be run again and again: a week
// is judged by its activities, which no longer change once it is locked, so
// when it runs does not change them, even after the challenge is over.
// The last week of a challenge is left to its finalization. One thing is read
// as of the run: who is abandoned and when (see closeChallenge). Each challenge is
// read again and judged in a transaction holding the week lock shared, so
// that a recompute (Recompute) runs before or after, never in between; one
// with no locked week to close, as listed, opens none (nothingToClose). A
// challenge in error records nothing and does not stop the others; the
// errors are joined. Once ctx is cancelled, the rest is left to the next run.
func (s *Service) CloseWeeks(ctx context.Context) (Result, error) {
	now, err := s.now(ctx)
	if err != nil {
		return Result{}, err
	}
	listed, err := s.repo.ClosableChallenges(ctx, now)
	if err != nil {
		return Result{}, err
	}
	var result Result
	var errs []error
	// now was read before the lock of each challenge, unlike Recompute: an
	// earlier instant locks no more weeks, and the writes that checked
	// against it were awaited (s.now).
	for _, candidate := range listed {
		// Stopped (SIGTERM): the next run takes the rest, not failed.
		if err := ctx.Err(); err != nil {
			errs = append(errs, err)
			break
		}
		if nothingToClose(candidate, now) {
			continue
		}
		id := candidate.ID
		var weeks, eliminations int
		err := s.repo.WithWeeksShared(ctx, func(ctx context.Context) error {
			c, ok, err := s.reread(ctx, id)
			if err != nil || !ok {
				return err
			}
			closable, ok := closableOf(c)
			if !ok {
				return nil
			}
			weeks, eliminations, err = s.closeChallenge(ctx, closable, now)
			return err
		})
		if err != nil {
			// The transaction rolled back: nothing of it was recorded.
			weeks, eliminations = 0, 0
		}
		result.Weeks += weeks
		result.Eliminations += eliminations
		if weeks > 0 {
			result.Challenges++
		}
		if err != nil {
			// Stopped during the challenge: an interruption, not its failure.
			if ctx.Err() != nil {
				errs = append(errs, fmt.Errorf("challenge %s: %w", id, err))
				break
			}
			s.logger.Error("close weeks", slog.String("challenge_id", id), slog.String("error", err.Error()))
			errs = append(errs, fmt.Errorf("challenge %s: %w", id, err))
		}
	}
	return result, errors.Join(errs...)
}

// awaitWritesTimeout bounds the wait for the activity writes: meanwhile, new
// writes wait behind the run. A run that gives up judges nothing and is run
// again later, with the same result.
const awaitWritesTimeout = 30 * time.Second

// now reads the instant of a run, then waits for the activity writes that
// checked the lock of their weeks before it: an activity accepted just before
// a week locks may commit after that instant, and the week judged without it
// would stay so. Once they end, a week locked at now has all its activities,
// and no other write can change them (it reads a later clock, and is refused).
func (s *Service) now(ctx context.Context) (time.Time, error) {
	now := s.clock.Now()
	ctx, cancel := context.WithTimeout(ctx, awaitWritesTimeout)
	defer cancel()
	if err := s.repo.AwaitActivityWrites(ctx); err != nil {
		return time.Time{}, fmt.Errorf("await activity writes: %w", err)
	}
	return now, nil
}

// closeChallenge closes the weeks of one challenge that are locked at now and
// not closed, oldest first, and counts the weeks and eliminations recorded.
func (s *Service) closeChallenge(ctx context.Context, c Challenge, now time.Time) (weeks, eliminations int, err error) {
	closed, err := s.repo.ClosedWeeks(ctx, c.ID)
	if err != nil {
		return 0, 0, err
	}
	w, todo, err := weeksToClose(c.Timezone, c.StartsAt, c.EndsAt, now, closed)
	if err != nil {
		return 0, 0, err
	}
	if len(todo) == 0 {
		return 0, 0, nil
	}

	// Who is abandoned is read as of now, with when they left: someone who
	// abandons before a week locks is shown as abandoned, not eliminated, and
	// gets no row for it; one who abandons after is still judged in it
	// (scoring.Elimination.Eliminations), so a recompute keeps the
	// eliminations judged before they left.
	participants, err := s.data.Participants(ctx, c.ID)
	if err != nil {
		return 0, 0, err
	}
	// The elimination is run in the reference sport (challenge rules), never
	// weighed (scoring.DistanceFactors); the factors are read as the
	// leaderboard reads them, so both judge the same distances.
	activities, err := s.data.Activities(ctx, c.ID, w, c.ReferenceSport, c.Sport, 0, false, false)
	if err != nil {
		return 0, 0, err
	}
	// No ProgressRanking: it orders the survivors, never who is eliminated.
	scorer := scoring.Elimination{Sport: c.Sport, StepMeters: c.StepMeters, FirstWeekMinMeters: c.FirstWeekMinMeters, ChallengeCreatedAt: c.CreatedAt}
	eliminated := scorer.Eliminations(w, participants, activities)

	for _, week := range todo {
		var inWeek []scoring.Eliminated
		for _, e := range eliminated {
			if e.Week == week {
				inWeek = append(inWeek, e)
			}
		}
		recorded, written, err := s.repo.CloseWeek(ctx, c, week, now, inWeek)
		if err != nil {
			return weeks, eliminations, fmt.Errorf("close week %d: %w", week, err)
		}
		if recorded {
			weeks++
			eliminations += written
		}
	}
	return weeks, eliminations, nil
}

// reread reads challenge id again under the week lock: a recompute may have
// changed it since it was listed (its settings, its dates) or deleted it
// (false).
func (s *Service) reread(ctx context.Context, id string) (ChallengeWithCategories, bool, error) {
	c, ok, err := s.repo.Challenge(ctx, id)
	if err != nil {
		return ChallengeWithCategories{}, false, fmt.Errorf("read challenge again: %w", err)
	}
	return c, ok, nil
}

// closableOf is c as close-weeks judges it, with its elimination category;
// false without one: only the elimination category is judged week by week.
func closableOf(c ChallengeWithCategories) (Challenge, bool) {
	for _, cat := range c.Categories {
		if cat.Type == categoryElimination {
			return Challenge{
				ID: c.ID, Timezone: c.Timezone, StartsAt: c.StartsAt, EndsAt: c.EndsAt, ReferenceSport: c.ReferenceSport,
				CategoryID: cat.ID, Sport: cat.Sport, StepMeters: cat.StepMeters, FirstWeekMinMeters: cat.FirstWeekMinMeters,
				CreatedAt: cat.ChallengeCreatedAt,
			}, true
		}
	}
	return Challenge{}, false
}

// Recompute judges challenge id again, as the worker would at the instant of
// the clock, after an admin change to its past (README §2.12): its
// eliminations, the closures of its weeks and its result snapshots are
// erased, every week locked at now but the last is judged again in order
// (close-weeks), then, once the last week is locked, the results are frozen
// again with the closure of that week (finalize-challenges). A challenge the
// change made in progress again (longer, later) thus loses its results until
// its new end. It is the code of the worker on the same data, so it gives
// the same result; who is abandoned is read as of now, as by a run.
//
// It runs in the transaction of the change, which ctx carries (db.InTx), so
// that the change and its consequences commit or roll back together; outside
// of one it is refused. It holds the week lock alone (LockWeeks) until that
// transaction ends: no activity write and no run of the worker on a
// challenge is in progress meanwhile, and the clock is read once it is held,
// so that a week locked at now has all its activities. The change takes the
// lock first, before any row (db.LockWeeks). 404 challenge_not_found for a
// challenge unknown or deleted. It checks no right: it is called by the
// admin changes only (admin.Corrections), never by a handler.
func (s *Service) Recompute(ctx context.Context, id string) error {
	if err := s.repo.LockWeeks(ctx); err != nil {
		return err
	}
	now := s.clock.Now()
	c, ok, err := s.repo.Challenge(ctx, id)
	if err != nil {
		return fmt.Errorf("read challenge: %w", err)
	}
	if !ok {
		return apperr.New(apperr.CodeChallengeNotFound, nil)
	}
	if err := s.repo.ClearResults(ctx, id); err != nil {
		return err
	}
	if closable, ok := closableOf(c); ok {
		if _, _, err := s.closeChallenge(ctx, closable, now); err != nil {
			return err
		}
	}
	if _, err := s.finalizeChallenge(ctx, c, now); err != nil {
		return err
	}
	return nil
}

// nothingToClose tells whether listed has no week locked at now left to
// close, as listed: it is then skipped without a transaction. A change
// committed since the listing is read under the lock, or by the next run. A
// challenge whose window cannot be read is not skipped: its transaction
// reports the error.
func nothingToClose(listed Listed, now time.Time) bool {
	_, todo, err := weeksToClose(listed.Timezone, listed.StartsAt, listed.EndsAt, now, listed.Closed)
	return err == nil && len(todo) == 0
}

// weeksToClose gives the window of a challenge at now and its weeks locked
// at now and not closed, oldest first. The last week locks after the
// challenge: its finalization judges it.
func weeksToClose(timezone string, startsAt, endsAt, now time.Time, closed []int) (scoring.Window, []int, error) {
	loc, err := time.LoadLocation(timezone)
	if err != nil {
		return scoring.Window{}, nil, fmt.Errorf("challenge time zone %q: %w", timezone, err)
	}
	w := scoring.Window{Start: startsAt, End: endsAt, Location: loc, Now: now}
	return w, openWeeks(min(w.LockedWeeks(), w.Weeks()-1), closed), nil
}

// openWeeks lists, in order, the weeks 1 to locked that are not in closed.
func openWeeks(locked int, closed []int) []int {
	isClosed := make(map[int]bool, len(closed))
	for _, n := range closed {
		isClosed[n] = true
	}
	var todo []int
	for n := 1; n <= locked; n++ {
		if !isClosed[n] {
			todo = append(todo, n)
		}
	}
	return todo
}

// FinalizeChallenges freezes the results of every challenge whose last week
// is locked (7 am, local time, on the first day after the challenge) and has
// none: until then, an activity of the last week can still be entered. The final ranking
// of each category, computed from the raw activities by the scorer of the
// category, is recorded in one transaction per challenge, with the closure
// of its last week and the eliminations judged in it (as close-weeks records
// the other weeks). It can be run again and again: a challenge with its
// snapshots is not listed, and a run at the same time records nothing. Who
// is abandoned is read as of the run, which changes nothing after the end:
// nobody can abandon or be excluded from a challenge that is over, and the
// activities of a locked week no longer change. Challenges deleted get no
// snapshot. Each challenge is read again and frozen in a transaction holding
// the week lock shared, as in CloseWeeks. A challenge in error does not stop
// the others, a cancelled ctx does; the errors are joined.
func (s *Service) FinalizeChallenges(ctx context.Context) (FinalizeResult, error) {
	now, err := s.now(ctx)
	if err != nil {
		return FinalizeResult{}, err
	}
	ids, err := s.repo.EndedChallenges(ctx, now)
	if err != nil {
		return FinalizeResult{}, err
	}
	var result FinalizeResult
	var errs []error
	for _, id := range ids {
		// Stopped (SIGTERM), as in CloseWeeks.
		if err := ctx.Err(); err != nil {
			errs = append(errs, err)
			break
		}
		var done bool
		err := s.repo.WithWeeksShared(ctx, func(ctx context.Context) error {
			c, ok, err := s.reread(ctx, id)
			if err != nil || !ok {
				return err
			}
			done, err = s.finalizeChallenge(ctx, c, now)
			return err
		})
		if err != nil {
			done = false
		}
		if done {
			result.Challenges++
		}
		if err != nil {
			// Stopped during the challenge: an interruption, not its failure.
			if ctx.Err() != nil {
				errs = append(errs, fmt.Errorf("challenge %s: %w", id, err))
				break
			}
			s.logger.Error("finalize challenge", slog.String("challenge_id", id), slog.String("error", err.Error()))
			errs = append(errs, fmt.Errorf("challenge %s: %w", id, err))
		}
	}
	return result, errors.Join(errs...)
}

// finalizeChallenge records the snapshots of one challenge once its last
// week is locked, and reports whether this run did. The results are frozen
// when they are written, not when the last week locks: an account deleted
// until then leaves them, and in the points category the next ones take its
// places and its points (README §2.2). So a deletion between the ranking and
// the writing has the challenge ranked again.
func (s *Service) finalizeChallenge(ctx context.Context, c ChallengeWithCategories, now time.Time) (bool, error) {
	loc, err := time.LoadLocation(c.Timezone)
	if err != nil {
		return false, fmt.Errorf("challenge time zone %q: %w", c.Timezone, err)
	}
	w := scoring.Window{Start: c.StartsAt, End: c.EndsAt, Location: loc, Now: now}
	if now.Before(w.WeekLocksAt(w.Weeks())) {
		return false, nil
	}
	for attempt := 1; ; attempt++ {
		done, err := s.freeze(ctx, c, w)
		if errors.Is(err, errRankedAccountDeleted) && attempt < freezeAttempts {
			continue
		}
		return done, err
	}
}

// freeze ranks every category of challenge c in window w and records the
// snapshots, with the closure of its last week.
func (s *Service) freeze(ctx context.Context, c ChallengeWithCategories, w scoring.Window) (bool, error) {
	last := LastWeek{Number: w.Weeks()}
	participants, err := s.data.Participants(ctx, c.ID)
	if err != nil {
		return false, err
	}
	overall := hasOverall(c.Categories)
	activities, err := s.data.Activities(ctx, c.ID, w, c.ReferenceSport, eliminationSport(c.Categories), minSessionSeconds(c.Categories), hasElevation(c.Categories), overall)
	if err != nil {
		return false, err
	}
	snapshots := make([]Snapshot, len(c.Categories))
	for i, cat := range c.Categories {
		if cat.Type == categoryWOD {
			workouts, err := s.data.Workouts(ctx, c.ID, w)
			if err != nil {
				return false, err
			}
			payload, err := json.Marshal(wodPayloadOf(scoring.WOD{Workouts: workouts}, w, participants))
			if err != nil {
				return false, fmt.Errorf("encode rankings of category %s: %w", cat.ID, err)
			}
			snapshots[i] = Snapshot{CategoryID: cat.ID, Type: cat.Type, Payload: payload}
			continue
		}
		scorer, err := scorerOf(cat)
		if err != nil {
			return false, err
		}
		if cat.Type == categoryElimination {
			last.CategoryID = cat.ID
			// The eliminations only: the ranking, ProgressRanking included, is scorerOf's.
			e := scoring.Elimination{Sport: cat.Sport, StepMeters: cat.StepMeters, FirstWeekMinMeters: cat.FirstWeekMinMeters, ChallengeCreatedAt: cat.ChallengeCreatedAt}
			for _, out := range e.Eliminations(w, participants, activities) {
				if out.Week == last.Number {
					last.Eliminated = append(last.Eliminated, out)
				}
			}
		}
		frozen := newPayload(scorer.Score(w, participants, activities))
		if points, ok := scorer.(scoring.Points); ok {
			frozen.addBreakdown(points.Breakdown(w, participants, activities))
		}
		if overall {
			podiums := weekPodiums(scoring.WeekRankingsOf(scorer, w, participants, activities))
			frozen.WeekPodiums = &podiums
		}
		payload, err := json.Marshal(frozen)
		if err != nil {
			return false, fmt.Errorf("encode ranking of category %s: %w", cat.ID, err)
		}
		snapshots[i] = Snapshot{CategoryID: cat.ID, Type: cat.Type, Payload: payload}
	}
	done, err := s.repo.SaveSnapshots(ctx, c.ID, w.Now, snapshots, last)
	if err != nil {
		return false, fmt.Errorf("save snapshots: %w", err)
	}
	return done, nil
}

// eliminationSport is the sport of the elimination category, the only one
// counted week by week; empty without such a category.
func eliminationSport(categories []Category) string {
	for _, cat := range categories {
		if cat.Type == categoryElimination {
			return cat.Sport
		}
	}
	return ""
}

// minSessionSeconds is the minimum session of the points category, whose
// groups are then read; 0 without such a category.
func minSessionSeconds(categories []Category) int {
	for _, cat := range categories {
		if cat.Type == categoryPoints {
			return cat.MinSessionSeconds
		}
	}
	return 0
}

// hasElevation reports whether categories need the elevation gains read:
// the cumulative elevation category, or the weekly elevation criterion of the
// points category.
func hasElevation(categories []Category) bool {
	for _, cat := range categories {
		if cat.Type == categoryElevation || (cat.Type == categoryPoints && slices.Contains(cat.Criteria, scoring.CriterionWeeklyElevation)) {
			return true
		}
	}
	return false
}

// hasOverall reports whether categories give an overall ranking (scoring.HasOverall).
func hasOverall(categories []Category) bool {
	categoryTypes := make([]string, len(categories))
	for index, cat := range categories {
		categoryTypes[index] = cat.Type
	}
	return scoring.HasOverall(categoryTypes)
}

// scorerOf returns the scorer of a category, from the type and the settings
// frozen at the creation of the challenge (as the leaderboard does).
func scorerOf(cat Category) (scoring.Scorer, error) {
	switch cat.Type {
	case categoryCumulativeTime:
		return scoring.Duration{}, nil
	case categoryCumulativeDistance:
		return scoring.Distance{}, nil
	case categoryElimination:
		return scoring.Elimination{Sport: cat.Sport, StepMeters: cat.StepMeters, FirstWeekMinMeters: cat.FirstWeekMinMeters, ProgressRanking: cat.ProgressRanking, ChallengeCreatedAt: cat.ChallengeCreatedAt}, nil
	case categoryPoints:
		return scoring.Points{Criteria: cat.Criteria, Podium: cat.Podium}, nil
	case categoryElevation:
		return scoring.Elevation{}, nil
	default:
		return nil, fmt.Errorf("unknown category type %q", cat.Type)
	}
}

// payload is the stored ranking of a category. It names participants by id,
// never by pseudo; an account deleted since is left out when it is served.
type payload struct {
	Entries []payloadEntry `json:"entries"`
	// WeekPodiums is, in a challenge with an overall ranking, the podium of
	// each week of the category, frozen with the rest so that nobody moves up
	// in them once an account is deleted (README §2.6). A pointer: an empty
	// list when there is none, absent without an overall ranking and in the
	// results frozen before it, which compute them when read.
	WeekPodiums *[]payloadPodium `json:"week_podiums,omitempty"`
}

// payloadPodium is a line of the podium of week Week (scoring.OnPodium).
type payloadPodium struct {
	Week   int    `json:"week"`
	UserID string `json:"user_id"`
	Rank   int    `json:"rank"`
	Value  int    `json:"value"`
}

// weekPodiums is the podium lines of rankings, the ranking of week n at
// index n-1 (scoring.WeekRankingsOf), week by week.
func weekPodiums(rankings [][]scoring.Entry) []payloadPodium {
	podiums := []payloadPodium{}
	for index, ranking := range rankings {
		for _, line := range ranking {
			if scoring.OnPodium(line) {
				podiums = append(podiums, payloadPodium{Week: index + 1, UserID: line.UserID, Rank: line.Rank, Value: line.Value})
			}
		}
	}
	return podiums
}

type payloadEntry struct {
	UserID    string `json:"user_id"`
	Rank      int    `json:"rank"`
	Value     int    `json:"value"`
	Abandoned bool   `json:"abandoned"`
	// EliminatedWeek is the week of the elimination, in the elimination
	// category; absent for a survivor.
	EliminatedWeek int `json:"eliminated_week,omitempty"`
	// ProgressMeters is the final total progress of a survivor of the
	// elimination ranked by it; absent otherwise.
	ProgressMeters *int `json:"progress_meters,omitempty"`
	// Weeks is, in the points category only, the points of each week the
	// participant is ranked in (scoring.Points.Breakdown), frozen with the
	// rest: an empty list when there is none, absent in the other
	// categories.
	Weeks *[]payloadWeek `json:"weeks,omitempty"`
	// WODWeeks is, in the WOD category only, the points of each week the
	// participant is ranked in, WOD by WOD (scoring.WOD.Breakdown).
	WODWeeks *[]wodWeek `json:"wod_weeks,omitempty"`
}

// payloadWeek is what a participant scored in a week of the points category.
type payloadWeek struct {
	Week     int                `json:"week"`
	Points   int                `json:"points"`
	Criteria []payloadCriterion `json:"criteria"`
}

// payloadCriterion is the line of a participant in the ranking of a
// criterion for a week; rank 0 for a value of 0.
type payloadCriterion struct {
	Criterion string `json:"criterion"`
	Rank      int    `json:"rank"`
	Value     int    `json:"value"`
	Points    int    `json:"points"`
}

// addBreakdown sets the weeks of each entry from breakdown, by participant.
func (p payload) addBreakdown(breakdown map[string][]scoring.WeekPoints) {
	for i := range p.Entries {
		weeks := make([]payloadWeek, 0, len(breakdown[p.Entries[i].UserID]))
		for _, wp := range breakdown[p.Entries[i].UserID] {
			pw := payloadWeek{Week: wp.Week, Points: wp.Points, Criteria: make([]payloadCriterion, len(wp.Criteria))}
			for j, c := range wp.Criteria {
				pw.Criteria[j] = payloadCriterion(c)
			}
			weeks = append(weeks, pw)
		}
		p.Entries[i].Weeks = &weeks
	}
}

func newPayload(entries []scoring.Entry) payload {
	p := payload{Entries: make([]payloadEntry, len(entries))}
	for i, e := range entries {
		p.Entries[i] = payloadEntry{UserID: e.UserID, Rank: e.Rank, Value: e.Value, Abandoned: e.Abandoned}
		if e.Progress != nil && e.Progress.Status == scoring.StatusEliminated {
			p.Entries[i].EliminatedWeek = e.Progress.EliminatedWeek
		}
		if e.Progress != nil && !e.Abandoned {
			p.Entries[i].ProgressMeters = e.Progress.ProgressMeters
		}
	}
	return p
}

// wodPayload is the stored rankings of the WOD category: men, women and
// scratch, in that order.
type wodPayload struct {
	Rankings []wodRanking `json:"rankings"`
}

type wodRanking struct {
	Division string         `json:"division"`
	Entries  []payloadEntry `json:"entries"`
}

type wodWeek struct {
	Week   int          `json:"week"`
	Points int          `json:"points"`
	WODs   []wodOfAWeek `json:"wods"`
}

// wodOfAWeek is the line of a participant in WOD WODID; Result is nil
// without a result, which has no rank.
type wodOfAWeek struct {
	WODID  string     `json:"wod_id"`
	Rank   int        `json:"rank"`
	Points int        `json:"points"`
	Result *wodResult `json:"result"`
}

type wodResult struct {
	Rx          bool    `json:"rx"`
	TimeSeconds int     `json:"time_seconds"`
	Rounds      int     `json:"rounds"`
	Reps        int     `json:"reps"`
	MaxValue    float64 `json:"max_value"`
	SetTimes    []*int  `json:"set_times,omitempty"`
}

// wodPayloadOf ranks the WOD category c of window w, every week locked, with
// the detail of each line by week and WOD.
func wodPayloadOf(c scoring.WOD, w scoring.Window, participants []scoring.Participant) wodPayload {
	rankings, breakdown := c.Score(w, participants), c.Breakdown(w, participants)
	var p wodPayload
	for _, r := range []string{scoring.DivisionMen, scoring.DivisionWomen, scoring.RankingScratch} {
		entries := newPayload(rankings[r]).Entries
		for i := range entries {
			weeks := make([]wodWeek, 0, len(breakdown[r][entries[i].UserID]))
			for _, wk := range breakdown[r][entries[i].UserID] {
				week := wodWeek{Week: wk.Week, Points: wk.Points, WODs: make([]wodOfAWeek, len(wk.WODs))}
				for index, line := range wk.WODs {
					week.WODs[index] = wodOfAWeek{WODID: line.WODID, Rank: line.Rank, Points: line.Points}
					if result := line.Result; result != nil {
						week.WODs[index].Result = &wodResult{Rx: result.Rx, TimeSeconds: result.TimeSeconds, Rounds: result.Rounds, Reps: result.Reps, MaxValue: result.MaxValue, SetTimes: result.SetTimes}
					}
				}
				weeks = append(weeks, week)
			}
			entries[i].WODWeeks = &weeks
		}
		p.Rankings = append(p.Rankings, wodRanking{Division: r, Entries: entries})
	}
	return p
}
