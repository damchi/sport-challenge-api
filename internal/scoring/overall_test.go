package scoring

import (
	"reflect"
	"slices"
	"testing"
)

func TestOverall(t *testing.T) {
	active := func(userIDs ...string) []Participant {
		participants := make([]Participant, len(userIDs))
		for index, userID := range userIDs {
			participants[index] = Participant{UserID: userID}
		}
		return participants
	}
	// ranking ranks the given users in this order, from 100 down.
	ranking := func(userIDs ...string) []Entry {
		entries := make([]Entry, len(userIDs))
		for index, userID := range userIDs {
			entries[index] = Entry{UserID: userID, Rank: index + 1, Value: 100 - index}
		}
		return entries
	}
	// line is an expected line: rank, then golds, silvers and bronzes.
	line := func(userID string, rank, gold, silver, bronze int) OverallEntry {
		return OverallEntry{UserID: userID, Rank: rank, Gold: gold, Silver: silver, Bronze: bronze}
	}
	// weekly ranks a category week by week, each week in the order given.
	weekly := func(weeks ...[]Entry) [][]Entry { return weeks }
	tests := []struct {
		name         string
		participants []Participant
		rankings     [][]Entry
		weeks        [][][]Entry
		want         []OverallEntry
	}{
		{
			name:         "README example: 2 golds and last places before 1 gold and 2 silvers",
			participants: active("a", "b", "c", "d"),
			rankings: [][]Entry{
				ranking("a", "b", "c", "d"), ranking("a", "b", "c", "d"),
				ranking("b", "c", "d", "a"), ranking("c", "d", "b", "a"),
			},
			want: []OverallEntry{line("a", 1, 2, 0, 0), line("b", 2, 1, 2, 1), line("c", 3, 1, 1, 2), line("d", 4, 0, 1, 1)},
		},
		{
			// b, eliminated at rank 2, has no silver there (README §2.6, SC-API-586).
			name:         "an eliminated participant wins no medal in the elimination",
			participants: active("a", "b"),
			rankings: [][]Entry{
				ranking("a", "b"),
				{{UserID: "a", Rank: 1, Value: 9000}, {UserID: "b", Rank: 2, Value: 5000, Progress: &Progress{Status: StatusEliminated, EliminatedWeek: 2}}},
			},
			want: []OverallEntry{line("a", 1, 2, 0, 0), line("b", 2, 0, 1, 0)},
		},
		{
			name:         "everyone eliminated: no medal in the elimination, everyone tied at rank 1",
			participants: active("a", "b"),
			rankings: [][]Entry{{
				{UserID: "a", Rank: 1, Value: 9000, Progress: &Progress{Status: StatusEliminated, EliminatedWeek: 2}},
				{UserID: "b", Rank: 2, Value: 5000, Progress: &Progress{Status: StatusEliminated, EliminatedWeek: 1}},
			}},
			want: []OverallEntry{line("a", 1, 0, 0, 0), line("b", 1, 0, 0, 0)},
		},
		{
			name:         "a survivor at 0 and an eliminated participant above 0: no medal for either",
			participants: active("a", "b"),
			rankings: [][]Entry{{
				{UserID: "a", Rank: 1, Value: 0, Progress: &Progress{}},
				{UserID: "b", Rank: 2, Value: 5000, Progress: &Progress{Status: StatusEliminated, EliminatedWeek: 1}},
			}},
			want: []OverallEntry{line("a", 1, 0, 0, 0), line("b", 1, 0, 0, 0)},
		},
		{
			name:         "a survivor keeps its medal next to an eliminated participant at rank 3",
			participants: active("a", "b", "c"),
			rankings: [][]Entry{{
				{UserID: "a", Rank: 1, Value: 9000, Progress: &Progress{}},
				{UserID: "b", Rank: 2, Value: 7000, Progress: &Progress{}},
				{UserID: "c", Rank: 3, Value: 5000, Progress: &Progress{Status: StatusEliminated, EliminatedWeek: 1}},
			}},
			want: []OverallEntry{line("a", 1, 1, 0, 0), line("b", 2, 0, 1, 0), line("c", 3, 0, 0, 0)},
		},
		{
			// The zero value is the cumulative distance, even ranked by
			// progress (README §2.6, SC-API-682).
			name:         "a survivor with a negative progress and a distance wins its medal",
			participants: active("a", "b"),
			rankings: [][]Entry{{
				{UserID: "a", Rank: 1, Value: 12000, Progress: &Progress{}},
				{UserID: "b", Rank: 2, Value: 9000, Progress: &Progress{ProgressMeters: new(-4000)}},
			}},
			want: []OverallEntry{line("a", 1, 1, 0, 0), line("b", 2, 0, 1, 0)},
		},
		{
			name:         "same golds: the silvers decide",
			participants: active("a", "b", "c"),
			rankings:     [][]Entry{ranking("a", "b", "c"), ranking("b", "c", "a"), ranking("c", "b", "a")},
			want:         []OverallEntry{line("b", 1, 1, 2, 0), line("c", 2, 1, 1, 1), line("a", 3, 1, 0, 2)},
		},
		{
			name:         "same golds and silvers: the bronzes decide",
			participants: active("a", "b", "c", "d"),
			rankings:     [][]Entry{ranking("a", "b", "c"), ranking("b", "a", "d"), ranking("d", "c", "a")},
			want:         []OverallEntry{line("a", 1, 1, 1, 1), line("b", 2, 1, 1, 0), line("d", 3, 1, 0, 1), line("c", 4, 0, 1, 1)},
		},
		{
			name:         "same three counts share the rank (1, 1, 3), the others after",
			participants: active("d", "c", "b", "a"),
			rankings:     [][]Entry{ranking("a", "b", "c"), ranking("b", "a", "c")},
			want:         []OverallEntry{line("a", 1, 1, 1, 0), line("b", 1, 1, 1, 0), line("c", 3, 0, 0, 2), line("d", 4, 0, 0, 0)},
		},
		{
			name:         "tie at the top of a category: gold for both, bronze for the next",
			participants: active("a", "b", "c", "d"),
			rankings: [][]Entry{{
				{UserID: "a", Rank: 1, Value: 30},
				{UserID: "b", Rank: 1, Value: 30},
				{UserID: "c", Rank: 3, Value: 20},
				{UserID: "d", Rank: 4, Value: 10},
			}},
			want: []OverallEntry{line("a", 1, 1, 0, 0), line("b", 1, 1, 0, 0), line("c", 3, 0, 0, 1), line("d", 4, 0, 0, 0)},
		},
		{
			name:         "value 0 everywhere: no medal, everyone tied at rank 1",
			participants: active("b", "a"),
			rankings: [][]Entry{
				{{UserID: "a", Rank: 1}, {UserID: "b", Rank: 1}},
				{{UserID: "a", Rank: 1}, {UserID: "b", Rank: 1}},
			},
			want: []OverallEntry{line("a", 1, 0, 0, 0), line("b", 1, 0, 0, 0)},
		},
		{
			name:         "a value of 0 on the podium gives no medal",
			participants: active("a", "b", "c"),
			rankings:     [][]Entry{{{UserID: "a", Rank: 1, Value: 5}, {UserID: "b", Rank: 2}, {UserID: "c", Rank: 2}}},
			want:         []OverallEntry{line("a", 1, 1, 0, 0), line("b", 2, 0, 0, 0), line("c", 2, 0, 0, 0)},
		},
		{
			name:         "abandoned: last, without rank nor medal, even where a category still ranks them",
			participants: []Participant{{UserID: "a", Abandoned: true}, {UserID: "b"}, {UserID: "c"}},
			rankings: [][]Entry{
				{{UserID: "b", Rank: 1, Value: 20}, {UserID: "c", Rank: 2, Value: 10}, {UserID: "a", Abandoned: true}},
				ranking("a", "c", "b"),
			},
			want: []OverallEntry{line("b", 1, 1, 0, 1), line("c", 2, 0, 2, 0), {UserID: "a", Abandoned: true}},
		},
		{
			name:         "abandoned line of a category gives no medal",
			participants: active("a", "b"),
			rankings:     [][]Entry{{{UserID: "b", Rank: 1, Value: 20}, {UserID: "a", Rank: 2, Value: 10, Abandoned: true}}},
			want:         []OverallEntry{line("b", 1, 1, 0, 0), line("a", 2, 0, 0, 0)},
		},
		{
			name:         "a line of someone who is not a participant is ignored",
			participants: active("a"),
			rankings:     [][]Entry{ranking("x", "a")},
			want:         []OverallEntry{line("a", 1, 0, 1, 0)},
		},
		{
			name:         "single category: same order as its podium, the others tied after",
			participants: active("e", "d", "c", "b", "a"),
			rankings:     [][]Entry{ranking("c", "a", "e", "b", "d")},
			want:         []OverallEntry{line("c", 1, 1, 0, 0), line("a", 2, 0, 1, 0), line("e", 3, 0, 0, 1), line("b", 4, 0, 0, 0), line("d", 4, 0, 0, 0)},
		},
		{
			name:         "no category: everyone tied at rank 1",
			participants: active("b", "a"),
			want:         []OverallEntry{line("a", 1, 0, 0, 0), line("b", 1, 0, 0, 0)},
		},
		{
			name:         "tie at rank 2 of a category: silver for both, no bronze",
			participants: active("a", "b", "c"),
			rankings:     [][]Entry{{{UserID: "a", Rank: 1, Value: 30}, {UserID: "b", Rank: 2, Value: 20}, {UserID: "c", Rank: 2, Value: 20}}},
			want:         []OverallEntry{line("a", 1, 1, 0, 0), line("b", 2, 0, 1, 0), line("c", 2, 0, 1, 0)},
		},
		{name: "no participant", want: []OverallEntry{}},
		{
			// README example: a 1st in week 1, 4th in week 2, 2nd in week 3.
			name:         "weekly medals, no final ranking before the end",
			participants: active("a", "b", "c", "d"),
			weeks:        [][][]Entry{weekly(ranking("a", "b", "c", "d"), ranking("b", "c", "d", "a"), ranking("c", "a", "b", "d"))},
			want:         []OverallEntry{line("b", 1, 1, 1, 1), line("c", 1, 1, 1, 1), line("a", 3, 1, 1, 0), line("d", 4, 0, 0, 1)},
		},
		{
			name:         "a final medal weighs as much as a weekly one",
			participants: active("a", "b", "c"),
			rankings:     [][]Entry{ranking("a", "c"), ranking("c", "a")},
			weeks:        [][][]Entry{weekly(ranking("b", "c")), weekly(ranking("c", "b"))},
			want:         []OverallEntry{line("c", 1, 2, 2, 0), line("a", 2, 1, 1, 0), line("b", 2, 1, 1, 0)},
		},
		{
			name:         "one week: a weekly and a final medal for the same result",
			participants: active("a", "b"),
			rankings:     [][]Entry{ranking("a", "b")},
			weeks:        [][][]Entry{weekly(ranking("a", "b"))},
			want:         []OverallEntry{line("a", 1, 2, 0, 0), line("b", 2, 0, 2, 0)},
		},
		{
			name:         "abandoned: keeps the weekly medals they are ranked for, no final one, last without rank",
			participants: []Participant{{UserID: "a", Abandoned: true}, {UserID: "b"}},
			rankings:     [][]Entry{{{UserID: "b", Rank: 1, Value: 20}, {UserID: "a", Abandoned: true}}},
			weeks:        [][][]Entry{weekly(ranking("a", "b"), ranking("b"))},
			want:         []OverallEntry{line("b", 1, 2, 1, 0), {UserID: "a", Gold: 1, Abandoned: true}},
		},
		{
			name:         "more medals than categories: 3 silvers stay behind 1 gold",
			participants: active("a", "b", "c"),
			weeks:        [][][]Entry{weekly(ranking("b", "a"), ranking("c", "a"), ranking("c", "a"))},
			want:         []OverallEntry{line("c", 1, 2, 0, 0), line("b", 2, 1, 0, 0), line("a", 3, 0, 3, 0)},
		},
		{
			name:         "a value of 0 in a week gives no medal",
			participants: active("a", "b"),
			weeks:        [][][]Entry{weekly([]Entry{{UserID: "a", Rank: 1, Value: 5}, {UserID: "b", Rank: 2}})},
			want:         []OverallEntry{line("a", 1, 1, 0, 0), line("b", 2, 0, 0, 0)},
		},
		{
			name:         "tie at the top of a week: gold for both, bronze for the next",
			participants: active("a", "b", "c"),
			weeks:        [][][]Entry{weekly([]Entry{{UserID: "a", Rank: 1, Value: 9}, {UserID: "b", Rank: 1, Value: 9}, {UserID: "c", Rank: 3, Value: 5}})},
			want:         []OverallEntry{line("a", 1, 1, 0, 0), line("b", 1, 1, 0, 0), line("c", 3, 0, 0, 1)},
		},
		{
			name:         "a weekly line of someone who is not a participant is ignored",
			participants: active("a"),
			weeks:        [][][]Entry{weekly(ranking("x", "a"))},
			want:         []OverallEntry{line("a", 1, 0, 1, 0)},
		},
		{
			name:         "more weekly categories than finals: the weekly medals count",
			participants: active("a", "b"),
			rankings:     [][]Entry{ranking("a")},
			weeks:        [][][]Entry{weekly(ranking("b")), weekly(ranking("b", "a"))},
			want:         []OverallEntry{line("b", 1, 2, 0, 0), line("a", 2, 1, 1, 0)},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := Overall(test.participants, test.rankings, test.weeks)
			if !reflect.DeepEqual(withoutMedals(got), test.want) {
				t.Errorf("Overall() = %+v, want %+v", got, test.want)
			}
			for _, entry := range got {
				checkMedals(t, entry, test.rankings, test.weeks)
			}
			// The order of the categories and of the participants changes nothing.
			participants := slices.Clone(test.participants)
			slices.Reverse(participants)
			rankings := slices.Clone(test.rankings)
			slices.Reverse(rankings)
			weeks := slices.Clone(test.weeks)
			slices.Reverse(weeks)
			if reversed := withoutMedals(Overall(participants, rankings, weeks)); !reflect.DeepEqual(reversed, test.want) {
				t.Errorf("Overall() with reversed inputs = %+v, want %+v", reversed, test.want)
			}
		})
	}
}

func TestOverallMedalOrder(t *testing.T) {
	participants := []Participant{{UserID: "a"}}
	finals := [][]Entry{{{UserID: "a", Rank: 2, Value: 1}}, {{UserID: "a", Rank: 1, Value: 1}}}
	weeks := [][][]Entry{{{{UserID: "a", Rank: 1, Value: 1}}, {{UserID: "a", Rank: 1, Value: 1}}}, {{{UserID: "a", Rank: 2, Value: 1}}}}
	want := []Medal{{Category: 0, Week: 1, Place: 1}, {Category: 0, Week: 2, Place: 1}, {Category: 1, Week: 0, Place: 1}, {Category: 1, Week: 1, Place: 2}, {Category: 0, Week: 0, Place: 2}}
	if got := Overall(participants, finals, weeks)[0].Medals; !reflect.DeepEqual(got, want) {
		t.Errorf("Medals = %+v, want %+v", got, want)
	}
}

// withoutMedals is entries without the list of their medals, which
// TestOverall checks with checkMedals.
func withoutMedals(entries []OverallEntry) []OverallEntry {
	stripped := slices.Clone(entries)
	for index := range stripped {
		stripped[index].Medals = nil
	}
	return stripped
}

// checkMedals checks the list of the medals of entry against its counts and
// the rankings: one medal per count, from gold to bronze, then by week, the
// final ones last, then in category order, each one the place of the
// participant in its ranking.
func checkMedals(t *testing.T, entry OverallEntry, rankings [][]Entry, weeks [][][]Entry) {
	t.Helper()
	counts := [3]int{}
	for index, medal := range entry.Medals {
		counts[medal.Place-1]++
		if index > 0 && compareMedals(entry.Medals[index-1], medal) >= 0 {
			t.Errorf("medals of %s = %+v, want from gold to bronze, then by week, the final ones last, then in category order", entry.UserID, entry.Medals)
		}
		var ranking []Entry
		if medal.Week > 0 {
			ranking = weeks[medal.Category][medal.Week-1]
		} else {
			ranking = rankings[medal.Category]
		}
		if !slices.ContainsFunc(ranking, func(line Entry) bool { return line.UserID == entry.UserID && line.Rank == medal.Place }) {
			t.Errorf("medal %+v of %s is not their place in that ranking", medal, entry.UserID)
		}
	}
	if counts != [3]int{entry.Gold, entry.Silver, entry.Bronze} {
		t.Errorf("medals of %s = %+v, want %d golds, %d silvers and %d bronzes", entry.UserID, entry.Medals, entry.Gold, entry.Silver, entry.Bronze)
	}
}

func TestHasOverall(t *testing.T) {
	tests := []struct {
		name          string
		categoryTypes []string
		want          bool
	}{
		{name: "no category", categoryTypes: nil, want: true},
		{name: "cumulative time alone", categoryTypes: []string{"cumulative_time"}, want: true},
		{name: "every category but CrossFit's", categoryTypes: []string{"cumulative_time", "cumulative_distance", "elimination", "points", "cumulative_elevation"}, want: true},
		{name: "CrossFit challenge", categoryTypes: []string{CategoryWOD}, want: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := HasOverall(test.categoryTypes); got != test.want {
				t.Errorf("HasOverall(%v) = %v, want %v", test.categoryTypes, got, test.want)
			}
		})
	}
}

func TestOnPodium(t *testing.T) {
	tests := []struct {
		name string
		line Entry
		want bool
	}{
		{name: "rank 1 above 0", line: Entry{Rank: 1, Value: 1}, want: true},
		{name: "rank 3 above 0", line: Entry{Rank: 3, Value: 5}, want: true},
		{name: "rank 4", line: Entry{Rank: 4, Value: 5}},
		{name: "rank 0, unranked", line: Entry{Value: 5}},
		{name: "value 0", line: Entry{Rank: 1}},
		{name: "negative value", line: Entry{Rank: 1, Value: -2000}},
		{name: "abandoned", line: Entry{Rank: 1, Value: 5, Abandoned: true}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := OnPodium(test.line); got != test.want {
				t.Errorf("OnPodium(%+v) = %v, want %v", test.line, got, test.want)
			}
		})
	}
}
