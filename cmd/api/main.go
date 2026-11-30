// Command api runs the HTTP API.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"
	// The time zone database, embedded: challenges are cut in their own time
	// zone, and a minimal image may have no zoneinfo.
	_ "time/tzdata"

	"github.com/gin-gonic/gin"

	"github.com/damchi/sport-challenge-api/internal/activity"
	"github.com/damchi/sport-challenge-api/internal/admin"
	"github.com/damchi/sport-challenge-api/internal/challenge"
	"github.com/damchi/sport-challenge-api/internal/closure"
	"github.com/damchi/sport-challenge-api/internal/health"
	"github.com/damchi/sport-challenge-api/internal/invitation"
	"github.com/damchi/sport-challenge-api/internal/leaderboard"
	"github.com/damchi/sport-challenge-api/internal/platform/auth"
	"github.com/damchi/sport-challenge-api/internal/platform/buildinfo"
	"github.com/damchi/sport-challenge-api/internal/platform/clock"
	"github.com/damchi/sport-challenge-api/internal/platform/config"
	"github.com/damchi/sport-challenge-api/internal/platform/db"
	"github.com/damchi/sport-challenge-api/internal/platform/httpx"
	"github.com/damchi/sport-challenge-api/internal/platform/logging"
	"github.com/damchi/sport-challenge-api/internal/sport"
	"github.com/damchi/sport-challenge-api/internal/user"
)

// shutdownTimeout stays under the 10 seconds Cloud Run waits after SIGTERM.
const shutdownTimeout = 8 * time.Second

// startupPingTimeout bounds the database check done at startup.
const startupPingTimeout = 5 * time.Second

// poolSize is the number of database connections of one instance. 3
// instances at most hold 12 of the 22 that db-f1-micro leaves to the
// application, next to the worker and migrate jobs (docs/deploiement.md).
// Raise it only with that budget.
const poolSize = 4

// requestTimeout bounds each request, waiting for a connection of the pool
// included. It stays under the WriteTimeout of the server (30 s), so the
// error still reaches the client, and well above the wait of an admin
// change for a lock (lockTimeout, internal/admin: 10 s), which answers busy
// before it.
const requestTimeout = 25 * time.Second

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return err
	}

	if err := checkTrustedProxies(cfg.Env, cfg.TrustedProxies); err != nil {
		return err
	}

	logger := logging.New(os.Stdout, cfg.LogLevel, "api")
	slog.SetDefault(logger)
	build := buildinfo.Get()
	clk := clock.New(cfg.ClockOffset)
	if cfg.ClockOffset != 0 {
		logger.Warn("clock moved forward", slog.Duration("offset", cfg.ClockOffset))
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()

	pool, err := db.NewPool(ctx, cfg.DatabaseURL, poolSize)
	if err != nil {
		return err
	}
	// The pool closes when run returns, after srv.Shutdown below has drained
	// the requests. Keep Shutdown in the body of run, not in a defer.
	defer pool.Close()
	pingDatabase(ctx, logger, pool.Ping)

	// ctx stops the background JWKS refresh when the API shuts down.
	domains := []string{cfg.Auth0Domain}
	if cfg.Auth0PreviousDomain != "" {
		domains = append(domains, cfg.Auth0PreviousDomain)
	}
	verifier, err := auth.NewAuth0Verifier(ctx, cfg.Auth0Audience, domains...)
	if err != nil {
		return err
	}
	gdb, err := db.NewGorm(pool, logger)
	if err != nil {
		return err
	}
	// Each needs the other: deleting an account locks its challenges and
	// erases its rows in the other modules, which read the profiles; the
	// challenge list reads the standings from the leaderboard, which reads
	// the challenges. The closures resolve the services once set.
	var (
		challenges   *challenge.Service
		activities   *activity.Service
		invitations  *invitation.Service
		leaderboards *leaderboard.Service
	)
	standings := challengeStandings{
		standings: func(ctx context.Context, actorID string, cs []leaderboard.Challenge, now time.Time) (map[string]leaderboard.Standing, error) {
			return leaderboards.Standings(ctx, actorID, cs, now)
		},
		results: func(ctx context.Context, actorID string, cs []leaderboard.Challenge) (map[string][]leaderboard.Place, error) {
			return leaderboards.Results(ctx, actorID, cs)
		},
	}
	deletionLock := lockForDeletionFunc(func(ctx context.Context, userID string) error {
		return challenges.LockForDeletion(ctx, userID)
	})
	// The deletion of an account erases its profile and the values of its
	// activities from the admin journal too, whoever deletes it: the journal
	// first, as it finds the lines of the activities by them.
	adminRepo := admin.NewRepository(gdb)
	journal := admin.NewJournal(adminRepo, clk)
	erasers := accountErasers(journal, &invitations, &activities, &challenges)
	management := auth.NewAuth0Management(cfg.Auth0MgmtDomain, cfg.Auth0MgmtClientID, cfg.Auth0MgmtClientSecret)
	users := user.NewService(user.NewRepository(gdb), deletionLock, erasers, management, clk, logger)

	gin.SetMode(gin.ReleaseMode)
	sports := sport.NewService(sport.NewRepository(gdb))
	challenges = challenge.NewService(challenge.NewRepository(gdb), challengeProfiles{users}, sports, standings, clk)
	activities = activity.NewService(activity.NewRepository(gdb), activityProfiles{users}, activityCatalogue{sports}, participations{challenges}, activityScopes{challenges}, clk)
	leaderboards = leaderboard.NewService(leaderboardChallenges{challenges}, leaderboardProfiles{users}, leaderboard.NewRepository(gdb), clk, cfg.AtRiskThreshold)
	invitations = invitation.NewService(invitationChallenges{challenges}, invitation.NewRepository(gdb), clk)
	challengeHandler := challenge.NewHandler(challenges)
	// The admin changes judge a challenge again with the code of the worker
	// (cmd/worker), from the same data as the rankings.
	recompute := closure.NewService(closure.NewRepository(gdb), leaderboard.NewRepository(gdb), clk, logger)
	corrections := admin.NewCorrections(adminRepo, journal, recompute, leaderboards)
	challengeCorrections := admin.NewChallengeCorrections(corrections, challenges, invitations)
	memberCorrections := admin.NewMemberCorrections(corrections, challenges)
	activityCorrections := admin.NewActivityCorrections(corrections, activities)
	accountCorrections := admin.NewAccountCorrections(corrections, users)
	handlers := server{
		Handler:            health.NewHandler(pool, logger, build),
		userHandler:        user.NewHandler(users),
		sportHandler:       sport.NewHandler(sports),
		challengeHandler:   challengeHandler,
		activityHandler:    activity.NewHandler(activities),
		leaderboardHandler: leaderboard.NewHandler(leaderboards),
		invitationHandler:  invitation.NewHandler(invitations, challengeHandler),
		adminHandler:       admin.NewHandler(admin.NewService(adminRepo, activities, clk, build), challengeCorrections, memberCorrections, activityCorrections, accountCorrections),
	}
	opts := routerOptions{
		allowedOrigins: cfg.CORSAllowedOrigins,
		trustedProxies: cfg.TrustedProxies,
		ipLimiter:      httpx.NewRateLimiter(cfg.RateLimitIP.RPS, cfg.RateLimitIP.Burst, clock.Real{}),
		userLimiter:    httpx.NewRateLimiter(cfg.RateLimitUser.RPS, cfg.RateLimitUser.Burst, clock.Real{}),
	}
	router, err := newRouter(logger, opts, handlers, verifier, resolveUser(users))
	if err != nil {
		return err
	}
	logRoutes(logger, router.Routes())

	srv := &http.Server{
		Addr:              ":" + strconv.Itoa(cfg.Port),
		Handler:           router,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	serveErr := make(chan error, 1)
	go func() {
		logger.Info("server started", slog.Int("port", cfg.Port), slog.String("env", string(cfg.Env)),
			slog.String("version", build.Version), slog.String("commit", build.Commit))
		serveErr <- srv.ListenAndServe()
	}()

	select {
	case err := <-serveErr:
		return fmt.Errorf("serve: %w", err)
	case <-ctx.Done():
	}

	logger.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shutdown: %w", err)
	}
	logger.Info("server stopped")
	return nil
}

// pingDatabase only warns when the database does not answer at startup: the
// API still starts and /ready reports 503 until the database is back.
func pingDatabase(ctx context.Context, logger *slog.Logger, ping func(context.Context) error) {
	ctx, cancel := context.WithTimeout(ctx, startupPingTimeout)
	defer cancel()
	if err := ping(ctx); err != nil {
		logger.Warn("database unavailable at startup", slog.String("error", err.Error()))
		return
	}
	logger.Info("database connected")
}
