package logging

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func TestNewIsCloudLoggingCompatible(t *testing.T) {
	tests := []struct {
		level    slog.Level
		severity string
	}{
		{slog.LevelDebug, "DEBUG"},
		{slog.LevelInfo, "INFO"},
		{slog.LevelWarn, "WARNING"},
		{slog.LevelError, "ERROR"},
	}
	for _, tt := range tests {
		t.Run(tt.severity, func(t *testing.T) {
			var out bytes.Buffer
			New(&out, slog.LevelDebug, "api").Log(t.Context(), tt.level, "hello")

			var line map[string]any
			if err := json.Unmarshal(out.Bytes(), &line); err != nil {
				t.Fatalf("not JSON: %q", out.String())
			}
			if line["severity"] != tt.severity || line["message"] != "hello" || line["time"] == nil {
				t.Fatalf("line = %v, want severity %s, message and time", line, tt.severity)
			}
			if ts, _ := line["time"].(string); !strings.HasSuffix(ts, "Z") {
				t.Fatalf("time = %v, want UTC", line["time"])
			}
			if _, ok := line["level"]; ok {
				t.Fatalf("line still has level: %v", line)
			}
		})
	}
}

// TestNewKeepsUserAttributesNamedLikeBuiltIns: an attribute named time or
// level whose value is not an instant or a level is the caller's: kept as
// it is, never turned into the built-in field (nor a panic).
func TestNewKeepsUserAttributesNamedLikeBuiltIns(t *testing.T) {
	var out bytes.Buffer
	New(&out, slog.LevelDebug, "api").Info("hello", "time", "12:00", "level", "high")
	line := out.String()
	for _, want := range []string{`"time":"12:00"`, `"level":"high"`, `"severity":"INFO"`, `"message":"hello"`} {
		if !strings.Contains(line, want) {
			t.Fatalf("line = %s, want %s", line, want)
		}
	}
	if strings.Count(line, `"severity"`) != 1 {
		t.Fatalf("line = %s, want one severity", line)
	}
}

func TestNewFiltersBelowLevel(t *testing.T) {
	var out bytes.Buffer
	New(&out, slog.LevelWarn, "api").Info("hidden")
	if out.Len() != 0 {
		t.Fatalf("info written at warn level: %q", out.String())
	}
}

func TestNewReportsErrorsToErrorReporting(t *testing.T) {
	tests := []struct {
		level    slog.Level
		reported bool
	}{
		{slog.LevelDebug, false},
		{slog.LevelInfo, false},
		{slog.LevelWarn, false},
		{slog.LevelError, true},
	}
	for _, tt := range tests {
		t.Run(tt.level.String(), func(t *testing.T) {
			var out bytes.Buffer
			New(&out, slog.LevelDebug, "worker").With("request_id", "r1").Log(t.Context(), tt.level, "boom", "challenge_id", "c1")

			var line map[string]any
			if err := json.Unmarshal(out.Bytes(), &line); err != nil {
				t.Fatalf("not JSON: %q", out.String())
			}
			marker, hasMarker := line["@type"]
			service, _ := line["serviceContext"].(map[string]any)
			if hasMarker != tt.reported || (service["service"] == "worker") != tt.reported {
				t.Fatalf("line = %v, want reported %v", line, tt.reported)
			}
			if tt.reported && marker != errorEventType {
				t.Fatalf("@type = %v, want %s", marker, errorEventType)
			}
			if tt.reported {
				// Error Reporting needs a stack trace or the place of the call.
				location, _ := line["context"].(map[string]any)["reportLocation"].(map[string]any)
				file, _ := location["filePath"].(string)
				function, _ := location["functionName"].(string)
				if !strings.HasSuffix(file, "logging_test.go") || !strings.Contains(function, "TestNewReportsErrorsToErrorReporting") || location["lineNumber"] == nil {
					t.Fatalf("reportLocation = %v, want the file, line and function of the log call", location)
				}
			} else if _, ok := line["context"]; ok {
				t.Fatalf("line = %v, a line below ERROR must not carry a context", line)
			}
			// The other attributes stay where they were.
			if line["request_id"] != "r1" || line["challenge_id"] != "c1" || line["message"] != "boom" {
				t.Fatalf("line = %v lost an attribute", line)
			}
		})
	}
}

func TestNewAddsTheRequestIDOfTheContext(t *testing.T) {
	for _, level := range []slog.Level{slog.LevelWarn, slog.LevelError} {
		var out bytes.Buffer
		logger := New(&out, slog.LevelDebug, "api")
		ctx := WithRequestID(t.Context(), "r1")
		logger.Log(ctx, level, "boom")
		logger.Log(ctx, level, "boom", "request_id", "r1")
		logger.Log(t.Context(), level, "boom")
		lines := strings.Split(strings.TrimSpace(out.String()), "\n")
		for index, want := range []int{1, 1, 0} {
			if got := strings.Count(lines[index], `"request_id":"r1"`); got != want {
				t.Errorf("%s: %d request_id, want %d: %s", level, got, want, lines[index])
			}
		}
	}
}

func TestNewKeepsTheErrorReportingFieldsAtTheRootInsideAGroup(t *testing.T) {
	var out bytes.Buffer
	New(&out, slog.LevelDebug, "api").WithGroup("g").Error("boom", "k", "v")

	var line map[string]any
	if err := json.Unmarshal(out.Bytes(), &line); err != nil {
		t.Fatalf("not JSON: %q", out.String())
	}
	service, _ := line["serviceContext"].(map[string]any)
	_, hasLocation := line["context"].(map[string]any)["reportLocation"]
	if line["@type"] != errorEventType || service["service"] != "api" || !hasLocation {
		t.Fatalf("line = %v, want @type, serviceContext and context.reportLocation at the root", line)
	}
	if group, _ := line["g"].(map[string]any); group["k"] != "v" {
		t.Fatalf("line = %v, want the attribute k inside the group g", line)
	}
}

func TestNewReplaysAttributesBeforeAndAfterAGroup(t *testing.T) {
	var out bytes.Buffer
	logger := New(&out, slog.LevelDebug, "api").With("before", "b").WithGroup("g").With("inside", "i")
	logger.Error("boom", "k", "v")

	var line map[string]any
	if err := json.Unmarshal(out.Bytes(), &line); err != nil {
		t.Fatalf("not JSON: %q", out.String())
	}
	group, _ := line["g"].(map[string]any)
	if line["before"] != "b" || group["inside"] != "i" || group["k"] != "v" || line["@type"] != errorEventType {
		t.Fatalf("line = %v, want before at the root, inside and k in g, and @type at the root", line)
	}
}

func TestNewReportsARecordWithoutACallSite(t *testing.T) {
	var out bytes.Buffer
	// A record built by hand has no program counter: it must still be written.
	record := slog.NewRecord(time.Now(), slog.LevelError, "boom", 0)
	if err := New(&out, slog.LevelDebug, "api").Handler().Handle(t.Context(), record); err != nil {
		t.Fatalf("handle: %v", err)
	}

	var line map[string]any
	if err := json.Unmarshal(out.Bytes(), &line); err != nil {
		t.Fatalf("not JSON: %q", out.String())
	}
	if line["@type"] != errorEventType || line["message"] != "boom" {
		t.Fatalf("line = %v, want an error event", line)
	}
}
