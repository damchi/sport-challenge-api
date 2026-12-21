package scoring

import (
	"cmp"
	"math"
	"slices"
)

// CrossFitSport is the reference sport of a CrossFit challenge.
const CrossFitSport = "crossfit"

// CategoryWOD is the category type of a CrossFit challenge, its only one
// (README §2.1, Q-U), as the challenge module stores it (categories.type).
const CategoryWOD = "wod"

// HasOverall tells whether a challenge whose categories have these types has
// an overall ranking: not a CrossFit challenge, which has the WOD category
// (README §2.3).
func HasOverall(categoryTypes []string) bool {
	return !slices.Contains(categoryTypes, CategoryWOD)
}

// OverallEntry is the line of a participant in the overall ranking of a
// challenge: their medals over its categories. Rank starts at 1, the same
// three counts share it (1, 1, 3). An abandoned participant has rank 0 and
// only the medals of the weeks they are ranked in. Medals lists the medals
// counted by Gold, Silver and Bronze, from gold to bronze, then by week, the
// final ones last, then in category order; nil without a medal.
type OverallEntry struct {
	UserID    string
	Rank      int
	Gold      int
	Silver    int
	Bronze    int
	Medals    []Medal
	Abandoned bool
}

// Medal is a place on a podium of a category: Place 1 (gold), 2 (silver)
// or 3 (bronze) in the ranking of week Week of the category at index
// Category, or in its final ranking when Week is 0.
type Medal struct {
	Category int
	Week     int
	Place    int
}

// Overall ranks the participants by medals: most golds first, then silvers,
// then bronzes, with the ties and the order of Rank. Every medal weighs the
// same. A medal is a line of a podium: rank 1 (gold), 2 (silver) or 3
// (bronze), a value above 0, not abandoned nor eliminated, in the final
// ranking of a category (finals, nil before the end of the challenge: no
// final medal) or in the ranking of one of its weeks
// (weeks[category][week-1], WeekRankings).
// Participants without a medal tie after the medallists; abandoned
// participants come last, unranked, with the medals of the weeks they are
// ranked in (README §2.3, overall podium).
func Overall(participants []Participant, finals [][]Entry, weeks [][][]Entry) []OverallEntry {
	abandoned := make(map[string]bool, len(participants))
	for _, participant := range participants {
		abandoned[participant.UserID] = participant.Abandoned
	}
	// medals counts, per participant, the golds, silvers and bronzes, and won
	// lists them.
	medals := make(map[string][3]int, len(participants))
	won := make(map[string][]Medal, len(participants))
	// podiums is how many rankings may give a medal: no count exceeds it.
	podiums := 0
	award := func(category, week int, ranking []Entry) {
		podiums++
		for _, line := range ranking {
			if !OnPodium(line) {
				continue
			}
			if _, isParticipant := abandoned[line.UserID]; !isParticipant || (week == 0 && abandoned[line.UserID]) {
				continue
			}
			counts := medals[line.UserID]
			counts[line.Rank-1]++
			medals[line.UserID] = counts
			won[line.UserID] = append(won[line.UserID], Medal{Category: category, Week: week, Place: line.Rank})
		}
	}
	for category, ranking := range finals {
		award(category, 0, ranking)
	}
	for category, rankings := range weeks {
		for index, ranking := range rankings {
			award(category, index+1, ranking)
		}
	}
	// In base podiums+1, one value orders by golds, then silvers, then
	// bronzes.
	base := podiums + 1
	values := make(map[string]int, len(medals))
	for userID, counts := range medals {
		values[userID] = (counts[0]*base+counts[1])*base + counts[2]
	}
	ranked := Rank(participants, values)
	entries := make([]OverallEntry, len(ranked))
	for index, entry := range ranked {
		counts := medals[entry.UserID]
		slices.SortFunc(won[entry.UserID], compareMedals)
		entries[index] = OverallEntry{
			UserID: entry.UserID, Rank: entry.Rank, Abandoned: entry.Abandoned,
			Gold: counts[0], Silver: counts[1], Bronze: counts[2], Medals: won[entry.UserID],
		}
	}
	return entries
}

// OnPodium reports whether a line of a ranking, final or of a week, is on
// its podium, so a medal: rank 1 (gold), 2 (silver) or 3 (bronze), a value
// above 0, not abandoned nor eliminated, nor in a double-or-nothing week of
// the elimination (README §2.3, §2.6). Only a final line carries that week (Progress): the
// weekly rankings leave its weeks out themselves.
func OnPodium(line Entry) bool {
	inSursis := line.Progress != nil && line.Progress.DoubleOrNothing
	return line.Rank >= 1 && line.Rank <= 3 && line.Value > 0 && !line.Abandoned && !line.Eliminated() && !inSursis
}

// compareMedals orders the medals of a line: by place, then by week, the
// final ones (week 0) last, then by category.
func compareMedals(first, second Medal) int {
	week := func(medal Medal) int {
		if medal.Week == 0 {
			return math.MaxInt
		}
		return medal.Week
	}
	return cmp.Or(cmp.Compare(first.Place, second.Place), cmp.Compare(week(first), week(second)), cmp.Compare(first.Category, second.Category))
}
