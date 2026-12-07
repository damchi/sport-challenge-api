package scoring

// OverallEntry is the line of a participant in the overall ranking of a
// challenge: their medals over its categories. Rank starts at 1, the same
// three counts share it (1, 1, 3). An abandoned participant has rank 0 and no
// medal.
type OverallEntry struct {
	UserID    string
	Rank      int
	Gold      int
	Silver    int
	Bronze    int
	Abandoned bool
}

// Overall ranks the participants by medals over the rankings of the
// categories: most golds first, then silvers, then bronzes, with the ties and
// the order of Rank. A medal is a line of the podium of a category: rank 1
// (gold), 2 (silver) or 3 (bronze), a value above 0, not abandoned.
// Participants without a medal tie after the medallists; abandoned
// participants come last, unranked and without medal.
func Overall(participants []Participant, rankings [][]Entry) []OverallEntry {
	abandoned := make(map[string]bool, len(participants))
	for _, participant := range participants {
		abandoned[participant.UserID] = participant.Abandoned
	}
	// medals counts, per participant, the golds, silvers and bronzes.
	medals := make(map[string][3]int, len(participants))
	for _, ranking := range rankings {
		for _, line := range ranking {
			if line.Rank < 1 || line.Rank > 3 || line.Value <= 0 || line.Abandoned || abandoned[line.UserID] {
				continue
			}
			counts := medals[line.UserID]
			counts[line.Rank-1]++
			medals[line.UserID] = counts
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
		entries[index] = OverallEntry{
			UserID: entry.UserID, Rank: entry.Rank, Abandoned: entry.Abandoned,
			Gold: counts[0], Silver: counts[1], Bronze: counts[2],
		}
	}
	return entries
}
