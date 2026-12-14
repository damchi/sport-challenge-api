package scoring

import (
	"slices"
	"sort"
	"time"
)

// WeekRankings ranks the participants week by week with scorer, a category
// that sums the activities of its window (Duration, Distance, Elevation):
// the ranking at index n-1 is that of week n, on the activities started in
// it alone, for each week started at Now (the current one live, none before
// the start). A participant who left is ranked, as active, in the weeks
// locked before they left (rankedIn), so that nobody moves up in them, and
// is not in the others (README §2.3, overall podium). The activities are
// sorted into their weeks once, so that each week reads its own alone.
func WeekRankings(scorer Scorer, w Window, participants []Participant, activities []Activity) [][]Entry {
	// starts[n-1] is the start of week n. An activity of the window is in
	// the week after the last start at or before it: instants compared,
	// without converting each to the time zone of the challenge.
	starts := make([]time.Time, w.Weeks())
	for index := range starts {
		starts[index], _ = w.WeekBounds(index + 1)
	}
	weekOf := make([]int, len(activities))
	// offsets[n] is where the activities of week n start in order, sorted by
	// week (a counting sort: two passes, nothing grown).
	offsets := make([]int, len(starts)+2)
	for position, activity := range activities {
		if w.Contains(activity.StartedAt) {
			weekOf[position] = sort.Search(len(starts), func(index int) bool { return starts[index].After(activity.StartedAt) })
			offsets[weekOf[position]+1]++
		}
	}
	for week := 1; week < len(offsets); week++ {
		offsets[week] += offsets[week-1]
	}
	order, cursor := make([]int, offsets[len(offsets)-1]), slices.Clone(offsets)
	for position, week := range weekOf {
		if week > 0 {
			order[cursor[week]] = position
			cursor[week]++
		}
	}
	var ofTheWeek []Activity
	return eachStartedWeek(w, participants, func(week int, inWeek []Participant) []Entry {
		ofTheWeek = ofTheWeek[:0]
		for _, position := range order[offsets[week]:offsets[week+1]] {
			ofTheWeek = append(ofTheWeek, activities[position])
		}
		start, end := w.WeekBounds(week)
		return scorer.Score(Window{Start: start, End: end, Location: w.Location, Now: w.Now}, inWeek, ofTheWeek)
	})
}

// WeekRankings ranks the participants week by week, as the package
// function does, on the points of each week (Breakdown), provisional ones
// included.
func (p Points) WeekRankings(w Window, participants []Participant, activities []Activity) [][]Entry {
	breakdown := p.Breakdown(w, participants, activities)
	return eachStartedWeek(w, participants, func(week int, inWeek []Participant) []Entry {
		values := make(map[string]int, len(inWeek))
		for _, participant := range inWeek {
			// Ranked in week n, a participant has weeks 1 to n in Breakdown.
			values[participant.UserID] = breakdown[participant.UserID][week-1].Points
		}
		return Rank(inWeek, values)
	})
}

// WeekRankings ranks the participants week by week, as the package
// function does, on the progress of each week: its distance minus the
// base distance (judgement.baseDistance), the value of each line. Only the
// weeks after the base week of a participant rank them, up to the week
// before their elimination, and neither the missed week nor the
// double-or-nothing week once the missed week is judged (judged as
// Eliminations does; judgement.aroundDouble). Equal progress: the higher
// cumulative distance from week 1 to the end of the week ranks first, then
// the same rank (README §2.3, overall podium).
func (e Elimination) WeekRankings(w Window, participants []Participant, activities []Activity) [][]Entry {
	weekly := e.weeklyDistances(w, participants, activities)
	judged := w.LockedWeeks()
	locks := judgedLocks(w, judged)
	paths := make(map[string]judgement, len(participants))
	for _, participant := range participants {
		upTo := judged
		if participant.Abandoned {
			upTo = lockedWhenLeft(locks, participant.AbandonedAt, judged)
		}
		paths[participant.UserID] = e.judge(weekly[participant.UserID], upTo, e.firstWeekMinimum(w, participant))
	}
	return eachStartedWeek(w, participants, func(week int, inWeek []Participant) []Entry {
		var ranked []Participant
		progress := make(map[string]int, len(inWeek))
		cumulative := make(map[string]int, len(inWeek))
		for _, participant := range inWeek {
			user, distances, base := participant.UserID, weekly[participant.UserID], baseWeek(w, participant)
			path := paths[user]
			if week <= base || (path.eliminatedWeek > 0 && week >= path.eliminatedWeek) || path.aroundDouble(week) {
				continue
			}
			ranked = append(ranked, participant)
			// Raw on purpose, unlike progressScore: no floor at 0, a value
			// of 0 or less gives no medal (README §2.3, SC-API-728).
			progress[user] = distances[week] - path.baseDistance(distances, base)
			for _, distance := range distances[1 : week+1] {
				cumulative[user] += distance
			}
		}
		entries := rankByTier(ranked, cumulative, progress, nil)
		for index := range entries {
			entries[index].Value = progress[entries[index].UserID]
		}
		return entries
	})
}

// eachStartedWeek calls rank for each week started at Now (none before the
// start) with the participants ranked in it, as active: the active ones, and
// those who left once the week was locked (rankedIn). Its result for week n
// is at index n-1.
func eachStartedWeek(w Window, participants []Participant, rank func(week int, inWeek []Participant) []Entry) [][]Entry {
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
		rankings[week-1] = rank(week, inWeek)
	}
	return rankings
}

// WeekRankingsOf ranks the participants week by week in the category of
// scorer: on the points of each week in the points category, on the progress
// of each week in the elimination, on the sum of each week in the others
// (WeekRankings).
func WeekRankingsOf(scorer Scorer, w Window, participants []Participant, activities []Activity) [][]Entry {
	switch category := scorer.(type) {
	case Points:
		return category.WeekRankings(w, participants, activities)
	case Elimination:
		return category.WeekRankings(w, participants, activities)
	default:
		return WeekRankings(scorer, w, participants, activities)
	}
}
