package leaderboard

import (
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
// the activities (README §2.3, Q15). The frozen part rankings come with
// SC-API-276: until then they are computed. A challenge without a WOD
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
