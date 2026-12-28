// Command worker runs one scheduled task and exits: the same image as the
// API with another command, started by Cloud Scheduler as a Cloud Run job.
//
//	worker close-weeks
//	worker finalize-challenges
//	worker retry-auth0-deletions
//	worker purge-deleted-subjects
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	// The time zone database, embedded: challenges are cut in their own time
	// zone, and a minimal image may have no zoneinfo.
	_ "time/tzdata"

	"github.com/damchi/sport-challenge-api/internal/closure"
	"github.com/damchi/sport-challenge-api/internal/leaderboard"
	"github.com/damchi/sport-challenge-api/internal/platform/auth"
	"github.com/damchi/sport-challenge-api/internal/platform/buildinfo"
	"github.com/damchi/sport-challenge-api/internal/platform/clock"
	"github.com/damchi/sport-challenge-api/internal/platform/config"
	"github.com/damchi/sport-challenge-api/internal/platform/db"
	"github.com/damchi/sport-challenge-api/internal/platform/logging"
	"github.com/damchi/sport-challenge-api/internal/user"
	"github.com/damchi/sport-challenge-api/internal/workerrun"
)

// taskCloseWeeks is the name of the task that closes the weeks that ended.
const taskCloseWeeks = "close-weeks"

// taskFinalizeChallenges is the name of the task that freezes the results of
// the challenges that are over.
const taskFinalizeChallenges = "finalize-challenges"

// taskRetryAuth0Deletions is the name of the task that replays the deletions
// at Auth0 that failed.
const taskRetryAuth0Deletions = "retry-auth0-deletions"

// taskPurgeDeletedSubjects is the name of the task that purges the
// fingerprints of deleted subjects once kept long enough.
const taskPurgeDeletedSubjects = "purge-deleted-subjects"

// poolSize is the number of database connections of a worker job. A task runs
// its queries one after the other: one connection would do, the second is a
// margin. Counted in the budget of docs/deploiement.md.
const poolSize = 2

// errUsage is returned for a missing or unknown task.
var errUsage = errors.New("usage: worker close-weeks|finalize-challenges|retry-auth0-deletions|purge-deleted-subjects")

// errLogged is what run returns once the error of the task is logged.
var errLogged = errors.New("task failed, error logged")

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		// Only an error from before the logger is left to print.
		if !errors.Is(err, errLogged) {
			fmt.Fprintln(os.Stderr, err)
		}
		os.Exit(1)
	}
}

// workerEnv reads the environment for config.Load. The worker has no server,
// but the configuration requires a port and Cloud Run does not let a job set
// PORT (it is a reserved name), so the worker falls back to the API default.
func workerEnv(key string) string {
	value := os.Getenv(key)
	if key == "PORT" && strings.TrimSpace(value) == "" {
		return "8080"
	}
	return value
}

// run runs the task of args and logs to logs. An error of the usage or of the
// configuration, which comes before the logger, is returned as is; any later
// one is logged with the task, and errLogged returned.
func run(args []string, logs io.Writer) error {
	task, err := parseTask(args)
	if err != nil {
		return err
	}
	cfg, err := config.Load(workerEnv)
	if err != nil {
		return err
	}
	logger := logging.New(logs, cfg.LogLevel, "worker")
	slog.SetDefault(logger)
	build := buildinfo.Get()
	logger.Info("worker started", slog.String("task", task),
		slog.String("version", build.Version), slog.String("commit", build.Commit))
	if err := runTask(cfg, logger, task); err != nil {
		logger.Error("worker failed", slog.String("task", task), slog.String("error", err.Error()))
		return errLogged
	}
	return nil
}

// runTask connects to the database and runs task, recorded for the admin
// dashboard.
func runTask(cfg config.Config, logger *slog.Logger, task string) error {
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
	defer pool.Close()
	gdb, err := db.NewGorm(pool, logger)
	if err != nil {
		return err
	}

	// The closure judges from the same data as the rankings.
	service := closure.NewService(closure.NewRepository(gdb), leaderboard.NewRepository(gdb), clk, logger)
	runs := workerrun.NewService(workerrun.NewRepository(gdb), clk, logger)
	// Only the replay and the purge of the user module are used: no
	// participations to abandon, no fingerprint to compute (no key).
	management := auth.NewAuth0Management(cfg.Auth0MgmtDomain, cfg.Auth0MgmtClientID, cfg.Auth0MgmtClientSecret, clk)
	deps := taskDeps{
		closure:   service,
		deletions: user.NewService(user.NewRepository(gdb, nil), nil, nil, management, clk, logger),
		logger:    logger,
	}
	// Each run is recorded for the admin dashboard, failure included.
	return runs.Run(ctx, task, func(ctx context.Context) error {
		return taskRuns()[task](ctx, deps) // a task of taskRuns: parseTask checked it
	})
}

// closer closes the weeks and finalizes the challenges (closure.Service).
type closer interface {
	CloseWeeks(ctx context.Context) (closure.Result, error)
	FinalizeChallenges(ctx context.Context) (closure.FinalizeResult, error)
}

// deletionReplayer replays the deletions pending at Auth0 and purges the
// fingerprints of deleted subjects (user.Service).
type deletionReplayer interface {
	RetryAuth0Deletions(ctx context.Context) (user.RetryResult, error)
	PurgeDeletedSubjects(ctx context.Context) (int64, error)
}

// taskDeps are the services the tasks run with.
type taskDeps struct {
	closure   closer
	deletions deletionReplayer
	logger    *slog.Logger
}

// taskRuns gives each task of the worker its run: the only list of the
// tasks, so that parseTask accepts none without one.
func taskRuns() map[string]func(ctx context.Context, deps taskDeps) error {
	return map[string]func(ctx context.Context, deps taskDeps) error{
		taskCloseWeeks: func(ctx context.Context, deps taskDeps) error {
			result, err := deps.closure.CloseWeeks(ctx)
			logTaskResult(ctx, deps.logger, taskCloseWeeks, err,
				slog.Int("challenges", result.Challenges), slog.Int("weeks", result.Weeks), slog.Int("eliminations", result.Eliminations))
			return err
		},
		taskFinalizeChallenges: func(ctx context.Context, deps taskDeps) error {
			result, err := deps.closure.FinalizeChallenges(ctx)
			logTaskResult(ctx, deps.logger, taskFinalizeChallenges, err, slog.Int("challenges", result.Challenges))
			return err
		},
		taskRetryAuth0Deletions: func(ctx context.Context, deps taskDeps) error {
			result, err := deps.deletions.RetryAuth0Deletions(ctx)
			logTaskResult(ctx, deps.logger, taskRetryAuth0Deletions, err,
				slog.Int("deleted", result.Deleted), slog.Int("failed", result.Failed), slog.Int("blocked", result.Blocked))
			return err
		},
		taskPurgeDeletedSubjects: func(ctx context.Context, deps taskDeps) error {
			purged, err := deps.deletions.PurgeDeletedSubjects(ctx)
			logTaskResult(ctx, deps.logger, taskPurgeDeletedSubjects, err, slog.Int64("purged", purged))
			return err
		},
	}
}

// logTaskResult logs the end of a task with its counters: "task failed" at
// ERROR when it returns an error (the counters are then partial), "task done"
// at INFO otherwise. The error itself is not repeated: run logs it on exit
// (and the closure logs each failed challenge where it happens).
func logTaskResult(ctx context.Context, logger *slog.Logger, task string, err error, counters ...slog.Attr) {
	attrs := append([]slog.Attr{slog.String("task", task)}, counters...)
	if err != nil {
		logger.LogAttrs(ctx, slog.LevelError, "task failed", attrs...)
		return
	}
	logger.LogAttrs(ctx, slog.LevelInfo, "task done", attrs...)
}

// parseTask reads the name of the task: exactly one argument, a task of
// taskRuns.
func parseTask(args []string) (string, error) {
	if len(args) != 1 {
		return "", errUsage
	}
	if _, ok := taskRuns()[args[0]]; !ok {
		return "", errUsage
	}
	return args[0], nil
}
