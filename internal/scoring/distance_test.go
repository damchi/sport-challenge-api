package scoring

import (
	"reflect"
	"testing"
	"time"
)

func meters(m int) *int { return &m }

// TestDistanceScore: the scorer sums the meters it is given, whatever the
// sport: they arrive weighed by the factor of their sport (README §2.4,
// DistanceFactors, WeighMeters).
func TestDistanceScore(t *testing.T) {
	w := window(t, "America/Toronto", [3]int{2026, 3, 2}, 2)
	in := w.Start.Add(time.Hour)
	act := func(user, sport string, at time.Time, distance *int) Activity {
		return Activity{UserID: user, SportCode: sport, StartedAt: at, DurationSeconds: 3600, DistanceMeters: distance}
	}
	one := func(sport string, distance *int) []Activity { return []Activity{act("a", sport, in, distance)} }
	alone := []Participant{{UserID: "a"}}
	tests := []struct {
		name         string
		participants []Participant
		activities   []Activity
		want         []Entry
	}{
		{name: "run", participants: alone, activities: one("run", meters(5000)), want: []Entry{{UserID: "a", Rank: 1, Value: 5000}}},
		{name: "ride: the meters given", participants: alone, activities: one("ride", meters(20000)), want: []Entry{{UserID: "a", Rank: 1, Value: 20000}}},
		{name: "rowing: the meters given", participants: alone, activities: one("rowing", meters(8000)), want: []Entry{{UserID: "a", Rank: 1, Value: 8000}}},
		{
			name:         "ride and run meters summed",
			participants: alone,
			activities:   []Activity{act("a", "ride", in, meters(30000)), act("a", "run", in, meters(10000))},
			want:         []Entry{{UserID: "a", Rank: 1, Value: 40000}},
		},
		{
			// paragliding joined the catalogue after challenges of 2026-11:
			// it counts in them all the same.
			name:         "sport added to the catalogue after the creation counts",
			participants: alone,
			activities:   one("paragliding", meters(12000)),
			want:         []Entry{{UserID: "a", Rank: 1, Value: 12000}},
		},
		{name: "other with a distance counts", participants: alone, activities: one("other", meters(3000)), want: []Entry{{UserID: "a", Rank: 1, Value: 3000}}},
		{name: "activity without distance does not count", participants: alone, activities: one("other", nil), want: []Entry{{UserID: "a", Rank: 1}}},
		{
			name:         "sum exact, to the meter",
			participants: alone,
			activities:   []Activity{act("a", "ride", in, meters(1001)), act("a", "walk", in, meters(1))},
			want:         []Entry{{UserID: "a", Rank: 1, Value: 1002}},
		},
		{
			name:         "non-participant ignored, abandoned at 0",
			participants: []Participant{{UserID: "a"}, {UserID: "b", Abandoned: true}},
			activities: []Activity{
				act("a", "run", in, meters(1000)), act("b", "run", in, meters(9000)), act("z", "run", in, meters(9000)),
			},
			want: []Entry{{UserID: "a", Rank: 1, Value: 1000}, {UserID: "b", Abandoned: true}},
		},
		{
			name:         "same distance in different sports: tie",
			participants: []Participant{{UserID: "a"}, {UserID: "b"}},
			activities:   []Activity{act("a", "ride", in, meters(3000)), act("b", "run", in, meters(3000))},
			want:         []Entry{{UserID: "a", Rank: 1, Value: 3000}, {UserID: "b", Rank: 1, Value: 3000}},
		},
		{
			name:         "one meter apart: no tie",
			participants: []Participant{{UserID: "a"}, {UserID: "b"}},
			activities:   []Activity{act("a", "ride", in, meters(3001)), act("b", "run", in, meters(3000))},
			want:         []Entry{{UserID: "a", Rank: 1, Value: 3001}, {UserID: "b", Rank: 2, Value: 3000}},
		},
		{
			name:         "only the activities of the window count",
			participants: alone,
			activities: []Activity{
				act("a", "run", w.Start.Add(-time.Second), meters(100)),
				act("a", "run", w.Start, meters(10)),
				act("a", "run", w.End.Add(-time.Second), meters(20)),
				act("a", "run", w.End, meters(1000)),
			},
			want: []Entry{{UserID: "a", Rank: 1, Value: 30}},
		},
		{
			name:         "sports mixed, participant without activity at 0",
			participants: []Participant{{UserID: "a"}, {UserID: "b"}},
			activities:   []Activity{act("a", "run", in, meters(5000)), act("a", "ride", in, meters(10000))},
			want:         []Entry{{UserID: "a", Rank: 1, Value: 15000}, {UserID: "b", Rank: 2}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Distance{}.Score(w, tt.participants, tt.activities)
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("Score() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func deref(p *int) any {
	if p == nil {
		return nil
	}
	return *p
}

// TestDistanceScoreNovember: the last second of week 1 across the November
// time change counts, the next second does not (README §2.5).
func TestDistanceScoreNovember(t *testing.T) {
	w, lastSecond, nextSecond := novemberWindow(t, 1)
	alone := []Participant{{UserID: "a"}}
	run := func(at time.Time, distance int) Activity {
		return Activity{UserID: "a", SportCode: "run", StartedAt: at, DurationSeconds: 3600, DistanceMeters: meters(distance)}
	}
	tests := []struct {
		name       string
		activities []Activity
		want       []Entry
	}{
		{
			name:       "november: the first and the last second of the 169 h week count",
			activities: []Activity{run(w.Start, 10), run(lastSecond, 20)},
			want:       []Entry{{UserID: "a", Rank: 1, Value: 30}},
		},
		{
			name:       "november: the next second, Monday 00:00 local, does not count",
			activities: []Activity{run(lastSecond, 20), run(nextSecond, 1000)},
			want:       []Entry{{UserID: "a", Rank: 1, Value: 20}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := (Distance{}).Score(w, alone, tt.activities); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("Score() = %+v, want %+v", got, tt.want)
			}
		})
	}
}
