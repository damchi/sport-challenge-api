package leaderboard

import (
	"context"
	"slices"

	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/platform/auth"
	"github.com/damchi/sport-challenge-api/internal/scoring"
)

// ParticipantWeeks returns the value of participant userID in each week of
// the category of type categoryType of challenge id, as actor may read its
// leaderboard (the rule is the challenge module's, and nothing is loaded
// before it passes), values included (README §2.3): computed from the
// activities at the clock instant, as Get would rank them at that instant
// (scoring.ParticipantWeeks), not from the ranking kept, so that the weeks
// sum to its value. Once the results of the challenge are frozen, they are
// computed alike, every week locked, at the instant of the freeze: the
// value of a participant depends on nobody else, and an admin correction
// freezes them again (README §2.12). A rule changed since the freeze may
// give another total than the frozen value (README §2.6). A category other
// than time, distance, elevation and elimination is invalid; a challenge
// without the category, a user who never joined it or whose account was
// deleted, answer 404 not_found.
func (s *Service) ParticipantWeeks(ctx context.Context, actor auth.Actor, id, userID, categoryType string) (ParticipantWeeks, error) {
	switch categoryType {
	case CategoryCumulativeTime, CategoryCumulativeDistance, CategoryElevation, CategoryElimination:
	default:
		return ParticipantWeeks{}, apperr.InvalidFields(nil, "category")
	}
	challenge, err := s.challenges.Challenge(ctx, actor, id)
	if err != nil {
		return ParticipantWeeks{}, err
	}
	index := slices.IndexFunc(challenge.Categories, func(cat Category) bool { return cat.Type == categoryType })
	if index < 0 {
		return ParticipantWeeks{}, apperr.New(apperr.CodeNotFound, nil)
	}
	now := s.clock.Now()
	window, scorers, err := s.prepare(challenge, now)
	if err != nil {
		return ParticipantWeeks{}, err
	}
	out := ParticipantWeeks{Category: categoryType, ComputedAt: now}
	if !now.Before(challenge.EndsAt) {
		payloads, frozenAt, err := s.repo.Snapshots(ctx, challenge.ID)
		if err != nil {
			return ParticipantWeeks{}, err
		}
		if _, ok := payloads[categoryType]; ok {
			out.Frozen, out.ComputedAt = true, frozenAt
		}
	}
	byChallenge, err := s.repo.ParticipantsOf(ctx, []string{challenge.ID})
	if err != nil {
		return ParticipantWeeks{}, err
	}
	participants := byChallenge[challenge.ID]
	me := slices.IndexFunc(participants, func(participant scoring.Participant) bool { return participant.UserID == userID })
	if me < 0 {
		return ParticipantWeeks{}, apperr.New(apperr.CodeNotFound, nil)
	}
	// Every sport summed per week, whether the challenge has an overall
	// ranking or not, for the participant alone.
	scope := scopeOf(challenge, window)
	scope.EveryWeek, scope.UserID = true, userID
	activities, err := s.repo.ActivitiesOf(ctx, []Scope{scope})
	if err != nil {
		return ParticipantWeeks{}, err
	}
	weeks, total := scoring.ParticipantWeeks(scorers[index], window, participants[me], activities[challenge.ID])
	out.Abandoned, out.Total = participants[me].Abandoned, total
	out.Weeks = make([]ParticipantWeek, len(weeks))
	locked := window.LockedWeeks()
	for position, week := range weeks {
		start, end := window.WeekBounds(week.Week)
		out.Weeks[position] = ParticipantWeek{WeekValue: week, StartsAt: start, EndsAt: end, Locked: week.Week <= locked}
	}
	return out, nil
}
