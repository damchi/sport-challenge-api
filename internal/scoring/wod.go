package scoring

import (
	"cmp"
	"slices"
	"time"
)

// Score types of a part of a WOD.
const (
	ScoreTime           = "time"
	ScoreRoundsReps     = "rounds_reps"
	ScoreReps           = "reps"
	ScoreCalories       = "calories"
	ScoreLoad           = "load"
	ScoreHeightDistance = "height_distance"
)

// GramsPerPound converts a load in lbs, kept in grams (README §2.5).
const GramsPerPound = 453.59237

// Divisions of a participant of a CrossFit challenge.
const (
	DivisionMen   = "men"
	DivisionWomen = "women"
)

// PartScore is the score of a participant on a part of a WOD, every value
// strictly positive where the score type sets it. Division is that of the
// participation, empty without one.
type PartScore struct {
	UserID   string
	Division string
	Rx       bool
	// TimeSeconds is 0 for a part for time stopped at the cap.
	TimeSeconds int
	Rounds      int
	// Reps of a part for reps or rounds and reps, or done at the cap.
	Reps int
	// Value is the calories, the load in grams or the height/distance in cm.
	Value int
}

// PartLine is the line of a participant in a ranking of a part.
type PartLine struct {
	UserID       string
	Rank, Points int
}

// PartRankings are the three rankings of a part, each with its own points:
// the men, the women, and the scratch, where everyone is.
type PartRankings struct {
	Men, Women, Scratch []PartLine
}

// RankWOD ranks the results of a typed WOD by the way it counts, counting
// (ScoreTime, ScoreRoundsReps or ScoreReps, README §2.3, Q-C), in the men,
// the women and the scratch rankings, and gives the points of the top 10, 25
// to 1 (Q-F). Rx always comes before Scaled; then for time the fastest
// first, and those who did not finish a For Time within its cap
// (TimeSeconds 0) behind all who finished, by the most reps (Q-D); for
// rounds and reps the most rounds, then the most reps; for reps the most
// reps. Equal results share the rank and the points (1, 1, 3), at the edge
// of the top too. A participant without a result is neither ranked nor
// scores; without a division, they are in the scratch only (Q16). Until the
// points come from the WOD results (SC-API-492), Breakdown and Part still
// call it once per part, counting being the score type of the part; until
// the scores by part go (SC-API-494), calories, load or height/distance rank
// the highest value first.
func RankWOD(counting string, results []PartScore) PartRankings {
	divisions := make(map[string][]PartScore)
	for _, result := range results {
		divisions[result.Division] = append(divisions[result.Division], result)
	}
	return PartRankings{
		Men:     rankPart(counting, divisions[DivisionMen]),
		Women:   rankPart(counting, divisions[DivisionWomen]),
		Scratch: rankPart(counting, results),
	}
}

// partKey orders scores, the higher the better, field by field.
type partKey [3]int

func keyOf(scoreType string, s PartScore) partKey {
	rx := 0
	if s.Rx {
		rx = 1
	}
	switch scoreType {
	case ScoreTime:
		if s.TimeSeconds > 0 {
			return partKey{rx, 1, -s.TimeSeconds}
		}
		return partKey{rx, 0, s.Reps}
	case ScoreRoundsReps:
		return partKey{rx, s.Rounds, s.Reps}
	case ScoreReps:
		return partKey{rx, s.Reps}
	}
	return partKey{rx, s.Value}
}

func rankPart(scoreType string, scores []PartScore) []PartLine {
	type keyed struct {
		key    partKey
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
	lines := make([]PartLine, len(ks))
	for i, k := range ks {
		lines[i] = PartLine{UserID: k.userID, Rank: i + 1}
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

// WOD is the WOD category of a CrossFit challenge: the points of the parts
// of its workouts, summed by week and at the general, in three rankings.
type WOD struct {
	Workouts []Workout // sorted by Day
}

// Workout is a WOD published in the challenge: its day, as its first
// instant, and its parts with the scores that count, those of users who are
// not participants ignored; a typed WOD, its results, at most one per user,
// and the way they count (Counting, as in RankWOD).
type Workout struct {
	ID       string
	Day      time.Time
	Parts    []WODPart
	Counting string
	Results  []PartScore
}

// WODPart is a part of a workout and its scores, at most one per user.
type WODPart struct {
	ID        string
	ScoreType string
	Scores    []PartScore
}

// WODWeek is what a participant scored in a week in a ranking: the line of
// each part of the workouts of the week, in order, and their sum.
type WODWeek struct {
	Week   int
	Points int
	Parts  []WODPartPoints
}

// WODPartPoints is the line of a participant in a part: their rank and the
// points it gives, and their score; nil without a score, which has no rank.
// Score is shared by the lines of the participant in their rankings: read
// only.
type WODPartPoints struct {
	PartID       string
	Rank, Points int
	Score        *PartScore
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
// scratch; without a division, in the scratch only. A part counts in the
// week of the day of its workout, nowhere outside the window. As in Points,
// a participant is in every week while active and, once abandoned, only in
// those locked by the time they left; each week ranks its parts among them.
func (c WOD) Breakdown(w Window, participants []Participant) map[string]map[string][]WODWeek {
	started := startedWeeks(w)
	parts := make([][]WODPart, started+1)
	for _, wo := range c.Workouts {
		if n := w.WeekOf(wo.Day); n > 0 && n <= started {
			parts[n] = append(parts[n], wo.Parts...)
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
					lines := make([]WODPartPoints, len(parts[n]))
					for j, part := range parts[n] {
						lines[j].PartID = part.ID
					}
					out[r][p.UserID] = append(out[r][p.UserID], WODWeek{Week: n, Parts: lines})
				}
			}
		}
		for j, part := range parts[n] {
			scores := counted(part.Scores, division)
			index := make(map[string]int, len(scores))
			for i, s := range scores {
				index[s.UserID] = i
			}
			pr := RankWOD(part.ScoreType, scores)
			for k, lines := range [...][]PartLine{pr.Men, pr.Women, pr.Scratch} {
				for _, l := range lines {
					weeks := out[rankings[k]][l.UserID] // week n is the last, appended above
					wk := &weeks[len(weeks)-1]
					wk.Parts[j] = WODPartPoints{PartID: part.ID, Rank: l.Rank, Points: l.Points, Score: &scores[index[l.UserID]]}
					wk.Points += l.Points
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

// Part ranks part partID of workout wodID as Breakdown does in the week of
// the workout: among the participants ranked in it, each in their division
// and in the scratch, with the score of each user ranked. It reports false
// for a part not in that workout, and for a workout outside the window or in
// a week not started at Now, which ranks nobody yet.
func (c WOD) Part(w Window, participants []Participant, wodID, partID string) (PartRankings, map[string]PartScore, bool) {
	part, week, ok := c.startedPart(w, wodID, partID)
	if !ok {
		return PartRankings{}, nil, false
	}
	rankings, byUser := rankInWeek(w, week, participants, part.ScoreType, part.Scores)
	return rankings, byUser, true
}

// RankWorkout ranks the results of typed WOD wodID by RankWOD among the
// participants ranked in its week, each in their division and in the
// scratch, with the result of each user ranked (README §2.3, Q-J). It
// reports false for an unknown WOD, and for a WOD outside the window or in a
// week not started at Now, which ranks nobody yet.
func (c WOD) RankWorkout(w Window, participants []Participant, wodID string) (PartRankings, map[string]PartScore, bool) {
	workout, week, ok := c.startedWorkout(w, wodID)
	if !ok {
		return PartRankings{}, nil, false
	}
	rankings, byUser := rankInWeek(w, week, participants, workout.Counting, workout.Results)
	return rankings, byUser, true
}

// rankInWeek ranks by RankWOD the results of the participants ranked in
// week, each with their division, and gives them by user.
func rankInWeek(w Window, week int, participants []Participant, counting string, results []PartScore) (PartRankings, map[string]PartScore) {
	division := make(map[string]string, len(participants))
	for _, i := range rankedIn(w, week, participants, nil) {
		division[participants[i].UserID] = participants[i].Division
	}
	scores := counted(results, division)
	byUser := make(map[string]PartScore, len(scores))
	for _, s := range scores {
		byUser[s.UserID] = s
	}
	return RankWOD(counting, scores), byUser
}

// Unscored gives, by ranking (DivisionMen, DivisionWomen, RankingScratch),
// the participants who have not left and have no score in part partID of
// workout wodID, in participants order: each in their division and in the
// scratch, in the scratch alone without a division (README §2.3). Nobody
// once the week of the workout is locked, when no score can be entered any
// more, nor for a part Part does not find. A ranking with nobody has no key.
func (c WOD) Unscored(w Window, participants []Participant, wodID, partID string) map[string][]string {
	part, week, ok := c.startedPart(w, wodID, partID)
	if !ok {
		return nil
	}
	return unscored(w, week, participants, part.Scores)
}

// UnscoredWorkout gives, as Unscored does for a part, the participants who
// have not left and have no result in typed WOD wodID: nobody once its week
// is locked, nor for a WOD RankWorkout does not find.
func (c WOD) UnscoredWorkout(w Window, participants []Participant, wodID string) map[string][]string {
	workout, week, ok := c.startedWorkout(w, wodID)
	if !ok {
		return nil
	}
	return unscored(w, week, participants, workout.Results)
}

// unscored gives, by ranking, the participants who have not left and have
// no score in scores, until week n locks; nil from its lock.
func unscored(w Window, n int, participants []Participant, scores []PartScore) map[string][]string {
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

// startedPart finds part partID of workout wodID and the week of the
// workout; false for a part not in that workout, and for a workout outside
// the window or in a week not started at Now.
func (c WOD) startedPart(w Window, wodID, partID string) (WODPart, int, bool) {
	workout, week, ok := c.startedWorkout(w, wodID)
	if ok {
		for _, part := range workout.Parts {
			if part.ID == partID {
				return part, week, true
			}
		}
	}
	return WODPart{}, 0, false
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
func counted(results []PartScore, division map[string]string) []PartScore {
	scores := make([]PartScore, 0, len(results))
	for _, s := range results {
		if d, ok := division[s.UserID]; ok {
			s.Division = d
			scores = append(scores, s)
		}
	}
	return scores
}
