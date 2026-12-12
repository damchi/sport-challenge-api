package scoring

import (
	"reflect"
	"testing"
	"time"
)

func TestAttendanceScore(t *testing.T) {
	w := window(t, "America/Toronto", [3]int{2026, 3, 2}, 2)
	in := w.Start.Add(time.Hour)
	session := func(user string, at time.Time) Activity {
		return Activity{UserID: user, SportCode: CrossFitSport, StartedAt: at, DurationSeconds: 3600, Sessions: 1}
	}
	tests := []struct {
		name         string
		participants []Participant
		activities   []Activity
		want         []Entry
	}{
		{
			// The scorer knows nothing of the WODs: a session with one and
			// a session without are both one session.
			name:         "two sessions the same day count for two, with or without a WOD",
			participants: []Participant{{UserID: "a"}, {UserID: "b"}},
			activities:   []Activity{session("a", in), session("a", in.Add(2*time.Hour)), session("b", in)},
			want:         []Entry{{UserID: "a", Rank: 1, Value: 2}, {UserID: "b", Rank: 2, Value: 1}},
		},
		{
			name:         "no minimum duration",
			participants: []Participant{{UserID: "a"}},
			activities:   []Activity{{UserID: "a", SportCode: CrossFitSport, StartedAt: in, DurationSeconds: 1, Sessions: 1}},
			want:         []Entry{{UserID: "a", Rank: 1, Value: 1}},
		},
		{
			name:         "a group counts its sessions, as the repository sums them",
			participants: []Participant{{UserID: "a"}},
			activities:   []Activity{{UserID: "a", SportCode: CrossFitSport, StartedAt: w.Start, DurationSeconds: 18000, Sessions: 5}},
			want:         []Entry{{UserID: "a", Rank: 1, Value: 5}},
		},
		{
			name:         "the other sports do not count",
			participants: []Participant{{UserID: "a"}, {UserID: "b"}},
			activities: []Activity{
				session("a", in),
				{UserID: "a", SportCode: "hyrox", StartedAt: in, DurationSeconds: 3600, Sessions: 1},
				{UserID: "b", SportCode: "run", StartedAt: in, DurationSeconds: 3600, Sessions: 3},
				{UserID: "b", SportCode: "other", StartedAt: in, DurationSeconds: 3600, Sessions: 1},
			},
			want: []Entry{{UserID: "a", Rank: 1, Value: 1}, {UserID: "b", Rank: 2}},
		},
		{
			name:         "only the sessions started in the window count",
			participants: []Participant{{UserID: "a"}},
			activities: []Activity{
				session("a", w.Start.Add(-time.Second)),
				session("a", w.Start),
				session("a", w.End.Add(-time.Second)),
				session("a", w.End),
			},
			want: []Entry{{UserID: "a", Rank: 1, Value: 2}},
		},
		{
			// The March DST change makes the window 335 h, not 336 h: a
			// fixed-duration window would count the second session.
			name:         "window end follows the local calendar across the March DST change",
			participants: []Participant{{UserID: "a"}},
			activities: []Activity{
				session("a", w.End.Add(-time.Second)),
				session("a", w.Start.Add(14*24*time.Hour-30*time.Minute)),
			},
			want: []Entry{{UserID: "a", Rank: 1, Value: 1}},
		},
		{
			name:         "equal counts share the rank",
			participants: []Participant{{UserID: "a"}, {UserID: "b"}, {UserID: "c"}},
			activities:   []Activity{session("a", in), session("a", in), session("b", in), session("b", in), session("c", in)},
			want:         []Entry{{UserID: "a", Rank: 1, Value: 2}, {UserID: "b", Rank: 1, Value: 2}, {UserID: "c", Rank: 3, Value: 1}},
		},
		{
			name:         "participant without session at 0",
			participants: []Participant{{UserID: "a"}, {UserID: "b"}},
			activities:   []Activity{session("a", in)},
			want:         []Entry{{UserID: "a", Rank: 1, Value: 1}, {UserID: "b", Rank: 2}},
		},
		{
			name:         "sessions of non-participants ignored",
			participants: []Participant{{UserID: "a"}},
			activities:   []Activity{session("a", in), session("z", in), session("z", in)},
			want:         []Entry{{UserID: "a", Rank: 1, Value: 1}},
		},
		{
			name:         "abandoned participant listed, unranked, sessions not counted",
			participants: []Participant{{UserID: "a", Abandoned: true}, {UserID: "b"}},
			activities:   []Activity{session("a", in), session("a", in), session("b", in)},
			want:         []Entry{{UserID: "b", Rank: 1, Value: 1}, {UserID: "a", Abandoned: true}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := (Attendance{}).Score(w, tt.participants, tt.activities); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("Score() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

// TestAttendanceScoreNovember: the last second of week 1 across the
// November time change counts, the next second does not (README §2.5).
func TestAttendanceScoreNovember(t *testing.T) {
	w, lastSecond, nextSecond := novemberWindow(t, 1)
	session := func(at time.Time) Activity {
		return Activity{UserID: "a", SportCode: CrossFitSport, StartedAt: at, DurationSeconds: 3600, Sessions: 1}
	}
	tests := []struct {
		name       string
		activities []Activity
		want       []Entry
	}{
		{
			name:       "november: the first and the last second of the 169 h week count",
			activities: []Activity{session(w.Start), session(lastSecond)},
			want:       []Entry{{UserID: "a", Rank: 1, Value: 2}},
		},
		{
			name:       "november: the next second, Monday 00:00 local, does not count",
			activities: []Activity{session(lastSecond), session(nextSecond)},
			want:       []Entry{{UserID: "a", Rank: 1, Value: 1}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := (Attendance{}).Score(w, []Participant{{UserID: "a"}}, tt.activities); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("Score() = %+v, want %+v", got, tt.want)
			}
		})
	}
}
