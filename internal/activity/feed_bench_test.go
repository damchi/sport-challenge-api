//go:build integration

package activity

import (
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/damchi/sport-challenge-api/internal/platform/db"
	"github.com/damchi/sport-challenge-api/internal/platform/db/testdb"
)

// BenchmarkFeed5000 measures a page of the feed of a challenge of 5 000
// participants, 12 weeks, 5 activities a week each (300 000 activities): the
// first page, one in the middle, and that of a single user.
func BenchmarkFeed5000(b *testing.B) {
	pool := testdb.New(b)
	gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		b.Fatal(err)
	}
	start := time.Date(2026, 3, 2, 5, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 0, 84)
	if _, err := pool.Exec(b.Context(), `INSERT INTO users (auth_subject) SELECT 'bench|' || n FROM generate_series(1, 5000) n`); err != nil {
		b.Fatal(err)
	}
	if _, err := pool.Exec(b.Context(), `INSERT INTO activities (user_id, sport_code, started_at, duration_seconds, distance_meters)
		SELECT u.id, 'run', $1::timestamptz + (week * 7 + day) * interval '1 day' + (random() * 50000)::int * interval '1 second', 1800, 5000
		FROM users u, generate_series(0, 11) week, generate_series(0, 4) day`, start); err != nil {
		b.Fatal(err)
	}
	if _, err := pool.Exec(b.Context(), `ANALYZE`); err != nil {
		b.Fatal(err)
	}
	var ids []string
	if err := pool.QueryRow(b.Context(), `SELECT array_agg(id::text) FROM users`).Scan(&ids); err != nil {
		b.Fatal(err)
	}
	repo := NewRepository(gdb)
	middle := &Position{}
	if err := pool.QueryRow(b.Context(), `SELECT started_at, id::text FROM activities ORDER BY started_at DESC, id DESC OFFSET 150000 LIMIT 1`).
		Scan(&middle.StartedAt, &middle.ID); err != nil {
		b.Fatal(err)
	}
	for _, bench := range []struct {
		name  string
		query ListQuery
	}{
		{"first page", ListQuery{UserIDs: ids, From: &start, To: &end, Limit: 21}},
		{"middle page", ListQuery{UserIDs: ids, From: &start, To: &end, Limit: 21, After: middle}},
		{"one user", ListQuery{UserIDs: ids[:1], From: &start, To: &end, Limit: 21}},
	} {
		b.Run(bench.name, func(b *testing.B) {
			for b.Loop() {
				rows, err := repo.List(b.Context(), bench.query)
				if err != nil || len(rows) != 21 {
					b.Fatalf("%d activities, %v", len(rows), err)
				}
			}
		})
	}
}
