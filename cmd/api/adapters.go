package main

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/damchi/sport-challenge-api/internal/activity"
	"github.com/damchi/sport-challenge-api/internal/challenge"
	"github.com/damchi/sport-challenge-api/internal/exercise"
	"github.com/damchi/sport-challenge-api/internal/invitation"
	"github.com/damchi/sport-challenge-api/internal/leaderboard"
	"github.com/damchi/sport-challenge-api/internal/platform/auth"
	"github.com/damchi/sport-challenge-api/internal/platform/clock"
	"github.com/damchi/sport-challenge-api/internal/scoring"
	"github.com/damchi/sport-challenge-api/internal/sport"
	"github.com/damchi/sport-challenge-api/internal/user"
	"github.com/damchi/sport-challenge-api/internal/wod"
)

// lockForDeletionFunc is a function as a user.DeletionLock.
type lockForDeletionFunc func(ctx context.Context, userID string) error

func (f lockForDeletionFunc) LockForDeletion(ctx context.Context, userID string) error {
	return f(ctx, userID)
}

// accountErasers lists what the deletion of an account erases from the
// other modules, in this order: first (the admin journal in run), then the
// invitations, the activities, the challenges and the exercises of the
// account. The journal must come before the activities: it finds the lines
// of the activities of the account by them (admin.Journal.EraseUser). The
// services are given by pointer, as they are built after the user service
// these erasers serve; exercises, which needs no other module, is built
// before.
func accountErasers(first user.Eraser, invitations **invitation.Service, activities **activity.Service, challenges **challenge.Service, exercises *exercise.Service) []user.Eraser {
	return []user.Eraser{
		first,
		eraseUserFunc(func(ctx context.Context, userID string) error { return (*invitations).EraseUser(ctx, userID) }),
		eraseUserFunc(func(ctx context.Context, userID string) error { return (*activities).EraseUser(ctx, userID) }),
		eraseUserFunc(func(ctx context.Context, userID string) error { return (*challenges).EraseUser(ctx, userID) }),
		exercises,
	}
}

// eraseUserFunc is a function as a user.Eraser.
type eraseUserFunc func(ctx context.Context, userID string) error

func (f eraseUserFunc) EraseUser(ctx context.Context, userID string) error {
	return f(ctx, userID)
}

// memberships is what participations reads from module challenge.
type memberships interface {
	Memberships(ctx context.Context, userID string) ([]challenge.UserChallenge, error)
}

// sportList is what the activity adapters read from module sport: the
// distance factors and the pace caps of the catalogue.
type sportList interface {
	List(ctx context.Context) ([]sport.Sport, error)
}

// sportRules returns, by sport code, the distance factor of each sport of
// the catalogue, in hundredths (scoring.FactorScale), and the pace cap of
// those that have one, in seconds per km: a sport without a cap is missing,
// as scoring.PaceCaps reads it.
func sportRules(ctx context.Context, sports sportList) (factors, caps map[string]int, err error) {
	list, err := sports.List(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("read the sports catalogue: %w", err)
	}
	factors, caps = make(map[string]int, len(list)), make(map[string]int)
	for _, sp := range list {
		factors[sp.Code] = int(math.Round(sp.DistanceFactor * scoring.FactorScale))
		if sp.MaxPaceSecondsPerKm != nil {
			caps[sp.Code] = *sp.MaxPaceSecondsPerKm
		}
	}
	return factors, caps, nil
}

// participations gives module activity the challenges of a user, as
// activity.Participations (toParticipation).
type participations struct {
	challenges memberships
	sports     sportList
	zones      *clock.Zones
}

func (p participations) Participations(ctx context.Context, userID string) ([]activity.Participation, error) {
	ms, err := p.challenges.Memberships(ctx, userID)
	if err != nil {
		return nil, err
	}
	factors, caps, err := sportRules(ctx, p.sports)
	if err != nil {
		return nil, err
	}
	out := make([]activity.Participation, 0, len(ms))
	for _, m := range ms {
		part, err := toParticipation(m, factors, caps, p.zones)
		if err != nil {
			return nil, err
		}
		out = append(out, part)
	}
	return out, nil
}

// scopes is what activityScopes reads from module challenge.
type scopes interface {
	ActivitiesScope(ctx context.Context, actor auth.Actor, id, userID string) (challenge.UserChallenge, error)
	AllActivitiesScope(ctx context.Context, actor auth.Actor, id string) (challenge.UserChallenge, map[string]challenge.Membership, error)
}

// activityScopes gives module activity the challenge where an actor reads
// the activities of a participant, as activity.Challenges: module challenge
// applies the rights matrix.
type activityScopes struct {
	challenges scopes
	sports     sportList
	zones      *clock.Zones
}

func (a activityScopes) ActivitiesScope(ctx context.Context, actor auth.Actor, challengeID, userID string) (activity.Participation, error) {
	m, err := a.challenges.ActivitiesScope(ctx, actor, challengeID, userID)
	if err != nil {
		return activity.Participation{}, err
	}
	factors, caps, err := sportRules(ctx, a.sports)
	if err != nil {
		return activity.Participation{}, err
	}
	return toParticipation(m, factors, caps, a.zones)
}

func (a activityScopes) AllActivitiesScope(ctx context.Context, actor auth.Actor, challengeID string) (activity.Participation, map[string]activity.Participation, error) {
	c, members, err := a.challenges.AllActivitiesScope(ctx, actor, challengeID)
	if err != nil {
		return activity.Participation{}, nil, err
	}
	factors, caps, err := sportRules(ctx, a.sports)
	if err != nil {
		return activity.Participation{}, nil, err
	}
	out, err := toParticipation(c, factors, caps, a.zones)
	if err != nil {
		return activity.Participation{}, nil, err
	}
	// The challenge is the same for every member: its time zone is loaded
	// once, only the membership changes.
	byUser := make(map[string]activity.Participation, len(members))
	for id, m := range members {
		byUser[id] = withMembership(out, m)
	}
	return out, byUser, nil
}

// withMembership gives p the participation of m: Active comes from the
// status of the participation, never the role (a creator who abandoned no
// longer competes, ADR 0001); AbandonedAt keeps the weeks locked before the
// abandon locked.
func withMembership(p activity.Participation, m challenge.Membership) activity.Participation {
	p.Active = m.Participant == challenge.ParticipantActive
	p.AbandonedAt = m.AbandonedAt
	return p
}

// toParticipation turns a challenge of a user into an activity.Participation,
// the membership of the user applied by withMembership, factors and caps
// those of the catalogue (sportRules), its time zone loaded once by zones.
func toParticipation(m challenge.UserChallenge, factors, caps map[string]int, zones *clock.Zones) (activity.Participation, error) {
	// Validated at creation: an unknown time zone is broken data.
	loc, err := zones.Load(m.Timezone)
	if err != nil {
		return activity.Participation{}, fmt.Errorf("time zone of challenge %s: %w", m.ID, err)
	}
	return withMembership(activity.Participation{
		ChallengeID:        m.ID,
		Title:              m.Title,
		StartsAt:           m.StartsAt,
		EndsAt:             m.EndsAt,
		Location:           loc,
		ReferenceSport:     m.ReferenceSport,
		CumulativeDistance: m.CumulativeDistance,
		DistanceFactors:    scoring.DistanceFactors(factors, m.ReferenceSport),
		PaceCaps:           scoring.PaceCaps(caps, m.ReferenceSport),
	}, m.Membership), nil
}

// profiles is what challengeProfiles and leaderboardProfiles read from module
// user.
type profiles interface {
	ProfileComplete(ctx context.Context, id string) (bool, error)
	MissingProfileFields(ctx context.Context, id string) ([]string, error)
	PublicNames(ctx context.Context, ids []string) (map[string]user.PublicName, error)
}

// challengeProfiles gives module challenge the profiles, as
// challenge.Profiles.
type challengeProfiles struct{ users profiles }

func (c challengeProfiles) ProfileComplete(ctx context.Context, id string) (bool, error) {
	return c.users.ProfileComplete(ctx, id)
}

func (c challengeProfiles) MissingProfileFields(ctx context.Context, id string) ([]string, error) {
	return c.users.MissingProfileFields(ctx, id)
}

func (c challengeProfiles) Names(ctx context.Context, ids []string) (map[string]challenge.Name, error) {
	names, err := c.users.PublicNames(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make(map[string]challenge.Name, len(names))
	for id, n := range names {
		out[id] = challenge.Name{Pseudo: n.Pseudo, FirstName: n.FirstName, LastName: n.LastName}
	}
	return out, nil
}

// activityCatalogue gives module activity the rules of a sport of the
// catalogue.
type activityCatalogue struct{ sports *sport.Service }

func (c activityCatalogue) SportRules(ctx context.Context, code string) (activity.SportRules, bool, error) {
	sp, found, err := c.sports.Find(ctx, code)
	return activity.SportRules{DistanceMode: sp.DistanceMode, ElevationAllowed: sp.ElevationAllowed}, found, err
}

// activityWODs gives module activity the WOD results, as activity.WODs.
type activityWODs struct{ wods *wod.Service }

func (a activityWODs) RecordResults(ctx context.Context, activityID, userID string, results []activity.Result, judge func([]*activity.ScoreTarget) error) error {
	entries := make([]wod.ResultEntry, len(results))
	for index, result := range results {
		entries[index] = wod.ResultEntry{WODID: result.WODID, Rx: result.Rx, ResultDraft: wod.ResultDraft{TimeSeconds: result.TimeSeconds, Rounds: result.Rounds, Reps: result.Reps, MaxValue: result.MaxValue, SetTimes: result.SetTimes}}
	}
	return a.wods.RecordResults(ctx, activityID, userID, entries, func(targets []*wod.WOD) error {
		judged := make([]*activity.ScoreTarget, len(targets))
		for index, target := range targets {
			if target != nil {
				judged[index] = &activity.ScoreTarget{ChallengeID: target.ChallengeID, Day: target.Day}
			}
		}
		return judge(judged)
	})
}

func (a activityWODs) DeleteResults(ctx context.Context, activityID string) error {
	return a.wods.DeleteResults(ctx, activityID)
}

func (activityWODs) Scoring(format, variant string, startInterval *int) string {
	return wod.Scoring(format, variant, startInterval)
}

// activityProfiles gives module activity the profiles, as
// activity.Profiles.
type activityProfiles struct{ users profiles }

func (a activityProfiles) ProfileComplete(ctx context.Context, id string) (bool, error) {
	return a.users.ProfileComplete(ctx, id)
}

func (a activityProfiles) Names(ctx context.Context, ids []string) (map[string]activity.Name, error) {
	names, err := a.users.PublicNames(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make(map[string]activity.Name, len(names))
	for id, n := range names {
		out[id] = activity.Name{Pseudo: n.Pseudo, FirstName: n.FirstName, LastName: n.LastName}
	}
	return out, nil
}

// leaderboardProfiles gives module leaderboard the public names, as
// leaderboard.Profiles.
type leaderboardProfiles struct{ users profiles }

func (l leaderboardProfiles) Names(ctx context.Context, ids []string) (map[string]leaderboard.Name, error) {
	names, err := l.users.PublicNames(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make(map[string]leaderboard.Name, len(names))
	for id, n := range names {
		out[id] = leaderboard.Name{Pseudo: n.Pseudo, FirstName: n.FirstName, LastName: n.LastName}
	}
	return out, nil
}

// details is what leaderboardChallenges reads from module challenge.
type details interface {
	Get(ctx context.Context, actor auth.Actor, id string) (challenge.Detail, error)
}

// leaderboardChallenges gives module leaderboard the challenge an actor
// reads, as leaderboard.Challenges: Get applies the rights matrix, so a
// private challenge the actor may not see is a 404 before anything else is
// loaded.
type leaderboardChallenges struct{ challenges details }

func (l leaderboardChallenges) Challenge(ctx context.Context, actor auth.Actor, id string) (leaderboard.Challenge, error) {
	d, err := l.challenges.Get(ctx, actor, id)
	if err != nil {
		return leaderboard.Challenge{}, err
	}
	c := toLeaderboardChallenge(d.Challenge)
	c.ReadsActivities = challenge.ReadsActivities(d.Role, actor.Admin)
	return c, nil
}

// toLeaderboardChallenge gives a challenge, with its categories, the shape
// of module leaderboard.
func toLeaderboardChallenge(c challenge.Challenge) leaderboard.Challenge {
	categories := make([]leaderboard.Category, len(c.Categories))
	for i, cat := range c.Categories {
		categories[i] = leaderboard.Category{
			Type: cat.Type, Sport: cat.Params.Sport, StepMeters: cat.Params.StepMeters,
			FirstWeekMinMeters: c.EliminationFirstWeekMinMeters, ProgressRanking: c.EliminationProgressRanking, ChallengeCreatedAt: c.CreatedAt,
			Criteria: cat.Params.Criteria, Podium: cat.Params.Podium, MinSessionSeconds: cat.Params.MinSessionSeconds,
		}
	}
	return leaderboard.Challenge{ID: c.ID, Timezone: c.Timezone, StartsAt: c.StartsAt, EndsAt: c.EndsAt, ReferenceSport: c.ReferenceSport, Categories: categories}
}

// challengeStandings gives module challenge the standings and the frozen
// results of module leaderboard, as challenge.Standings.
type challengeStandings struct {
	standings func(ctx context.Context, actorID string, challenges []leaderboard.Challenge, now time.Time) (map[string]leaderboard.Standing, error)
	results   func(ctx context.Context, actorID string, challenges []leaderboard.Challenge) (map[string][]leaderboard.Place, error)
}

func (f challengeStandings) Standings(ctx context.Context, actorID string, challenges []challenge.Challenge, now time.Time) (map[string]challenge.Standing, error) {
	standings, err := f.standings(ctx, actorID, toLeaderboardChallenges(challenges), now)
	if err != nil {
		return nil, err
	}
	out := make(map[string]challenge.Standing, len(standings))
	for id, st := range standings {
		out[id] = challenge.Standing{Week: st.Week, WeekEndsAt: st.WeekEndsAt, Rankings: toRankings(st.Categories)}
	}
	return out, nil
}

func (f challengeStandings) Results(ctx context.Context, actorID string, challenges []challenge.Challenge) (map[string][]challenge.Ranking, error) {
	results, err := f.results(ctx, actorID, toLeaderboardChallenges(challenges))
	if err != nil {
		return nil, err
	}
	out := make(map[string][]challenge.Ranking, len(results))
	for id, places := range results {
		out[id] = toRankings(places)
	}
	return out, nil
}

// toLeaderboardChallenges turns challenges into their form of module
// leaderboard.
func toLeaderboardChallenges(challenges []challenge.Challenge) []leaderboard.Challenge {
	out := make([]leaderboard.Challenge, len(challenges))
	for i, c := range challenges {
		out[i] = toLeaderboardChallenge(c)
	}
	return out
}

// toRankings turns the places of module leaderboard into the rankings of
// module challenge, in the same order.
func toRankings(places []leaderboard.Place) []challenge.Ranking {
	out := make([]challenge.Ranking, len(places))
	for i, p := range places {
		out[i] = challenge.Ranking{
			Type: p.Type, Division: p.Division, Rank: p.Entry.Rank, RankedCount: p.RankedCount, Progress: p.Entry.Progress, Provisional: p.Entry.Provisional,
		}
	}
	return out
}

// invited is what invitationChallenges reads from module challenge.
type invited interface {
	InvitationDeadline(ctx context.Context, actorID, id string, now time.Time) (time.Time, error)
	Get(ctx context.Context, actor auth.Actor, id string) (challenge.Detail, error)
	Join(ctx context.Context, actorID, id string) (challenge.Detail, error)
}

// invitationChallenges gives module invitation the challenge of an
// invitation, as invitation.Challenges: module challenge applies the rights
// matrix and the join rule to the actor.
type invitationChallenges struct{ challenges invited }

func (i invitationChallenges) InvitationDeadline(ctx context.Context, actorID, challengeID string, now time.Time) (time.Time, error) {
	return i.challenges.InvitationDeadline(ctx, actorID, challengeID, now)
}

func (i invitationChallenges) Preview(ctx context.Context, actorID, challengeID string) (invitation.Challenge, error) {
	// An invitation is opened as a user: the admin permission plays no part.
	d, err := i.challenges.Get(ctx, auth.Actor{ID: actorID}, challengeID)
	if err != nil {
		return invitation.Challenge{}, err
	}
	return invitation.Challenge{ID: d.ID, Title: d.Title, StartsAt: d.StartsAt, EndsAt: d.EndsAt}, nil
}

func (i invitationChallenges) Join(ctx context.Context, actorID, challengeID string) error {
	_, err := i.challenges.Join(ctx, actorID, challengeID)
	return err
}
