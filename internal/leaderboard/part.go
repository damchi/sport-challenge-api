package leaderboard

import (
	"cmp"
	"context"
	"math"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"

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
// or computed at the same instant; its score, as entered, only for a reader
// who may see the activities (README §2.3, Q15); once the challenge is over
// and frozen, from its frozen results (thawed.part), a part nobody was
// ranked in giving three empty rankings, as live. A challenge without a WOD
// category, a part not in that WOD of the challenge, or in a week not
// started, answers 404 not_found; an unknown division, a negative limit or
// a cursor of another division or ranking (that of the WOD, another part),
// 400 validation_failed. The cursors given carry the part.
func (s *Service) PartPage(ctx context.Context, actor auth.Actor, id, wodID, partID string, req PageRequest) (Page, error) {
	divisions, err := divisionsOf(req)
	if err != nil {
		return Page{}, err
	}
	if req.After != nil && (req.After.Category != CategoryWOD || req.After.Division != req.Division || req.After.Part != partID || req.After.Week != 0) {
		return Page{}, apperr.InvalidFields(nil, "cursor")
	}
	c, err := s.challenges.Challenge(ctx, actor, id)
	if err != nil {
		return Page{}, err
	}
	if !slices.ContainsFunc(c.Categories, func(cat Category) bool { return cat.Type == CategoryWOD }) {
		return Page{}, apperr.New(apperr.CodeNotFound, nil)
	}
	// Nil for a reader who may not see the scores.
	var settings *PartSettings
	if c.ReadsActivities {
		read, found, err := s.repo.PartSettings(ctx, id, wodID, partID)
		if err != nil {
			return Page{}, err
		}
		if !found {
			return Page{}, apperr.New(apperr.CodeNotFound, nil)
		}
		settings = &read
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
			byDivision, found := f.part(c.Categories, wodID, partID, settings)
			// A part nobody was ranked in is absent from the frozen detail:
			// it exists if the database has it, as for a live part (a
			// member's was read above).
			if !found && settings == nil {
				if _, found, err = s.repo.PartSettings(ctx, id, wodID, partID); err != nil {
					return Page{}, err
				}
			}
			if !found && settings == nil {
				return Page{}, apperr.New(apperr.CodeNotFound, nil)
			}
			page := Page{ComputedAt: f.at, Categories: make([]CategoryPage, len(divisions))}
			for i, d := range divisions {
				if page.Categories[i], err = paginate(byDivision[d], actor.ID, req.Limit, req.After); err != nil {
					return Page{}, err
				}
				if next := page.Categories[i].Next; next != nil {
					next.Part = partID
				}
				// Every week is locked: no score can be entered any more.
				page.Categories[i].Unscored = []Named{}
			}
			return page, nil
		}
	}
	live, err := s.live(ctx, c, w, scorers)
	if err != nil {
		return Page{}, err
	}
	wod := scoring.WOD{Workouts: live.workouts}
	rankings, scores, ok := wod.Part(live.window, live.participants, wodID, partID)
	if !ok {
		return Page{}, apperr.New(apperr.CodeNotFound, nil)
	}
	unscored := wod.Unscored(live.window, live.participants, wodID, partID)
	categories, err := rankedPages(divisions, rankings, scores, unscored, live.names, settings, actor.ID, req)
	if err != nil {
		return Page{}, err
	}
	for _, cat := range categories {
		if cat.Next != nil {
			cat.Next.Part = partID
		}
	}
	return Page{ComputedAt: live.window.Now, Categories: categories}, nil
}

// divisionsOf gives the rankings of the WOD category req asks for: men,
// women and scratch, or req.Division alone. An unknown division or a
// negative limit answers 400 validation_failed.
func divisionsOf(req PageRequest) ([]string, error) {
	divisions := []string{scoring.DivisionMen, scoring.DivisionWomen, scoring.RankingScratch}
	if req.Division != "" {
		if !slices.Contains(divisions, req.Division) {
			return nil, apperr.InvalidFields(nil, "division")
		}
		divisions = []string{req.Division}
	}
	if req.Limit < 0 {
		return nil, apperr.InvalidFields(nil, "limit")
	}
	return divisions, nil
}

// rankedPages cuts for actorID, as req asks, each ranking of divisions of a
// WOD or of one of its parts: the lines of rankings, their points as Value,
// with names, and with settings each score of scores as entered (none
// without); then the participants of unscored in it, by name.
func rankedPages(divisions []string, rankings scoring.PartRankings, scores map[string]scoring.PartScore, unscored map[string][]string,
	names map[string]Name, settings *PartSettings, actorID string, req PageRequest,
) ([]CategoryPage, error) {
	byDivision := map[string][]scoring.PartLine{scoring.DivisionMen: rankings.Men, scoring.DivisionWomen: rankings.Women, scoring.RankingScratch: rankings.Scratch}
	pages := make([]CategoryPage, len(divisions))
	for index, division := range divisions {
		lines := byDivision[division]
		cat := CategoryRanking{Type: CategoryWOD, Division: division, RankedCount: len(lines), Entries: make([]Ranked, len(lines))}
		for lineIndex, line := range lines {
			cat.Entries[lineIndex] = Ranked{Entry: scoring.Entry{UserID: line.UserID, Rank: line.Rank, Value: line.Points}, Name: names[line.UserID]}
			if settings != nil {
				cat.Entries[lineIndex].Score = settings.entered(scores[line.UserID])
			}
		}
		var err error
		if pages[index], err = paginate(cat, actorID, req.Limit, req.After); err != nil {
			return nil, err
		}
		pages[index].Unscored = byName(unscored[division], names)
	}
	return pages, nil
}

// byName gives each participant of userIDs with their name, sorted by
// display name, the pseudo, else the first and last names (README §2.3),
// case and accents ignored, then by ID for a stable order.
func byName(userIDs []string, names map[string]Name) []Named {
	out := make([]Named, len(userIDs))
	for index, userID := range userIDs {
		out[index] = Named{UserID: userID, Name: names[userID]}
	}
	slices.SortFunc(out, func(first, second Named) int {
		return cmp.Or(strings.Compare(first.Name.sortKey(), second.Name.sortKey()), strings.Compare(first.UserID, second.UserID))
	})
	return out
}

// sortKey is the display name of n, in lower case and without accents: the
// pseudo, else the first and last names.
func (n Name) sortKey() string {
	if n.Pseudo != nil && *n.Pseudo != "" {
		return folded(*n.Pseudo)
	}
	var parts []string
	for _, part := range []*string{n.FirstName, n.LastName} {
		if part != nil && *part != "" {
			parts = append(parts, *part)
		}
	}
	return folded(strings.Join(parts, " "))
}

// folded gives name in lower case, its accents removed: decomposed (NFD),
// then without its combining marks, so that « Élodie » sorts as « elodie ».
func folded(name string) string {
	return strings.ToLower(strings.Map(func(letter rune) rune {
		if unicode.Is(unicode.Mn, letter) {
			return -1
		}
		return letter
	}, norm.NFD.String(name)))
}

// entered gives score as it was entered in a part with settings p: a 0 is a
// value for rounds and reps alone, and a load in lbs, kept in grams, is
// rounded to 0.01 lbs as module activity gives it.
func (p PartSettings) entered(score scoring.PartScore) *Score {
	out := &Score{Rx: score.Rx}
	switch p.ScoreType {
	case scoring.ScoreTime:
		if score.TimeSeconds > 0 {
			out.TimeSeconds = &score.TimeSeconds
		} else { // stopped at the cap
			out.Reps = &score.Reps
		}
	case scoring.ScoreRoundsReps:
		out.Rounds, out.Reps = &score.Rounds, &score.Reps
	case scoring.ScoreReps:
		out.Reps = &score.Reps
	case scoring.ScoreCalories:
		out.Calories = &score.Value
	case scoring.ScoreLoad:
		load := float64(score.Value) / 1000
		if p.LoadUnit == "lbs" {
			load = math.Round(float64(score.Value)/scoring.GramsPerPound*100) / 100
		}
		out.Load = &load
	case scoring.ScoreHeightDistance:
		meters := float64(score.Value) / 100
		out.HeightDistance = &meters
	}
	return out
}

// part gives, in each frozen ranking of the WOD by division, the lines of
// part partID of workout wodID that have a score, as scoring.WOD.Part ranks
// them: by their frozen rank, ranked again without the accounts deleted
// since (1, 1, 3), their points unchanged; with settings, each score as entered.
// It reports false for a part the frozen detail does not have.
func (f thawed) part(categories []Category, wodID, partID string, settings *PartSettings) (map[string]CategoryRanking, bool) {
	rankings := f.wod(categories)
	out := make(map[string]CategoryRanking, len(rankings))
	found := false
	for _, r := range rankings {
		var lines []frozenEntry
		scoreOf := make(map[string]scoring.PartScore)
		for _, e := range r.Entries {
			for _, wk := range e.WODWeeks {
				for _, p := range wk.Parts {
					if p.WODID != wodID || p.PartID != partID {
						continue
					}
					found = true
					if sc := p.Score; sc != nil && !f.deleted[e.UserID] {
						lines = append(lines, frozenEntry{UserID: e.UserID, Rank: p.Rank, Value: p.Points})
						scoreOf[e.UserID] = scoring.PartScore{Rx: sc.Rx, TimeSeconds: sc.TimeSeconds, Rounds: sc.Rounds, Reps: sc.Reps, Value: sc.Value}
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
		if settings != nil {
			for i := range cat.Entries {
				cat.Entries[i].Score = settings.entered(scoreOf[cat.Entries[i].UserID])
			}
		}
		out[r.Division] = cat
	}
	return out, found
}
