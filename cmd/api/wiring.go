package main

import (
	"context"
	"log/slog"
	"time"

	"gorm.io/gorm"

	"github.com/damchi/sport-challenge-api/internal/activity"
	"github.com/damchi/sport-challenge-api/internal/admin"
	"github.com/damchi/sport-challenge-api/internal/challenge"
	"github.com/damchi/sport-challenge-api/internal/closure"
	"github.com/damchi/sport-challenge-api/internal/exercise"
	"github.com/damchi/sport-challenge-api/internal/invitation"
	"github.com/damchi/sport-challenge-api/internal/leaderboard"
	"github.com/damchi/sport-challenge-api/internal/platform/buildinfo"
	"github.com/damchi/sport-challenge-api/internal/platform/clock"
	"github.com/damchi/sport-challenge-api/internal/sport"
	"github.com/damchi/sport-challenge-api/internal/user"
	"github.com/damchi/sport-challenge-api/internal/wod"
)

// services are the services of the API, wired together by wire.
type services struct {
	users                *user.Service
	sports               *sport.Service
	exercises            *exercise.Service
	challenges           *challenge.Service
	activities           *activity.Service
	leaderboards         *leaderboard.Service
	invitations          *invitation.Service
	wods                 *wod.Service
	admin                *admin.Service
	challengeCorrections *admin.ChallengeCorrections
	memberCorrections    *admin.MemberCorrections
	activityCorrections  *admin.ActivityCorrections
	accountCorrections   *admin.AccountCorrections
	wodCorrections       *admin.WODCorrections
}

// wire builds the services of the API on gdb. It reads neither the
// configuration nor the environment: what varies is passed to it, so the
// integration tests wire the services as production does.
func wire(gdb *gorm.DB, clk clock.Clock, logger *slog.Logger, identities user.Identities, atRiskThreshold time.Duration, build buildinfo.Info, subjectKey []byte) services {
	// Each needs the other: deleting an account locks its challenges and
	// erases its rows in the other modules, which read the profiles; the
	// challenge list reads the standings from the leaderboard, which reads
	// the challenges. The closures resolve the services once set.
	var s services
	standings := challengeStandings{
		standings: func(ctx context.Context, actorID string, cs []leaderboard.Challenge, now time.Time) (map[string]leaderboard.Standing, error) {
			return s.leaderboards.Standings(ctx, actorID, cs, now)
		},
		results: func(ctx context.Context, actorID string, cs []leaderboard.Challenge) (map[string][]leaderboard.Place, error) {
			return s.leaderboards.Results(ctx, actorID, cs)
		},
	}
	deletionLock := lockForDeletionFunc(func(ctx context.Context, userID string) error {
		return s.challenges.LockForDeletion(ctx, userID)
	})
	// The deletion of an account erases its profile and the values of its
	// activities from the admin journal too, whoever deletes it: the journal
	// first, as it finds the lines of the activities by them.
	adminRepo := admin.NewRepository(gdb)
	journal := admin.NewJournal(adminRepo, clk)
	// Built before users, unlike the others: it needs no module, and the
	// deletion of an account erases its exercises.
	s.exercises = exercise.NewService(exercise.NewRepository(gdb), clk)
	erasers := accountErasers(journal, &s.invitations, &s.activities, &s.challenges, s.exercises)
	s.users = user.NewService(user.NewRepository(gdb, subjectKey), deletionLock, erasers, identities, clk, logger)

	s.sports = sport.NewService(sport.NewRepository(gdb))
	s.challenges = challenge.NewService(challenge.NewRepository(gdb), challengeProfiles{s.users}, s.sports, standings, clk)
	s.wods = wod.NewService(s.challenges, wod.NewRepository(gdb), clk)
	s.challenges = s.challenges.WithWODs(s.wods)
	zones := clock.NewZones()
	s.activities = activity.NewService(activity.NewRepository(gdb), activityProfiles{s.users}, activityCatalogue{s.sports}, participations{s.challenges, s.sports, zones}, activityScopes{s.challenges, s.sports, zones}, activityWODs{s.wods}, clk)
	s.leaderboards = leaderboard.NewService(leaderboardChallenges{s.challenges}, leaderboardProfiles{s.users}, leaderboard.NewRepository(gdb), clk, atRiskThreshold)
	s.invitations = invitation.NewService(invitationChallenges{s.challenges}, invitation.NewRepository(gdb), clk)
	// The admin changes judge a challenge again with the code of the worker
	// (cmd/worker), from the same data as the rankings.
	recompute := closure.NewService(closure.NewRepository(gdb), leaderboard.NewRepository(gdb), clk, logger)
	corrections := admin.NewCorrections(adminRepo, journal, recompute, s.leaderboards)
	s.challengeCorrections = admin.NewChallengeCorrections(corrections, s.challenges, s.invitations)
	s.memberCorrections = admin.NewMemberCorrections(corrections, s.challenges)
	s.activityCorrections = admin.NewActivityCorrections(corrections, s.activities)
	s.accountCorrections = admin.NewAccountCorrections(corrections, s.users, adminRepo)
	s.wodCorrections = admin.NewWODCorrections(corrections, s.wods)
	s.admin = admin.NewService(adminRepo, s.activities, clk, build)
	return s
}
