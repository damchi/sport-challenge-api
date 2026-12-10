package leaderboard

import (
	"cmp"
	"math"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/scoring"
)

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
// WOD: the lines of rankings, their points as Value, with names, and with
// settings each score of scores as entered (none without); then the
// participants of unscored in it, by name.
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
