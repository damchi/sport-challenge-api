package scoring

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// wodLines writes lines as "user:rank:points", space separated.
func wodLines(lines []WODLine) string {
	s := make([]string, len(lines))
	for i, l := range lines {
		s[i] = fmt.Sprintf("%s:%d:%d", l.UserID, l.Rank, l.Points)
	}
	return strings.Join(s, " ")
}

func TestRankWOD(t *testing.T) {
	rx := func(result WODResult) WODResult { result.Rx = true; return result }
	// sets gives the times of the sets of user, 0 for a set not finished.
	sets := func(user string, times ...int) WODResult {
		result := WODResult{UserID: user, SetTimes: make([]*int, len(times))}
		for index := range times {
			if times[index] > 0 {
				result.SetTimes[index] = &times[index]
			}
		}
		return result
	}
	tests := []struct {
		name, counting string
		results        []WODResult
		want           string
	}{
		{"time: the fastest first", ScoreTime, []WODResult{{UserID: "a", TimeSeconds: 600}, {UserID: "b", TimeSeconds: 540}, {UserID: "c", TimeSeconds: 720}}, "b:1:25 a:2:18 c:3:15"},
		{"time: a tie shares the rank and the points (1, 1, 3)", ScoreTime, []WODResult{{UserID: "c", TimeSeconds: 400}, {UserID: "b", TimeSeconds: 300}, {UserID: "a", TimeSeconds: 300}}, "a:1:25 b:1:25 c:3:15"},
		{"time: not finished at the cap, behind all who finished, by the most reps", ScoreTime, []WODResult{{UserID: "a", Reps: 80}, {UserID: "b", TimeSeconds: 1200}, {UserID: "c", Reps: 95}, {UserID: "d", TimeSeconds: 700}, {UserID: "e", Reps: 80}}, "d:1:25 b:2:18 c:3:15 a:4:12 e:4:12"},
		{"time: not finished with 0 reps is still ranked, last", ScoreTime, []WODResult{{UserID: "a"}, {UserID: "b", Reps: 1}}, "b:1:25 a:2:18"},
		{"time: an Rx slower is ahead of a Scaled faster", ScoreTime, []WODResult{{UserID: "a", TimeSeconds: 300}, rx(WODResult{UserID: "b", TimeSeconds: 500})}, "b:1:25 a:2:18"},
		{"time: an Rx not finished is ahead of a Scaled who finished", ScoreTime, []WODResult{{UserID: "a", TimeSeconds: 300}, rx(WODResult{UserID: "b", Reps: 1})}, "b:1:25 a:2:18"},
		{"rounds and reps: 6 rounds ahead of 5 + 25", ScoreRoundsReps, []WODResult{{UserID: "a", Rounds: 5, Reps: 25}, {UserID: "b", Rounds: 6}}, "b:1:25 a:2:18"},
		{"rounds and reps: the most rounds, then the most reps, a tie (1, 1, 3)", ScoreRoundsReps, []WODResult{{UserID: "a", Rounds: 5, Reps: 20}, {UserID: "b", Rounds: 5, Reps: 21}, {UserID: "c", Rounds: 5, Reps: 20}, {UserID: "d", Rounds: 4, Reps: 99}}, "b:1:25 a:2:18 c:2:18 d:4:12"},
		{"rounds and reps: an Rx with fewer rounds is ahead of a Scaled", ScoreRoundsReps, []WODResult{{UserID: "a", Rounds: 9}, rx(WODResult{UserID: "b", Rounds: 3})}, "b:1:25 a:2:18"},
		{"reps: the most first, a tie (1, 1, 3)", ScoreReps, []WODResult{{UserID: "a", Reps: 50}, {UserID: "b", Reps: 60}, {UserID: "c", Reps: 60}}, "b:1:25 c:1:25 a:3:15"},
		{"reps: an Rx with fewer reps is ahead of a Scaled", ScoreReps, []WODResult{{UserID: "a", Reps: 90}, rx(WODResult{UserID: "b", Reps: 40})}, "b:1:25 a:2:18"},
		{"reps: the same reps Rx and Scaled is no tie", ScoreReps, []WODResult{{UserID: "a", Reps: 50}, rx(WODResult{UserID: "b", Reps: 50})}, "b:1:25 a:2:18"},
		{"time: Rx unfinished by reps, behind Rx finished, ahead of Scaled finished", ScoreTime, []WODResult{{UserID: "a", TimeSeconds: 100}, rx(WODResult{UserID: "b", Reps: 70}), rx(WODResult{UserID: "c", TimeSeconds: 900}), rx(WODResult{UserID: "d", Reps: 80})}, "c:1:25 d:2:18 b:3:15 a:4:12"},
		{"Rx tie: the next rank is 3, the first Scaled", ScoreReps, []WODResult{rx(WODResult{UserID: "a", Reps: 10}), rx(WODResult{UserID: "b", Reps: 10}), {UserID: "c", Reps: 99}}, "a:1:25 b:1:25 c:3:15"},
		{"rounds and reps: zero rounds ranked by reps", ScoreRoundsReps, []WODResult{{UserID: "a", Reps: 5}, {UserID: "b", Reps: 9}}, "b:1:25 a:2:18"},
		{"rounds and reps: 0 rounds and 0 reps is still ranked, last", ScoreRoundsReps, []WODResult{{UserID: "a"}, {UserID: "b", Reps: 1}}, "b:1:25 a:2:18"},
		{"reps: 0 reps is still ranked, last", ScoreReps, []WODResult{{UserID: "a"}, {UserID: "b", Reps: 1}}, "b:1:25 a:2:18"},
		{"max: the highest value first, a tie (1, 1, 3)", ScoreMax, []WODResult{{UserID: "a", MaxValue: 100}, {UserID: "b", MaxValue: 102.5}, {UserID: "c", MaxValue: 102.5}, {UserID: "d", MaxValue: 0.5}}, "b:1:25 c:1:25 a:3:15 d:4:12"},
		{"max: half a unit apart is no tie", ScoreMax, []WODResult{{UserID: "a", MaxValue: 60}, {UserID: "b", MaxValue: 60.5}}, "b:1:25 a:2:18"},
		{"max: no Rx group, a value read with Rx counts as any other", ScoreMax, []WODResult{rx(WODResult{UserID: "a", MaxValue: 80}), {UserID: "b", MaxValue: 90}}, "b:1:25 a:2:18"},
		{"set times: 5 sets in 15:45 ahead of 3 in 7:13, then the smaller total", ScoreSetTimes, []WODResult{sets("c", 150, 150, 200, 0, 0), sets("b", 140, 143, 150, 0, 0), sets("a", 189, 189, 189, 189, 189)}, "a:1:25 b:2:18 c:3:15"},
		{"set times: the same order in Rx", ScoreSetTimes, []WODResult{rx(sets("c", 150, 150, 200, 0, 0)), rx(sets("b", 140, 143, 150, 0, 0)), rx(sets("a", 189, 189, 189, 189, 189))}, "a:1:25 b:2:18 c:3:15"},
		{"set times: an Rx with 1 set ahead of a Scaled with 5", ScoreSetTimes, []WODResult{sets("a", 100, 100, 100, 100, 100), rx(sets("b", 0, 0, 0, 0, 200))}, "b:1:25 a:2:18"},
		{"set times: an Rx without a set finished is ahead of a Scaled who finished them all", ScoreSetTimes, []WODResult{sets("a", 100, 100), rx(sets("b", 0, 0))}, "b:1:25 a:2:18"},
		{"set times: no set finished is still ranked, last", ScoreSetTimes, []WODResult{sets("a", 0, 0), sets("b", 0, 210)}, "b:1:25 a:2:18"},
		{"set times: the same sets and total tie (1, 1, 3), whichever sets", ScoreSetTimes, []WODResult{sets("c", 0, 0, 0), sets("b", 0, 120, 80), sets("a", 100, 100, 0)}, "a:1:25 b:1:25 c:3:15"},
		{"set times: a nil SetTimes is no set finished, tied with all sets missed, behind one set", ScoreSetTimes, []WODResult{{UserID: "a"}, sets("b", 0, 0), sets("c", 900)}, "c:1:25 a:2:18 b:2:18"},
		{"set times: all sets exactly at the interval tie, one second less is ahead", ScoreSetTimes, []WODResult{sets("a", 300, 300, 300), sets("b", 300, 300, 300), sets("c", 300, 300, 299)}, "c:1:25 a:2:18 b:2:18"},
		{"set times: the same sets and total, Rx and Scaled, is no tie", ScoreSetTimes, []WODResult{sets("a", 100, 100), rx(sets("b", 100, 100))}, "b:1:25 a:2:18"},
		{"max: without a result, nobody is ranked", ScoreMax, nil, ""},
		{"without a result, nobody is ranked", ScoreReps, nil, ""},
		{"an unknown counting: Rx only, never the reps", "calories", []WODResult{{UserID: "a", Reps: 90}, rx(WODResult{UserID: "b", Reps: 10}), rx(WODResult{UserID: "c", Reps: 40})}, "b:1:25 c:1:25 a:3:15"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := wodLines(RankWOD(test.counting, test.results).Scratch); got != test.want {
				t.Errorf("Scratch = %q, want %q", got, test.want)
			}
		})
	}
}

func TestRankWODTopTen(t *testing.T) {
	results := make([]WODResult, 11)
	for index := range results {
		results[index] = WODResult{UserID: fmt.Sprintf("u%02d", index+1), Rounds: 20 - index}
	}
	top := "u01:1:25 u02:2:18 u03:3:15 u04:4:12 u05:5:10 u06:6:8 u07:7:6 u08:8:4 u09:9:2 u10:10:1"
	if got := wodLines(RankWOD(ScoreRoundsReps, results).Scratch); got != top+" u11:11:0" {
		t.Errorf("eleven participants = %q, want the top 10 from 25 to 1 point", got)
	}
	results[10].Rounds = results[9].Rounds
	if got := wodLines(RankWOD(ScoreRoundsReps, results).Scratch); got != top+" u11:10:1" {
		t.Errorf("a tie at the tenth rank = %q, want both tenth with the point", got)
	}
}

func TestRankWODSetTimesTieAtTenthAndDivisions(t *testing.T) {
	finish := func(user, division string, seconds int) WODResult {
		return WODResult{UserID: user, Division: division, SetTimes: []*int{&seconds}}
	}
	results := make([]WODResult, 11)
	for index := range results {
		results[index] = finish(fmt.Sprintf("u%02d", index+1), DivisionMen, 100+index)
	}
	results[10] = finish("u11", DivisionWomen, 109)
	got := RankWOD(ScoreSetTimes, results)
	if want := "u10:10:1 u11:10:1"; !strings.HasSuffix(wodLines(got.Scratch), want) {
		t.Errorf("set times, a tie at the tenth rank, Scratch = %q, want it to end with %q", wodLines(got.Scratch), want)
	}
	if want := "u11:1:25"; wodLines(got.Women) != want {
		t.Errorf("set times, Women = %q, want %q", wodLines(got.Women), want)
	}
	if want := "u10:10:1"; !strings.HasSuffix(wodLines(got.Men), want) {
		t.Errorf("set times, Men = %q, want it to end with %q", wodLines(got.Men), want)
	}
}

func TestRankWODKeepsInput(t *testing.T) {
	results := []WODResult{{UserID: "a", Reps: 1}, {UserID: "b", Reps: 3}, {UserID: "c", Reps: 2}}
	RankWOD(ScoreReps, results)
	for index, wantUser := range []string{"a", "b", "c"} {
		if results[index].UserID != wantUser {
			t.Errorf("results[%d] = %q, want %q: the input must not be reordered", index, results[index].UserID, wantUser)
		}
	}
}

func TestRankWODDivisions(t *testing.T) {
	got := RankWOD(ScoreTime, []WODResult{
		{UserID: "m1", Division: DivisionMen, TimeSeconds: 300},
		{UserID: "w1", Division: DivisionWomen, TimeSeconds: 300},
		{UserID: "n1", TimeSeconds: 400},
		{UserID: "m2", Division: DivisionMen, Reps: 60},
	})
	for _, ranking := range []struct{ name, got, want string }{
		{"Men", wodLines(got.Men), "m1:1:25 m2:2:18"},
		{"Women", wodLines(got.Women), "w1:1:25"},
		{"Scratch, without a division too", wodLines(got.Scratch), "m1:1:25 w1:1:25 n1:3:15 m2:4:12"},
	} {
		if ranking.got != ranking.want {
			t.Errorf("%s = %q, want %q", ranking.name, ranking.got, ranking.want)
		}
	}
}

// wodFixture is a CrossFit challenge of 2 weeks: m1 and m2 men, w1 a woman,
// n1 without a division; in week 1 a WOD of each way of counting (reps,
// rounds and reps, for time with m2 stopped at the cap), one in week 2, and
// one the day before the window, which counts nowhere, as the result of a
// deleted account.
func wodFixture(t *testing.T) (Window, WOD, func(int) time.Time) {
	w := window(t, "America/Toronto", [3]int{2026, 1, 5}, 2)
	day := func(n int) time.Time { return StartOfDay(2026, 1, 5+n, w.Location) }
	reps := func(user string, count int) WODResult { return WODResult{UserID: user, Reps: count} }
	roundsReps := func(user string, rounds, count int) WODResult {
		return WODResult{UserID: user, Rounds: rounds, Reps: count}
	}
	return w, WOD{Workouts: []Workout{
		{ID: "d-1", Day: day(-1), Counting: ScoreReps, Results: []WODResult{reps("n1", 99)}},
		{ID: "d0", Day: day(0), Counting: ScoreReps, Results: []WODResult{reps("m1", 50), reps("m2", 40), reps("w1", 60), reps("n1", 30), reps("gone", 99)}},
		{ID: "d3", Day: day(3), Counting: ScoreRoundsReps, Results: []WODResult{roundsReps("m1", 4, 20), roundsReps("m2", 5, 10), roundsReps("w1", 5, 10)}},
		{ID: "d6", Day: day(6), Counting: ScoreTime, Results: []WODResult{{UserID: "m1", TimeSeconds: 300}, {UserID: "w1", TimeSeconds: 200}, {UserID: "m2", Reps: 100}}},
		{ID: "d7", Day: day(7), Counting: ScoreReps, Results: []WODResult{reps("m2", 80), reps("m1", 70), reps("w1", 90)}},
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
			men:  "m1:1:0+86 m2:1:0+86", women: "w1:1:0+100", scratch: "m1:1:0+66 m2:1:0+73 n1:1:0+12 w1:1:0+100",
		},
		{
			name: "at the lock of week 1: acquired, week 2 provisional",
			now:  lock(1),
			men:  "m1:1:68+18 m2:2:61+25", women: "w1:1:75+25", scratch: "w1:1:75+25 m2:2:55+18 m1:3:51+15 n1:4:12+0",
		},
		{
			name: "every week locked: a tie at the general",
			now:  lock(2),
			men:  "m1:1:86 m2:1:86", women: "w1:1:100", scratch: "w1:1:100 m2:2:73 m1:3:66 n1:4:12",
		},
		{
			name:    "abandoned in week 2, still provisional: no provisional points",
			now:     lock(1).Add(2 * time.Hour),
			abandon: at(lock(1).Add(time.Hour)),
			men:     "m1:1:68+25 m2:abandoned", women: "w1:1:75+25", scratch: "w1:1:75+25 m1:2:51+18 n1:3:12+0 m2:abandoned",
		},
		{
			name:    "abandoned after the lock of week 1: kept in week 1, out of week 2",
			now:     lock(2),
			abandon: at(lock(1).Add(time.Hour)),
			men:     "m1:1:93 m2:abandoned", women: "w1:1:100", scratch: "w1:1:100 m1:2:69 n1:3:12 m2:abandoned",
		},
		{
			name: "before the window: no week started, no points, a tie at the scratch",
			now:  w.Start.Add(-time.Second),
			men:  "m1:1:0 m2:1:0", women: "w1:1:0", scratch: "m1:1:0 m2:1:0 n1:1:0 w1:1:0",
		},
		{
			name: "after the end, before the lock of the last week: week 2 still provisional",
			now:  w.End.Add(time.Second),
			men:  "m1:1:68+18 m2:2:61+25", women: "w1:1:75+25", scratch: "w1:1:75+25 m2:2:55+18 m1:3:51+15 n1:4:12+0",
		},
		{
			name:    "abandoned before the lock of week 1: no points at all",
			now:     lock(1),
			abandon: at(lock(1).Add(-time.Hour)),
			men:     "m1:1:75+25 m2:abandoned", women: "w1:1:75+25", scratch: "w1:1:75+25 m1:2:54+18 n1:3:15+0 m2:abandoned",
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

// wodWeeks writes weeks as "week:points[wod:rank:points ...]", "wod:-" for
// a WOD without a result.
func wodWeeks(weeks []WODWeek) string {
	s := make([]string, len(weeks))
	for i, wk := range weeks {
		wods := make([]string, len(wk.WODs))
		for j, line := range wk.WODs {
			wods[j] = line.WODID + ":-"
			if line.Result != nil {
				wods[j] = fmt.Sprintf("%s:%d:%d", line.WODID, line.Rank, line.Points)
			}
		}
		s[i] = fmt.Sprintf("%d:%d[%s]", wk.Week, wk.Points, strings.Join(wods, " "))
	}
	return strings.Join(s, " ")
}

func TestWODBreakdown(t *testing.T) {
	w, c, lock := wodFixture(t)
	w.Now = lock(2)
	got := c.Breakdown(w, wodParticipants())
	// m2 leaves an hour after the lock of week 1: kept in week 1, out of
	// week 2, whose WOD ranks without them.
	left := wodParticipants()
	left[1].Abandoned, left[1].AbandonedAt = true, at(lock(1).Add(time.Hour))
	gone := c.Breakdown(w, left)
	for _, b := range []struct{ name, got, want string }{
		{"m1 men", wodWeeks(got[DivisionMen]["m1"]), "1:68[d0:1:25 d3:2:18 d6:1:25] 2:18[d7:2:18]"},
		{"m1 scratch", wodWeeks(got[RankingScratch]["m1"]), "1:51[d0:2:18 d3:3:15 d6:2:18] 2:15[d7:3:15]"},
		{"m2 men, stopped at the cap", wodWeeks(got[DivisionMen]["m2"]), "1:61[d0:2:18 d3:1:25 d6:2:18] 2:25[d7:1:25]"},
		{"w1 women", wodWeeks(got[DivisionWomen]["w1"]), "1:75[d0:1:25 d3:1:25 d6:1:25] 2:25[d7:1:25]"},
		{"n1 scratch", wodWeeks(got[RankingScratch]["n1"]), "1:12[d0:4:12 d3:- d6:-] 2:0[d7:-]"},
		{"n1 in no division", fmt.Sprint(len(got[DivisionMen]["n1"]) + len(got[DivisionWomen]["n1"])), "0"},
		{"m2 men, abandoned", wodWeeks(gone[DivisionMen]["m2"]), "1:61[d0:2:18 d3:1:25 d6:2:18]"},
		{"m1 men, m2 abandoned", wodWeeks(gone[DivisionMen]["m1"]), "1:68[d0:1:25 d3:2:18 d6:1:25] 2:25[d7:1:25]"},
		{"m1 scratch, m2 abandoned", wodWeeks(gone[RankingScratch]["m1"]), "1:51[d0:2:18 d3:3:15 d6:2:18] 2:18[d7:2:18]"},
	} {
		if b.got != b.want {
			t.Errorf("%s = %q, want %q", b.name, b.got, b.want)
		}
	}
	if result := got[RankingScratch]["m1"][0].WODs[0].Result; result == nil || result.Reps != 50 {
		t.Errorf("m1 result of d0 = %+v, want its 50 reps", result)
	}
}

// TestWODBreakdownPerWOD: each WOD gives its own points, those of the same
// day add up (README §2.3, Q-R), and a week without a WOD ranks everyone at 0.
func TestWODBreakdownPerWOD(t *testing.T) {
	w := window(t, "America/Toronto", [3]int{2026, 1, 5}, 2)
	w.Now = w.WeekLocksAt(2)
	c := WOD{Workouts: []Workout{{
		ID: "d7", Day: StartOfDay(2026, 1, 12, w.Location), Counting: ScoreReps, Results: []WODResult{{UserID: "m1", Reps: 10}},
	}, {
		ID: "d7bis", Day: StartOfDay(2026, 1, 12, w.Location), Counting: ScoreReps, Results: []WODResult{{UserID: "m1", Reps: 20}},
	}}}
	breakdown := c.Breakdown(w, wodParticipants())
	if got := wodWeeks(breakdown[DivisionMen]["m1"]); got != "1:0[] 2:50[d7:1:25 d7bis:1:25]" {
		t.Errorf("m1 men = %q", got)
	}
	if got := wodEntries(c.Score(w, wodParticipants())[DivisionMen]); got != "m1:1:50 m2:2:0" {
		t.Errorf("men = %q", got)
	}
}

func TestWODBreakdownBounds(t *testing.T) {
	w, c, lock := wodFixture(t)
	w.Now = StartOfDay(2026, 1, 6, w.Location) // week 2 not started: its WOD counts nowhere
	if got := wodWeeks(c.Breakdown(w, wodParticipants())[DivisionMen]["m1"]); got != "1:68[d0:1:25 d3:2:18 d6:1:25]" {
		t.Errorf("before week 2, m1 = %q", got)
	}
	w.Now = lock(2)
	for _, a := range []struct {
		name, want string
		at         time.Time
	}{
		{"abandoned at the lock: kept in the week", "1:61[d0:2:18 d3:1:25 d6:2:18]", lock(1)},
		{"abandoned just before the lock: out, result ignored", "", lock(1).Add(-time.Nanosecond)},
	} {
		ps := wodParticipants()
		ps[1].Abandoned, ps[1].AbandonedAt = true, at(a.at)
		if got := wodWeeks(c.Breakdown(w, ps)[DivisionMen]["m2"]); got != a.want {
			t.Errorf("%s: m2 = %q, want %q", a.name, got, a.want)
		}
	}
}

// TestWODUnscoredLockAcrossDST: a WOD on the Sunday the clocks spring
// forward is unscored until WeekLocksAt, 7 am local the next Monday.
func TestWODUnscoredLockAcrossDST(t *testing.T) {
	w := window(t, "America/Toronto", [3]int{2026, 3, 2}, 1)
	c := WOD{Workouts: []Workout{{ID: "d", Day: StartOfDay(2026, 3, 8, w.Location), Counting: ScoreReps}}}
	lock := w.WeekLocksAt(1)
	for _, tt := range []struct {
		now  time.Time
		want string
	}{{lock.Add(-time.Nanosecond), "m1 n1"}, {lock, ""}} {
		w.Now = tt.now
		got := c.UnscoredWorkout(w, []Participant{wodParticipants()[0], wodParticipants()[3]}, "d")
		if users := strings.Join(got[RankingScratch], " "); users != tt.want {
			t.Errorf("now %v: %q, want %q", tt.now, users, tt.want)
		}
	}
}

// TestWODWeek: a week ranks the participants ranked in it by its points,
// those of Breakdown, 0 included; a departure before its lock leaves it.
func TestWODWeek(t *testing.T) {
	w, c, lock := wodFixture(t)
	for _, tt := range []struct {
		name                string
		now                 time.Time
		abandon             *time.Time
		week                int
		men, women, scratch string
	}{
		{"week 1 locked", lock(2), nil, 1, "m1:1:68 m2:2:61", "w1:1:75", "w1:1:75 m2:2:55 m1:3:51 n1:4:12"},
		{"week 2, n1 at 0", lock(2), nil, 2, "m2:1:25 m1:2:18", "w1:1:25", "w1:1:25 m2:2:18 m1:3:15 n1:4:0"},
		{"week 2 at its first instant", StartOfDay(2026, 1, 12, w.Location), nil, 2, "m2:1:25 m1:2:18", "w1:1:25", "w1:1:25 m2:2:18 m1:3:15 n1:4:0"},
		{"left after the lock of week 1: kept in it", lock(2), at(lock(1).Add(time.Hour)), 1, "m1:1:68 m2:2:61", "w1:1:75", "w1:1:75 m2:2:55 m1:3:51 n1:4:12"},
		{"left after the lock of week 1: out of week 2", lock(2), at(lock(1).Add(time.Hour)), 2, "m1:1:25", "w1:1:25", "w1:1:25 m1:2:18 n1:3:0"},
		{"left exactly at the lock of week 1: kept in it", lock(2), at(lock(1)), 1, "m1:1:68 m2:2:61", "w1:1:75", "w1:1:75 m2:2:55 m1:3:51 n1:4:12"},
		{"left exactly at the lock of week 1: out of week 2", lock(2), at(lock(1)), 2, "m1:1:25", "w1:1:25", "w1:1:25 m1:2:18 n1:3:0"},
		{"week 1 listed before its lock, same points", lock(1).Add(-time.Second), nil, 1, "m1:1:68 m2:2:61", "w1:1:75", "w1:1:75 m2:2:55 m1:3:51 n1:4:12"},
		{"last week long after the end of the window", lock(2).Add(90 * 24 * time.Hour), nil, 2, "m2:1:25 m1:2:18", "w1:1:25", "w1:1:25 m2:2:18 m1:3:15 n1:4:0"},
		{"left before the lock of week 1: out of it", lock(2), at(lock(1).Add(-time.Hour)), 1, "m1:1:75", "w1:1:75", "w1:1:75 m1:2:54 n1:3:15"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w.Now = tt.now
			ps := wodParticipants()
			if tt.abandon != nil {
				ps[1].Abandoned, ps[1].AbandonedAt = true, tt.abandon
			}
			got, ok := c.Week(w, ps, tt.week)
			if !ok {
				t.Fatal("week not found")
			}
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
	for _, m := range []struct {
		name string
		now  time.Time
		week int
	}{
		{"week 0", lock(2), 0},
		{"after the last week", lock(2), 3},
		{"week 2 not started", StartOfDay(2026, 1, 12, w.Location).Add(-time.Nanosecond), 2},
		{"before the window", w.Start.Add(-time.Nanosecond), 1},
	} {
		t.Run(m.name, func(t *testing.T) {
			w.Now = m.now
			if _, ok := c.Week(w, wodParticipants(), m.week); ok {
				t.Error("found")
			}
		})
	}
	// n2, without a division nor a score, ties with n1 at 0.
	w.Now = lock(2)
	got, _ := c.Week(w, append(wodParticipants(), Participant{UserID: "n2"}), 2)
	if s := wodEntries(got[RankingScratch]); s != "w1:1:25 m2:2:18 m1:3:15 n1:4:0 n2:4:0" {
		t.Errorf("scratch with a tie = %q", s)
	}
}

// typedWODFixture adds two workouts to the WOD of wodFixture: t0 in week
// 1 by rounds and reps, w1 without a result; t7 in week 2 for time, w1
// stopped at the cap.
func typedWODFixture(t *testing.T) (Window, WOD, func(int) time.Time) {
	w, c, lock := wodFixture(t)
	roundsReps := func(user string, rounds, reps int) WODResult {
		return WODResult{UserID: user, Rx: true, Rounds: rounds, Reps: reps}
	}
	c.Workouts = append(c.Workouts,
		Workout{ID: "t0", Day: StartOfDay(2026, 1, 5, w.Location), Counting: ScoreRoundsReps, Results: []WODResult{roundsReps("m1", 5, 10), roundsReps("m2", 5, 12), roundsReps("n1", 6, 0), roundsReps("gone", 9, 0)}},
		Workout{ID: "t7", Day: StartOfDay(2026, 1, 12, w.Location), Counting: ScoreTime, Results: []WODResult{{UserID: "m1", TimeSeconds: 300}, {UserID: "m2", TimeSeconds: 200}, {UserID: "w1", Reps: 50}}},
	)
	return w, c, lock
}

// TestWODRankWorkout: a typed WOD ranks its results among the participants
// ranked in its week, each in their division and in the scratch.
func TestWODRankWorkout(t *testing.T) {
	w, c, lock := typedWODFixture(t)
	w.Now = lock(2)
	for _, tt := range []struct {
		name, wodID         string
		abandon             *time.Time
		men, women, scratch string
	}{
		{name: "t0, a non participant ignored", wodID: "t0", men: "m2:1:25 m1:2:18", scratch: "n1:1:25 m2:2:18 m1:3:15"},
		{name: "t7 for time, w1 stopped at the cap behind", wodID: "t7", men: "m2:1:25 m1:2:18", women: "w1:1:25", scratch: "m2:1:25 m1:2:18 w1:3:15"},
		{name: "t0, m2 left after the lock of week 1: ranked", wodID: "t0", abandon: at(lock(1).Add(time.Hour)), men: "m2:1:25 m1:2:18", scratch: "n1:1:25 m2:2:18 m1:3:15"},
		{name: "t7, m2 left after the lock of week 1: out", wodID: "t7", abandon: at(lock(1).Add(time.Hour)), men: "m1:1:25", women: "w1:1:25", scratch: "m1:1:25 w1:2:18"},
		{name: "t0, m2 left before the lock of week 1: out", wodID: "t0", abandon: at(lock(1).Add(-time.Hour)), men: "m1:1:25", scratch: "n1:1:25 m1:2:18"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			participants := wodParticipants()
			if tt.abandon != nil {
				participants[1].Abandoned, participants[1].AbandonedAt = true, tt.abandon
			}
			got, results, ok := c.RankWorkout(w, participants, tt.wodID)
			for _, r := range []struct{ name, got, want string }{
				{"men", wodLines(got.Men), tt.men},
				{"women", wodLines(got.Women), tt.women},
				{"scratch", wodLines(got.Scratch), tt.scratch},
			} {
				if r.got != r.want {
					t.Errorf("%s = %q, want %q", r.name, r.got, r.want)
				}
			}
			if !ok || len(results) != len(got.Scratch) || results["m1"].Division != DivisionMen {
				t.Errorf("results = %+v, found %t", results, ok)
			}
		})
	}
	notStarted, before := w, w
	notStarted.Now = StartOfDay(2026, 1, 12, w.Location).Add(-time.Nanosecond)
	before.Now = w.Start.Add(-time.Nanosecond)
	for _, missing := range []struct {
		name, wodID string
		w           Window
	}{
		{"unknown wod", "nope", w},
		{"wod before the window", "d-1", w},
		{"week not started", "t7", notStarted},
		{"before the window", "t0", before},
	} {
		if _, _, ok := c.RankWorkout(missing.w, wodParticipants(), missing.wodID); ok {
			t.Errorf("%s: found", missing.name)
		}
		if unscored := c.UnscoredWorkout(missing.w, wodParticipants(), missing.wodID); unscored != nil {
			t.Errorf("%s: unscored %v", missing.name, unscored)
		}
	}
}

// TestWODUnscoredWorkout: the active participants without a result until
// the week of the typed WOD locks, in their division and the scratch.
func TestWODUnscoredWorkout(t *testing.T) {
	w, c, lock := typedWODFixture(t)
	abandoned := wodParticipants()
	abandoned[2].Abandoned, abandoned[2].AbandonedAt = true, at(lock(1).Add(-time.Hour))
	for _, tt := range []struct {
		name                string
		now                 time.Time
		participants        []Participant
		wodID               string
		men, women, scratch string
	}{
		{name: "t0, the last instant of its week", now: lock(1).Add(-time.Nanosecond), participants: wodParticipants(), wodID: "t0", women: "w1", scratch: "w1"},
		{name: "t0 at the lock of its week", now: lock(1), participants: wodParticipants(), wodID: "t0"},
		{name: "t0, w1 abandoned", now: lock(1).Add(-time.Nanosecond), participants: abandoned, wodID: "t0"},
		{name: "t7, n1 without a division", now: lock(2).Add(-time.Nanosecond), participants: wodParticipants(), wodID: "t7", scratch: "n1"},
		{name: "t7, a scorer not in the list is not listed", now: lock(2).Add(-time.Nanosecond), participants: wodParticipants()[3:], wodID: "t7", scratch: "n1"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w.Now = tt.now
			got := c.UnscoredWorkout(w, tt.participants, tt.wodID)
			for ranking, want := range map[string]string{DivisionMen: tt.men, DivisionWomen: tt.women, RankingScratch: tt.scratch} {
				if users := strings.Join(got[ranking], " "); users != want {
					t.Errorf("%s = %q, want %q", ranking, users, want)
				}
			}
		})
	}
}

// TestWODBreakdownTenthRankSummedInWeek (README §2.3, « Barème par WOD »):
// the points of each WOD are summed in the week, a tie at the tenth rank
// of one WOD keeps its point for both, the eleventh scores 0, and an Rx
// ahead in one WOD and Scaled in the other is ranked per WOD.
func TestWODBreakdownTenthRankSummedInWeek(t *testing.T) {
	w := window(t, "America/Toronto", [3]int{2026, 1, 5}, 1)
	w.Now = w.WeekLocksAt(1)
	var participants []Participant
	var first, second []WODResult
	for index := 1; index <= 11; index++ {
		user := fmt.Sprintf("u%02d", index)
		participants = append(participants, Participant{UserID: user})
		first = append(first, WODResult{UserID: user, Reps: 100 - min(index, 10)}) // u10 and u11 tie at the tenth rank
		second = append(second, WODResult{UserID: user, Reps: 100 - index, Rx: index == 11})
	}
	c := WOD{Workouts: []Workout{
		{ID: "a", Day: StartOfDay(2026, 1, 5, w.Location), Counting: ScoreReps, Results: first},
		{ID: "b", Day: StartOfDay(2026, 1, 11, w.Location), Counting: ScoreReps, Results: second},
	}}
	got := c.Breakdown(w, participants)[RankingScratch]
	for user, want := range map[string]string{
		"u01": "1:43[a:1:25 b:2:18]",
		"u09": "1:3[a:9:2 b:10:1]",
		"u10": "1:1[a:10:1 b:11:0]",
		"u11": "1:26[a:10:1 b:1:25]",
	} {
		if s := wodWeeks(got[user]); s != want {
			t.Errorf("%s = %q, want %q", user, s, want)
		}
	}
}

// TestWODNovember: week 1 lasts 169 h across the November time change. A
// WOD on Sunday 2026-11-01 is in week 1, one on Monday 2026-11-02 in week 2,
// and week 1 is judged at 7:00 local on Monday, never before.
func TestWODNovember(t *testing.T) {
	w, _, nextSecond := novemberWindow(t, 2)
	sunday := StartOfDay(2026, 11, 1, w.Location)
	if got := w.WeekOf(sunday); got != 1 {
		t.Fatalf("Sunday 2026-11-01 is in week %d, want 1", got)
	}
	c := WOD{Workouts: []Workout{
		{ID: "sunday", Day: sunday, Counting: ScoreReps, Results: []WODResult{{UserID: "m1", Reps: 50}, {UserID: "m2", Reps: 40}}},
		{ID: "monday", Day: nextSecond, Counting: ScoreReps, Results: []WODResult{{UserID: "m1", Reps: 10}, {UserID: "m2", Reps: 20}}},
	}}
	men := []Participant{{UserID: "m1", Division: DivisionMen}, {UserID: "m2", Division: DivisionMen}}
	lockOfWeek1 := time.Date(2026, 11, 2, 7, 0, 0, 0, w.Location)
	lockOfWeek2 := time.Date(2026, 11, 9, 7, 0, 0, 0, w.Location)

	t.Run("november: each WOD scores in its own week", func(t *testing.T) {
		w.Now = lockOfWeek2
		for _, week := range []struct {
			number int
			want   string
		}{{1, "m1:1:25 m2:2:18"}, {2, "m2:1:25 m1:2:18"}} {
			got, ok := c.Week(w, men, week.number)
			if !ok {
				t.Fatalf("week %d not found", week.number)
			}
			if ranked := wodEntries(got[DivisionMen]); ranked != week.want {
				t.Errorf("week %d = %q, want %q", week.number, ranked, week.want)
			}
		}
	})
	for _, tt := range []struct {
		name, workout string
		now           time.Time
		want          string
	}{
		{"november: the Sunday WOD is unscored one second before the lock of week 1", "sunday", lockOfWeek1.Add(-time.Second), "m1 m2"},
		{"november: the Sunday WOD is scored at 7:00 local on Monday", "sunday", lockOfWeek1, ""},
		{"november: the Monday WOD is still unscored when week 1 locks", "monday", lockOfWeek1, "m1 m2"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			noResults := WOD{Workouts: []Workout{{ID: tt.workout, Day: map[string]time.Time{"sunday": sunday, "monday": nextSecond}[tt.workout], Counting: ScoreReps}}}
			w.Now = tt.now
			got := noResults.UnscoredWorkout(w, men, tt.workout)
			if users := strings.Join(got[RankingScratch], " "); users != tt.want {
				t.Errorf("unscored = %q, want %q", users, tt.want)
			}
		})
	}
}
