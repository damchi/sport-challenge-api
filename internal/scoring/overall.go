package scoring

import "slices"

// Category types of a CrossFit challenge, as the challenge module stores
// them (categories.type).
const (
	CategoryAttendance = "attendance"
	CategoryWOD        = "wod"
)

// HasOverall tells whether a challenge whose categories have these types has
// an overall ranking: not a CrossFit challenge, which has the attendance and
// WOD categories (README §2.3).
func HasOverall(categoryTypes []string) bool {
	for _, categoryType := range categoryTypes {
		if categoryType == CategoryAttendance || categoryType == CategoryWOD {
			return false
		}
	}
	return true
}

// OverallEntry is the line of a participant in the overall ranking of a
// challenge: their medals over its categories. Rank starts at 1, the same
// three counts share it (1, 1, 3). An abandoned participant has rank 0 and no
// medal. Medals lists the medals counted by Gold, Silver and Bronze, from
// gold to bronze, then in category order; nil without a medal.
type OverallEntry struct {
	UserID    string
	Rank      int
	Gold      int
	Silver    int
	Bronze    int
	Medals    []Medal
	Abandoned bool
}

// Medal is a place on the podium of a category: Place 1 (gold), 2 (silver)
// or 3 (bronze) in the ranking at index Category of the rankings.
type Medal struct {
	Category int
	Place    int
}

// Overall ranks the participants by medals over the rankings of the
// categories: most golds first, then silvers, then bronzes, with the ties and
// the order of Rank. A medal is a line of the podium of a category: rank 1
// (gold), 2 (silver) or 3 (bronze), a value above 0, not abandoned nor
// eliminated.
// Participants without a medal tie after the medallists; abandoned
// participants come last, unranked and without medal.
func Overall(participants []Participant, rankings [][]Entry) []OverallEntry {
	abandoned := make(map[string]bool, len(participants))
	for _, participant := range participants {
		abandoned[participant.UserID] = participant.Abandoned
	}
	// medals counts, per participant, the golds, silvers and bronzes, and won
	// lists them in category order.
	medals := make(map[string][3]int, len(participants))
	won := make(map[string][]Medal, len(participants))
	for category, ranking := range rankings {
		for _, line := range ranking {
			if line.Rank < 1 || line.Rank > 3 || line.Value <= 0 || line.Abandoned || line.Eliminated() || abandoned[line.UserID] {
				continue
			}
			counts := medals[line.UserID]
			counts[line.Rank-1]++
			medals[line.UserID] = counts
			won[line.UserID] = append(won[line.UserID], Medal{Category: category, Place: line.Rank})
		}
	}
	// One line per participant and category: a count never exceeds len(rankings),
	// so in that base one value orders by golds, then silvers, then bronzes.
	base := len(rankings) + 1
	values := make(map[string]int, len(medals))
	for userID, counts := range medals {
		values[userID] = (counts[0]*base+counts[1])*base + counts[2]
	}
	ranked := Rank(participants, values)
	entries := make([]OverallEntry, len(ranked))
	for index, entry := range ranked {
		counts := medals[entry.UserID]
		// A stable sort keeps the category order within a place.
		slices.SortStableFunc(won[entry.UserID], func(first, second Medal) int { return first.Place - second.Place })
		entries[index] = OverallEntry{
			UserID: entry.UserID, Rank: entry.Rank, Abandoned: entry.Abandoned,
			Gold: counts[0], Silver: counts[1], Bronze: counts[2], Medals: won[entry.UserID],
		}
	}
	return entries
}
