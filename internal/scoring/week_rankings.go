package scoring

// WeekRankings ranks the participants week by week with scorer, a category
// that sums the activities of its window (Duration, Distance, Elevation):
// the ranking at index n-1 is that of week n, on the activities started in
// it alone, for each week started at Now (the current one live, none before
// the start). A participant who left is ranked, as active, in the weeks
// locked before they left (rankedIn), so that nobody moves up in them, and
// is not in the others (README §2.3, overall podium).
func WeekRankings(scorer Scorer, w Window, participants []Participant, activities []Activity) [][]Entry {
	started := startedWeeks(w)
	if started == 0 {
		return nil
	}
	rankings := make([][]Entry, started)
	var ranked []int
	for week := 1; week <= started; week++ {
		ranked = rankedIn(w, week, participants, ranked[:0])
		inWeek := make([]Participant, len(ranked))
		for index, position := range ranked {
			inWeek[index] = participants[position]
			inWeek[index].Abandoned, inWeek[index].AbandonedAt = false, nil
		}
		start, end := w.WeekBounds(week)
		rankings[week-1] = scorer.Score(Window{Start: start, End: end, Location: w.Location, Now: w.Now}, inWeek, activities)
	}
	return rankings
}
