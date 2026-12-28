// Package leaderboard assembles the rankings of a challenge: it loads the
// participants and their activities, and has the scorer of each category
// rank them. Nothing is stored: a ranking is always computed from the raw
// activities.
package leaderboard

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/damchi/sport-challenge-api/internal/platform/auth"
	"github.com/damchi/sport-challenge-api/internal/platform/clock"
	"github.com/damchi/sport-challenge-api/internal/platform/db"
	"github.com/damchi/sport-challenge-api/internal/scoring"
)

// repository is what the service needs from the storage.
type repository interface {
	// ParticipantsOf gives the participants of each challenge, in one query.
	ParticipantsOf(ctx context.Context, challengeIDs []string) (map[string][]scoring.Participant, error)
	// ActivitiesOf gives, in one query once the distance factors and the
	// pace caps of the catalogue are read, the totals of the activities of the
	// active participants of each challenge started in its window: per
	// participant and week for its weekly sport (abandoned participants
	// included), per participant and sport for the others; with a points
	// category, per participant, week and sport for every sport, abandoned
	// participants included.
	ActivitiesOf(ctx context.Context, scopes []Scope) (map[string][]scoring.Activity, error)
	// WODsOf gives the WODs of each challenge with the way each counts and
	// its results that count.
	WODsOf(ctx context.Context, scopes []Scope) (map[string][]scoring.Workout, error)
	// TypedWOD gives WOD wodID of the challenge with its day in the time zone
	// of window w, or false when the challenge has no such WOD.
	TypedWOD(ctx context.Context, challengeID, wodID string, w scoring.Window) (TypedWOD, bool, error)
	// Snapshots gives the frozen results of the challenge by category type,
	// and when they were frozen; none until the worker has finalized it.
	Snapshots(ctx context.Context, challengeID string) (map[string]json.RawMessage, time.Time, error)
	// SnapshotsOf gives, in one query, the frozen results of each challenge
	// by category type; none for a challenge not finalized yet.
	SnapshotsOf(ctx context.Context, challengeIDs []string) (map[string]map[string]json.RawMessage, error)
	// DeletedAccounts gives which of ids are deleted (anonymized) accounts,
	// left out of the frozen results.
	DeletedAccounts(ctx context.Context, ids []string) (map[string]bool, error)
}

// Challenges gives challenge challengeID, with its categories, for actor to
// read its leaderboard; it answers 404 challenge_not_found when the rights
// matrix forbids it (module challenge).
type Challenges interface {
	Challenge(ctx context.Context, actor auth.Actor, challengeID string) (Challenge, error)
}

// Profiles gives the public name of each user of ids; an anonymized account
// has none (module user).
type Profiles interface {
	Names(ctx context.Context, ids []string) (map[string]Name, error)
}

// Service holds the use cases of the leaderboard.
type Service struct {
	challenges Challenges
	profiles   Profiles
	repo       repository
	clock      clock.Clock
	// atRisk is how long before the end of a week a participant under the
	// minimum is at risk.
	atRisk time.Duration
	// rankings keeps the rankings computed by this instance a short while.
	rankings *rankings
	// zones keeps the time zones of the challenges once loaded, for this
	// service (the API builds one).
	zones *clock.Zones
}

// NewService returns a Service.
func NewService(challenges Challenges, profiles Profiles, repo repository, c clock.Clock, atRisk time.Duration) *Service {
	return &Service{challenges: challenges, profiles: profiles, repo: repo, clock: c, atRisk: atRisk, rankings: newRankings(), zones: clock.NewZones()}
}

// Get returns the ranking of every category of challenge id, in position
// order, as actor may read it (the rule is the challenge module's, and
// nothing is loaded before it passes). Abandoned participants are listed in
// each category, unranked; deleted accounts are not listed at all. The weeks
// locked at the instant of the clock are judged (7 am, local time, on the first
// day of the next week). Once the challenge is over, the frozen results are
// served; until the worker has frozen them, at the earliest when the last
// week locks, the ranking is computed, which gives the same result once it
// is locked: the weeks are locked by the clock, not by the worker. The
// rights are checked on every call; the ranking computed may then be one
// kept from less than keptFor before, at the instant it was computed
// (ComputedAt), except in a transaction (live).
func (s *Service) Get(ctx context.Context, actor auth.Actor, id string) (Leaderboard, error) {
	c, err := s.challenges.Challenge(ctx, actor, id)
	if err != nil {
		return Leaderboard{}, err
	}
	now := s.clock.Now()
	w, scorers, err := s.prepare(c, now)
	if err != nil {
		return Leaderboard{}, err
	}

	if !now.Before(c.EndsAt) {
		board, ok, err := s.frozen(ctx, c, w, scorers)
		if err != nil {
			return Leaderboard{}, err
		}
		if ok {
			return board, nil
		}
	}

	live, err := s.live(ctx, c, w, scorers)
	if err != nil {
		return Leaderboard{}, err
	}
	return live.board, nil
}

// live returns the ranking of challenge c computed from the raw activities
// in window w, by the scorers of its categories. Outside of a transaction,
// the one computed less than keptFor before is served, at the instant it was
// computed (rankings); in the transaction of an admin correction, it is
// always computed, and never kept: it reads what the transaction has not
// committed yet. The ranking is shared by every reader: nothing of it may
// depend on the actor of the request that computes it.
func (s *Service) live(ctx context.Context, c Challenge, w scoring.Window, scorers []scoring.Scorer) (computed, error) {
	if _, ok := db.Tx(ctx); ok {
		return s.compute(ctx, c, w, scorers)
	}
	// The next week to lock is judged then: the ranking no longer holds.
	until := w.Now.Add(keptFor)
	if n := w.LockedWeeks(); n < w.Weeks() && w.WeekLocksAt(n+1).Before(until) {
		until = w.WeekLocksAt(n + 1)
	}
	return s.rankings.get(ctx, c, w.Now, until, func() (computed, error) {
		return s.compute(ctx, c, w, scorers)
	})
}

// compute ranks the participants of challenge c from their activities in
// window w, by the scorers of its categories, with their names.
func (s *Service) compute(ctx context.Context, c Challenge, w scoring.Window, scorers []scoring.Scorer) (computed, error) {
	byChallenge, err := s.repo.ParticipantsOf(ctx, []string{c.ID})
	if err != nil {
		return computed{}, err
	}
	participants := byChallenge[c.ID]
	scope := scopeOf(c, w)
	var activities []scoring.Activity
	if countsActivities(c) {
		activitiesOf, err := s.repo.ActivitiesOf(ctx, []Scope{scope})
		if err != nil {
			return computed{}, err
		}
		activities = activitiesOf[c.ID]
	}
	ids := make([]string, len(participants))
	for i, p := range participants {
		ids[i] = p.UserID
	}
	names, err := s.profiles.Names(ctx, ids)
	if err != nil {
		return computed{}, fmt.Errorf("read names: %w", err)
	}

	// The WODs are read only for a WOD category, in one more query.
	var workouts []scoring.Workout
	if slices.ContainsFunc(c.Categories, func(cat Category) bool { return cat.Type == CategoryWOD }) {
		wods, err := s.repo.WODsOf(ctx, []Scope{{ChallengeID: c.ID, Window: w}})
		if err != nil {
			return computed{}, err
		}
		workouts = wods[c.ID]
	}

	// The WOD category gives its three rankings, one after the other. The
	// categories of a challenge with an overall ranking are also ranked week
	// by week, for its weekly medals.
	board := Leaderboard{ComputedAt: w.Now, Categories: make([]CategoryRanking, 0, len(c.Categories)+2)}
	var weeks [][][]scoring.Entry
	if scope.EveryWeek {
		weeks = make([][][]scoring.Entry, len(c.Categories))
	}
	for i, cat := range c.Categories {
		if cat.Type == CategoryWOD {
			rankings := scoring.WOD{Workouts: workouts}.Score(w, participants)
			for _, d := range []string{scoring.DivisionMen, scoring.DivisionWomen, scoring.RankingScratch} {
				board.Categories = append(board.Categories, CategoryRanking{Type: cat.Type, Division: d, RankedCount: rankedCount(rankings[d]), Entries: named(rankings[d], names)})
			}
			continue
		}
		entries := scorers[i].Score(w, participants, activities)
		board.Categories = append(board.Categories, CategoryRanking{Type: cat.Type, RankedCount: rankedCount(entries), Entries: named(entries, names)})
		if weeks != nil {
			weeks[i] = scoring.WeekRankingsOf(scorers[i], w, participants, activities)
		}
	}
	// The final medals count once the challenge is over (README §2.3).
	board.Overall = overallOf(board.Categories, weeks, !w.Now.Before(w.End))
	return computed{window: w, participants: participants, activities: activities, workouts: workouts, names: names, weeks: weeks, board: board}, nil
}

// countsActivities reports whether a category of c ranks the activities: all
// but the WOD, which ranks its results.
func countsActivities(c Challenge) bool {
	return slices.ContainsFunc(c.Categories, func(cat Category) bool { return cat.Type != CategoryWOD })
}

// named gives each line of entries the public name of its participant.
func named(entries []scoring.Entry, names map[string]Name) []Ranked {
	ranked := make([]Ranked, len(entries))
	for i, e := range entries {
		ranked[i] = Ranked{Entry: e, Name: names[e.UserID]}
	}
	return ranked
}

// Standings returns where actorID stands in each of challenges that is in
// its weeks at now, by challenge ID: the current week and the actor's line
// in every category, as Get computes it at that instant. now is the caller's,
// so that its own statuses and the standings tell the same instant. A
// challenge outside its weeks, or where the actor is not an active
// participant, is left out. The WOD category gives the actor's line in
// their division then at the scratch, at the scratch alone without a
// division. The challenges are the caller's list of the actor's own;
// however many, they are read in two queries (participants, totals of the
// activities), the second only when a challenge other than CrossFit is among
// them, and one more for the WODs when a CrossFit challenge is. The catalogue
// of the sports is read once per instance.
func (s *Service) Standings(ctx context.Context, actorID string, challenges []Challenge, now time.Time) (map[string]Standing, error) {
	type running struct {
		c       Challenge
		w       scoring.Window
		scorers []scoring.Scorer
	}
	var runs []running
	ids := make([]string, 0, len(challenges))
	for _, c := range challenges {
		w, scorers, err := s.prepare(c, now)
		if err != nil {
			return nil, err
		}
		if week, _ := w.CurrentWeek(); week == 0 {
			continue
		}
		runs = append(runs, running{c: c, w: w, scorers: scorers})
		ids = append(ids, c.ID)
	}
	out := make(map[string]Standing, len(runs))
	if len(runs) == 0 {
		return out, nil
	}
	participants, err := s.repo.ParticipantsOf(ctx, ids)
	if err != nil {
		return nil, err
	}
	// The activities are only read where the actor is still in the running,
	// and where they count.
	kept := runs[:0]
	var scopes []Scope
	for _, r := range runs {
		if isActive(participants[r.c.ID], actorID) {
			kept = append(kept, r)
			if !countsActivities(r.c) {
				continue
			}
			// The standings have no overall ranking: no need of every week.
			sc := scopeOf(r.c, r.w)
			sc.EveryWeek = false
			scopes = append(scopes, sc)
		}
	}
	if len(kept) == 0 {
		return out, nil
	}
	var activities map[string][]scoring.Activity
	if len(scopes) > 0 {
		if activities, err = s.repo.ActivitiesOf(ctx, scopes); err != nil {
			return nil, err
		}
	}
	var wodScopes []Scope
	for _, r := range kept {
		if slices.ContainsFunc(r.c.Categories, func(cat Category) bool { return cat.Type == CategoryWOD }) {
			wodScopes = append(wodScopes, Scope{ChallengeID: r.c.ID, Window: r.w})
		}
	}
	var workouts map[string][]scoring.Workout
	if len(wodScopes) > 0 {
		if workouts, err = s.repo.WODsOf(ctx, wodScopes); err != nil {
			return nil, err
		}
	}
	for _, r := range kept {
		week, ends := r.w.CurrentWeek()
		ps := participants[r.c.ID]
		st := Standing{Week: week, WeekEndsAt: ends, Categories: make([]Place, 0, len(r.c.Categories)+1)}
		for i, cat := range r.c.Categories {
			if cat.Type != CategoryWOD {
				st.Categories = append(st.Categories, placeOf(cat.Type, r.scorers[i].Score(r.w, ps, activities[r.c.ID]), actorID))
				continue
			}
			rankings := scoring.WOD{Workouts: workouts[r.c.ID]}.Score(r.w, ps)
			divisions := []string{scoring.RankingScratch}
			if me := slices.IndexFunc(ps, func(p scoring.Participant) bool { return p.UserID == actorID }); me >= 0 && ps[me].Division != "" {
				divisions = []string{ps[me].Division, scoring.RankingScratch}
			}
			for _, d := range divisions {
				place := placeOf(cat.Type, rankings[d], actorID)
				place.Division = d
				st.Categories = append(st.Categories, place)
			}
		}
		out[r.c.ID] = st
	}
	return out, nil
}

// isActive reports whether userID is among participants and has not
// abandoned.
func isActive(participants []scoring.Participant, userID string) bool {
	for _, p := range participants {
		if p.UserID == userID {
			return !p.Abandoned
		}
	}
	return false
}

// placeOf is the line of userID in the ranking entries of a category, with
// how many are ranked in it.
func placeOf(categoryType string, entries []scoring.Entry, userID string) Place {
	p := Place{Type: categoryType, RankedCount: rankedCount(entries)}
	for _, e := range entries {
		if e.UserID == userID {
			p.Entry = e
		}
	}
	return p
}

// rankedCount is how many of the ranking entries of a category are ranked:
// an abandoned participant has no rank. The count of the leaderboard and of
// the standings.
func rankedCount(entries []scoring.Entry) int {
	n := 0
	for _, e := range entries {
		if e.Rank > 0 {
			n++
		}
	}
	return n
}

// prepare returns the window of challenge c at now and the scorer of each of
// its categories.
func (s *Service) prepare(c Challenge, now time.Time) (scoring.Window, []scoring.Scorer, error) {
	loc, err := s.zones.Load(c.Timezone)
	if err != nil {
		return scoring.Window{}, nil, fmt.Errorf("challenge time zone %q: %w", c.Timezone, err)
	}
	scorers := make([]scoring.Scorer, len(c.Categories))
	for i, cat := range c.Categories {
		if scorers[i], err = s.scorerOf(cat); err != nil {
			return scoring.Window{}, nil, err
		}
	}
	return scoring.Window{Start: c.StartsAt, End: c.EndsAt, Location: loc, Now: now}, scorers, nil
}

// scorerOf returns the scorer of a category, from the type and the settings
// frozen at the creation of the challenge.
func (s *Service) scorerOf(cat Category) (scoring.Scorer, error) {
	switch cat.Type {
	case CategoryCumulativeTime:
		return scoring.Duration{}, nil
	case CategoryCumulativeDistance:
		return scoring.Distance{}, nil
	case CategoryElimination:
		return scoring.Elimination{Sport: cat.Sport, StepMeters: cat.StepMeters, FirstWeekMinMeters: cat.FirstWeekMinMeters, ProgressRanking: cat.ProgressRanking, ChallengeCreatedAt: cat.ChallengeCreatedAt, AtRisk: s.atRisk}, nil
	case CategoryPoints:
		return scoring.Points{Criteria: cat.Criteria, Podium: cat.Podium}, nil
	case CategoryElevation:
		return scoring.Elevation{}, nil
	case CategoryWOD:
		// Ranked from its WODs, not from the activities (compute).
		return nil, nil
	default:
		return nil, fmt.Errorf("unknown category type %q", cat.Type)
	}
}

// frozenRanking is the ranking of a category as the worker stored it; the
// WOD category has its three rankings instead, men, women then scratch.
type frozenRanking struct {
	Entries  []frozenEntry `json:"entries"`
	Rankings []struct {
		Division string        `json:"division"`
		Entries  []frozenEntry `json:"entries"`
	} `json:"rankings"`
	// WeekPodiums is the podium of each week of the category, in a challenge
	// with an overall ranking; nil in results frozen before them (SC-API-690).
	WeekPodiums *[]struct {
		Week   int    `json:"week"`
		UserID string `json:"user_id"`
		Rank   int    `json:"rank"`
		Value  int    `json:"value"`
	} `json:"week_podiums"`
}

type frozenEntry struct {
	UserID         string `json:"user_id"`
	Rank           int    `json:"rank"`
	Value          int    `json:"value"`
	Abandoned      bool   `json:"abandoned"`
	EliminatedWeek int    `json:"eliminated_week"`
	// ProgressMeters is the final total progress of a survivor of the
	// elimination; nil without it, and in results frozen before it.
	ProgressMeters *int `json:"progress_meters"`
	// Weeks is the breakdown of the points category; nil in the other
	// categories, and in results frozen before it was stored.
	Weeks *[]frozenWeek `json:"weeks"`
	// WODWeeks is the detail of a line of the WOD, by week and WOD.
	WODWeeks []struct {
		Week   int         `json:"week"`
		Points int         `json:"points"`
		WODs   []frozenWOD `json:"wods"`
	} `json:"wod_weeks"`
}

// frozenWOD is the line of a participant in a WOD, in the frozen detail of a
// week; Result is nil without a result, which has no rank.
type frozenWOD struct {
	WODID  string `json:"wod_id"`
	Rank   int    `json:"rank"`
	Points int    `json:"points"`
	Result *struct {
		Rx          bool    `json:"rx"`
		TimeSeconds int     `json:"time_seconds"`
		Rounds      int     `json:"rounds"`
		Reps        int     `json:"reps"`
		MaxValue    float64 `json:"max_value"`
		SetTimes    []*int  `json:"set_times"`
	} `json:"result"`
}

// frozenWeek is a week of the frozen breakdown of the points category.
type frozenWeek struct {
	Week     int `json:"week"`
	Points   int `json:"points"`
	Criteria []struct {
		Criterion string `json:"criterion"`
		Rank      int    `json:"rank"`
		Value     int    `json:"value"`
		Points    int    `json:"points"`
	} `json:"criteria"`
}

// frozen builds the leaderboard of a challenge that is over from its result
// snapshots, and reports false when they are not all there yet. The names
// are read now, and an account deleted since is left out: the participants
// after it move up in the categories, not in the weekly podiums.
func (s *Service) frozen(ctx context.Context, c Challenge, w scoring.Window, scorers []scoring.Scorer) (Leaderboard, bool, error) {
	f, ok, err := s.loadFrozen(ctx, c)
	if err != nil || !ok {
		return Leaderboard{}, false, err
	}
	board := Leaderboard{ComputedAt: f.at, Categories: make([]CategoryRanking, 0, len(c.Categories)+2)}
	for i, cat := range c.Categories {
		for _, r := range split(cat.Type, f.rankings[i]) {
			entries := thaw(cat.Type, r.Entries, f.deleted)
			board.Categories = append(board.Categories, CategoryRanking{Type: cat.Type, Division: r.Division, RankedCount: rankedCount(entries), Entries: named(entries, f.names)})
		}
	}
	weeks, err := s.frozenWeeks(ctx, c, w, scorers, f.rankings, f.deleted)
	if err != nil {
		return Leaderboard{}, false, err
	}
	board.Overall = overallOf(board.Categories, weeks, true)
	return board, true, nil
}

// thawed is what the frozen results of a challenge are served from: the
// rankings of its categories, in their order, frozen at at, the accounts
// deleted since, and the names of the others.
type thawed struct {
	rankings []frozenRanking
	at       time.Time
	deleted  map[string]bool
	names    map[string]Name
}

// loadFrozen reads the frozen results of challenge c, and reports false
// when they are not all there yet.
func (s *Service) loadFrozen(ctx context.Context, c Challenge) (thawed, bool, error) {
	payloads, createdAt, err := s.repo.Snapshots(ctx, c.ID)
	if err != nil {
		return thawed{}, false, err
	}
	rankings, ok, err := decodeFrozen(c.Categories, payloads)
	if err != nil || !ok {
		return thawed{}, false, err
	}
	ids := frozenUsers(nil, rankings)
	deleted, err := s.repo.DeletedAccounts(ctx, ids)
	if err != nil {
		return thawed{}, false, err
	}
	// The names of the deleted accounts are not even asked for.
	kept := make([]string, 0, len(ids))
	for _, id := range ids {
		if !deleted[id] {
			kept = append(kept, id)
		}
	}
	names, err := s.profiles.Names(ctx, kept)
	if err != nil {
		return thawed{}, false, fmt.Errorf("read names: %w", err)
	}
	return thawed{rankings: rankings, at: createdAt, deleted: deleted, names: names}, true, nil
}

// wod is the frozen WOD of categories, its three rankings in order; none
// without a WOD category.
func (f thawed) wod(categories []Category) []frozenDivision {
	if i := slices.IndexFunc(categories, func(cat Category) bool { return cat.Type == CategoryWOD }); i >= 0 {
		return split(CategoryWOD, f.rankings[i])
	}
	return nil
}

// frozenWeeks is the rankings of the weeks of the categories of a frozen
// challenge with an overall ranking (nil without one), for its weekly
// medals: the podiums frozen with its results, the lines of the accounts
// deleted since left out without anybody moving up (README §2.6); computed
// from the activities in window w when they were frozen before them, every
// category then (the freeze writes them all at once), a deleted account no
// longer read and the others moving up in them (README §2.6, decision of
// 2026-12-13).
func (s *Service) frozenWeeks(ctx context.Context, c Challenge, w scoring.Window, scorers []scoring.Scorer, rankings []frozenRanking, deleted map[string]bool) ([][][]scoring.Entry, error) {
	scope := scopeOf(c, w)
	if !scope.EveryWeek {
		return nil, nil
	}
	weeks := make([][][]scoring.Entry, len(c.Categories))
	for index, ranking := range rankings {
		if ranking.WeekPodiums == nil {
			return s.computedWeeks(ctx, c.ID, w, scorers, scope)
		}
		weeks[index] = make([][]scoring.Entry, w.Weeks())
		for _, line := range *ranking.WeekPodiums {
			if line.Week < 1 || line.Week > len(weeks[index]) {
				return nil, fmt.Errorf("frozen podium of week %d outside the %d weeks of challenge %s", line.Week, len(weeks[index]), c.ID)
			}
			if !deleted[line.UserID] {
				weeks[index][line.Week-1] = append(weeks[index][line.Week-1], scoring.Entry{UserID: line.UserID, Rank: line.Rank, Value: line.Value})
			}
		}
	}
	return weeks, nil
}

// computedWeeks ranks the categories of challenge id week by week from the
// activities read with scope, as compute does.
func (s *Service) computedWeeks(ctx context.Context, id string, w scoring.Window, scorers []scoring.Scorer, scope Scope) ([][][]scoring.Entry, error) {
	participants, err := s.repo.ParticipantsOf(ctx, []string{id})
	if err != nil {
		return nil, err
	}
	activities, err := s.repo.ActivitiesOf(ctx, []Scope{scope})
	if err != nil {
		return nil, err
	}
	weeks := make([][][]scoring.Entry, len(scorers))
	for index, scorer := range scorers {
		weeks[index] = scoring.WeekRankingsOf(scorer, w, participants[id], activities[id])
	}
	return weeks, nil
}

// Results returns actorID's line in each category of the frozen results of
// challenges, in category order, by challenge ID: the lines of Get once the
// challenge is over, deleted accounts left out and the participants after
// them moving up. A line where actorID is not in the frozen ranking has a
// zero entry (no rank). A challenge whose results are not all frozen yet is
// left out, and so is a CrossFit one, which has no best result (README
// §2.3). However many, the challenges are read in two queries.
func (s *Service) Results(ctx context.Context, actorID string, challenges []Challenge) (map[string][]Place, error) {
	out := make(map[string][]Place, len(challenges))
	if len(challenges) == 0 {
		return out, nil
	}
	ids := make([]string, len(challenges))
	for i, c := range challenges {
		ids[i] = c.ID
	}
	payloads, err := s.repo.SnapshotsOf(ctx, ids)
	if err != nil {
		return nil, err
	}
	frozenOf := make(map[string][]frozenRanking, len(challenges))
	var users []string
	for _, c := range challenges {
		rankings, ok, err := decodeFrozen(c.Categories, payloads[c.ID])
		if err != nil {
			return nil, err
		}
		if ok && !slices.ContainsFunc(c.Categories, func(cat Category) bool { return cat.Type == CategoryWOD }) {
			frozenOf[c.ID] = rankings
			users = frozenUsers(users, rankings)
		}
	}
	if len(frozenOf) == 0 {
		return out, nil
	}
	deleted, err := s.repo.DeletedAccounts(ctx, users)
	if err != nil {
		return nil, err
	}
	for _, c := range challenges {
		rankings, ok := frozenOf[c.ID]
		if !ok {
			continue
		}
		places := make([]Place, len(c.Categories))
		for i, cat := range c.Categories {
			places[i] = placeOf(cat.Type, thaw(cat.Type, rankings[i].Entries, deleted), actorID)
		}
		out[c.ID] = places
	}
	return out, nil
}

// decodeFrozen decodes the frozen ranking of each of categories, in their
// order, from payloads by category type, and reports false when one is not
// there yet, or when there is no category.
func decodeFrozen(categories []Category, payloads map[string]json.RawMessage) ([]frozenRanking, bool, error) {
	if len(categories) == 0 {
		return nil, false, nil
	}
	rankings := make([]frozenRanking, len(categories))
	for i, cat := range categories {
		payload, ok := payloads[cat.Type]
		if !ok {
			return nil, false, nil
		}
		if err := json.Unmarshal(payload, &rankings[i]); err != nil {
			return nil, false, fmt.Errorf("decode snapshot of category %s: %w", cat.Type, err)
		}
		// A WOD frozen without its rankings is computed rather than lost.
		if cat.Type == CategoryWOD && len(rankings[i].Rankings) == 0 {
			return nil, false, nil
		}
	}
	return rankings, true, nil
}

// frozenUsers appends to ids the users of rankings not in it yet, in their
// order.
func frozenUsers(ids []string, rankings []frozenRanking) []string {
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		seen[id] = true
	}
	for _, r := range rankings {
		lists := [][]frozenEntry{r.Entries}
		for _, d := range r.Rankings {
			lists = append(lists, d.Entries)
		}
		for _, entries := range lists {
			for _, e := range entries {
				if !seen[e.UserID] {
					seen[e.UserID] = true
					ids = append(ids, e.UserID)
				}
			}
		}
	}
	return ids
}

// frozenDivision is a frozen ranking of a category: its only one, without
// division, or one of the three of the WOD.
type frozenDivision struct {
	Division string
	Entries  []frozenEntry
}

// split gives the frozen rankings of a category of type categoryType, in
// order.
func split(categoryType string, r frozenRanking) []frozenDivision {
	if categoryType != CategoryWOD {
		return []frozenDivision{{Entries: r.Entries}}
	}
	out := make([]frozenDivision, len(r.Rankings))
	for i, d := range r.Rankings {
		out[i] = frozenDivision{Division: d.Division, Entries: d.Entries}
	}
	return out
}

// thaw returns the frozen entries of a ranking of a category of type
// categoryType without the deleted accounts: the ranks are given again, in
// the frozen order, and equal ones still share a rank (1, 1, 3); the values
// stay as frozen.
func thaw(categoryType string, frozen []frozenEntry, deleted map[string]bool) []scoring.Entry {
	entries := make([]scoring.Entry, 0, len(frozen))
	var frozenRank, rank int
	for _, e := range frozen {
		if deleted[e.UserID] {
			continue
		}
		entry := scoring.Entry{UserID: e.UserID, Value: e.Value, Abandoned: e.Abandoned}
		if e.Rank > 0 {
			if e.Rank != frozenRank {
				frozenRank, rank = e.Rank, len(entries)+1
			}
			entry.Rank = rank
		}
		// As computed: a survivor of the elimination category has an empty
		// progress once the challenge is over, an abandoned one has none.
		if categoryType == CategoryElimination && !e.Abandoned {
			entry.Progress = &scoring.Progress{ProgressMeters: e.ProgressMeters}
			if e.EliminatedWeek > 0 {
				entry.Progress = &scoring.Progress{Status: scoring.StatusEliminated, EliminatedWeek: e.EliminatedWeek}
			}
		}
		entries = append(entries, entry)
	}
	return entries
}

// scopeOf is what the activities of challenge c are read for in window w,
// with the distance factors and the pace caps of its reference sport: the
// sport of its elimination category summed per week, the groups of its points category,
// and the elevation gains of its
// cumulative elevation category or of the weekly elevation criterion of its
// points category; none without such a category. Every sport is summed per
// week for a challenge with an overall ranking, whose weekly podiums need it.
func scopeOf(c Challenge, w scoring.Window) Scope {
	sc := Scope{ChallengeID: c.ID, Window: w, ReferenceSport: c.ReferenceSport}
	categoryTypes := make([]string, len(c.Categories))
	for index, cat := range c.Categories {
		categoryTypes[index] = cat.Type
		switch cat.Type {
		case CategoryElimination:
			sc.WeeklySport = cat.Sport
		case CategoryPoints:
			sc.Points = &PointsRead{MinSessionSeconds: cat.MinSessionSeconds}
			if slices.Contains(cat.Criteria, scoring.CriterionWeeklyElevation) {
				sc.Elevation = true
			}
		case CategoryElevation:
			sc.Elevation = true
		}
	}
	sc.EveryWeek = scoring.HasOverall(categoryTypes)
	return sc
}
