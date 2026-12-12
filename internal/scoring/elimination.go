package scoring

import (
	"cmp"
	"slices"
	"time"
)

// Elimination is category 3, elimination in the reference sport: the
// distance covered in a week must be at least the distance of the week
// before plus the step, or the participant is eliminated from this
// category, for good.
//
// Sport and StepMeters are the frozen settings of the category. Only the
// activities of that sport count. A week is judged when it locks
// (Window.WeekLocksAt), 7 am on the first day of the next week, never
// before: until then the minimum of the next week may still rise.
//
// Week 1 has no reference: its minimum is FirstWeekMinMeters, frozen on the
// challenge, for the participants there at the start: JoinedAt not after
// Window.Start, or not after ChallengeCreatedAt (a challenge created on its
// first day starts at local midnight, before its creator joins). One who
// joined later is not judged in week 1, and nobody is when FirstWeekMinMeters
// is 0 (a challenge started before SC-API-447).
//
// Value is the cumulative distance of a survivor, and of an eliminated
// participant up to the week of the elimination: later activities change
// nothing.
type Elimination struct {
	Sport      string
	StepMeters int
	// ProgressRanking ranks the survivors by total progress over their base
	// week; false, by cumulative distance (a challenge finished before the
	// progress ranking).
	ProgressRanking bool
	// FirstWeekMinMeters is the minimum of week 1, 0 when it is not judged.
	FirstWeekMinMeters int
	// ChallengeCreatedAt is when the challenge was created.
	ChallengeCreatedAt time.Time
	// AtRisk is how long before the end of the week a participant under the
	// minimum is at risk (a setting of the service, not of the challenge).
	AtRisk time.Duration
}

var _ Scorer = Elimination{}

// Score ranks the survivors first, by cumulative distance whatever their
// base, or with ProgressRanking by total progress over their base week then
// cumulative distance; then the eliminated, the last one eliminated first,
// then by cumulative distance up to their elimination.
func (e Elimination) Score(w Window, participants []Participant, activities []Activity) []Entry {
	weeks := w.Weeks()
	weekly := e.weeklyDistances(w, participants, activities)
	judged := w.LockedWeeks()

	week, weekEnd := w.CurrentWeek()
	// The progress counts up to the running week, every week after the end.
	lastCounted := week
	if !w.Now.Before(w.End) {
		lastCounted = weeks
	}
	progress := make(map[string]*Progress, len(participants))
	values := make(map[string]int, len(participants))
	// scores stays empty without ProgressRanking: the value alone ranks.
	scores := make(map[string]int, len(participants))
	// A survivor is in the tier above every week of elimination.
	tiers := make(map[string]int, len(participants))
	for _, participant := range participants {
		user, distances := participant.UserID, weekly[participant.UserID]
		firstWeekMinimum := e.firstWeekMinimum(w, participant)
		last, tier, eliminatedWeek := weeks, weeks+1, 0
		if n := e.firstEliminatedWeek(distances, judged, firstWeekMinimum); n > 0 {
			last, tier, eliminatedWeek = n, n, n
		}
		progress[user] = e.progress(distances, firstWeekMinimum, eliminatedWeek, week, weekEnd, w.Now)
		for _, d := range distances[1 : last+1] {
			values[user] += d
		}
		if e.ProgressRanking && eliminatedWeek == 0 {
			score := progressScore(distances, baseWeek(w, participant), lastCounted)
			scores[user] = score
			if lastCounted > 0 {
				progress[user].ProgressMeters = &score
			}
		}
		tiers[user] = tier
	}
	entries := rankByTier(participants, values, scores, tiers)
	for i := range entries {
		if !entries[i].Abandoned {
			entries[i].Progress = progress[entries[i].UserID]
		}
	}
	return entries
}

// baseWeek is the week a participant's progress starts from: week 1, or the
// week they joined in when later.
func baseWeek(w Window, participant Participant) int {
	return max(1, w.WeekOf(participant.JoinedAt))
}

// progressScore is the total progress over the base week up to week last:
// the sum, over each week after base, of its distance minus the distance of
// the base week. A week under the base takes away; a small base is kept.
func progressScore(distances []int, base, last int) int {
	score := 0
	for week := base + 1; week <= last; week++ {
		score += distances[week] - distances[base]
	}
	return score
}

// Eliminated is a participant eliminated from the category: the first week
// judged under the minimum, the distance covered that week and the minimum.
type Eliminated struct {
	UserID         string
	Week           int
	DistanceMeters int
	MinimumMeters  int
}

// Eliminations lists the participants eliminated in the weeks locked at the
// instant of the window, by week then participant. An abandoned participant
// is judged only in the weeks locked when they left (AbandonedAt at or after
// Window.WeekLocksAt, the bound of the points category): an elimination
// judged before they left stays, and the weeks locked after are not judged
// (shown as abandoned, not as eliminated); without AbandonedAt, in none. A
// week judged keeps its eliminations whenever it is computed, abandons
// since included: running it later, or again after an admin change (README
// §2.12), only adds the weeks that locked since.
func (e Elimination) Eliminations(w Window, participants []Participant, activities []Activity) []Eliminated {
	weekly := e.weeklyDistances(w, participants, activities)
	judged := w.LockedWeeks()
	// The locks of the judged weeks once, not once per participant who left.
	locks := make([]time.Time, judged+1)
	for n := 1; n <= judged; n++ {
		locks[n] = w.WeekLocksAt(n)
	}
	var out []Eliminated
	for _, p := range participants {
		upTo := judged
		if p.Abandoned {
			upTo = lockedWhenLeft(locks, p.AbandonedAt, judged)
		}
		distances := weekly[p.UserID]
		firstWeekMinimum := e.firstWeekMinimum(w, p)
		if n := e.firstEliminatedWeek(distances, upTo, firstWeekMinimum); n > 0 {
			out = append(out, Eliminated{
				UserID: p.UserID, Week: n, DistanceMeters: distances[n], MinimumMeters: e.weekMinimum(distances, n, firstWeekMinimum),
			})
		}
	}
	slices.SortFunc(out, func(a, b Eliminated) int {
		return cmp.Or(cmp.Compare(a.Week, b.Week), cmp.Compare(a.UserID, b.UserID))
	})
	return out
}

// lockedWhenLeft is how many of the judged weeks were locked when a
// participant left at left (nil: none), the weeks they are still ranked in
// (RankedAfterLeaving); locks[n] is the lock of week n.
func lockedWhenLeft(locks []time.Time, left *time.Time, judged int) int {
	n := 0
	for n < judged && leftWhenLocked(left, locks[n+1]) {
		n++
	}
	return n
}

// weeklyDistances is the distance covered in the sport by each participant
// in each week: weekly[user][n] for week n, index 0 unused.
func (e Elimination) weeklyDistances(w Window, participants []Participant, activities []Activity) map[string][]int {
	weeks := w.Weeks()
	weekly := make(map[string][]int, len(participants))
	for _, p := range participants {
		weekly[p.UserID] = make([]int, weeks+1)
	}
	for _, a := range activities {
		n := w.WeekOf(a.StartedAt)
		if a.SportCode != e.Sport || a.DistanceMeters == nil || n == 0 {
			continue
		}
		if distances, ok := weekly[a.UserID]; ok {
			distances[n] += *a.DistanceMeters
		}
	}
	return weekly
}

// firstWeekMinimum is the minimum of week 1 for participant:
// FirstWeekMinMeters when they were there at the start of the challenge (or
// at its creation, when later), 0 (not judged in week 1) when they joined
// after both.
func (e Elimination) firstWeekMinimum(w Window, participant Participant) int {
	if participant.JoinedAt.After(w.Start) && participant.JoinedAt.After(e.ChallengeCreatedAt) {
		return 0
	}
	return e.FirstWeekMinMeters
}

// weekMinimum is the minimum of week n: firstWeekMinimum in week 1 (0 when
// it is not judged), then the distance of the week before plus the step.
func (e Elimination) weekMinimum(distances []int, n, firstWeekMinimum int) int {
	if n == 1 {
		return firstWeekMinimum
	}
	return minimumMeters(distances[n-1], e.StepMeters)
}

// firstEliminatedWeek is the first of the judged weeks where the distance
// misses the minimum (weekMinimum; never week 1 when it is not judged); 0 if
// none. Exactly the minimum is enough.
func (e Elimination) firstEliminatedWeek(distances []int, judged, firstWeekMinimum int) int {
	if judged >= 1 && distances[1] < firstWeekMinimum {
		return 1
	}
	for n := 2; n <= judged; n++ {
		if isEliminated(distances[n-1], distances[n], e.StepMeters) {
			return n
		}
	}
	return 0
}

// progress is the live situation of a participant eliminated in
// eliminatedWeek (0 if not) while week, ending at weekEnd, is running (0 if
// none).
func (e Elimination) progress(distances []int, firstWeekMinimum, eliminatedWeek, week int, weekEnd, now time.Time) *Progress {
	switch {
	case eliminatedWeek > 0:
		return &Progress{Status: StatusEliminated, EliminatedWeek: eliminatedWeek}
	case week == 0:
		return &Progress{}
	case week == 1 && firstWeekMinimum == 0:
		return &Progress{DistanceMeters: distances[1], WeekEndsAt: weekEnd}
	}
	minimum := e.weekMinimum(distances, week, firstWeekMinimum)
	p := &Progress{MinimumMeters: &minimum, DistanceMeters: distances[week], WeekEndsAt: weekEnd}
	switch {
	case p.DistanceMeters >= minimum:
		p.Status = StatusReached
	case weekEnd.Sub(now) <= e.AtRisk:
		p.Status = StatusAtRisk
	default:
		p.Status = StatusInProgress
	}
	return p
}

// minimumMeters is the rule of the minimum, the only place it lives: the
// minimum of a week is the distance really covered the week before plus
// the step, so covering more than the minimum raises the next one.
func minimumMeters(previous, step int) int {
	return previous + step
}

// isEliminated reports whether current misses the minimum. Exactly the
// minimum is enough.
func isEliminated(previous, current, step int) bool {
	return current < minimumMeters(previous, step)
}
