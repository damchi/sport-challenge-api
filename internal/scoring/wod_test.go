package scoring

import (
	"fmt"
	"strings"
	"testing"
)

// partLines writes lines as "user:rank:points", space separated.
func partLines(lines []PartLine) string {
	s := make([]string, len(lines))
	for i, l := range lines {
		s[i] = fmt.Sprintf("%s:%d:%d", l.UserID, l.Rank, l.Points)
	}
	return strings.Join(s, " ")
}

func TestRankWODPart(t *testing.T) {
	rx := func(s PartScore) PartScore { s.Rx = true; return s }
	tests := []struct {
		name, scoreType string
		scores          []PartScore
		want            string
	}{
		{"for time, the shortest first", ScoreTime, []PartScore{{UserID: "a", TimeSeconds: 600}, {UserID: "b", TimeSeconds: 540}}, "b:1:25 a:2:18"},
		{"stopped at the cap, behind all who finished, by reps", ScoreTime, []PartScore{{UserID: "a", Reps: 80}, {UserID: "b", TimeSeconds: 900}, {UserID: "c", Reps: 95}, {UserID: "d", TimeSeconds: 700}, {UserID: "e", Reps: 80}}, "d:1:25 b:2:18 c:3:15 a:4:12 e:4:12"},
		{"an Rx second at time is ahead of the fastest Scaled", ScoreTime, []PartScore{{UserID: "a", TimeSeconds: 300}, rx(PartScore{UserID: "b", TimeSeconds: 500}), rx(PartScore{UserID: "c", TimeSeconds: 400})}, "c:1:25 b:2:18 a:3:15"},
		{"an Rx stopped at the cap is behind an Rx and ahead of a Scaled who finished", ScoreTime, []PartScore{{UserID: "a", TimeSeconds: 300}, rx(PartScore{UserID: "b", Reps: 1}), rx(PartScore{UserID: "c", TimeSeconds: 900})}, "c:1:25 b:2:18 a:3:15"},
		{"rounds and reps: the most rounds, then the most reps", ScoreRoundsReps, []PartScore{{UserID: "a", Rounds: 5, Reps: 20}, {UserID: "b", Rounds: 6}, {UserID: "c", Rounds: 5, Reps: 21}, {UserID: "d", Rounds: 5, Reps: 20}}, "b:1:25 c:2:18 a:3:15 d:3:15"},
		{"reps: the most first", ScoreReps, []PartScore{{UserID: "a", Reps: 50}, {UserID: "b", Reps: 60}}, "b:1:25 a:2:18"},
		{"calories: the most first", ScoreCalories, []PartScore{{UserID: "a", Value: 100}, {UserID: "b", Value: 120}}, "b:1:25 a:2:18"},
		{"load: the heaviest first", ScoreLoad, []PartScore{{UserID: "a", Value: 100}, {UserID: "b", Value: 120}}, "b:1:25 a:2:18"},
		{"height/distance: the highest first", ScoreHeightDistance, []PartScore{{UserID: "a", Value: 100}, {UserID: "b", Value: 120}}, "b:1:25 a:2:18"},
		{"equal scores share the rank and the points (1, 1, 3)", ScoreTime, []PartScore{{UserID: "c", TimeSeconds: 400}, {UserID: "b", TimeSeconds: 300}, {UserID: "a", TimeSeconds: 300}}, "a:1:25 b:1:25 c:3:15"},
		{"the same value Rx and Scaled is no tie", ScoreReps, []PartScore{{UserID: "a", Reps: 50}, rx(PartScore{UserID: "b", Reps: 50})}, "b:1:25 a:2:18"},
		{"without a score, nobody is ranked", ScoreReps, nil, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := partLines(RankWODPart(tt.scoreType, tt.scores).Scratch); got != tt.want {
				t.Errorf("Scratch = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestRankWODPartTopTen(t *testing.T) {
	scores := make([]PartScore, 11)
	for i := range scores {
		scores[i] = PartScore{UserID: fmt.Sprintf("u%02d", i+1), Reps: 100 - i}
	}
	top := "u01:1:25 u02:2:18 u03:3:15 u04:4:12 u05:5:10 u06:6:8 u07:7:6 u08:8:4 u09:9:2 u10:10:1"
	if got := partLines(RankWODPart(ScoreReps, scores).Scratch); got != top+" u11:11:0" {
		t.Errorf("eleven participants = %q", got)
	}
	scores[10].Reps = scores[9].Reps
	if got := partLines(RankWODPart(ScoreReps, scores).Scratch); got != top+" u11:10:1" {
		t.Errorf("a tie at the tenth rank = %q, want both tenth with the point", got)
	}
}

func TestRankWODPartDivisions(t *testing.T) {
	got := RankWODPart(ScoreReps, []PartScore{
		{UserID: "m1", Division: DivisionMen, Reps: 90},
		{UserID: "w1", Division: DivisionWomen, Reps: 90},
		{UserID: "n1", Reps: 70},
		{UserID: "m2", Division: DivisionMen, Reps: 60},
	})
	for _, c := range []struct{ ranking, got, want string }{
		{"Men", partLines(got.Men), "m1:1:25 m2:2:18"},
		{"Women", partLines(got.Women), "w1:1:25"},
		{"Scratch, without a division too", partLines(got.Scratch), "m1:1:25 w1:1:25 n1:3:15 m2:4:12"},
	} {
		if c.got != c.want {
			t.Errorf("%s = %q, want %q", c.ranking, c.got, c.want)
		}
	}
}
