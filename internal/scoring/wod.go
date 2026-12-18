package scoring

import (
	"cmp"
	"math"
	"slices"
	"time"
)

// The ways a WOD counts (README §2.3, Q-C, Q-O, Q-AG).
const (
	ScoreTime       = "time"
	ScoreRoundsReps = "rounds_reps"
	ScoreReps       = "reps"
	ScoreMax        = "max"
	ScoreSetTimes   = "set_times"
)

// Divisions of a participant of a CrossFit challenge.
const (
	DivisionMen   = "men"
	DivisionWomen = "women"
)

// WODResult is the result of a participant on a WOD, with the values its
// way of counting sets: rounds and reps may be 0 (README §2.5). Division is
// that of the participation, empty without one.
type WODResult struct {
	UserID   string
	Division string
	Rx       bool
	// TimeSeconds is 0 for a WOD for time not finished (stopped at the cap).
	TimeSeconds int
	Rounds      int
	// Reps of a WOD for reps or rounds and reps, or done at the cap.
	Reps int
	// MaxValue is the load or the height of a max, in steps of 0.5 (Q-O).
	MaxValue float64
	// SetTimes are the times of the sets of a WOD for set times, in order,
	// nil for a set not finished (Q-AG).
	SetTimes []*int
}

// WODLine is the line of a participant in a ranking of a WOD.
type WODLine struct {
	UserID       string
	Rank, Points int
}

// WODRankings are the three rankings of a WOD, each with its own points:
// the men, the women, and the scratch, where everyone is.
type WODRankings struct {
	Men, Women, Scratch []WODLine
}

// RankWOD ranks the results of a typed WOD by the way it counts, counting
// (ScoreTime, ScoreRoundsReps, ScoreReps, ScoreMax or ScoreSetTimes, README
// §2.3, Q-C, Q-O, Q-AG), in the men, the women and the scratch rankings, and
// gives the points of the top 10, 25 to 1 (Q-F). Rx comes before Scaled, but
// in a max, which has no Rx (Q-T); then for time the fastest first, and
// those who did not finish a For Time within its cap (TimeSeconds 0) behind
// all who finished, by the most reps (Q-D); for rounds and reps the most
// rounds, then the most reps; for reps the most reps; for a max the highest
// value; for set times the most sets finished, then the smallest total of
// their times. Equal results share the rank and the points (1, 1, 3), at the
// edge of the top too. A participant without a result is neither ranked nor
// scores; without a division, they are in the scratch only (Q16). Any other
// counting compares Rx only.
func RankWOD(counting string, results []WODResult) WODRankings {
	divisions := make(map[string][]WODResult)
	for _, result := range results {
		divisions[result.Division] = append(divisions[result.Division], result)
	}
	return WODRankings{
		Men:     rankResults(counting, divisions[DivisionMen]),
		Women:   rankResults(counting, divisions[DivisionWomen]),
		Scratch: rankResults(counting, results),
	}
}

// resultKey orders results, the higher the better, field by field.
type resultKey [3]int

func keyOf(scoreType string, s WODResult) resultKey {
	rx := 0
	if s.Rx {
		rx = 1
	}
	switch scoreType {
	case ScoreTime:
		if s.TimeSeconds > 0 {
			return resultKey{rx, 1, -s.TimeSeconds}
		}
		return resultKey{rx, 0, s.Reps}
	case ScoreRoundsReps:
		return resultKey{rx, s.Rounds, s.Reps}
	case ScoreReps:
		return resultKey{rx, s.Reps}
	case ScoreMax:
		// In tenths: the steps of 0.5 compare exactly.
		return resultKey{int(math.Round(s.MaxValue * 10))}
	case ScoreSetTimes:
		finished, total := 0, 0
		for _, setTime := range s.SetTimes {
			if setTime != nil {
				finished++
				total += *setTime
			}
		}
		return resultKey{rx, finished, -total}
	}
	// No other counting is a case of the product (its callers refuse one):
	// nothing but Rx is compared, rather than another way's values.
	return resultKey{rx}
}

func rankResults(scoreType string, scores []WODResult) []WODLine {
	type keyed struct {
		key    resultKey
		userID string
	}
	ks := make([]keyed, len(scores))
	for i, s := range scores {
		ks[i] = keyed{keyOf(scoreType, s), s.UserID}
	}
	slices.SortFunc(ks, func(a, b keyed) int {
		for f := range a.key {
			if c := cmp.Compare(b.key[f], a.key[f]); c != 0 {
				return c
			}
		}
		return cmp.Compare(a.userID, b.userID)
	})
	scale := pointsScale(10)
	lines := make([]WODLine, len(ks))
	for i, k := range ks {
		lines[i] = WODLine{UserID: k.userID, Rank: i + 1}
		if i > 0 && k.key == ks[i-1].key {
			lines[i].Rank = lines[i-1].Rank
		}
		if lines[i].Rank <= len(scale) {
			lines[i].Points = scale[lines[i].Rank-1]
		}
	}
	return lines
}

// RankingScratch is the WOD ranking of all participants, with or without a
// division.
const RankingScratch = "scratch"

// WOD is the WOD category of a CrossFit challenge: the points of its
// workouts, summed by week and at the general, in three rankings.
type WOD struct {
	Workouts []Workout // sorted by Day
}

// Workout is a WOD published in the challenge: its day, as its first
// instant, its results that count, at most one per user, those of users who
// are not participants ignored, and the way they count (Counting, as in
// RankWOD).
type Workout struct {
	ID       string
	Day      time.Time
	Counting string
	Results  []WODResult
}

// WODWeek is what a participant scored in a week in a ranking: the line of
// each workout of the week, by day, and their sum.
type WODWeek struct {
	Week   int
	Points int
	WODs   []WODPoints
}

// WODPoints is the line of a participant in a workout: their rank and the
// points it gives, and their result; nil without a result, which has no
// rank. Result is shared by the lines of the participant in their rankings:
// read only.
type WODPoints struct {
	WODID        string
	Rank, Points int
	Result       *WODResult
}

// Score ranks the participants in each ranking (DivisionMen, DivisionWomen,
// RankingScratch) by the points of the locked weeks; those of the weeks
// started but not locked yet are only Provisional, as in Points. A
// participant is in the ranking of their division and in the scratch;
// without a division, in the scratch only. The points are those of
// Breakdown, summed.
func (c WOD) Score(w Window, participants []Participant) map[string][]Entry {
	locked := w.LockedWeeks()
	breakdown := c.Breakdown(w, participants) // one entry by ranking
	out := make(map[string][]Entry, len(breakdown))
	for r, users := range breakdown {
		members := make([]Participant, 0, len(participants))
		for _, p := range participants {
			if r == RankingScratch || p.Division == r {
				members = append(members, p)
			}
		}
		acquired := make(map[string]int, len(members))
		provisional := make(map[string]int, len(members))
		for user, weeks := range users {
			for _, wk := range weeks {
				if wk.Week <= locked {
					acquired[user] += wk.Points
				} else {
					provisional[user] += wk.Points
				}
			}
		}
		out[r] = rankAcquired(w, members, acquired, provisional)
	}
	return out
}

// Breakdown gives, by ranking (DivisionMen, DivisionWomen, RankingScratch)
// then participant, the points of each week started at Now, in order; Score
// sums them. A participant is in the ranking of their division and in the
// scratch; without a division, in the scratch only. A workout counts in the
// week of its day, nowhere outside the window, and ranks its results by the
// way they count (RankWOD). As in Points, a participant is in every week
// while active and, once abandoned, only in those locked by the time they
// left; each week ranks its workouts among them.
func (c WOD) Breakdown(w Window, participants []Participant) map[string]map[string][]WODWeek {
	started := startedWeeks(w)
	workouts := make([][]Workout, started+1)
	for _, workout := range c.Workouts {
		if n := w.WeekOf(workout.Day); n > 0 && n <= started {
			workouts[n] = append(workouts[n], workout)
		}
	}
	rankings := [...]string{DivisionMen, DivisionWomen, RankingScratch}
	out := map[string]map[string][]WODWeek{DivisionMen: {}, DivisionWomen: {}, RankingScratch: {}}
	ranked := make([]int, 0, len(participants))
	for n := 1; n <= started; n++ {
		ranked = rankedIn(w, n, participants, ranked[:0])
		division := make(map[string]string, len(ranked))
		for _, i := range ranked {
			p := participants[i]
			division[p.UserID] = p.Division
			for _, r := range rankings {
				if r == RankingScratch || r == p.Division {
					lines := make([]WODPoints, len(workouts[n]))
					for index, workout := range workouts[n] {
						lines[index].WODID = workout.ID
					}
					out[r][p.UserID] = append(out[r][p.UserID], WODWeek{Week: n, WODs: lines})
				}
			}
		}
		for position, workout := range workouts[n] {
			results := counted(workout.Results, division)
			resultOf := make(map[string]int, len(results))
			for index, result := range results {
				resultOf[result.UserID] = index
			}
			ranked := RankWOD(workout.Counting, results)
			for ranking, lines := range [...][]WODLine{ranked.Men, ranked.Women, ranked.Scratch} {
				for _, line := range lines {
					weeks := out[rankings[ranking]][line.UserID] // week n is the last, appended above
					wk := &weeks[len(weeks)-1]
					wk.WODs[position] = WODPoints{WODID: workout.ID, Rank: line.Rank, Points: line.Points, Result: &results[resultOf[line.UserID]]}
					wk.Points += line.Points
				}
			}
		}
	}
	return out
}

// Week ranks, in each ranking (DivisionMen, DivisionWomen, RankingScratch),
// the participants ranked in week n by the points of that week, those of
// Breakdown: equal points share the rank (1, 1, 3), 0 included, and a
// participant who left before the week locked is not listed. Whether the
// points are acquired is the lock of the week (Window.LockedWeeks). It
// reports false for a week outside the window or not started at Now.
func (c WOD) Week(w Window, participants []Participant, n int) (map[string][]Entry, bool) {
	if n < 1 || n > startedWeeks(w) {
		return nil, false
	}
	breakdown := c.Breakdown(w, participants)
	out := make(map[string][]Entry, len(breakdown))
	for r, users := range breakdown {
		members := make([]Participant, 0, len(users))
		points := make(map[string]int, len(users))
		for user, weeks := range users {
			if i := slices.IndexFunc(weeks, func(wk WODWeek) bool { return wk.Week == n }); i >= 0 {
				// Ranked in the week, even if they left after its lock.
				members = append(members, Participant{UserID: user})
				points[user] = weeks[i].Points
			}
		}
		out[r] = Rank(members, points)
	}
	return out, true
}

// RankWorkout ranks the results of typed WOD wodID by RankWOD among the
// participants ranked in its week, each in their division and in the
// scratch, with the result of each user ranked (README §2.3, Q-J). It
// reports false for an unknown WOD, and for a WOD outside the window or in a
// week not started at Now, which ranks nobody yet.
func (c WOD) RankWorkout(w Window, participants []Participant, wodID string) (WODRankings, map[string]WODResult, bool) {
	workout, week, ok := c.startedWorkout(w, wodID)
	if !ok {
		return WODRankings{}, nil, false
	}
	rankings, byUser := rankInWeek(w, week, participants, workout.Counting, workout.Results)
	return rankings, byUser, true
}

// rankInWeek ranks by RankWOD the results of the participants ranked in
// week, each with their division, and gives them by user.
func rankInWeek(w Window, week int, participants []Participant, counting string, results []WODResult) (WODRankings, map[string]WODResult) {
	division := make(map[string]string, len(participants))
	for _, i := range rankedIn(w, week, participants, nil) {
		division[participants[i].UserID] = participants[i].Division
	}
	scores := counted(results, division)
	byUser := make(map[string]WODResult, len(scores))
	for _, s := range scores {
		byUser[s.UserID] = s
	}
	return RankWOD(counting, scores), byUser
}

// UnscoredWorkout gives, by ranking (DivisionMen, DivisionWomen,
// RankingScratch), the participants who have not left and have no result in
// typed WOD wodID, in participants order: each in their division and in the
// scratch, in the scratch alone without a division (README §2.3). Nobody
// once its week is locked, when no result can be entered any more, nor for a
// WOD RankWorkout does not find. A ranking with nobody has no key.
func (c WOD) UnscoredWorkout(w Window, participants []Participant, wodID string) map[string][]string {
	workout, week, ok := c.startedWorkout(w, wodID)
	if !ok {
		return nil
	}
	return unscored(w, week, participants, workout.Results)
}

// unscored gives, by ranking, the participants who have not left and have
// no score in scores, until week n locks; nil from its lock.
func unscored(w Window, n int, participants []Participant, scores []WODResult) map[string][]string {
	if !w.Now.Before(w.WeekLocksAt(n)) {
		return nil
	}
	scored := make(map[string]bool, len(scores))
	for _, score := range scores {
		scored[score.UserID] = true
	}
	out := make(map[string][]string, 3)
	for _, participant := range participants {
		if participant.Abandoned || scored[participant.UserID] {
			continue
		}
		out[RankingScratch] = append(out[RankingScratch], participant.UserID)
		if participant.Division != "" {
			out[participant.Division] = append(out[participant.Division], participant.UserID)
		}
	}
	return out
}

// startedWorkout finds workout wodID and its week; false for an unknown
// workout, and for one outside the window or in a week not started at Now.
func (c WOD) startedWorkout(w Window, wodID string) (Workout, int, bool) {
	index := slices.IndexFunc(c.Workouts, func(workout Workout) bool { return workout.ID == wodID })
	if index < 0 {
		return Workout{}, 0, false
	}
	week := w.WeekOf(c.Workouts[index].Day)
	if week <= 0 || week > startedWeeks(w) {
		return Workout{}, 0, false
	}
	return c.Workouts[index], week, true
}

// counted keeps the results whose user is in division (the participants
// ranked in their week), each with their division.
func counted(results []WODResult, division map[string]string) []WODResult {
	scores := make([]WODResult, 0, len(results))
	for _, s := range results {
		if d, ok := division[s.UserID]; ok {
			s.Division = d
			scores = append(scores, s)
		}
	}
	return scores
}
