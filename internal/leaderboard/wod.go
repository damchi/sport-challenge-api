package leaderboard

import (
	"context"
	"fmt"
	"slices"

	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/platform/auth"
	"github.com/damchi/sport-challenge-api/internal/scoring"
	"github.com/damchi/sport-challenge-api/internal/wod"
)

// WODPage returns the rankings of typed WOD wodID of challenge id, as actor
// may read its leaderboard (the rule is the challenge module's), in the
// form of PartPage: men, women and scratch, or req.Division alone, each cut
// as Page cuts a category, with its participants without a result, until
// the week of the WOD locks (README §5.6, Q-J). A line is a participant with
// a result that counts, its rank and its points (Value), ranked by the way
// the WOD counts (scoring.WOD.RankWorkout), among the participants of the
// leaderboard kept or computed, at its instant; its result only for a reader
// who may see the activities (README §2.3, Q15). The results are read at
// each call: until the kept leaderboard holds them (SC-API-492), one entered
// since its instant already counts. The page gives the format, the variant
// and the way the WOD counts. A challenge without a WOD category, a WOD not
// of the challenge, or in a week not started, answers 404 not_found; an
// unknown division, a negative limit or a cursor of another division or
// ranking, 400 validation_failed. The cursors given carry the WOD. The
// frozen results of a challenge over are not read yet (SC-API-492).
func (s *Service) WODPage(ctx context.Context, actor auth.Actor, id, wodID string, req PageRequest) (Page, error) {
	divisions, err := divisionsOf(req)
	if err != nil {
		return Page{}, err
	}
	if req.After != nil && (req.After.Category != CategoryWOD || req.After.Division != req.Division || req.After.WOD != wodID || req.After.Part != "" || req.After.Week != 0) {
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
	live, err := s.live(ctx, challenge, window, scorers)
	if err != nil {
		return Page{}, err
	}
	ranked := scoring.WOD{Workouts: []scoring.Workout{{ID: wodID, Day: typed.Day, Counting: counting, Results: typed.Results}}}
	rankings, results, ok := ranked.RankWorkout(live.window, live.participants, wodID)
	if !ok {
		return Page{}, apperr.New(apperr.CodeNotFound, nil)
	}
	// Nil for a reader who may not see the results.
	var settings *PartSettings
	if challenge.ReadsActivities {
		settings = &PartSettings{ScoreType: counting}
	}
	unscored := ranked.UnscoredWorkout(live.window, live.participants, wodID)
	categories, err := rankedPages(divisions, rankings, results, unscored, live.names, settings, actor.ID, req)
	if err != nil {
		return Page{}, err
	}
	for _, cat := range categories {
		if cat.Next != nil {
			cat.Next.WOD = wodID
		}
	}
	return Page{
		ComputedAt: live.window.Now,
		Categories: categories,
		WOD:        &PageWOD{Format: typed.Format, Variant: typed.Variant, Counting: counting},
	}, nil
}
