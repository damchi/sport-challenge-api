package leaderboard

import "github.com/damchi/sport-challenge-api/internal/scoring"

// overallOf ranks the participants of a challenge by the medals of the
// rankings of its weeks (weeks[category][week-1], scoring.WeekRankingsOf) and,
// once ended, of the final rankings of its categories (scoring.Overall), with
// the names of their lines: nothing more is read. nil for a challenge without
// an overall ranking (scoring.HasOverall).
func overallOf(categories []CategoryRanking, weeks [][][]scoring.Entry, ended bool) []OverallRanked {
	categoryTypes := make([]string, len(categories))
	for index, category := range categories {
		categoryTypes[index] = category.Type
	}
	if !scoring.HasOverall(categoryTypes) {
		return nil
	}
	rankings := make([][]scoring.Entry, len(categories))
	var participants []scoring.Participant
	names := map[string]Name{}
	for index, category := range categories {
		rankings[index] = make([]scoring.Entry, len(category.Entries))
		for position, line := range category.Entries {
			rankings[index][position] = line.Entry
			if _, listed := names[line.UserID]; !listed {
				names[line.UserID] = line.Name
				participants = append(participants, scoring.Participant{UserID: line.UserID, Abandoned: line.Abandoned})
			}
		}
	}
	if !ended {
		rankings = nil
	}
	entries := scoring.Overall(participants, rankings, weeks)
	overall := make([]OverallRanked, len(entries))
	for index, entry := range entries {
		overall[index] = OverallRanked{OverallEntry: entry, Name: names[entry.UserID]}
	}
	return overall
}

// overallRanking is the overall ranking of board as paginate cuts a
// category: each line has its medals, with the type of their category, and
// their count for value, so that a participant without a medal is never on
// the podium.
func overallRanking(board Leaderboard) CategoryRanking {
	ranking := CategoryRanking{Type: CategoryOverall, Entries: make([]Ranked, len(board.Overall))}
	for index, line := range board.Overall {
		medals := Medals{Gold: line.Gold, Silver: line.Silver, Bronze: line.Bronze}
		for _, medal := range line.Medals {
			medals.Won = append(medals.Won, Medal{Category: board.Categories[medal.Category].Type, Week: medal.Week, Place: medal.Place})
		}
		ranking.Entries[index] = Ranked{
			Entry:  scoring.Entry{UserID: line.UserID, Rank: line.Rank, Value: medals.Gold + medals.Silver + medals.Bronze, Abandoned: line.Abandoned},
			Name:   line.Name,
			Medals: &medals,
		}
		if line.Rank > 0 {
			ranking.RankedCount++
		}
	}
	return ranking
}
