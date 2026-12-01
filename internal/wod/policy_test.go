package wod

import (
	"errors"
	"testing"

	"github.com/damchi/sport-challenge-api/internal/challenge"
	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/scoring"
)

// code is the code of err, "" for nil.
func code(err error) apperr.Code {
	var e *apperr.Error
	if errors.As(err, &e) {
		return e.Code
	}
	if err != nil {
		return apperr.Code(err.Error())
	}
	return ""
}

func TestWriteRefusal(t *testing.T) {
	creator := challenge.Membership{Creator: true, Participant: challenge.ParticipantActive}
	tests := []struct {
		name       string
		m          challenge.Membership
		visibility string
		crossFit   bool
		want       apperr.Code
	}{
		{"a creator", creator, challenge.VisibilityPrivate, true, ""},
		{"a creator of a public challenge", creator, challenge.VisibilityPublic, true, ""},
		{"a creator who abandoned", challenge.Membership{Creator: true, Participant: challenge.ParticipantAbandoned}, challenge.VisibilityPrivate, true, ""},
		{"a participant", challenge.Membership{Participant: challenge.ParticipantActive}, challenge.VisibilityPrivate, true, apperr.CodeForbidden},
		{"a participant who abandoned", challenge.Membership{Participant: challenge.ParticipantAbandoned}, challenge.VisibilityPrivate, true, apperr.CodeForbidden},
		{"an invited user", challenge.Membership{Invited: true}, challenge.VisibilityPrivate, true, apperr.CodeForbidden},
		{"an outsider of a public challenge", challenge.Membership{}, challenge.VisibilityPublic, true, apperr.CodeForbidden},
		{"an outsider of a private challenge", challenge.Membership{}, challenge.VisibilityPrivate, true, apperr.CodeChallengeNotFound},
		{"an outsider of a private challenge not CrossFit", challenge.Membership{}, challenge.VisibilityPrivate, false, apperr.CodeChallengeNotFound},
		{"a participant of a challenge not CrossFit", challenge.Membership{Participant: challenge.ParticipantActive}, challenge.VisibilityPublic, false, apperr.CodeForbidden},
		{"a creator of a challenge not CrossFit", creator, challenge.VisibilityPublic, false, apperr.CodeNotCrossFitChallenge},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := code(WriteRefusal(tt.m, tt.visibility, tt.crossFit)); got != tt.want {
				t.Errorf("WriteRefusal() = %q, want %q", got, tt.want)
			}
		})
	}
}

// stored is the WOD of valid() on 2026-03-10, its first part scored when
// scored.
func stored(scored bool) []StoredPart {
	ps := valid().Parts
	return []StoredPart{{PartDraft: ps[0], Scored: scored}, {PartDraft: ps[1]}}
}

func TestDeleteRefusal(t *testing.T) {
	if got := code(DeleteRefusal(stored(false))); got != "" {
		t.Errorf("without a score = %q, want nil", got)
	}
	if got := code(DeleteRefusal(stored(true))); got != apperr.CodeWODScored {
		t.Errorf("a part scored = %q, want wod_scored", got)
	}
}

func TestChangeRefusal(t *testing.T) {
	tests := []struct {
		name   string
		scored bool
		change func(*Draft)
		want   apperr.Code
	}{
		{"without a score, anything", false, func(d *Draft) {
			d.Day, d.Parts = "2026-03-11", []PartDraft{{Description: "Max reps", ScoreType: scoring.ScoreReps}}
		}, ""},
		{"a part scored: the title and the descriptions (Q9)", true, func(d *Draft) {
			d.Title, d.Description, d.Parts[0].Description, d.Parts[1].Description = ptr("Fran"), "Fran", "21-15-9 thrusters", "Squat"
		}, ""},
		{"a part scored: the day stays", true, func(d *Draft) { d.Day = "2026-03-11" }, apperr.CodeWODScored},
		{"a part scored: no part added", true, func(d *Draft) { d.Parts = append(d.Parts, d.Parts[1]) }, apperr.CodeWODScored},
		{"a part scored: no part removed", true, func(d *Draft) { d.Parts = d.Parts[:1] }, apperr.CodeWODScored},
		{"a part scored: its score type stays", true, func(d *Draft) { d.Parts[0].ScoreType, d.Parts[0].TimeCapSeconds = scoring.ScoreReps, nil }, apperr.CodeWODPartScored},
		{"a part scored: its time cap stays", true, func(d *Draft) { d.Parts[0].TimeCapSeconds = ptr(900) }, apperr.CodeWODPartScored},
		{"a part scored: its time cap is not removed", true, func(d *Draft) { d.Parts[0].TimeCapSeconds = nil }, apperr.CodeWODPartScored},
		{"a part scored: its unit stays", true, func(d *Draft) { d.Parts[0].LoadUnit = ptr("lbs") }, apperr.CodeWODPartScored},
		{"a part scored: the same time cap by another pointer", true, func(d *Draft) { d.Parts[0].TimeCapSeconds = ptr(600) }, ""},
		{"a part scored: the parts are not swapped", true, func(d *Draft) { d.Parts[0], d.Parts[1] = d.Parts[1], d.Parts[0] }, apperr.CodeWODPartScored},
		{"a part scored: a part without a score changes", true, func(d *Draft) { d.Parts[1].LoadUnit = ptr("lbs") }, ""},
		{"every score of the WOD gone: it changes again (Q10)", false, func(d *Draft) { d.Parts[0].ScoreType, d.Parts[0].TimeCapSeconds = scoring.ScoreReps, nil }, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := valid()
			tt.change(&d)
			if got := code(ChangeRefusal("2026-03-10", stored(tt.scored), d)); got != tt.want {
				t.Errorf("ChangeRefusal() = %q, want %q", got, tt.want)
			}
		})
	}
}
