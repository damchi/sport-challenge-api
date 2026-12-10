package leaderboard

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/damchi/sport-challenge-api/internal/scoring"
)

// partLines writes lines as "user:rank:points:seconds", "-" for a hidden score.
func partLines(lines []Ranked) string {
	s := make([]string, len(lines))
	for i, l := range lines {
		score := "-"
		if l.Score != nil {
			score = fmt.Sprint(*l.Score.TimeSeconds)
		}
		s[i] = fmt.Sprintf("%s:%d:%d:%s", l.UserID, l.Rank, l.Value, score)
	}
	return strings.Join(s, " ")
}

// TestPartSettingsEntered: a score is given back as it was entered, the
// values its type does not take null (README §2.3, Q4).
func TestPartSettingsEntered(t *testing.T) {
	number := func(value int) *int { return &value }
	decimal := func(value float64) *float64 { return &value }
	for _, tt := range []struct {
		name, scoreType, loadUnit string
		score                     scoring.PartScore
		want                      Score
	}{
		{"a time", scoring.ScoreTime, "", scoring.PartScore{Rx: true, TimeSeconds: 300}, Score{Rx: true, TimeSeconds: number(300)}},
		{"stopped at the cap", scoring.ScoreTime, "", scoring.PartScore{Reps: 50}, Score{Reps: number(50)}},
		{"rounds without more reps", scoring.ScoreRoundsReps, "", scoring.PartScore{Rounds: 5}, Score{Rounds: number(5), Reps: number(0)}},
		{"reps before a full round", scoring.ScoreRoundsReps, "", scoring.PartScore{Reps: 7}, Score{Rounds: number(0), Reps: number(7)}},
		{"reps", scoring.ScoreReps, "", scoring.PartScore{Reps: 30}, Score{Reps: number(30)}},
		{"calories", scoring.ScoreCalories, "", scoring.PartScore{Value: 45}, Score{Calories: number(45)}},
		{"a load in kg", scoring.ScoreLoad, "kg", scoring.PartScore{Value: 62500}, Score{Load: decimal(62.5)}},
		{"a load in lbs, 225 kept to the gram", scoring.ScoreLoad, "lbs", scoring.PartScore{Value: 102058}, Score{Load: decimal(225)}},
		{"a height", scoring.ScoreHeightDistance, "", scoring.PartScore{Value: 155}, Score{HeightDistance: decimal(1.55)}},
	} {
		settings := PartSettings{ScoreType: tt.scoreType, LoadUnit: tt.loadUnit}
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
