package leaderboard

import (
	"cmp"
	"context"
	"slices"

	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/platform/auth"
	"github.com/damchi/sport-challenge-api/internal/scoring"
)

// PartPage returns the rankings of part partID of WOD wodID of challenge
// id, as actor may read its leaderboard (the rule is the challenge
// module's): men, women and scratch, or req.Division alone, each cut as
// Page cuts a category (req.Category is not read). A line is a participant
// with a score in the part, its rank and its points (Value), ranked as the
// WOD category ranks the part (scoring.WOD.Part), from the leaderboard kept
// or computed at the same instant; its score only for a reader who may see
// the activities (README §2.3, Q15); once the challenge is over and frozen,
// from its frozen results (thawed.part). A challenge without a WOD
// category, a part not in that WOD of the challenge, or in a week not
// started, answers 404 not_found; an unknown division, a negative limit or
// a cursor of another division, 400 validation_failed.
func (s *Service) PartPage(ctx context.Context, actor auth.Actor, id, wodID, partID string, req PageRequest) (Page, error) {
	divisions := []string{scoring.DivisionMen, scoring.DivisionWomen, scoring.RankingScratch}
	if req.Division != "" {
		if !slices.Contains(divisions, req.Division) {
			return Page{}, apperr.InvalidFields(nil, "division")
		}
		divisions = []string{req.Division}
	}
	if req.Limit < 0 {
		return Page{}, apperr.InvalidFields(nil, "limit")
	}
	if req.After != nil && (req.After.Category != CategoryWOD || req.After.Division != req.Division) {
		return Page{}, apperr.InvalidFields(nil, "cursor")
	}
	c, err := s.challenges.Challenge(ctx, actor, id)
	if err != nil {
		return Page{}, err
	}
	if !slices.ContainsFunc(c.Categories, func(cat Category) bool { return cat.Type == CategoryWOD }) {
		return Page{}, apperr.New(apperr.CodeNotFound, nil)
	}
	w, scorers, err := s.prepare(c, s.clock.Now())
	if err != nil {
		return Page{}, err
	}
	if !w.Now.Before(c.EndsAt) {
		f, ok, err := s.loadFrozen(ctx, c)
		if err != nil {
			return Page{}, err
		}
		if ok {
			byDivision, found := f.part(c.Categories, wodID, partID, c.ReadsActivities)
			if !found {
				return Page{}, apperr.New(apperr.CodeNotFound, nil)
			}
			page := Page{ComputedAt: f.at, Categories: make([]CategoryPage, len(divisions))}
			for i, d := range divisions {
				if page.Categories[i], err = paginate(byDivision[d], actor.ID, req.Limit, req.After); err != nil {
					return Page{}, err
				}
			}
			return page, nil
		}
	}
	live, err := s.live(ctx, c, w, scorers)
	if err != nil {
		return Page{}, err
	}
	rankings, scores, ok := scoring.WOD{Workouts: live.workouts}.Part(live.window, live.participants, wodID, partID)
	if !ok {
		return Page{}, apperr.New(apperr.CodeNotFound, nil)
	}
	byDivision := map[string][]scoring.PartLine{scoring.DivisionMen: rankings.Men, scoring.DivisionWomen: rankings.Women, scoring.RankingScratch: rankings.Scratch}
	page := Page{ComputedAt: live.window.Now, Categories: make([]CategoryPage, len(divisions))}
	for i, d := range divisions {
		cat := CategoryRanking{Type: CategoryWOD, Division: d, RankedCount: len(byDivision[d]), Entries: make([]Ranked, len(byDivision[d]))}
		for j, l := range byDivision[d] {
			cat.Entries[j] = Ranked{Entry: scoring.Entry{UserID: l.UserID, Rank: l.Rank, Value: l.Points}, Name: live.names[l.UserID]}
			if c.ReadsActivities {
				score := scores[l.UserID]
				cat.Entries[j].Score = &score
			}
		}
		if page.Categories[i], err = paginate(cat, actor.ID, req.Limit, req.After); err != nil {
			return Page{}, err
		}
	}
	return page, nil
}

// part gives, in each frozen ranking of the WOD by division, the lines of
// part partID of workout wodID that have a score, as scoring.WOD.Part ranks
// them: by their frozen rank, ranked again without the accounts deleted
// since (1, 1, 3), their points unchanged; with scores, the score of each.
// It reports false for a part the frozen detail does not have.
func (f thawed) part(categories []Category, wodID, partID string, scores bool) (map[string]CategoryRanking, bool) {
	rankings := f.wod(categories)
	// The division of a participant is the men's or the women's ranking it is in.
	division := make(map[string]string)
	for _, r := range rankings {
		if r.Division != scoring.RankingScratch {
			for _, e := range r.Entries {
				division[e.UserID] = r.Division
			}
		}
	}
	out := make(map[string]CategoryRanking, len(rankings))
	found := false
	for _, r := range rankings {
		var lines []frozenEntry
		scoreOf := make(map[string]*scoring.PartScore)
		for _, e := range r.Entries {
			for _, wk := range e.WODWeeks {
				for _, p := range wk.Parts {
					if p.WODID != wodID || p.PartID != partID {
						continue
					}
					found = true
					if sc := p.Score; sc != nil && !f.deleted[e.UserID] {
						lines = append(lines, frozenEntry{UserID: e.UserID, Rank: p.Rank, Value: p.Points})
						scoreOf[e.UserID] = &scoring.PartScore{UserID: e.UserID, Division: division[e.UserID], Rx: sc.Rx, TimeSeconds: sc.TimeSeconds, Rounds: sc.Rounds, Reps: sc.Reps, Value: sc.Value}
					}
				}
			}
		}
		// Ties in user order, as scoring.WOD.Part gives them.
		slices.SortFunc(lines, func(a, b frozenEntry) int {
			return cmp.Or(cmp.Compare(a.Rank, b.Rank), cmp.Compare(a.UserID, b.UserID))
		})
		entries := thaw(CategoryWOD, lines, nil)
		cat := CategoryRanking{Type: CategoryWOD, Division: r.Division, RankedCount: len(entries), Entries: named(entries, f.names)}
		if scores {
			for i := range cat.Entries {
				cat.Entries[i].Score = scoreOf[cat.Entries[i].UserID]
			}
		}
		out[r.Division] = cat
	}
	return out, found
}
