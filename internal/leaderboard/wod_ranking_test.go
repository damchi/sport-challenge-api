package leaderboard

import (
	"reflect"
	"testing"

	"github.com/damchi/sport-challenge-api/internal/scoring"
)

// TestWODSettingsEntered: a result is given back as it was entered, the
// values the way its WOD counts does not take null, and Rx null for a max
// (README §2.3, Q-C, Q-T).
func TestWODSettingsEntered(t *testing.T) {
	number := func(value int) *int { return &value }
	rx, scaled, value := true, false, 102.5
	for _, tt := range []struct {
		name, scoreType string
		score           scoring.WODResult
		want            Score
	}{
		{"a time", scoring.ScoreTime, scoring.WODResult{Rx: true, TimeSeconds: 300}, Score{Rx: &rx, TimeSeconds: number(300)}},
		{"stopped at the cap", scoring.ScoreTime, scoring.WODResult{Reps: 50}, Score{Rx: &scaled, Reps: number(50)}},
		{"rounds without more reps", scoring.ScoreRoundsReps, scoring.WODResult{Rounds: 5}, Score{Rx: &scaled, Rounds: number(5), Reps: number(0)}},
		{"reps before a full round", scoring.ScoreRoundsReps, scoring.WODResult{Reps: 7}, Score{Rx: &scaled, Rounds: number(0), Reps: number(7)}},
		{"reps", scoring.ScoreReps, scoring.WODResult{Reps: 30}, Score{Rx: &scaled, Reps: number(30)}},
		{"a max: its value, no Rx", scoring.ScoreMax, scoring.WODResult{MaxValue: 102.5}, Score{MaxValue: &value}},
		{"set times, a set not finished", scoring.ScoreSetTimes, scoring.WODResult{Rx: true, SetTimes: []*int{number(180), nil}}, Score{Rx: &rx, SetTimes: []*int{number(180), nil}}},
	} {
		settings := WODSettings{ScoreType: tt.scoreType}
		if got := settings.entered(tt.score); !reflect.DeepEqual(*got, tt.want) {
			t.Errorf("%s: %+v, want %+v", tt.name, *got, tt.want)
		}
	}
}

// TestByName: the participants without a score are sorted by display name,
// the pseudo, else the first and last names, case and accents ignored, then
// by ID for a stable order (README §2.3, SC-API-463).
func TestByName(t *testing.T) {
	text := func(value string) *string { return &value }
	tests := []struct {
		name  string
		names map[string]Name
		want  []string
	}{
		{
			name:  "accent first, same name without accent, by ID",
			names: map[string]Name{"u1": {Pseudo: text("Zed")}, "u2": {Pseudo: text("elodie")}, "u3": {Pseudo: text("Élodie")}},
			want:  []string{"u2", "u3", "u1"},
		},
		{
			name:  "same name, accent on the lower ID",
			names: map[string]Name{"u1": {Pseudo: text("Élodie")}, "u2": {Pseudo: text("elodie")}, "u3": {Pseudo: text("Zed")}},
			want:  []string{"u1", "u2", "u3"},
		},
		{
			name:  "accent in the middle",
			names: map[string]Name{"u1": {Pseudo: text("Lez")}, "u2": {Pseudo: text("Léa")}, "u3": {Pseudo: text("Leb")}},
			want:  []string{"u2", "u3", "u1"},
		},
		{
			name:  "upper case accented letters",
			names: map[string]Name{"u1": {FirstName: text("ÉRIC"), LastName: text("Zola")}, "u2": {FirstName: text("Emma"), LastName: text("Roy")}, "u3": {FirstName: text("Ève")}},
			want:  []string{"u2", "u1", "u3"},
		},
		{
			name:  "the pseudo before the first and last names",
			names: map[string]Name{"u1": {Pseudo: text("Ábel"), FirstName: text("Zoé")}, "u2": {FirstName: text("Bruno"), LastName: text("Àlvarez")}, "u3": {Pseudo: text("aaron"), LastName: text("Zz")}},
			want:  []string{"u3", "u1", "u2"},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			userIDs := make([]string, 0, len(test.names))
			for userID := range test.names {
				userIDs = append(userIDs, userID)
			}
			named := byName(userIDs, test.names)
			got := make([]string, len(named))
			for index, participant := range named {
				got[index] = participant.UserID
			}
			if !reflect.DeepEqual(got, test.want) {
				t.Errorf("byName: %v, want %v", got, test.want)
			}
		})
	}
}
