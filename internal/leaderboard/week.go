package leaderboard

import (
	"context"
	"slices"

	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/platform/auth"
	"github.com/damchi/sport-challenge-api/internal/scoring"
)

// week returns the ranking of week number of category categoryType of challenge
// id, as actor may read its leaderboard (the rule is the challenge
// module's), from the leaderboard kept or computed at the same instant, and
// the week, locked or provisional. The WOD category gives its three
// rankings (men, women, then scratch) by the points of the week
// (scoring.WOD.Week); the frozen week rankings come with SC-API-276: until
// then they are computed. Another category gives the ranking of its weekly
// podium (scoring.WeekRankingsOf, README §2.3), always computed, even once
// the results are frozen. A category not in the challenge answers 400
// validation_failed on category; a week outside the challenge or not
// started, or a challenge without weekly rankings (CrossFit), on week.
func (s *Service) week(ctx context.Context, actor auth.Actor, id, categoryType string, number int) (Leaderboard, *PageWeek, error) {
	c, err := s.challenges.Challenge(ctx, actor, id)
	if err != nil {
		return Leaderboard{}, nil, err
	}
	index := slices.IndexFunc(c.Categories, func(cat Category) bool { return cat.Type == categoryType })
	if index < 0 {
		return Leaderboard{}, nil, apperr.InvalidFields(nil, "category")
	}
	w, scorers, err := s.prepare(c, s.clock.Now())
	if err != nil {
		return Leaderboard{}, nil, err
	}
	live, err := s.live(ctx, c, w, scorers)
	if err != nil {
		return Leaderboard{}, nil, err
	}
	board := Leaderboard{ComputedAt: live.window.Now}
	if categoryType == CategoryWOD {
		rankings, ok := scoring.WOD{Workouts: live.workouts}.Week(live.window, live.participants, number)
		if !ok {
			return Leaderboard{}, nil, apperr.InvalidFields(nil, "week")
		}
		for _, division := range []string{scoring.DivisionMen, scoring.DivisionWomen, scoring.RankingScratch} {
			board.Categories = append(board.Categories, CategoryRanking{Type: CategoryWOD, Division: division, RankedCount: rankedCount(rankings[division]), Entries: named(rankings[division], live.names)})
		}
	} else {
		if live.weeks == nil || number > len(live.weeks[index]) {
			return Leaderboard{}, nil, apperr.InvalidFields(nil, "week")
		}
		entries := live.weeks[index][number-1]
		board.Categories = []CategoryRanking{{Type: categoryType, RankedCount: rankedCount(entries), Entries: named(entries, live.names)}}
	}
	return board, &PageWeek{Number: number, Locked: number <= live.window.LockedWeeks()}, nil
}
