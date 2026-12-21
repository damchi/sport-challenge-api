package scoring

import (
	"cmp"
	"maps"
	"slices"
	"time"
)

// Elimination is category 3, elimination in the reference sport: the
// distance covered in a week must be at least the distance of the week
// before plus the step. A first miss gives a double-or-nothing week (judge);
// otherwise the participant is eliminated from this category, for good.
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
// joined later is not judged in week 1, nor in any week before the one they
// joined in, and nobody is judged in week 1 when FirstWeekMinMeters is 0 (a
// challenge started before SC-API-447).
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
// cumulative distance; then the participants in a double-or-nothing week, by
// how far they are towards their double, then cumulative distance; then the
// eliminated, the last one eliminated first, then by cumulative distance up
// to their elimination.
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
	// scores ranks the survivors only with ProgressRanking (else the value
	// alone ranks them), and the participants in a double-or-nothing week by
	// how far they are towards their double: scoreTowardsDouble replaces
	// their score, not the progress they are shown.
	scores := make(map[string]int, len(participants))
	// Tiers, highest first: the survivors, the participants in a
	// double-or-nothing week, then the eliminated by week.
	survivorTier, sursisTier := weeks+2, weeks+1
	tiers := make(map[string]int, len(participants))
	towards := make(map[string]fraction, len(participants))
	for _, participant := range participants {
		user, distances := participant.UserID, weekly[participant.UserID]
		judgement := e.judge(distances, judged, e.firstWeekMinimum(w, participant), e.arrivalWeek(w, participant))
		last, tier := weeks, survivorTier
		switch {
		case judgement.eliminatedWeek > 0:
			last, tier = judgement.eliminatedWeek, judgement.eliminatedWeek
		case judgement.inSursis(judged):
			tier = sursisTier
			double := judgement.doubleWeek
			towards[user] = fraction{distances[double], judgement.minimums[double]}
		}
		progress[user] = e.progress(distances, judgement, week, weekEnd, w.Now)
		progress[user].DoubleOrNothing = tier == sursisTier
		for _, d := range distances[1 : last+1] {
			values[user] += d
		}
		if e.ProgressRanking && judgement.eliminatedWeek == 0 {
			score := progressScore(distances, judgement, baseWeek(w, participant), lastCounted)
			scores[user] = score
			if lastCounted > 0 {
				progress[user].ProgressMeters = &score
			}
		}
		tiers[user] = tier
	}
	scoreTowardsDouble(towards, scores)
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
// the sum, over each week after base, of its distance minus its reference
// (path.reference), without the missed week and the double-or-nothing week
// of path. A week under its reference counts 0, never less (README §2.3,
// decisions of 2026-12-14, SC-API-728, and 2026-12-20, SC-API-777): the
// week that starts takes nothing away.
func progressScore(distances []int, path judgement, base, last int) int {
	score := 0
	for week := base + 1; week <= last; week++ {
		if !path.aroundDouble(week) {
			score += max(0, distances[week]-path.reference(distances, week))
		}
	}
	return score
}

// fraction is how far a participant is towards their double: the distance
// of the double-or-nothing week over its minimum.
type fraction struct {
	distance, minimum int
}

// compareFractions orders two fractions exactly, by cross products: their
// minimums are above 0, a week judged at 0 never being missed.
func compareFractions(first, second fraction) int {
	return cmp.Compare(first.distance*second.minimum, second.distance*first.minimum)
}

// scoreTowardsDouble gives each participant in a double-or-nothing week a
// score in scores that ranks them by how far they are towards their double,
// equal fractions sharing a score.
func scoreTowardsDouble(towards map[string]fraction, scores map[string]int) {
	users := slices.Sorted(maps.Keys(towards))
	slices.SortStableFunc(users, func(first, second string) int {
		return compareFractions(towards[first], towards[second])
	})
	score := 0
	for index, user := range users {
		if index == 0 || compareFractions(towards[users[index-1]], towards[user]) != 0 {
			score++
		}
		scores[user] = score
	}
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
	locks := judgedLocks(w, judged)
	var out []Eliminated
	for _, p := range participants {
		upTo := judged
		if p.Abandoned {
			upTo = lockedWhenLeft(locks, p.AbandonedAt, judged)
		}
		distances := weekly[p.UserID]
		judgement := e.judge(distances, upTo, e.firstWeekMinimum(w, p), e.arrivalWeek(w, p))
		if n := judgement.eliminatedWeek; n > 0 {
			out = append(out, Eliminated{
				UserID: p.UserID, Week: n, DistanceMeters: distances[n], MinimumMeters: judgement.minimums[n],
			})
		}
	}
	slices.SortFunc(out, func(a, b Eliminated) int {
		return cmp.Or(cmp.Compare(a.Week, b.Week), cmp.Compare(a.UserID, b.UserID))
	})
	return out
}

// judgedLocks is the lock of each of the judged weeks, locks[n] for week n
// (index 0 unused): computed once, not once per participant who left.
func judgedLocks(w Window, judged int) []time.Time {
	locks := make([]time.Time, judged+1)
	for n := 1; n <= judged; n++ {
		locks[n] = w.WeekLocksAt(n)
	}
	return locks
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

// late reports whether participant joined after the start of the challenge
// and after its creation: one who joined at the creation at the latest is
// there at the start, even in a challenge started before it.
func (e Elimination) late(w Window, participant Participant) bool {
	return participant.JoinedAt.After(w.Start) && participant.JoinedAt.After(e.ChallengeCreatedAt)
}

// firstWeekMinimum is the minimum of week 1 for participant:
// FirstWeekMinMeters when they were there at the start, 0 (not judged in
// week 1) for a late one.
func (e Elimination) firstWeekMinimum(w Window, participant Participant) int {
	if e.late(w, participant) {
		return 0
	}
	return e.FirstWeekMinMeters
}

// arrivalWeek is the week participant is judged from: the one they joined in
// for a late one, week 1 otherwise.
func (e Elimination) arrivalWeek(w Window, participant Participant) int {
	if e.late(w, participant) {
		return baseWeek(w, participant)
	}
	return 1
}

// judgement is the elimination path of a participant through the weeks:
// the minimum of each week (minimums[n] for week n, index 0 unused; 0 in a
// week not judged, and after the elimination), the double-or-nothing week
// (0 if none) and the week of the elimination (0 if none).
type judgement struct {
	minimums       []int
	doubleWeek     int
	eliminatedWeek int
}

// judge walks the weeks of a participant (README §2.3). The weeks before
// arrivalWeek are not judged. The minimum of week 1 is
// firstWeekMinimum, then the distance of the week before plus the step
// (minimumMeters). Only the first judged weeks are judged (exactly the
// minimum is enough): a first miss in week s, not the last one, gives the
// double-or-nothing week s+1, at twice the missed minimum; reached, the
// minimum of week s+2 is the missed one plus the step, whatever was run. A
// double missed, a second miss, a miss in the last week or a miss without
// having ever run (0 cumulative meters up to that week) eliminates. A week
// not judged yet keeps the rule of the minimum: its distance plus the step
// makes the minimum of the next one, provisional.
func (e Elimination) judge(distances []int, judged, firstWeekMinimum, arrivalWeek int) judgement {
	weeks := len(distances) - 1
	out := judgement{minimums: make([]int, weeks+1)}
	ran := 0
	for week := 1; week <= weeks; week++ {
		ran += distances[week]
		switch {
		case week < arrivalWeek:
			// Not judged: a minimum of 0 is never missed.
		case week == 1:
			out.minimums[week] = firstWeekMinimum
		case week == out.doubleWeek:
			out.minimums[week] = 2 * out.minimums[week-1]
		case out.doubleWeek > 0 && week == out.doubleWeek+1:
			out.minimums[week] = minimumMeters(out.minimums[week-2], e.StepMeters)
		default:
			out.minimums[week] = minimumMeters(distances[week-1], e.StepMeters)
		}
		if week > judged || distances[week] >= out.minimums[week] {
			continue
		}
		if out.doubleWeek == 0 && week < weeks && ran > 0 {
			out.doubleWeek = week + 1
			continue
		}
		out.eliminatedWeek = week
		break
	}
	return out
}

// inSursis reports whether, judged weeks locked, the participant is in their
// double-or-nothing week: from the lock of the missed week to its own lock.
func (path judgement) inSursis(judged int) bool {
	return path.doubleWeek > judged
}

// aroundDouble reports whether week is the missed week or the
// double-or-nothing week of path: neither counts in the progress (README
// §2.3).
func (path judgement) aroundDouble(week int) bool {
	return path.doubleWeek > 0 && (week == path.doubleWeek-1 || week == path.doubleWeek)
}

// reference is the distance the progress of week counts from: the distance
// of the week before, or, for the week after a double-or-nothing week, the
// minimum missed the week before the double, on which its own minimum
// builds (missed + step) (README §2.3, decision of 2026-12-20, SC-API-777).
func (path judgement) reference(distances []int, week int) int {
	if path.doubleWeek > 0 && week == path.doubleWeek+1 {
		return path.minimums[path.doubleWeek-1]
	}
	return distances[week-1]
}

// progress is the live situation of a participant on their path while
// week, ending at weekEnd, is running (0 if none).
func (e Elimination) progress(distances []int, path judgement, week int, weekEnd, now time.Time) *Progress {
	switch {
	case path.eliminatedWeek > 0:
		return &Progress{Status: StatusEliminated, EliminatedWeek: path.eliminatedWeek}
	case week == 0:
		return &Progress{}
	case path.minimums[week] == 0:
		return &Progress{DistanceMeters: distances[week], WeekEndsAt: weekEnd}
	}
	minimum := path.minimums[week]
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
// the step, so covering more than the minimum raises the next one. After a
// double reached, previous is the missed minimum.
func minimumMeters(previous, step int) int {
	return previous + step
}
