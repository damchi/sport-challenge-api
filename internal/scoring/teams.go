package scoring

// TeamEntry is the line of a team in the team ranking, a view of the
// cumulative time (README §2.13). Value is the sum of the values of its
// members, Rank starts at 1 and equal totals share it (1, 1, 3).
type TeamEntry struct {
	TeamID        string
	Rank          int
	Value         int
	Contributions []Contribution
}

// Contribution is the value a member brings to the total of their team.
type Contribution struct {
	UserID string
	Value  int
}

// RankTeams ranks the teams by the sum of the values of their members in
// entries, the ranking of the cumulative time; members maps a user ID to
// their team ID. A participant without a team does not count, nor does a
// member missing from entries (deleted account) or abandoned (who left or
// was excluded), so a team none of whose members is ranked is left out.
// Contributions follow the order of entries.
func RankTeams(entries []Entry, members map[string]string) []TeamEntry {
	totals := map[string]int{}
	contributions := map[string][]Contribution{}
	var teams []Participant
	for _, entry := range entries {
		teamID, ok := members[entry.UserID]
		if !ok || entry.Abandoned {
			continue
		}
		if _, seen := contributions[teamID]; !seen {
			teams = append(teams, Participant{UserID: teamID})
		}
		totals[teamID] += entry.Value
		contributions[teamID] = append(contributions[teamID], Contribution{UserID: entry.UserID, Value: entry.Value})
	}
	// Rank only needs an ID and a value: the team ID plays the user ID.
	ranked := Rank(teams, totals)
	result := make([]TeamEntry, len(ranked))
	for index, team := range ranked {
		result[index] = TeamEntry{
			TeamID:        team.UserID,
			Rank:          team.Rank,
			Value:         team.Value,
			Contributions: contributions[team.UserID],
		}
	}
	return result
}
