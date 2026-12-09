package scoring

import (
	"fmt"
	"reflect"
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

func TestRankWOD(t *testing.T) {
	rx := func(result PartScore) PartScore { result.Rx = true; return result }
	tests := []struct {
		name, counting string
		results        []PartScore
		want           string
	}{
		{"time: the fastest first", ScoreTime, []PartScore{{UserID: "a", TimeSeconds: 600}, {UserID: "b", TimeSeconds: 540}, {UserID: "c", TimeSeconds: 720}}, "b:1:25 a:2:18 c:3:15"},
		{"time: a tie shares the rank and the points (1, 1, 3)", ScoreTime, []PartScore{{UserID: "c", TimeSeconds: 400}, {UserID: "b", TimeSeconds: 300}, {UserID: "a", TimeSeconds: 300}}, "a:1:25 b:1:25 c:3:15"},
		{"time: not finished at the cap, behind all who finished, by the most reps", ScoreTime, []PartScore{{UserID: "a", Reps: 80}, {UserID: "b", TimeSeconds: 1200}, {UserID: "c", Reps: 95}, {UserID: "d", TimeSeconds: 700}, {UserID: "e", Reps: 80}}, "d:1:25 b:2:18 c:3:15 a:4:12 e:4:12"},
		{"time: not finished with 0 reps is still ranked, last", ScoreTime, []PartScore{{UserID: "a"}, {UserID: "b", Reps: 1}}, "b:1:25 a:2:18"},
		{"time: an Rx slower is ahead of a Scaled faster", ScoreTime, []PartScore{{UserID: "a", TimeSeconds: 300}, rx(PartScore{UserID: "b", TimeSeconds: 500})}, "b:1:25 a:2:18"},
		{"time: an Rx not finished is ahead of a Scaled who finished", ScoreTime, []PartScore{{UserID: "a", TimeSeconds: 300}, rx(PartScore{UserID: "b", Reps: 1})}, "b:1:25 a:2:18"},
		{"rounds and reps: 6 rounds ahead of 5 + 25", ScoreRoundsReps, []PartScore{{UserID: "a", Rounds: 5, Reps: 25}, {UserID: "b", Rounds: 6}}, "b:1:25 a:2:18"},
		{"rounds and reps: the most rounds, then the most reps, a tie (1, 1, 3)", ScoreRoundsReps, []PartScore{{UserID: "a", Rounds: 5, Reps: 20}, {UserID: "b", Rounds: 5, Reps: 21}, {UserID: "c", Rounds: 5, Reps: 20}, {UserID: "d", Rounds: 4, Reps: 99}}, "b:1:25 a:2:18 c:2:18 d:4:12"},
		{"rounds and reps: an Rx with fewer rounds is ahead of a Scaled", ScoreRoundsReps, []PartScore{{UserID: "a", Rounds: 9}, rx(PartScore{UserID: "b", Rounds: 3})}, "b:1:25 a:2:18"},
		{"reps: the most first, a tie (1, 1, 3)", ScoreReps, []PartScore{{UserID: "a", Reps: 50}, {UserID: "b", Reps: 60}, {UserID: "c", Reps: 60}}, "b:1:25 c:1:25 a:3:15"},
		{"reps: an Rx with fewer reps is ahead of a Scaled", ScoreReps, []PartScore{{UserID: "a", Reps: 90}, rx(PartScore{UserID: "b", Reps: 40})}, "b:1:25 a:2:18"},
		{"reps: the same reps Rx and Scaled is no tie", ScoreReps, []PartScore{{UserID: "a", Reps: 50}, rx(PartScore{UserID: "b", Reps: 50})}, "b:1:25 a:2:18"},
		{"time: Rx unfinished by reps, behind Rx finished, ahead of Scaled finished", ScoreTime, []PartScore{{UserID: "a", TimeSeconds: 100}, rx(PartScore{UserID: "b", Reps: 70}), rx(PartScore{UserID: "c", TimeSeconds: 900}), rx(PartScore{UserID: "d", Reps: 80})}, "c:1:25 d:2:18 b:3:15 a:4:12"},
		{"Rx tie: the next rank is 3, the first Scaled", ScoreReps, []PartScore{rx(PartScore{UserID: "a", Reps: 10}), rx(PartScore{UserID: "b", Reps: 10}), {UserID: "c", Reps: 99}}, "a:1:25 b:1:25 c:3:15"},
		{"rounds and reps: zero rounds ranked by reps", ScoreRoundsReps, []PartScore{{UserID: "a", Reps: 5}, {UserID: "b", Reps: 9}}, "b:1:25 a:2:18"},
		{"without a result, nobody is ranked", ScoreReps, nil, ""},
		{"a part, until SC-API-494: the most calories first", ScoreCalories, []PartScore{{UserID: "a", Value: 100}, {UserID: "b", Value: 120}}, "b:1:25 a:2:18"},
		{"a part, until SC-API-494: the heaviest load first", ScoreLoad, []PartScore{{UserID: "a", Value: 100}, {UserID: "b", Value: 120}}, "b:1:25 a:2:18"},
		{"a part, until SC-API-494: the highest height/distance first", ScoreHeightDistance, []PartScore{{UserID: "a", Value: 100}, {UserID: "b", Value: 120}}, "b:1:25 a:2:18"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := partLines(RankWOD(test.counting, test.results).Scratch); got != test.want {
				t.Errorf("Scratch = %q, want %q", got, test.want)
			}
		})
	}
}

func TestRankWODTopTen(t *testing.T) {
	results := make([]PartScore, 11)
	for index := range results {
		results[index] = PartScore{UserID: fmt.Sprintf("u%02d", index+1), Rounds: 20 - index}
	}
	top := "u01:1:25 u02:2:18 u03:3:15 u04:4:12 u05:5:10 u06:6:8 u07:7:6 u08:8:4 u09:9:2 u10:10:1"
	if got := partLines(RankWOD(ScoreRoundsReps, results).Scratch); got != top+" u11:11:0" {
		t.Errorf("eleven participants = %q, want the top 10 from 25 to 1 point", got)
	}
	results[10].Rounds = results[9].Rounds
	if got := partLines(RankWOD(ScoreRoundsReps, results).Scratch); got != top+" u11:10:1" {
		t.Errorf("a tie at the tenth rank = %q, want both tenth with the point", got)
	}
}

func TestRankWODKeepsInput(t *testing.T) {
	results := []PartScore{{UserID: "a", Reps: 1}, {UserID: "b", Reps: 3}, {UserID: "c", Reps: 2}}
	RankWOD(ScoreReps, results)
	for index, wantUser := range []string{"a", "b", "c"} {
		if results[index].UserID != wantUser {
			t.Errorf("results[%d] = %q, want %q: the input must not be reordered", index, results[index].UserID, wantUser)
		}
	}
}

func TestRankWODDivisions(t *testing.T) {
	got := RankWOD(ScoreTime, []PartScore{
		{UserID: "m1", Division: DivisionMen, TimeSeconds: 300},
		{UserID: "w1", Division: DivisionWomen, TimeSeconds: 300},
		{UserID: "n1", TimeSeconds: 400},
		{UserID: "m2", Division: DivisionMen, Reps: 60},
	})
	for _, ranking := range []struct{ name, got, want string }{
		{"Men", partLines(got.Men), "m1:1:25 m2:2:18"},
		{"Women", partLines(got.Women), "w1:1:25"},
		{"Scratch, without a division too", partLines(got.Scratch), "m1:1:25 w1:1:25 n1:3:15 m2:4:12"},
	} {
		if ranking.got != ranking.want {
			t.Errorf("%s = %q, want %q", ranking.name, ranking.got, ranking.want)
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
		{ID: "d-1", Day: day(-1), Parts: []WODPart{{ID: "p0", ScoreType: ScoreReps, Scores: []PartScore{reps("n1", 99)}}}},
		{ID: "d0", Day: day(0), Parts: []WODPart{{ID: "p1", ScoreType: ScoreReps, Scores: []PartScore{reps("m1", 50), reps("m2", 40), reps("w1", 60), reps("n1", 30), reps("gone", 99)}}}},
		{ID: "d6", Day: day(6), Parts: []WODPart{
			{ID: "p2", ScoreType: ScoreTime, Scores: []PartScore{{UserID: "m1", TimeSeconds: 300}, {UserID: "w1", TimeSeconds: 200}}},
			{ID: "p3", ScoreType: ScoreLoad, Scores: []PartScore{{UserID: "m2", Value: 100}}},
		}},
		{ID: "d7", Day: day(7), Parts: []WODPart{{ID: "p4", ScoreType: ScoreReps, Scores: []PartScore{reps("m2", 80), reps("m1", 70), reps("w1", 90)}}}},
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

func TestWODPart(t *testing.T) {
	w, c, lock := wodFixture(t)
	w.Now = lock(2)
	// m2 leaves an hour after the lock of week 1: in p1, not in p4.
	ps := wodParticipants()
	ps[1].Abandoned, ps[1].AbandonedAt = true, at(lock(1).Add(time.Hour))
	p1, scores, ok := c.Part(w, ps, "d0", "p1")
	p4, _, _ := c.Part(w, ps, "d7", "p4")
	for _, b := range []struct{ name, got, want string }{
		{"p1 men", partLines(p1.Men), "m1:1:25 m2:2:18"},
		{"p1 women", partLines(p1.Women), "w1:1:25"},
		{"p1 scratch, a non participant ignored", partLines(p1.Scratch), "w1:1:25 m1:2:18 m2:3:15 n1:4:12"},
		{"p4 men, m2 abandoned", partLines(p4.Men), "m1:1:25"},
		{"p1 score of m1", fmt.Sprintf("%t %d %s %d", ok, scores["m1"].Reps, scores["m1"].Division, len(scores)), "true 50 men 4"},
	} {
		if b.got != b.want {
			t.Errorf("%s = %q, want %q", b.name, b.got, b.want)
		}
	}
	notStarted, before := w, w
	notStarted.Now = StartOfDay(2026, 1, 12, w.Location).Add(-time.Nanosecond)
	before.Now = w.Start.Add(-time.Nanosecond)
	for _, m := range []struct {
		name          string
		w             Window
		wodID, partID string
	}{
		{"unknown part", w, "d0", "nope"},
		{"part of another wod", w, "d6", "p1"},
		{"wod before the window", w, "d-1", "p0"},
		{"week not started", notStarted, "d7", "p4"},
		{"before the window", before, "d0", "p1"},
	} {
		if _, _, ok := c.Part(m.w, ps, m.wodID, m.partID); ok {
			t.Errorf("%s: found", m.name)
		}
	}
	// A part without a score is found, with nobody ranked.
	c.Workouts = append(c.Workouts, Workout{ID: "d8", Day: StartOfDay(2026, 1, 13, w.Location), Parts: []WODPart{{ID: "p5", ScoreType: ScoreReps}}})
	if empty, scores, ok := c.Part(w, ps, "d8", "p5"); !ok || len(empty.Scratch)+len(empty.Men)+len(empty.Women)+len(scores) != 0 {
		t.Errorf("part without a score: %+v, %v, %t", empty, scores, ok)
	}
}

// TestWODUnscored: until the week of the workout locks, the active
// participants without a score in the part, in their division and in the
// scratch (in the scratch alone without a division); nobody from the lock.
func TestWODUnscored(t *testing.T) {
	w, c, lock := wodFixture(t)
	abandoned := wodParticipants()
	abandoned[0].Abandoned, abandoned[0].AbandonedAt = true, at(lock(1).Add(-time.Hour))
	tests := []struct {
		name                string
		now                 time.Time
		participants        []Participant
		wodID, partID       string
		men, women, scratch string
	}{
		{name: "p3, the last instant of its week", now: lock(1).Add(-time.Nanosecond), participants: wodParticipants(), wodID: "d6", partID: "p3", men: "m1", women: "w1", scratch: "m1 w1 n1"},
		{name: "p3 at the lock of its week", now: lock(1), participants: wodParticipants(), wodID: "d6", partID: "p3"},
		{name: "p3, m1 abandoned", now: lock(1).Add(-time.Nanosecond), participants: abandoned, wodID: "d6", partID: "p3", women: "w1", scratch: "w1 n1"},
		{name: "p4, only n1 without a score", now: lock(2).Add(-time.Nanosecond), participants: wodParticipants(), wodID: "d7", partID: "p4", scratch: "n1"},
		{name: "p4, its week not started", now: StartOfDay(2026, 1, 12, w.Location).Add(-time.Nanosecond), participants: wodParticipants(), wodID: "d7", partID: "p4"},
		{name: "unknown part", now: lock(1).Add(-time.Nanosecond), participants: wodParticipants(), wodID: "d6", partID: "nope"},
		{name: "p2, scorers m1 and w1 left out", now: lock(1).Add(-time.Nanosecond), participants: wodParticipants(), wodID: "d6", partID: "p2", men: "m2", scratch: "m2 n1"},
		{name: "p4, a scorer not in the list is not listed", now: lock(2).Add(-time.Nanosecond), participants: wodParticipants()[3:], wodID: "d7", partID: "p4", scratch: "n1"},
		{name: "workout before the window", now: lock(1).Add(-time.Nanosecond), participants: wodParticipants(), wodID: "d-1", partID: "p0"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w.Now = tt.now
			got := c.Unscored(w, tt.participants, tt.wodID, tt.partID)
			for ranking, want := range map[string]string{DivisionMen: tt.men, DivisionWomen: tt.women, RankingScratch: tt.scratch} {
				if users := strings.Join(got[ranking], " "); users != want {
					t.Errorf("%s = %q, want %q", ranking, users, want)
				}
			}
		})
	}
}

// TestWODUnscoredLockAcrossDST: the lock is local midnight, 23 hours after
// the start of the last day when the clocks spring forward that Sunday.
func TestWODUnscoredLockAcrossDST(t *testing.T) {
	w := window(t, "America/Toronto", [3]int{2026, 3, 2}, 1)
	c := WOD{Workouts: []Workout{{ID: "d", Day: StartOfDay(2026, 3, 8, w.Location), Parts: []WODPart{{ID: "empty", ScoreType: ScoreReps}}}}}
	lock := w.WeekLocksAt(1)
	for _, tt := range []struct {
		now  time.Time
		want string
	}{{lock.Add(-time.Nanosecond), "m1 n1"}, {lock, ""}} {
		w.Now = tt.now
		got := c.Unscored(w, []Participant{wodParticipants()[0], wodParticipants()[3]}, "d", "empty")
		if users := strings.Join(got[RankingScratch], " "); users != tt.want {
			t.Errorf("now %v: %q, want %q", tt.now, users, tt.want)
		}
	}
}

// TestWODPartMatchesBreakdown: every part of a started week ranks as in
// Breakdown, Now at the lock of week 2 and exactly at its start.
func TestWODPartMatchesBreakdown(t *testing.T) {
	w, c, lock := wodFixture(t)
	ps := wodParticipants()
	ps[1].Abandoned, ps[1].AbandonedAt = true, at(lock(1).Add(time.Hour))
	for _, now := range []time.Time{lock(2), StartOfDay(2026, 1, 12, w.Location)} {
		w.Now = now
		bd := c.Breakdown(w, ps)
		for _, wo := range c.Workouts[1:] { // the first is before the window
			for _, part := range wo.Parts {
				got, _, ok := c.Part(w, ps, wo.ID, part.ID)
				for r, lines := range map[string][]PartLine{DivisionMen: got.Men, DivisionWomen: got.Women, RankingScratch: got.Scratch} {
					fromPart, fromBreakdown := map[string]PartLine{}, map[string]PartLine{}
					for _, l := range lines {
						fromPart[l.UserID] = l
					}
					for user, weeks := range bd[r] {
						for _, wk := range weeks {
							for _, pp := range wk.Parts {
								if pp.PartID == part.ID && pp.Score != nil {
									fromBreakdown[user] = PartLine{UserID: user, Rank: pp.Rank, Points: pp.Points}
								}
							}
						}
					}
					if !ok || !reflect.DeepEqual(fromPart, fromBreakdown) {
						t.Errorf("%v %s %s: Part %v (%t), Breakdown %v", now, r, part.ID, fromPart, ok, fromBreakdown)
					}
				}
			}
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
		{"week 1 locked", lock(2), nil, 1, "m1:1:50 m2:2:43", "w1:1:50", "w1:1:50 m2:2:40 m1:3:36 n1:4:12"},
		{"week 2, n1 at 0", lock(2), nil, 2, "m2:1:25 m1:2:18", "w1:1:25", "w1:1:25 m2:2:18 m1:3:15 n1:4:0"},
		{"week 2 at its first instant", StartOfDay(2026, 1, 12, w.Location), nil, 2, "m2:1:25 m1:2:18", "w1:1:25", "w1:1:25 m2:2:18 m1:3:15 n1:4:0"},
		{"left after the lock of week 1: kept in it", lock(2), at(lock(1).Add(time.Hour)), 1, "m1:1:50 m2:2:43", "w1:1:50", "w1:1:50 m2:2:40 m1:3:36 n1:4:12"},
		{"left after the lock of week 1: out of week 2", lock(2), at(lock(1).Add(time.Hour)), 2, "m1:1:25", "w1:1:25", "w1:1:25 m1:2:18 n1:3:0"},
		{"left exactly at the lock of week 1: kept in it", lock(2), at(lock(1)), 1, "m1:1:50 m2:2:43", "w1:1:50", "w1:1:50 m2:2:40 m1:3:36 n1:4:12"},
		{"left exactly at the lock of week 1: out of week 2", lock(2), at(lock(1)), 2, "m1:1:25", "w1:1:25", "w1:1:25 m1:2:18 n1:3:0"},
		{"week 1 listed before its lock, same points", lock(1).Add(-time.Second), nil, 1, "m1:1:50 m2:2:43", "w1:1:50", "w1:1:50 m2:2:40 m1:3:36 n1:4:12"},
		{"last week long after the end of the window", lock(2).Add(90 * 24 * time.Hour), nil, 2, "m2:1:25 m1:2:18", "w1:1:25", "w1:1:25 m2:2:18 m1:3:15 n1:4:0"},
		{"left before the lock of week 1: out of it", lock(2), at(lock(1).Add(-time.Hour)), 1, "m1:1:50", "w1:1:50", "w1:1:50 m1:2:36 n1:3:15"},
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

// typedWODFixture adds typed workouts to the WOD of wodFixture: t0 in week
// 1 by rounds and reps, w1 without a result; t7 in week 2 for time, w1
// stopped at the cap.
func typedWODFixture(t *testing.T) (Window, WOD, func(int) time.Time) {
	w, c, lock := wodFixture(t)
	roundsReps := func(user string, rounds, reps int) PartScore {
		return PartScore{UserID: user, Rx: true, Rounds: rounds, Reps: reps}
	}
	c.Workouts = append(c.Workouts,
		Workout{ID: "t0", Day: StartOfDay(2026, 1, 5, w.Location), Counting: ScoreRoundsReps, Results: []PartScore{roundsReps("m1", 5, 10), roundsReps("m2", 5, 12), roundsReps("n1", 6, 0), roundsReps("gone", 9, 0)}},
		Workout{ID: "t7", Day: StartOfDay(2026, 1, 12, w.Location), Counting: ScoreTime, Results: []PartScore{{UserID: "m1", TimeSeconds: 300}, {UserID: "m2", TimeSeconds: 200}, {UserID: "w1", Reps: 50}}},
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
				{"men", partLines(got.Men), tt.men},
				{"women", partLines(got.Women), tt.women},
				{"scratch", partLines(got.Scratch), tt.scratch},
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
