package leaderboard

import (
	"context"
	"slices"

	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/platform/auth"
	"github.com/damchi/sport-challenge-api/internal/scoring"
)

// week returns the three rankings of week n of the WOD category of
// challenge id (men, women, then scratch), as actor may read its
// leaderboard (the rule is the challenge module's): the participants ranked
// in the week by its points (scoring.WOD.Week), from the leaderboard kept or
// computed at the same instant, and the week, locked or provisional; once
// the challenge is over and frozen, from its frozen results (thawed.week).
// A challenge without a WOD category answers 400 validation_failed on
// category; a week outside the challenge or not started, on week.
func (s *Service) week(ctx context.Context, actor auth.Actor, id string, n int) (Leaderboard, *PageWeek, error) {
	c, err := s.challenges.Challenge(ctx, actor, id)
	if err != nil {
		return Leaderboard{}, nil, err
	}
	if !slices.ContainsFunc(c.Categories, func(cat Category) bool { return cat.Type == CategoryWOD }) {
		return Leaderboard{}, nil, apperr.InvalidFields(nil, "category")
	}
	w, scorers, err := s.prepare(c, s.clock.Now())
	if err != nil {
		return Leaderboard{}, nil, err
	}
	if !w.Now.Before(c.EndsAt) {
		f, ok, err := s.loadFrozen(ctx, c)
		if err != nil {
			return Leaderboard{}, nil, err
		}
		if ok {
			if n < 1 || n > w.Weeks() {
				return Leaderboard{}, nil, apperr.InvalidFields(nil, "week")
			}
			return f.week(c.Categories, n), &PageWeek{Number: n, Locked: true}, nil
		}
	}
	live, err := s.live(ctx, c, w, scorers)
	if err != nil {
		return Leaderboard{}, nil, err
	}
	rankings, ok := scoring.WOD{Workouts: live.workouts}.Week(live.window, live.participants, n)
	if !ok {
		return Leaderboard{}, nil, apperr.InvalidFields(nil, "week")
	}
	board := Leaderboard{ComputedAt: live.window.Now}
	for _, d := range []string{scoring.DivisionMen, scoring.DivisionWomen, scoring.RankingScratch} {
		board.Categories = append(board.Categories, CategoryRanking{Type: CategoryWOD, Division: d, RankedCount: rankedCount(rankings[d]), Entries: named(rankings[d], live.names)})
	}
	return board, &PageWeek{Number: n, Locked: n <= live.window.LockedWeeks()}, nil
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
