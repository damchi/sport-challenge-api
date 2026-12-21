package leaderboard

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"

	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/platform/auth"
)

// podiumRanks is how many ranks the podium shows, always: equal ones share
// a rank, so it may hold more lines. A value of 0 is never on it (decision
// of 2026-11-23): at the start of a challenge, everyone is equal at 0.
const podiumRanks = 3

// Page returns the part of the leaderboard of challenge id that req asks
// for, as actor may read it (Get, whose rules and computation it keeps: it
// only cuts the ranking computed), or with req.Week the ranking of that
// week of req.Category (week). The overall ranking comes with the
// categories when none is asked for, and alone with CategoryOverall. A
// category not in the challenge (the overall ranking of a CrossFit challenge
// too), a division outside the WOD category, a week without a category or
// with the overall ranking, or a cursor of another category, division or
// week, or of a WOD (WODPage), answers 400 validation_failed; a cursor given
// in a ranking that has changed since answers 400 cursor_invalid.
func (s *Service) Page(ctx context.Context, actor auth.Actor, id string, req PageRequest) (Page, error) {
	// The contract bounds the limit; the page never relies on it alone.
	if req.Limit < 0 {
		return Page{}, apperr.InvalidFields(nil, "limit")
	}
	if req.Division != "" && req.Category != CategoryWOD {
		return Page{}, apperr.InvalidFields(nil, "division")
	}
	if req.Week < 0 || (req.Week != 0 && (req.Category == "" || req.Category == CategoryOverall)) {
		return Page{}, apperr.InvalidFields(nil, "week")
	}
	var board Leaderboard
	var week *PageWeek
	var err error
	if req.Week != 0 {
		board, week, err = s.week(ctx, actor, id, req.Category, req.Week)
	} else {
		board, err = s.Get(ctx, actor, id)
	}
	if err != nil {
		return Page{}, err
	}
	categories := board.Categories
	wantsOverall := req.Category == CategoryOverall
	if wantsOverall {
		if board.Overall == nil {
			return Page{}, apperr.InvalidFields(nil, "category")
		}
		categories = nil
	} else if req.Category != "" {
		categories = slices.DeleteFunc(slices.Clone(categories), func(cat CategoryRanking) bool { return cat.Type != req.Category })
		if len(categories) == 0 {
			return Page{}, apperr.InvalidFields(nil, "category")
		}
	}
	if req.Division != "" {
		categories = slices.DeleteFunc(categories, func(cat CategoryRanking) bool { return cat.Division != req.Division })
		if len(categories) == 0 {
			return Page{}, apperr.InvalidFields(nil, "division")
		}
	}
	if req.After != nil && (req.After.Category != req.Category || req.After.Division != req.Division || req.After.WOD != "" || req.After.Week != req.Week) {
		return Page{}, apperr.InvalidFields(nil, "cursor")
	}
	page := Page{ComputedAt: board.ComputedAt, Week: week, Categories: make([]CategoryPage, len(categories))}
	for i, cat := range categories {
		if page.Categories[i], err = paginate(cat, actor.ID, req.Limit, req.After); err != nil {
			return Page{}, err
		}
		if next := page.Categories[i].Next; next != nil {
			next.Week = req.Week
		}
	}
	if board.Overall != nil && (wantsOverall || req.Category == "") {
		var overall CategoryPage
		if overall, err = paginate(overallRanking(board), actor.ID, req.Limit, req.After); err != nil {
			return Page{}, err
		}
		page.Overall = &overall
	}
	return page, nil
}

// paginate cuts the ranking of a category for userID: without limit, every
// line; with it, the podium (onPodium), then limit lines after
// it from after (nil for the first page), and the position of the next page
// when lines are left. The ranking orders the ranked lines first, the
// abandoned ones last, so the lines after the podium keep that order.
func paginate(cat CategoryRanking, userID string, limit int, after *Position) (CategoryPage, error) {
	out := CategoryPage{Type: cat.Type, Division: cat.Division, RankedCount: cat.RankedCount}
	for i := range cat.Entries {
		if cat.Entries[i].UserID == userID {
			me := cat.Entries[i]
			out.Me = &me
		}
	}
	if limit == 0 {
		out.Entries = cat.Entries
		return out, nil
	}
	// Every line onPodium, in the order of the ranking, whatever comes before
	// it (a survivor at 0 ranked by progress, an eliminated one): the medals
	// of the overall ranking take the same lines. The others follow, in the
	// same order, paginated.
	// Never nil with a limit: an empty podium is not a missing one.
	out.Podium = make([]Ranked, 0, podiumRanks)
	rest := make([]Ranked, 0, len(cat.Entries))
	for _, line := range cat.Entries {
		if onPodium(line) {
			out.Podium = append(out.Podium, line)
		} else {
			rest = append(rest, line)
		}
	}
	version := versionOf(cat)
	from := 0
	if after != nil {
		if after.Version != version {
			return CategoryPage{}, apperr.New(apperr.CodeCursorInvalid, nil)
		}
		if after.Offset <= 0 || after.Offset > len(rest) {
			return CategoryPage{}, apperr.InvalidFields(nil, "cursor")
		}
		from = after.Offset
	}
	to := min(from+limit, len(rest))
	out.Entries = rest[from:to]
	if to < len(rest) {
		out.Next = &Position{Category: cat.Type, Division: cat.Division, Offset: to, Version: version}
	}
	return out, nil
}

// onPodium tells whether line takes a place on the podium: ranks 1 to
// podiumRanks, a value above 0, never eliminated (README §2.6).
func onPodium(line Ranked) bool {
	return line.Rank > 0 && line.Rank <= podiumRanks && line.Value > 0 && !line.Eliminated()
}

// versionOf is the state of the ranking of a category: who is on each line,
// with which rank, value, abandonment and elimination (which takes a line
// off the podium, onPodium), and in the overall ranking with which medals,
// from which categories. Any change of one (an activity entered, a week
// locked, someone leaving or eliminated) changes it; the provisional points
// and the elimination progress that moves no line do not.
func versionOf(cat CategoryRanking) string {
	h := sha256.New()
	for _, e := range cat.Entries {
		// A hash never fails to write.
		_, _ = fmt.Fprintf(h, "%s:%d:%d:%t:%t;", e.UserID, e.Rank, e.Value, e.Abandoned, e.Eliminated())
		if e.Medals != nil {
			_, _ = fmt.Fprintf(h, "%d:%d:%d;", e.Medals.Gold, e.Medals.Silver, e.Medals.Bronze)
			for _, medal := range e.Medals.Won {
				_, _ = fmt.Fprintf(h, "%s:%d;", medal.Category, medal.Place)
			}
		}
	}
	return hex.EncodeToString(h.Sum(nil)[:8])
}
