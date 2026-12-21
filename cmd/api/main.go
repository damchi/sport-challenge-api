// Command api runs the HTTP API.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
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
	"github.com/damchi/sport-challenge-api/internal/exercise"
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
	"github.com/damchi/sport-challenge-api/internal/wod"
)

// shutdownTimeout stays under the 10 seconds Cloud Run waits after SIGTERM.
const shutdownTimeout = 8 * time.Second

// startupPingTimeout bounds the database check done at startup.
const startupPingTimeout = 5 * time.Second

// poolSize is the number of database connections of one instance: the
// instances at most, the worker and migrate jobs share the connections of
// the database (budget of docs/deploiement.md, values in the private
// document). Raise it only with that budget.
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
	// Required here only: the worker shares the configuration but computes no fingerprint.
	if cfg.SubjectHMACKey == nil {
		return errors.New("invalid configuration: SUBJECT_HMAC_KEY is required")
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
	// The pool closes when run returns, after stopServer below has drained
	// the requests, or closed the connections of those still running. Keep
	// it in the body of run, not in a defer.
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
	management := auth.NewAuth0Management(cfg.Auth0MgmtDomain, cfg.Auth0MgmtClientID, cfg.Auth0MgmtClientSecret, clk)
	svc := wire(gdb, clk, logger, management, cfg.AtRiskThreshold, build, cfg.SubjectHMACKey)
	challengeHandler := challenge.NewHandler(svc.challenges)
	handlers := server{
		Handler:            health.NewHandler(pool, logger, build),
		userHandler:        user.NewHandler(svc.users),
		sportHandler:       sport.NewHandler(svc.sports),
		exerciseHandler:    exercise.NewHandler(svc.exercises),
		challengeHandler:   challengeHandler,
		activityHandler:    activity.NewHandler(svc.activities),
		leaderboardHandler: leaderboard.NewHandler(svc.leaderboards),
		invitationHandler:  invitation.NewHandler(svc.invitations, challengeHandler),
		wodHandler:         wod.NewHandler(svc.wods),
		adminHandler:       admin.NewHandler(svc.admin, svc.challengeCorrections, svc.memberCorrections, svc.activityCorrections, svc.accountCorrections, svc.wodCorrections),
	}
	opts := routerOptions{
		allowedOrigins: cfg.CORSAllowedOrigins,
		trustedProxies: cfg.TrustedProxies,
		ipLimiter:      httpx.NewRateLimiter(cfg.RateLimitIP.RPS, cfg.RateLimitIP.Burst, clock.Real{}),
		userLimiter:    httpx.NewRateLimiter(cfg.RateLimitUser.RPS, cfg.RateLimitUser.Burst, clock.Real{}),
	}
	gin.SetMode(gin.ReleaseMode)
	router, err := newRouter(logger, opts, handlers, verifier, resolveUser(svc.users))
	if err != nil {
		return err
	}
	logRoutes(logger, router.Routes())

	// requests is the context of every request, cancelled when the shutdown
	// outlasts its delay (stopServer).
	requests, cancelRequests := context.WithCancel(context.Background())
	defer cancelRequests()
	srv := &http.Server{
		Addr:              ":" + strconv.Itoa(cfg.Port),
		Handler:           router,
		BaseContext:       func(net.Listener) context.Context { return requests },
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
	return stopServer(srv, cancelRequests, shutdownTimeout, logger)
}

// stopServer drains the requests of srv for at most delay. Past it, the
// requests still running are cancelled (cancelRequests, the cancel of the
// base context of srv) and their connections closed: they give their
// database connections back, so that the pool closes (pool.Close, when run
// returns) before Cloud Run kills the process.
func stopServer(srv *http.Server, cancelRequests context.CancelFunc, delay time.Duration, logger *slog.Logger) error {
	ctx, cancel := context.WithTimeout(context.Background(), delay)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		cancelRequests()
		closeErr := srv.Close()
		logger.Error("server closed before its requests ended", slog.String("error", err.Error()))
		return errors.Join(fmt.Errorf("shutdown: %w", err), closeErr)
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
