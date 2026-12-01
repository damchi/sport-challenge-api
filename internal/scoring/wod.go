package scoring

import (
	"cmp"
	"slices"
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

// RankWODPart ranks the scores of a part of type scoreType and gives the
// points of the top 10, equal scores sharing the rank and the points (1, 1,
// 3), at the edge of the top too. Rx always comes before Scaled. For time, the
// shortest first, then those stopped at the cap by reps; rounds and reps,
// the most rounds then the most reps; the other types, the highest value.
// A participant without a score is neither ranked nor scores.
func RankWODPart(scoreType string, scores []PartScore) PartRankings {
	divisions := make(map[string][]PartScore)
	for _, s := range scores {
		divisions[s.Division] = append(divisions[s.Division], s)
	}
	return PartRankings{
		Men:     rankPart(scoreType, divisions[DivisionMen]),
		Women:   rankPart(scoreType, divisions[DivisionWomen]),
		Scratch: rankPart(scoreType, scores),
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
