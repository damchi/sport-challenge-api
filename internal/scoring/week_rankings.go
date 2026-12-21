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
// function does, on the progress of each week: its distance minus its
// reference (judgement.reference), the value of each line. Only the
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
		paths[participant.UserID] = e.judge(weekly[participant.UserID], upTo, e.firstWeekMinimum(w, participant), e.arrivalWeek(w, participant))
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
			progress[user] = distances[week] - path.reference(distances, week)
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

// Outcomes of a week of the elimination category that are not live
// statuses (WeekJudgement.Outcome).
const (
	// OutcomeMissed is a week whose minimum was missed, which gave the
	// double-or-nothing week after it.
	OutcomeMissed = "missed"
	// OutcomeNotJudged is a week without minimum: week 1, or one before the
	// arrival of the participant.
	OutcomeNotJudged = "not_judged"
)

// WeekValue is the value of a participant in week Week of a category
// (ParticipantWeeks): seconds, meters or meters of elevation gain; the
// distance of the week in the reference sport in the elimination.
type WeekValue struct {
	Week  int
	Value int
	// Elimination judges the week in the elimination category; nil in the
	// others.
	Elimination *WeekJudgement
}

// WeekJudgement is a week of a participant in the elimination category.
type WeekJudgement struct {
	// MinimumMeters is the minimum of the week, provisional until the week
	// before locks; nil in a week not judged.
	MinimumMeters *int
	// Outcome is StatusReached, StatusEliminated, OutcomeMissed,
	// StatusInProgress until the week locks, or OutcomeNotJudged.
	Outcome string
	// Counts reports whether the week counts in the total progress: neither
	// the base week, nor the missed and the double-or-nothing weeks, nor the
	// week of the elimination (README §2.3).
	Counts bool
	// ProgressMeters is the progress of a week that counts, in a category
	// ranked by progress: its distance above its reference (the week before,
	// or the missed minimum after a double), 0 under it (progressScore); nil
	// otherwise.
	ProgressMeters *int
}

// ParticipantWeeks gives the value of participant in each week of the
// category of scorer, the elimination or a category that sums the
// activities of its window (Duration, Distance, Elevation), and their total:
// each week started at Now, in order, as the ranking computes it at Now;
// for a participant who left, the weeks locked before they left (rankedIn);
// for one eliminated, up to the week of the elimination. The total is the
// sum of the values; in the elimination ranked by progress, the sum of the
// progress of the weeks, the total progress of the ranking, nil once
// eliminated (README §2.3).
func ParticipantWeeks(scorer Scorer, window Window, participant Participant, activities []Activity) ([]WeekValue, *int) {
	shown := startedWeeks(window)
	if participant.Abandoned {
		judged := window.LockedWeeks()
		shown = lockedWhenLeft(judgedLocks(window, judged), participant.AbandonedAt, judged)
	}
	if category, ok := scorer.(Elimination); ok {
		return category.participantWeeks(window, participant, activities, shown)
	}
	// Scored as active in each week shown: Score leaves out one who left.
	active := []Participant{participant}
	active[0].Abandoned, active[0].AbandonedAt = false, nil
	var own []Activity
	for _, activity := range activities {
		if activity.UserID == participant.UserID {
			own = append(own, activity)
		}
	}
	weeks := make([]WeekValue, shown)
	total := 0
	for index := range weeks {
		weekWindow := window
		weekWindow.Start, weekWindow.End = window.WeekBounds(index + 1)
		value := scorer.Score(weekWindow, active, own)[0].Value
		weeks[index] = WeekValue{Week: index + 1, Value: value}
		total += value
	}
	return weeks, &total
}

// participantWeeks is ParticipantWeeks in the elimination, on the first
// shown weeks: judged as Eliminations does.
func (e Elimination) participantWeeks(window Window, participant Participant, activities []Activity, shown int) ([]WeekValue, *int) {
	distances := e.weeklyDistances(window, []Participant{participant}, activities)[participant.UserID]
	judged := window.LockedWeeks()
	if participant.Abandoned {
		judged = shown
	}
	path := e.judge(distances, judged, e.firstWeekMinimum(window, participant), e.arrivalWeek(window, participant))
	if path.eliminatedWeek > 0 {
		shown = min(shown, path.eliminatedWeek)
	}
	base := baseWeek(window, participant)
	weeks := make([]WeekValue, shown)
	sum, progress := 0, 0
	for week := 1; week <= shown; week++ {
		judgement := &WeekJudgement{
			Outcome: path.outcome(week, judged),
			Counts:  week > base && !path.aroundDouble(week) && week != path.eliminatedWeek,
		}
		if judgement.Outcome != OutcomeNotJudged {
			minimum := path.minimums[week]
			judgement.MinimumMeters = &minimum
		}
		if judgement.Counts && e.ProgressRanking {
			weekProgress := max(0, distances[week]-path.reference(distances, week))
			judgement.ProgressMeters = &weekProgress
			progress += weekProgress
		}
		sum += distances[week]
		weeks[week-1] = WeekValue{Week: week, Value: distances[week], Elimination: judgement}
	}
	switch {
	case !e.ProgressRanking:
		return weeks, &sum
	case path.eliminatedWeek > 0:
		return weeks, nil
	default:
		return weeks, &progress
	}
}

// outcome is how week ended on path, judged weeks locked.
func (path judgement) outcome(week, judged int) string {
	switch {
	case path.minimums[week] == 0:
		return OutcomeNotJudged
	case week > judged:
		return StatusInProgress
	case week == path.eliminatedWeek:
		return StatusEliminated
	case path.doubleWeek > 0 && week == path.doubleWeek-1:
		return OutcomeMissed
	default:
		return StatusReached
	}
}
