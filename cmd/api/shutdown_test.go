package main

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

// TestStopServer: a request still running when the delay of the shutdown
// ends is cancelled and its connection closed, so that the request stops
// and the shutdown returns, with its error logged; without one, the stop
// is clean.
func TestStopServer(t *testing.T) {
	tests := []struct {
		name    string
		running bool
	}{
		{name: "a request longer than the delay", running: true},
		{name: "no request"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			started, stopped := make(chan struct{}), make(chan struct{})
			requests, cancelRequests := context.WithCancel(t.Context())
			defer cancelRequests()
			srv := &http.Server{
				ReadHeaderTimeout: time.Second,
				BaseContext:       func(net.Listener) context.Context { return requests },
				Handler: http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
					close(started)
					<-r.Context().Done() // as a query waits for its context
					close(stopped)
				}),
			}
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			go func() { _ = srv.Serve(listener) }()
			if tt.running {
				go func() {
					// A body never read: closing the connection alone would
					// not cancel the request.
					resp, err := http.Post("http://"+listener.Addr().String(), "application/json", strings.NewReader(`{"title": "Run"}`))
					if err == nil {
						_ = resp.Body.Close()
					}
				}()
				<-started
			}

			var logs bytes.Buffer
			err = stopServer(srv, cancelRequests, 50*time.Millisecond, slog.New(slog.NewJSONHandler(&logs, nil)))
			if tt.running {
				if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(logs.String(), "server closed") {
					t.Fatalf("stopServer() = %v, logs %s; want the delay exceeded and the close logged", err, logs.String())
				}
				select {
				case <-stopped:
				case <-time.After(5 * time.Second):
					t.Fatal("the running request was not stopped")
				}
				return
			}
			if err != nil || !strings.Contains(logs.String(), "server stopped") {
				t.Fatalf("stopServer() = %v, logs %s; want a clean stop", err, logs.String())
			}
		})
	}
}
