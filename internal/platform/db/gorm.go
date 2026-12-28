package db

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
	"gorm.io/gorm/utils"
)

// slowQueryThreshold marks a query as slow in the logs.
const slowQueryThreshold = 200 * time.Millisecond

// uniqueViolation is the PostgreSQL code of a duplicate key.
const uniqueViolation = "23505"

// NewGorm returns a GORM handle on pool. The schema only comes from the
// migrations: never call AutoMigrate. Queries are logged through slog, as
// JSON, without their values (they may hold personal data), and only when
// they fail unexpectedly or are slow (queryLogger).
func NewGorm(pool *pgxpool.Pool, logger *slog.Logger) (*gorm.DB, error) {
	gdb, err := gorm.Open(postgres.New(postgres.Config{Conn: stdlib.OpenDBFromPool(pool)}), &gorm.Config{
		Logger: queryLogger{
			Interface: gormlogger.NewSlogLogger(logger, gormlogger.Config{LogLevel: gormlogger.Warn, ParameterizedQueries: true}),
			logger:    logger,
		},
	})
	if err != nil {
		return nil, fmt.Errorf("open gorm: %w", err)
	}
	return gdb, nil
}

// queryLogger is the slog logger of GORM with its own Trace: a line at ERROR
// goes to Error Reporting, and some failures are no fault of the server.
// Trace does not call that of GORM, whose lines would all carry this file as
// their place instead of the repository that queried.
type queryLogger struct {
	gormlogger.Interface
	logger *slog.Logger
}

// Trace logs a query that failed unexpectedly at ERROR, a slow one at WARN.
func (l queryLogger) Trace(ctx context.Context, begin time.Time, query func() (sql string, rows int64), err error) {
	elapsed := time.Since(begin) //nolint:forbidigo // the duration of the query, not a business instant
	level := slog.LevelWarn
	switch {
	case err != nil && !expected(err):
		level = slog.LevelError
	case elapsed <= slowQueryThreshold:
		return
	}
	if !l.logger.Enabled(ctx, level) {
		return
	}
	sql, rows := query()
	fields := []any{slog.Float64("duration_ms", float64(elapsed.Microseconds())/1000), slog.String("sql", sql), slog.Int64("rows", rows)}
	if err != nil {
		fields = append(fields, slog.String("error", err.Error()))
	}
	record := slog.NewRecord(time.Now(), level, "SQL executed", utils.CallerFrame().PC) //nolint:forbidigo // the time of the line
	record.AddAttrs(slog.Group("trace", fields...))
	_ = l.logger.Handler().Handle(ctx, record)
}

// ParamsFilter keeps the values out of the queries given to Trace: GORM looks
// for this method on its logger.
func (l queryLogger) ParamsFilter(_ context.Context, sql string, _ ...any) (string, []any) {
	return sql, nil
}

// expected reports whether err is no failure of the server: no row, a query
// cancelled (the client left, or the program stops), a value already taken.
// The caller still gets it, and what it cannot handle is logged as the cause
// of a 500 (httpx.RespondError).
func expected(err error) bool {
	if errors.Is(err, gorm.ErrRecordNotFound) || errors.Is(err, context.Canceled) {
		return true
	}
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == uniqueViolation
}
