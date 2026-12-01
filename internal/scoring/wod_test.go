package scoring

import (
	"fmt"
	"strings"
	"testing"
	"time"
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

// wodFixture is a CrossFit challenge of 2 weeks: m1 and m2 men, w1 a woman,
// n1 without a division; two WODs in week 1, one in week 2, and one the day
// before the window, which counts nowhere, as the score of a deleted account.
func wodFixture(t *testing.T) (Window, WOD, func(int) time.Time) {
	w := window(t, "America/Toronto", [3]int{2026, 1, 5}, 2)
	day := func(n int) time.Time { return StartOfDay(2026, 1, 5+n, w.Location) }
	reps := func(user string, n int) PartScore { return PartScore{UserID: user, Reps: n} }
	return w, WOD{Workouts: []Workout{
		{Day: day(-1), Parts: []WODPart{{ID: "p0", ScoreType: ScoreReps, Scores: []PartScore{reps("n1", 99)}}}},
		{Day: day(0), Parts: []WODPart{{ID: "p1", ScoreType: ScoreReps, Scores: []PartScore{reps("m1", 50), reps("m2", 40), reps("w1", 60), reps("n1", 30), reps("gone", 99)}}}},
		{Day: day(6), Parts: []WODPart{
			{ID: "p2", ScoreType: ScoreTime, Scores: []PartScore{{UserID: "m1", TimeSeconds: 300}, {UserID: "w1", TimeSeconds: 200}}},
			{ID: "p3", ScoreType: ScoreLoad, Scores: []PartScore{{UserID: "m2", Value: 100}}},
		}},
		{Day: day(7), Parts: []WODPart{{ID: "p4", ScoreType: ScoreReps, Scores: []PartScore{reps("m2", 80), reps("m1", 70), reps("w1", 90)}}}},
	}}, w.WeekLocksAt
}

func wodParticipants() []Participant {
	return []Participant{{UserID: "m1", Division: DivisionMen}, {UserID: "m2", Division: DivisionMen}, {UserID: "w1", Division: DivisionWomen}, {UserID: "n1"}}
}

// wodEntries writes entries as "user:rank:value", "+provisional" when
// there are provisional points, "user:abandoned" for an abandoned one
// without rank, total nor provisional points.
func wodEntries(entries []Entry) string {
	s := make([]string, len(entries))
	for i, e := range entries {
		switch {
		case e.Abandoned && e.Rank == 0 && e.Value == 0 && e.Provisional == nil:
			s[i] = e.UserID + ":abandoned"
		case e.Provisional != nil:
			s[i] = fmt.Sprintf("%s:%d:%d+%d", e.UserID, e.Rank, e.Value, *e.Provisional)
		default:
			s[i] = fmt.Sprintf("%s:%d:%d", e.UserID, e.Rank, e.Value)
		}
	}
	return strings.Join(s, " ")
}

func TestWODScore(t *testing.T) {
	w, c, lock := wodFixture(t)
	tests := []struct {
		name                string
		now                 time.Time
		abandon             *time.Time
		men, women, scratch string
	}{
		{
			name: "week 2 started, week 1 not locked yet: everything provisional",
			now:  lock(1).Add(-time.Second),
			men:  "m1:1:0+68 m2:1:0+68", women: "w1:1:0+75", scratch: "m1:1:0+51 m2:1:0+58 n1:1:0+12 w1:1:0+75",
		},
		{
			name: "at the lock of week 1: acquired, week 2 provisional",
			now:  lock(1),
			men:  "m1:1:50+18 m2:2:43+25", women: "w1:1:50+25", scratch: "w1:1:50+25 m2:2:40+18 m1:3:36+15 n1:4:12+0",
		},
		{
			name: "every week locked: a tie at the general",
			now:  lock(2),
			men:  "m1:1:68 m2:1:68", women: "w1:1:75", scratch: "w1:1:75 m2:2:58 m1:3:51 n1:4:12",
		},
		{
			name:    "abandoned in week 2, still provisional: no provisional points",
			now:     lock(1).Add(2 * time.Hour),
			abandon: at(lock(1).Add(time.Hour)),
			men:     "m1:1:50+25 m2:abandoned", women: "w1:1:50+25", scratch: "w1:1:50+25 m1:2:36+18 n1:3:12+0 m2:abandoned",
		},
		{
			name:    "abandoned after the lock of week 1: kept in week 1, out of week 2",
			now:     lock(2),
			abandon: at(lock(1).Add(time.Hour)),
			men:     "m1:1:75 m2:abandoned", women: "w1:1:75", scratch: "w1:1:75 m1:2:54 n1:3:12 m2:abandoned",
		},
		{
			name: "before the window: no week started, no points, a tie at the scratch",
			now:  w.Start.Add(-time.Second),
			men:  "m1:1:0 m2:1:0", women: "w1:1:0", scratch: "m1:1:0 m2:1:0 n1:1:0 w1:1:0",
		},
		{
			name: "after the end, before the lock of the last week: week 2 still provisional",
			now:  w.End.Add(time.Second),
			men:  "m1:1:50+18 m2:2:43+25", women: "w1:1:50+25", scratch: "w1:1:50+25 m2:2:40+18 m1:3:36+15 n1:4:12+0",
		},
		{
			name:    "abandoned before the lock of week 1: no points at all",
			now:     lock(1),
			abandon: at(lock(1).Add(-time.Hour)),
			men:     "m1:1:50+25 m2:abandoned", women: "w1:1:50+25", scratch: "w1:1:50+25 m1:2:36+18 n1:3:15+0 m2:abandoned",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w.Now = tt.now
			participants := wodParticipants()
			if tt.abandon != nil {
				participants[1].Abandoned, participants[1].AbandonedAt = true, tt.abandon
			}
			got := c.Score(w, participants)
			for _, r := range []struct{ name, got, want string }{
				{"men", wodEntries(got[DivisionMen]), tt.men},
				{"women", wodEntries(got[DivisionWomen]), tt.women},
				{"scratch", wodEntries(got[RankingScratch]), tt.scratch},
			} {
				if r.got != r.want {
					t.Errorf("%s = %q, want %q", r.name, r.got, r.want)
				}
			}
		})
	}
}

// wodWeeks writes weeks as "week:points[part:rank:points ...]", "part:-"
// for a part without a score.
func wodWeeks(weeks []WODWeek) string {
	s := make([]string, len(weeks))
	for i, wk := range weeks {
		parts := make([]string, len(wk.Parts))
		for j, p := range wk.Parts {
			parts[j] = p.PartID + ":-"
			if p.Score != nil {
				parts[j] = fmt.Sprintf("%s:%d:%d", p.PartID, p.Rank, p.Points)
			}
		}
		s[i] = fmt.Sprintf("%d:%d[%s]", wk.Week, wk.Points, strings.Join(parts, " "))
	}
	return strings.Join(s, " ")
}

func TestWODBreakdown(t *testing.T) {
	w, c, lock := wodFixture(t)
	w.Now = lock(2)
	got := c.Breakdown(w, wodParticipants())
	// m2 leaves an hour after the lock of week 1: kept in week 1, out of
	// week 2, whose part ranks without them.
	left := wodParticipants()
	left[1].Abandoned, left[1].AbandonedAt = true, at(lock(1).Add(time.Hour))
	gone := c.Breakdown(w, left)
	for _, b := range []struct{ name, got, want string }{
		{"m1 men", wodWeeks(got[DivisionMen]["m1"]), "1:50[p1:1:25 p2:1:25 p3:-] 2:18[p4:2:18]"},
		{"m1 scratch", wodWeeks(got[RankingScratch]["m1"]), "1:36[p1:2:18 p2:2:18 p3:-] 2:15[p4:3:15]"},
		{"m2 men", wodWeeks(got[DivisionMen]["m2"]), "1:43[p1:2:18 p2:- p3:1:25] 2:25[p4:1:25]"},
		{"w1 women", wodWeeks(got[DivisionWomen]["w1"]), "1:50[p1:1:25 p2:1:25 p3:-] 2:25[p4:1:25]"},
		{"n1 scratch", wodWeeks(got[RankingScratch]["n1"]), "1:12[p1:4:12 p2:- p3:-] 2:0[p4:-]"},
		{"n1 in no division", fmt.Sprint(len(got[DivisionMen]["n1"]) + len(got[DivisionWomen]["n1"])), "0"},
		{"m2 men, abandoned", wodWeeks(gone[DivisionMen]["m2"]), "1:43[p1:2:18 p2:- p3:1:25]"},
		{"m1 men, m2 abandoned", wodWeeks(gone[DivisionMen]["m1"]), "1:50[p1:1:25 p2:1:25 p3:-] 2:25[p4:1:25]"},
		{"m1 scratch, m2 abandoned", wodWeeks(gone[RankingScratch]["m1"]), "1:36[p1:2:18 p2:2:18 p3:-] 2:18[p4:2:18]"},
	} {
		if b.got != b.want {
			t.Errorf("%s = %q, want %q", b.name, b.got, b.want)
		}
	}
	if s := got[RankingScratch]["m1"][0].Parts[0].Score; s == nil || s.Reps != 50 {
		t.Errorf("m1 score of p1 = %+v, want its 50 reps", s)
	}
}

func TestWODBreakdownBounds(t *testing.T) {
	w, c, lock := wodFixture(t)
	w.Now = StartOfDay(2026, 1, 6, w.Location) // week 2 not started: its part counts nowhere
	if got := wodWeeks(c.Breakdown(w, wodParticipants())[DivisionMen]["m1"]); got != "1:50[p1:1:25 p2:1:25 p3:-]" {
		t.Errorf("before week 2, m1 = %q", got)
	}
	w.Now = lock(2)
	for _, a := range []struct {
		name, want string
		at         time.Time
	}{
		{"abandoned at the lock: kept in the week", "1:43[p1:2:18 p2:- p3:1:25]", lock(1)},
		{"abandoned just before the lock: out, score ignored", "", lock(1).Add(-time.Nanosecond)},
	} {
		ps := wodParticipants()
		ps[1].Abandoned, ps[1].AbandonedAt = true, at(a.at)
		if got := wodWeeks(c.Breakdown(w, ps)[DivisionMen]["m2"]); got != a.want {
			t.Errorf("%s: m2 = %q, want %q", a.name, got, a.want)
		}
	}
}
