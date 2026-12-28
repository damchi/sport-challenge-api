//go:build integration

package db_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/damchi/sport-challenge-api/internal/platform/db"
	"github.com/damchi/sport-challenge-api/internal/platform/db/testdb"
	"github.com/damchi/sport-challenge-api/internal/platform/logging"
)

func TestGormLogsQueriesWithoutValues(t *testing.T) {
	var logs bytes.Buffer
	gdb, err := db.NewGorm(testdb.New(t), slog.New(slog.NewJSONHandler(&logs, nil)))
	if err != nil {
		t.Fatal(err)
	}

	// A failing query is logged: its value must not be.
	const secret = "someone@example.com"
	if err := gdb.WithContext(t.Context()).Exec("SELECT * FROM no_such_table WHERE email = ?", secret).Error; err == nil {
		t.Fatal("query on a missing table succeeded")
	}
	if !strings.Contains(logs.String(), "no_such_table") {
		t.Fatalf("failed query not logged: %s", logs.String())
	}
	if strings.Contains(logs.String(), secret) {
		t.Fatalf("log contains the query value: %s", logs.String())
	}
	if !strings.HasPrefix(strings.TrimSpace(logs.String()), "{") {
		t.Fatalf("log is not JSON: %s", logs.String())
	}
}

// TestGormLogsOnlyUnexpectedFailuresAsErrors: a duplicate and a client that
// left write nothing; a real failure is an ERROR with the identifier of its
// request and the place of the query; a slow query is a WARNING.
func TestGormLogsOnlyUnexpectedFailuresAsErrors(t *testing.T) {
	var logs bytes.Buffer
	gdb, err := db.NewGorm(testdb.New(t), logging.New(&logs, slog.LevelInfo, "api"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := logging.WithRequestID(t.Context(), "r1")
	const insert = "INSERT INTO users (auth_subject) VALUES ('email|twice')"
	if err := gdb.WithContext(ctx).Exec(insert).Error; err != nil {
		t.Fatal(err)
	}
	if err := gdb.WithContext(ctx).Exec(insert).Error; err == nil {
		t.Fatal("duplicate accepted")
	}
	cancelled, cancel := context.WithCancel(ctx)
	time.AfterFunc(50*time.Millisecond, cancel)
	if err := gdb.WithContext(cancelled).Exec("SELECT pg_sleep(5)").Error; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled query: %v, want context.Canceled", err)
	}
	if strings.Contains(logs.String(), `"severity":"ERROR"`) {
		t.Fatalf("expected failures logged as errors: %s", logs.String())
	}
	logs.Reset()
	if err := gdb.WithContext(ctx).Exec("SELEC 1").Error; err == nil {
		t.Fatal("syntax error accepted")
	}
	for _, want := range []string{`"severity":"ERROR"`, `"request_id":"r1"`, "42601", "gorm_integration_test.go"} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("no %s in %s", want, logs.String())
		}
	}
	logs.Reset()
	if err := gdb.WithContext(ctx).Exec("SELECT pg_sleep(0.3)").Error; err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logs.String(), `"severity":"WARNING"`) {
		t.Errorf("slow query without a warning: %q", logs.String())
	}
}
