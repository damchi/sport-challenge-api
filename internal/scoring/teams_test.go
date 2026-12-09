package scoring

import (
	"reflect"
	"testing"
)

func TestRankTeams(t *testing.T) {
	tests := []struct {
		name    string
		entries []Entry
		members map[string]string
		want    []TeamEntry
	}{
		{
			name:    "no team",
			entries: []Entry{{UserID: "a", Rank: 1, Value: 60}},
			want:    []TeamEntry{},
		},
		{
			name:    "team of one person",
			entries: []Entry{{UserID: "a", Rank: 1, Value: 60}},
			members: map[string]string{"a": "t1"},
			want: []TeamEntry{
				{TeamID: "t1", Rank: 1, Value: 60, Contributions: []Contribution{{UserID: "a", Value: 60}}},
			},
		},
		{
			name: "total is the sum of the members, highest first",
			entries: []Entry{
				{UserID: "a", Rank: 1, Value: 50},
				{UserID: "b", Rank: 2, Value: 40},
				{UserID: "c", Rank: 3, Value: 30},
			},
			members: map[string]string{"a": "t1", "b": "t2", "c": "t2"},
			want: []TeamEntry{
				{TeamID: "t2", Rank: 1, Value: 70, Contributions: []Contribution{{UserID: "b", Value: 40}, {UserID: "c", Value: 30}}},
				{TeamID: "t1", Rank: 2, Value: 50, Contributions: []Contribution{{UserID: "a", Value: 50}}},
			},
		},
		{
			name: "two teams tied share the rank, the next one is 3",
			entries: []Entry{
				{UserID: "a", Rank: 1, Value: 50},
				{UserID: "b", Rank: 2, Value: 40},
				{UserID: "c", Rank: 3, Value: 30},
				{UserID: "d", Rank: 4, Value: 20},
				{UserID: "e", Rank: 5, Value: 10},
			},
			members: map[string]string{"a": "t2", "b": "t1", "d": "t1", "c": "t3", "e": "t2"},
			want: []TeamEntry{
				{TeamID: "t1", Rank: 1, Value: 60, Contributions: []Contribution{{UserID: "b", Value: 40}, {UserID: "d", Value: 20}}},
				{TeamID: "t2", Rank: 1, Value: 60, Contributions: []Contribution{{UserID: "a", Value: 50}, {UserID: "e", Value: 10}}},
				{TeamID: "t3", Rank: 3, Value: 30, Contributions: []Contribution{{UserID: "c", Value: 30}}},
			},
		},
		{
			name: "member without activity contributes 0",
			entries: []Entry{
				{UserID: "a", Rank: 1, Value: 30},
				{UserID: "b", Rank: 2},
				{UserID: "c", Rank: 2},
			},
			members: map[string]string{"a": "t1", "b": "t1", "c": "t2"},
			want: []TeamEntry{
				{TeamID: "t1", Rank: 1, Value: 30, Contributions: []Contribution{{UserID: "a", Value: 30}, {UserID: "b"}}},
				{TeamID: "t2", Rank: 2, Contributions: []Contribution{{UserID: "c"}}},
			},
		},
		{
			name: "participant without team ignored",
			entries: []Entry{
				{UserID: "a", Rank: 1, Value: 90},
				{UserID: "b", Rank: 2, Value: 20},
			},
			members: map[string]string{"b": "t1"},
			want: []TeamEntry{
				{TeamID: "t1", Rank: 1, Value: 20, Contributions: []Contribution{{UserID: "b", Value: 20}}},
			},
		},
		{
			name: "member missing from the individual ranking does not count",
			entries: []Entry{
				{UserID: "a", Rank: 1, Value: 20},
			},
			members: map[string]string{"a": "t1", "deleted": "t1", "gone": "t2"},
			want: []TeamEntry{
				{TeamID: "t1", Rank: 1, Value: 20, Contributions: []Contribution{{UserID: "a", Value: 20}}},
			},
		},
		{
			name:    "empty ranking gives no team",
			members: map[string]string{"a": "t1"},
			want:    []TeamEntry{},
		},
		{
			name: "abandoned member with a value does not count, a team of abandoned only is left out",
			entries: []Entry{
				{UserID: "a", Rank: 1, Value: 20},
				{UserID: "b", Value: 99, Abandoned: true},
				{UserID: "c", Value: 50, Abandoned: true},
			},
			members: map[string]string{"a": "t1", "b": "t1", "c": "t2"},
			want: []TeamEntry{
				{TeamID: "t1", Rank: 1, Value: 20, Contributions: []Contribution{{UserID: "a", Value: 20}}},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := RankTeams(tt.entries, tt.members)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("RankTeams() = %+v, want %+v", got, tt.want)
			}
		})
	}
}
