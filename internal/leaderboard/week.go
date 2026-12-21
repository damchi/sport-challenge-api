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
// (scoring.WOD.Week); once the challenge is over and frozen, from its frozen
// results (thawed.week). Another category gives the ranking of its weekly
// podium (scoring.WeekRankingsOf, README §2.3), always computed, even once
// the results are frozen. A category not in the challenge answers 400
// validation_failed on category; a week outside the challenge or not
// started, on week.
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
	if categoryType == CategoryWOD && !w.Now.Before(c.EndsAt) {
		f, ok, err := s.loadFrozen(ctx, c)
		if err != nil {
			return Leaderboard{}, nil, err
		}
		if ok {
			if number < 1 || number > w.Weeks() {
				return Leaderboard{}, nil, apperr.InvalidFields(nil, "week")
			}
			return f.week(c.Categories, number), &PageWeek{Number: number, Locked: true}, nil
		}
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

// week ranks, in each frozen ranking of the WOD, the participants ranked in
// week n by their frozen points of the week, as scoring.WOD.Week: an account
// deleted since is left out, the points of the others unchanged.
func (f thawed) week(categories []Category, n int) Leaderboard {
	board := Leaderboard{ComputedAt: f.at}
	for _, r := range f.wod(categories) {
		var members []scoring.Participant
		points := make(map[string]int)
		for _, e := range r.Entries {
			for _, wk := range e.WODWeeks {
				if wk.Week == n && !f.deleted[e.UserID] {
					members = append(members, scoring.Participant{UserID: e.UserID})
					points[e.UserID] = wk.Points
				}
			}
		}
		entries := scoring.Rank(members, points)
		board.Categories = append(board.Categories, CategoryRanking{Type: CategoryWOD, Division: r.Division, RankedCount: rankedCount(entries), Entries: named(entries, f.names)})
	}
	return board
}
