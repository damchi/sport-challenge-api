package leaderboard

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/platform/auth"
	"github.com/damchi/sport-challenge-api/internal/scoring"
	"github.com/damchi/sport-challenge-api/internal/wod"
)

// WODPage returns the rankings of typed WOD wodID of challenge id, as actor
// may read its leaderboard (the rule is the challenge module's): men,
// women and scratch, or req.Division alone, each cut as Page cuts a
// category, with its participants without a result, until
// the week of the WOD locks (README §5.6, Q-J). A line is a participant with
// a result that counts, its rank and its points (Value); its result only for
// a reader who may see the activities (README §2.3, Q15). Until the
// challenge is over and frozen, the WOD is ranked by the way it counts
// (liveWOD), its results read at each call: until it is ranked from the kept
// leaderboard (SC-API-572), one entered since its instant already counts.
// Once frozen, it is read from the frozen results (thawed.workout), nobody
// without a result. The page gives the format, the variant
// and the way the WOD counts. A challenge without a WOD category, a WOD not
// of the challenge, or in a week not started, answers 404 not_found; an
// unknown division, a negative limit or a cursor of another division or
// ranking, 400 validation_failed. The cursors given carry the WOD.
func (s *Service) WODPage(ctx context.Context, actor auth.Actor, id, wodID string, req PageRequest) (Page, error) {
	divisions, err := divisionsOf(req)
	if err != nil {
		return Page{}, err
	}
	if req.After != nil && (req.After.Category != CategoryWOD || req.After.Division != req.Division || req.After.WOD != wodID || req.After.Week != 0) {
		return Page{}, apperr.InvalidFields(nil, "cursor")
	}
	challenge, err := s.challenges.Challenge(ctx, actor, id)
	if err != nil {
		return Page{}, err
	}
	if !slices.ContainsFunc(challenge.Categories, func(cat Category) bool { return cat.Type == CategoryWOD }) {
		return Page{}, apperr.New(apperr.CodeNotFound, nil)
	}
	window, scorers, err := s.prepare(challenge, s.clock.Now())
	if err != nil {
		return Page{}, err
	}
	typed, found, err := s.repo.TypedWOD(ctx, id, wodID, window)
	if err != nil {
		return Page{}, err
	}
	if !found {
		return Page{}, apperr.New(apperr.CodeNotFound, nil)
	}
	// Every WOD has a format since SC-API-551: one without is no case of the
	// product, it cannot be ranked.
	counting := wod.Scoring(typed.Format, typed.Variant)
	if counting == "" {
		return Page{}, fmt.Errorf("wod %s: no way to count format %q, variant %q", wodID, typed.Format, typed.Variant)
	}
	var ranked rankedWOD
	frozen, isFrozen := thawed{}, false
	if !window.Now.Before(challenge.EndsAt) {
		if frozen, isFrozen, err = s.loadFrozen(ctx, challenge); err != nil {
			return Page{}, err
		}
	}
	if isFrozen {
		ranked = frozen.workout(challenge.Categories, wodID)
	} else if ranked, err = s.liveWOD(ctx, challenge, window, scorers, typed, wodID, counting); err != nil {
		return Page{}, err
	}
	// Nil for a reader who may not see the results.
	var settings *PartSettings
	if challenge.ReadsActivities {
		settings = &PartSettings{ScoreType: counting}
	}
	categories, err := rankedPages(divisions, ranked.rankings, ranked.results, ranked.unscored, ranked.names, settings, actor.ID, req)
	if err != nil {
		return Page{}, err
	}
	for _, cat := range categories {
		if cat.Next != nil {
			cat.Next.WOD = wodID
		}
	}
	return Page{
		ComputedAt: ranked.at,
		Categories: categories,
		WOD:        &PageWOD{Format: typed.Format, Variant: typed.Variant, Counting: counting},
	}, nil
}

// liveWOD ranks typed WOD wodID of challenge, counted by counting, among the
// participants of the leaderboard kept or computed at window, with who has
// no result until its week locks. A WOD outside the started weeks answers
// 404 not_found.
func (s *Service) liveWOD(ctx context.Context, challenge Challenge, window scoring.Window, scorers []scoring.Scorer, typed TypedWOD, wodID, counting string) (rankedWOD, error) {
	live, err := s.live(ctx, challenge, window, scorers)
	if err != nil {
		return rankedWOD{}, err
	}
	workout := scoring.WOD{Workouts: []scoring.Workout{{ID: wodID, Day: typed.Day, Counting: counting, Results: typed.Results}}}
	rankings, results, ok := workout.RankWorkout(live.window, live.participants, wodID)
	if !ok {
		return rankedWOD{}, apperr.New(apperr.CodeNotFound, nil)
	}
	unscored := workout.UnscoredWorkout(live.window, live.participants, wodID)
	return rankedWOD{rankings: rankings, results: results, unscored: unscored, names: live.names, at: live.window.Now}, nil
}

// rankedWOD is a typed WOD ranked: its three rankings, the result of each
// participant ranked, who has none by ranking, the names, and the instant.
type rankedWOD struct {
	rankings scoring.PartRankings
	results  map[string]scoring.PartScore
	unscored map[string][]string
	names    map[string]Name
	at       time.Time
}

// workout ranks, in each frozen ranking of the WOD, the participants with a
// result in WOD wodID by their frozen rank there, with their frozen result:
// an account deleted since is left out, the ranks given again as thaw does
// (1, 1, 3), equal ones in the order of scoring.RankWOD, the points
// unchanged. Nobody is without a result: every week is locked.
func (f thawed) workout(categories []Category, wodID string) rankedWOD {
	ranked := rankedWOD{results: make(map[string]scoring.PartScore), names: f.names, at: f.at}
	byDivision := make(map[string][]scoring.PartLine)
	for _, division := range f.wod(categories) {
		var lines []scoring.PartLine
		for _, entry := range division.Entries {
			if f.deleted[entry.UserID] {
				continue
			}
			for _, week := range entry.WODWeeks {
				for _, line := range week.WODs {
					if line.WODID != wodID || line.Result == nil || line.Rank < 1 {
						continue
					}
					lines = append(lines, scoring.PartLine{UserID: entry.UserID, Rank: line.Rank, Points: line.Points})
					result := line.Result
					ranked.results[entry.UserID] = scoring.PartScore{UserID: entry.UserID, Rx: result.Rx, TimeSeconds: result.TimeSeconds, Rounds: result.Rounds, Reps: result.Reps}
				}
			}
		}
		slices.SortFunc(lines, func(first, second scoring.PartLine) int {
			return cmp.Or(cmp.Compare(first.Rank, second.Rank), strings.Compare(first.UserID, second.UserID))
		})
		var frozenRank, rank int
		for index := range lines {
			if lines[index].Rank != frozenRank {
				frozenRank, rank = lines[index].Rank, index+1
			}
			lines[index].Rank = rank
		}
		byDivision[division.Division] = lines
	}
	ranked.rankings = scoring.PartRankings{Men: byDivision[scoring.DivisionMen], Women: byDivision[scoring.DivisionWomen], Scratch: byDivision[scoring.RankingScratch]}
	return ranked
}
