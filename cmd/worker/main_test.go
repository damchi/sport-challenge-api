package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/damchi/sport-challenge-api/internal/api"
	"github.com/damchi/sport-challenge-api/internal/closure"
	"github.com/damchi/sport-challenge-api/internal/platform/config"
	"github.com/damchi/sport-challenge-api/internal/user"
)

func TestParseTask(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		want    string
		wantErr error
	}{
		{name: "close-weeks", args: []string{"close-weeks"}, want: "close-weeks"},
		{name: "finalize-challenges", args: []string{"finalize-challenges"}, want: "finalize-challenges"},
		{name: "retry-auth0-deletions", args: []string{"retry-auth0-deletions"}, want: "retry-auth0-deletions"},
		{name: "purge-deleted-subjects", args: []string{"purge-deleted-subjects"}, want: "purge-deleted-subjects"},
		{name: "no task", wantErr: errUsage},
		{name: "unknown task", args: []string{"sync"}, wantErr: errUsage},
		{name: "two tasks", args: []string{"close-weeks", "close-weeks"}, wantErr: errUsage},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseTask(tt.args)
			if !errors.Is(err, tt.wantErr) || got != tt.want {
				t.Fatalf("parseTask(%v) = %q, %v; want %q, %v", tt.args, got, err, tt.want, tt.wantErr)
			}
		})
	}
}

func TestWorkerEnv(t *testing.T) {
	tests := []struct {
		name string
		key  string
		set  string
		want string
	}{
		{name: "PORT empty falls back to the API default", key: "PORT", set: "", want: "8080"},
		{name: "PORT of spaces falls back too", key: "PORT", set: "  ", want: "8080"},
		{name: "PORT set is kept", key: "PORT", set: "9090", want: "9090"},
		{name: "other keys are passed through", key: "LOG_LEVEL", set: "warn", want: "warn"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(tt.key, tt.set)
			if got := workerEnv(tt.key); got != tt.want {
				t.Fatalf("workerEnv(%s) with %q = %q; want %q", tt.key, tt.set, got, tt.want)
			}
		})
	}
}

// A job has every variable of the configuration but PORT, which Cloud Run does
// not let it set: the configuration must load, with the API default port.
func TestWorkerEnvSatisfiesTheConfiguration(t *testing.T) {
	setWorkerEnv(t, "postgres://db.example/x")
	cfg, err := config.Load(workerEnv)
	if err != nil {
		t.Fatalf("config.Load(workerEnv) = %v, want a valid configuration", err)
	}
	if cfg.Port != 8080 {
		t.Fatalf("Port = %d, want 8080", cfg.Port)
	}
}

// setWorkerEnv sets the environment of a job, with databaseURL.
func setWorkerEnv(t *testing.T, databaseURL string) {
	t.Helper()
	for key, value := range map[string]string{
		"ENV":                      "production",
		"LOG_LEVEL":                "info",
		"DATABASE_URL":             databaseURL,
		"AUTH0_DOMAIN":             "tenant.ca.auth0.com",
		"AUTH0_AUDIENCE":           "https://api.test",
		"AUTH0_MGMT_CLIENT_ID":     "mgmt-id",
		"AUTH0_MGMT_CLIENT_SECRET": "mgmt-secret", //nolint:gosec // test value, not a credential
		"PORT":                     "",
	} {
		t.Setenv(key, value)
	}
}

// TestRunLogsTheCauseOfAFailedTask: the error of a task that cannot reach the
// database is on one JSON line, with the task.
func TestRunLogsTheCauseOfAFailedTask(t *testing.T) {
	setWorkerEnv(t, "postgres://127.0.0.1:1/x?sslmode=disable")
	var logs bytes.Buffer
	if err := run([]string{taskCloseWeeks}, &logs); !errors.Is(err, errLogged) {
		t.Fatalf("run() = %v, want errLogged", err)
	}
	var causes []string
	for line := range strings.Lines(logs.String()) {
		var entry struct{ Message, Severity, Task, Error string }
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("not JSON: %q", line)
		}
		if entry.Message == "worker failed" && entry.Severity == "ERROR" && entry.Task == taskCloseWeeks {
			causes = append(causes, entry.Error)
		}
	}
	if len(causes) != 1 || !strings.Contains(causes[0], "127.0.0.1") {
		t.Fatalf("causes %q, want that of the connection, once", causes)
	}
}

// TestRunReturnsTheErrorsBeforeTheLogger: a wrong usage and a wrong
// configuration are left for main to print.
func TestRunReturnsTheErrorsBeforeTheLogger(t *testing.T) {
	setWorkerEnv(t, "")
	var logs bytes.Buffer
	if err := run(nil, &logs); !errors.Is(err, errUsage) {
		t.Errorf("run() without a task = %v, want errUsage", err)
	}
	if err := run([]string{taskCloseWeeks}, &logs); err == nil || errors.Is(err, errLogged) {
		t.Errorf("run() without a database = %v, want the configuration error", err)
	}
	if logs.Len() != 0 {
		t.Errorf("logged %q, want nothing", logs.String())
	}
}

// The end of a task is logged as a failure when the task returns an error,
// with its partial counters, and as done otherwise. The error text is not
// logged here: run logs it, once.
func TestLogTaskResult(t *testing.T) {
	tests := []struct {
		name      string
		err       error
		wantMsg   string
		wantLevel string
	}{
		{name: "success", wantMsg: "task done", wantLevel: "INFO"},
		{name: "failure", err: errors.New("challenge c-1: boom"), wantMsg: "task failed", wantLevel: "ERROR"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&buf, nil))
			logTaskResult(context.Background(), logger, taskCloseWeeks, tt.err, slog.Int("challenges", 3))

			lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
			if len(lines) != 1 {
				t.Fatalf("logged %d lines, want 1: %q", len(lines), buf.String())
			}
			var entry struct {
				Msg        string `json:"msg"`
				Level      string `json:"level"`
				Task       string `json:"task"`
				Challenges int    `json:"challenges"`
			}
			if err := json.Unmarshal([]byte(lines[0]), &entry); err != nil {
				t.Fatalf("decode %q: %v", lines[0], err)
			}
			if entry.Msg != tt.wantMsg || entry.Level != tt.wantLevel {
				t.Fatalf("logged %q at %s, want %q at %s", entry.Msg, entry.Level, tt.wantMsg, tt.wantLevel)
			}
			if entry.Task != taskCloseWeeks || entry.Challenges != 3 {
				t.Fatalf("attributes = task %q, challenges %d; want %q, 3", entry.Task, entry.Challenges, taskCloseWeeks)
			}
			if strings.Contains(lines[0], "c-1") {
				t.Fatalf("logged the error text: %s", lines[0])
			}
		})
	}
}

// fakeServices records which service a task called.
type fakeServices struct{ called []string }

func (f *fakeServices) CloseWeeks(context.Context) (closure.Result, error) {
	f.called = append(f.called, "CloseWeeks")
	return closure.Result{}, nil
}

func (f *fakeServices) FinalizeChallenges(context.Context) (closure.FinalizeResult, error) {
	f.called = append(f.called, "FinalizeChallenges")
	return closure.FinalizeResult{}, nil
}

func (f *fakeServices) RetryAuth0Deletions(context.Context) (user.RetryResult, error) {
	f.called = append(f.called, "RetryAuth0Deletions")
	return user.RetryResult{}, nil
}

func (f *fakeServices) PurgeDeletedSubjects(context.Context) (int64, error) {
	f.called = append(f.called, "PurgeDeletedSubjects")
	return 0, nil
}

// TestTasksMatchTheContract: the tasks of the worker are those of the enum of
// the contract, which the admin dashboard lists (internal/admin): a task added
// on one side only fails.
func TestTasksMatchTheContract(t *testing.T) {
	spec, err := api.GetSpec()
	if err != nil {
		t.Fatal(err)
	}
	enum := spec.Components.Schemas["AdminWorkerTask"].Value.Properties["task"].Value.Enum
	runs := taskRuns()
	if len(runs) != len(enum) {
		t.Fatalf("the worker has %d tasks, the contract %v", len(runs), enum)
	}
	for _, task := range enum {
		if name, ok := task.(string); !ok || runs[name] == nil {
			t.Errorf("task %v of the contract is not one of the worker", task)
		}
	}
}

// TestTaskRuns: each task runs its own service, and only it; every task has
// a run, and parseTask accepts those tasks only.
func TestTaskRuns(t *testing.T) {
	want := map[string]string{
		taskCloseWeeks:           "CloseWeeks",
		taskFinalizeChallenges:   "FinalizeChallenges",
		taskRetryAuth0Deletions:  "RetryAuth0Deletions",
		taskPurgeDeletedSubjects: "PurgeDeletedSubjects",
	}
	runs := taskRuns()
	if len(runs) != len(want) {
		t.Fatalf("%d tasks have a run, want %d", len(runs), len(want))
	}
	for task, method := range want {
		t.Run(task, func(t *testing.T) {
			services := &fakeServices{}
			deps := taskDeps{closure: services, deletions: services, logger: slog.New(slog.NewJSONHandler(io.Discard, nil))}
			if err := runs[task](t.Context(), deps); err != nil {
				t.Fatal(err)
			}
			if len(services.called) != 1 || services.called[0] != method {
				t.Fatalf("%s called %v, want %s only", task, services.called, method)
			}
			if got, err := parseTask([]string{task}); err != nil || got != task {
				t.Fatalf("parseTask(%s) = %q, %v", task, got, err)
			}
		})
	}
}
