//go:build integration

package leaderboard

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/platform/auth"
	"github.com/damchi/sport-challenge-api/internal/platform/clock"
	"github.com/damchi/sport-challenge-api/internal/platform/db"
	"github.com/damchi/sport-challenge-api/internal/platform/db/testdb"
	"github.com/damchi/sport-challenge-api/internal/scoring"
)

// staticChallenge gives the same challenge to every actor: the rights are
// the challenge module's, run end to end by cmd/api.
type staticChallenge Challenge

func (s staticChallenge) Challenge(context.Context, auth.Actor, string) (Challenge, error) {
	return Challenge(s), nil
}

type seed struct {
	t    *testing.T
	pool *pgxpool.Pool
}

func (s seed) exec(sql string, args ...any) {
	s.t.Helper()
	if _, err := s.pool.Exec(s.t.Context(), sql, args...); err != nil {
		s.t.Fatal(err)
	}
}

func (s seed) user(subject string) string {
	s.t.Helper()
	var id string
	if err := s.pool.QueryRow(s.t.Context(), "INSERT INTO users (auth_subject, pseudo) VALUES ($1, $1) RETURNING id", subject).Scan(&id); err != nil {
		s.t.Fatal(err)
	}
	return id
}

func (s seed) activity(user, sport string, started time.Time, seconds int, distance *int, deleted bool) {
	s.t.Helper()
	var deletedAt *time.Time
	if deleted {
		deletedAt = &started
	}
	s.exec(`INSERT INTO activities (user_id, sport_code, started_at, duration_seconds, distance_meters, deleted_at)
		VALUES ($1, $2, $3, $4, $5, $6)`, user, sport, started, seconds, distance, deletedAt)
}

func TestGetFromTheDatabase(t *testing.T) {
	pool := testdb.New(t)
	gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s := seed{t: t, pool: pool}
	loc := toronto(t)
	start := time.Date(2026, 6, 1, 0, 0, 0, 0, loc)
	end := start.AddDate(0, 0, 14)
	at := func(day, hour int) time.Time { return time.Date(2026, 6, day, hour, 0, 0, 0, loc) }

	runner, walker, quitter, stranger := s.user("runner"), s.user("walker"), s.user("quitter"), s.user("stranger")
	// Deleted accounts: one deleted after the end (still active here), one
	// that abandoned when it was deleted. Neither is listed.
	gone, goneQuitter := s.user("gone"), s.user("gone-quitter")
	s.exec("UPDATE users SET anonymized_at = now(), pseudo = NULL WHERE id IN ($1, $2)", gone, goneQuitter)
	var challengeID, other string
	for _, id := range []*string{&challengeID, &other} {
		if err := pool.QueryRow(t.Context(), `INSERT INTO challenges (title, visibility, timezone, starts_at, ends_at, created_by)
			VALUES ('Summer', 'public', 'America/Toronto', $1, $2, $3) RETURNING id`, start, end, runner).Scan(id); err != nil {
			t.Fatal(err)
		}
	}
	s.exec("INSERT INTO participants (challenge_id, user_id, joined_at) VALUES ($1, $2, $3), ($1, $4, $3)", challengeID, runner, start, walker)
	s.exec("INSERT INTO participants (challenge_id, user_id, status, joined_at, abandoned_at) VALUES ($1, $2, 'abandoned', $3, $4)", challengeID, quitter, start, at(5, 0))
	s.exec("INSERT INTO participants (challenge_id, user_id, joined_at) VALUES ($1, $2, $3)", challengeID, gone, start)
	s.exec("INSERT INTO participants (challenge_id, user_id, status, joined_at, abandoned_at) VALUES ($1, $2, 'abandoned', $3, $4)", challengeID, goneQuitter, start, at(5, 0))
	// The runner also takes part in another challenge over the same weeks: the
	// activities must not come twice, nor those of someone who is not here.
	s.exec("INSERT INTO participants (challenge_id, user_id, joined_at) VALUES ($1, $2, $3), ($1, $4, $3)", other, runner, start, stranger)

	km := func(m int) *int { return &m }
	s.activity(runner, "run", at(2, 7), 3600, km(10000), false)
	s.activity(runner, "run", at(9, 7), 3600, km(12000), false)
	s.activity(runner, "ride", at(3, 7), 1800, km(20000), false)
	s.activity(runner, "run", at(4, 7), 3600, km(50000), true)             // deleted
	s.activity(runner, "run", start.Add(-time.Second), 3600, km(1), false) // before the window
	s.activity(runner, "run", end, 3600, km(1), false)                     // at the end: out
	s.activity(walker, "walk", at(2, 8), 7200, km(4000), false)
	s.activity(walker, "yoga", at(3, 8), 3600, nil, false)
	s.activity(walker, "walk", start, 600, km(1000), false)       // at the start: in
	s.activity(quitter, "run", at(2, 9), 3600, km(99000), false)  // abandoned: no longer counts
	s.activity(stranger, "run", at(2, 9), 3600, km(99000), false) // in no participation here
	s.activity(gone, "run", at(2, 9), 3600, km(99000), false)     // deleted account: no longer counts

	c := Challenge{
		ID: challengeID, Timezone: "America/Toronto", StartsAt: start.UTC(), EndsAt: end.UTC(), ReferenceSport: "run",
		Categories: []Category{
			{Type: CategoryCumulativeTime},
			{Type: CategoryCumulativeDistance},
			{Type: CategoryElimination, Sport: "run", StepMeters: 2000},
		},
	}
	svc := NewService(staticChallenge(c), fakeProfiles{}, NewRepository(gdb), clock.NewFake(end), 24*time.Hour)

	got, err := svc.Get(t.Context(), auth.Actor{ID: runner}, challengeID)
	if err != nil {
		t.Fatal(err)
	}
	want := []struct {
		Type    string
		Entries []scoring.Entry
	}{
		{Type: CategoryCumulativeTime, Entries: []scoring.Entry{
			// The 2 h walk of 4 km counts 1 h at 4 km/h (README §2.4 bis).
			{UserID: runner, Rank: 1, Value: 9000}, {UserID: walker, Rank: 2, Value: 7800}, {UserID: quitter, Abandoned: true},
		}},
		{Type: CategoryCumulativeDistance, Entries: []scoring.Entry{
			// 22 km run, and the 20 km ride at 0.3 (README §2.4).
			{UserID: runner, Rank: 1, Value: 28000}, {UserID: walker, Rank: 2, Value: 5000}, {UserID: quitter, Abandoned: true},
		}},
		{Type: CategoryElimination, Entries: []scoring.Entry{
			{UserID: runner, Rank: 1, Value: 22000}, {UserID: walker, Rank: 2}, {UserID: quitter, Abandoned: true},
		}},
	}
	// The live progress of the elimination category has its own tests.
	plain := make([]struct {
		Type    string
		Entries []scoring.Entry
	}, len(got.Categories))
	for i, category := range got.Categories {
		plain[i].Type = category.Type
		for _, r := range category.Entries {
			r.Progress = nil
			plain[i].Entries = append(plain[i].Entries, r.Entry)
		}
	}
	if !reflect.DeepEqual(plain, want) {
		t.Fatalf("Get() = %+v, want %+v", plain, want)
	}
}

// TestGetServesTheSnapshotsOfAnEndedChallenge: once the challenge is over and
// its results are frozen, the ranking is the snapshot: an activity added to
// the table afterwards (the weeks are locked by the API, not by the table)
// changes nothing.
func TestGetServesTheSnapshotsOfAnEndedChallenge(t *testing.T) {
	pool := testdb.New(t)
	gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s := seed{t: t, pool: pool}
	start := time.Date(2026, 6, 1, 0, 0, 0, 0, toronto(t))
	end := start.AddDate(0, 0, 14)
	runner := s.user("runner")
	var challengeID, timeCategory string
	if err := pool.QueryRow(t.Context(), `INSERT INTO challenges (title, visibility, timezone, starts_at, ends_at, created_by)
		VALUES ('Summer', 'public', 'America/Toronto', $1, $2, $3) RETURNING id`, start, end, runner).Scan(&challengeID); err != nil {
		t.Fatal(err)
	}
	s.exec("INSERT INTO participants (challenge_id, user_id, joined_at) VALUES ($1, $2, $3)", challengeID, runner, start)
	if err := pool.QueryRow(t.Context(), "INSERT INTO categories (challenge_id, type, position) VALUES ($1, 'cumulative_time', 1) RETURNING id", challengeID).Scan(&timeCategory); err != nil {
		t.Fatal(err)
	}
	s.activity(runner, "run", start.Add(time.Hour), 3600, nil, false)

	c := Challenge{
		ID: challengeID, Timezone: "America/Toronto", StartsAt: start.UTC(), EndsAt: end.UTC(),
		Categories: []Category{{Type: CategoryCumulativeTime}},
	}
	fake := clock.NewFake(end)
	svc := NewService(staticChallenge(c), fakeProfiles{}, NewRepository(gdb), fake, 24*time.Hour)
	valueOf := func() (int, time.Time) {
		t.Helper()
		got, err := svc.Get(t.Context(), auth.Actor{ID: runner}, challengeID)
		if err != nil {
			t.Fatal(err)
		}
		return got.Categories[0].Entries[0].Value, got.ComputedAt
	}

	// The worker has not run: computed from the activities.
	if v, _ := valueOf(); v != 3600 {
		t.Fatalf("value = %d, want 3600 computed", v)
	}

	frozenAt := end.Add(time.Hour).UTC()
	s.exec(`INSERT INTO result_snapshot (category_id, challenge_id, category_type, payload, created_at) VALUES ($1, $2, 'cumulative_time', $3, $4)`,
		timeCategory, challengeID, `{"entries":[{"user_id":"`+runner+`","rank":1,"value":3600,"abandoned":false}]}`, frozenAt)
	s.activity(runner, "run", start.Add(2*time.Hour), 7200, nil, false)
	fake.Set(end.AddDate(0, 1, 0))

	if v, at := valueOf(); v != 3600 || !at.Equal(frozenAt) {
		t.Fatalf("value = %d at %s, want the snapshot 3600 at %s", v, at, frozenAt)
	}

	// An account deleted since is left out, even with a name served (the
	// database tells, not the names); a runner without a name stays.
	gone := s.user("gone")
	s.exec(`UPDATE result_snapshot SET payload = $2 WHERE category_id = $1`, timeCategory,
		`{"entries":[{"user_id":"`+gone+`","rank":1,"value":9000},{"user_id":"`+runner+`","rank":2,"value":3600}]}`)
	s.exec("UPDATE users SET anonymized_at = now() WHERE id = $1", gone)
	named := NewService(staticChallenge(c), fakeProfiles{names: map[string]Name{gone: {Pseudo: pseudo("gone")}}}, NewRepository(gdb), fake, 24*time.Hour)
	got, err := named.Get(t.Context(), auth.Actor{ID: runner}, challengeID)
	if err != nil {
		t.Fatal(err)
	}
	if e := got.Categories[0].Entries; len(e) != 1 || e[0].UserID != runner || e[0].Rank != 1 {
		t.Fatalf("entries = %+v, want the runner alone, first", e)
	}
}

// TestActivitiesGiveTheRankingsOfTheRawActivities checks that the totals of
// Activities (per participant, sport and week, SC-API-082) rank exactly as the
// raw activities do, for the three scorers, at every instant that matters: a
// varied data set over 4 weeks across the spring time change in Toronto, with
// several activities per week and sport, sports with and without distance,
// an optional distance left empty, a deleted activity and the first and last
// instants of each week.
func TestActivitiesGiveTheRankingsOfTheRawActivities(t *testing.T) {
	pool := testdb.New(t)
	gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s := seed{t: t, pool: pool}
	loc := toronto(t)
	start := scoring.StartOfDay(2026, 3, 2, loc) // the time changes on March 8, in week 1
	end := scoring.StartOfDay(2026, 3, 30, loc)
	users := []string{s.user("u1"), s.user("u2"), s.user("u3"), s.user("u4")}
	var challengeID string
	if err := pool.QueryRow(t.Context(), `INSERT INTO challenges (title, visibility, timezone, starts_at, ends_at, created_by)
		VALUES ('Spring', 'public', 'America/Toronto', $1, $2, $3) RETURNING id`, start, end, users[0]).Scan(&challengeID); err != nil {
		t.Fatal(err)
	}
	for _, u := range users {
		s.exec("INSERT INTO participants (challenge_id, user_id, joined_at) VALUES ($1, $2, $3)", challengeID, u, start)
	}
	w := scoring.Window{Start: start, End: end, Location: loc}
	// u4 abandons once week 2 is locked: the points category keeps it in
	// weeks 1 and 2, the others no longer count it.
	s.exec("UPDATE participants SET status = 'abandoned', abandoned_at = $1 WHERE user_id = $2", w.WeekLocksAt(2).Add(time.Hour), users[3])
	km := func(m int) *int { return &m }
	for i, u := range users {
		for n := 1; n <= 4; n++ {
			from, to := w.WeekBounds(n)
			s.activity(u, "run", from, 1800+i, km(5000+1000*n+i), false)                   // first instant of the week
			s.activity(u, "run", to.Add(-time.Second), 1200, km(2000*(i+1)), false)        // last instant of the week
			s.activity(u, "ride", from.Add(30*time.Hour), 3600, km(20000+i*n), false)      // another sport
			s.activity(u, scoring.CrossFitSport, from.Add(50*time.Hour), 2700, nil, false) // no distance
			// A walk capped at 4 km/h for u1 to u3 (u1's under 20 min once capped), not for u4.
			s.activity(u, "walk", from.Add(60*time.Hour), 2400+60*i, km(1200+600*i), false)
			// Optional distance left empty (a sport typed by hand needs its label).
			s.exec(`INSERT INTO activities (user_id, sport_code, sport_label, started_at, duration_seconds) VALUES ($1, 'other', 'Padel', $2, 600)`, u, from.Add(70*time.Hour))
			s.activity(u, "run", from.Add(90*time.Hour), 900, km(7000), i == 2) // deleted for u3
			if i == 0 {                                                         // u1 runs 3 km more each week: never eliminated
				s.activity(u, "run", from.Add(110*time.Hour), 900, km(3000*n), false)
			}
		}
	}
	s.activity(users[0], "run", start.Add(-time.Second), 3600, km(99000), false) // before the window
	s.activity(users[1], "run", end, 3600, km(99000), false)                     // at the end, outside
	// Elevation gains on some runs and rides, none elsewhere.
	s.exec(`UPDATE activities SET elevation_gain_meters = distance_meters / 40 WHERE sport_code IN ('run', 'ride') AND duration_seconds <> 1200`)

	repo := NewRepository(gdb)
	participantsOf, err := repo.ParticipantsOf(t.Context(), []string{challengeID})
	if err != nil {
		t.Fatal(err)
	}
	participants := participantsOf[challengeID]
	// The raw activities, as Activities read them before SC-API-082, those of
	// the abandoned participant included (the scorers do not count them but
	// in the weeks the points category keeps); each is its own group of
	// sessions, its distance weighed by the factor of its sport in a run
	// challenge, rounded per activity (README §2.4), the run real, and its
	// duration capped by the pace cap of its sport (README §2.4 bis).
	const minSession = 1200
	rideFactor := scoring.DistanceFactors(map[string]int{"run": scoring.FactorScale, "ride": 30}, "run")["ride"]
	walkPace := scoring.PaceCaps(map[string]int{"walk": 900}, "run")["walk"]
	rows, err := pool.Query(t.Context(), `SELECT a.user_id, a.sport_code, a.started_at, a.duration_seconds, a.distance_meters, a.elevation_gain_meters
		FROM participants p JOIN activities a ON a.user_id = p.user_id
		WHERE p.challenge_id = $1 AND a.deleted_at IS NULL AND a.started_at >= $2 AND a.started_at < $3`,
		challengeID, start, end)
	if err != nil {
		t.Fatal(err)
	}
	var raw []scoring.Activity
	for rows.Next() {
		var a scoring.Activity
		if err := rows.Scan(&a.UserID, &a.SportCode, &a.StartedAt, &a.DurationSeconds, &a.DistanceMeters, &a.ElevationMeters); err != nil {
			t.Fatal(err)
		}
		a.StartedAt = a.StartedAt.UTC()
		a.FastestSeconds, a.FastestMeters = a.DurationSeconds, a.DistanceMeters
		if a.SportCode == "walk" {
			a.DurationSeconds = scoring.CapSeconds(a.DurationSeconds, a.DistanceMeters, walkPace)
		}
		if a.SportCode == "ride" && a.DistanceMeters != nil {
			weighed := scoring.WeighMeters(*a.DistanceMeters, rideFactor)
			a.DistanceMeters = &weighed
		}
		a.LongestSeconds, a.LongestMeters = a.DurationSeconds, a.DistanceMeters
		if a.DurationSeconds >= minSession {
			a.Sessions = 1
		}
		raw = append(raw, a)
	}
	if rows.Err() != nil {
		t.Fatal(rows.Err())
	}
	totalsOf, err := repo.ActivitiesOf(t.Context(), []Scope{{ChallengeID: challengeID, Window: w, ReferenceSport: "run", WeeklySport: "run", Elevation: true}})
	if err != nil {
		t.Fatal(err)
	}
	totals := totalsOf[challengeID]
	if len(totals) >= len(raw) {
		t.Fatalf("%d totals for %d raw activities, want fewer rows", len(totals), len(raw))
	}
	// Without an elimination category, nothing is summed per week.
	noWeeklyOf, err := repo.ActivitiesOf(t.Context(), []Scope{{ChallengeID: challengeID, Window: w, ReferenceSport: "run", WeeklySport: ""}})
	if err != nil {
		t.Fatal(err)
	}
	noWeekly := noWeeklyOf[challengeID]
	// With a points category, every sport is grouped per week.
	groupsOf, err := repo.ActivitiesOf(t.Context(), []Scope{{ChallengeID: challengeID, Window: w, ReferenceSport: "run", WeeklySport: "run", Points: &PointsRead{MinSessionSeconds: minSession}, Elevation: true}})
	if err != nil {
		t.Fatal(err)
	}
	groups := groupsOf[challengeID]
	// With an overall ranking, every sport is summed per week.
	everyWeekOf, err := repo.ActivitiesOf(t.Context(), []Scope{{ChallengeID: challengeID, Window: w, ReferenceSport: "run", WeeklySport: "run", Elevation: true, EveryWeek: true}})
	if err != nil {
		t.Fatal(err)
	}
	everyWeek := everyWeekOf[challengeID]
	if len(groups) >= len(raw) || len(groups) <= len(totals) {
		t.Fatalf("%d groups for %d raw activities and %d totals, want between", len(groups), len(raw), len(totals))
	}
	elimination := scoring.Elimination{Sport: "run", StepMeters: 1500}
	points := scoring.Points{
		Criteria: []string{scoring.CriterionLongestDuration, scoring.CriterionLongestDistance, scoring.CriterionSessionCount},
		Podium:   5,
	}
	weeklyElevation := scoring.Points{Criteria: []string{scoring.CriterionWeeklyElevation}, Podium: 5}
	fastestRun := scoring.Points{Criteria: []string{scoring.CriterionFastestRun}, Podium: 5}
	scorers := []struct {
		name   string
		scorer scoring.Scorer
		totals []scoring.Activity
	}{
		{"time", scoring.Duration{}, totals},
		{"distance", scoring.Distance{}, totals},
		{"elimination", elimination, totals},
		{"time, no elimination category", scoring.Duration{}, noWeekly},
		{"distance, no elimination category", scoring.Distance{}, noWeekly},
		{"time, points category", scoring.Duration{}, groups},
		{"distance, points category", scoring.Distance{}, groups},
		{"elimination, points category", elimination, groups},
		{"points", points, groups},
		{"points, weekly elevation", weeklyElevation, groups},
		{"points, fastest run", fastestRun, groups},
		{"elevation", scoring.Elevation{}, totals},
		{"elevation, points category", scoring.Elevation{}, groups},
		{"time, every week", scoring.Duration{}, everyWeek},
		{"distance, every week", scoring.Distance{}, everyWeek},
		{"elimination, every week", elimination, everyWeek},
		{"elevation, every week", scoring.Elevation{}, everyWeek},
	}
	instants := []time.Time{start.Add(-time.Hour), end, end.Add(24 * time.Hour)}
	for n := 1; n <= 4; n++ {
		from, weekEnd := w.WeekBounds(n)
		instants = append(instants, from.Add(3*24*time.Hour), weekEnd.Add(-time.Second), weekEnd)
		// Around the lock, when the points of the week are acquired.
		instants = append(instants, w.WeekLocksAt(n).Add(-time.Second), w.WeekLocksAt(n))
	}
	for _, sc := range scorers {
		for _, now := range instants {
			w.Now = now
			want, got := sc.scorer.Score(w, participants, raw), sc.scorer.Score(w, participants, sc.totals)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("%s at %s: totals give %+v, raw activities %+v", sc.name, now, got, want)
			}
		}
	}
	// The weekly rankings of the overall ranking, the abandoned participant
	// ranked in weeks 1 and 2, rank the same from the sums of every week.
	for _, now := range instants {
		w.Now = now
		for _, scorer := range []scoring.Scorer{scoring.Duration{}, scoring.Distance{}, scoring.Elevation{}} {
			if got, want := scoring.WeekRankings(scorer, w, participants, everyWeek), scoring.WeekRankings(scorer, w, participants, raw); !reflect.DeepEqual(got, want) {
				t.Fatalf("week rankings of %T at %s: sums give %+v, raw activities %+v", scorer, now, got, want)
			}
		}
		if got, want := elimination.WeekRankings(w, participants, everyWeek), elimination.WeekRankings(w, participants, raw); !reflect.DeepEqual(got, want) {
			t.Fatalf("elimination week rankings at %s: sums give %+v, raw activities %+v", now, got, want)
		}
	}
	// The data set must judge something: at the end, someone is eliminated
	// and someone is not.
	w.Now = end
	var eliminated, survivors int
	for _, e := range elimination.Score(w, participants, raw) {
		if e.Progress != nil && e.Progress.Status == scoring.StatusEliminated {
			eliminated++
		} else {
			survivors++
		}
	}
	if eliminated == 0 || survivors == 0 {
		t.Fatalf("%d eliminated, %d survivors: want both, or the comparison proves little", eliminated, survivors)
	}
	// The elevation gains must rank someone.
	if e := (scoring.Elevation{}).Score(w, participants, raw); e[0].Value == 0 {
		t.Fatalf("elevation ranking %+v: want gains, or the comparison proves little", e)
	}
	// The weekly elevation must score too.
	if e := weeklyElevation.Score(w, participants, raw); e[0].Value == 0 {
		t.Fatalf("weekly elevation points %+v: want points, or the comparison proves little", e)
	}
	// So must the fastest run.
	if e := fastestRun.Score(w, participants, raw); e[0].Value == 0 {
		t.Fatalf("fastest run points %+v: want points, or the comparison proves little", e)
	}
	// And the points must differ, the abandoned participant's included.
	w.Now = w.WeekLocksAt(3)
	for _, e := range points.Score(w, participants, raw) {
		if !e.Abandoned && (e.Value == 0 || e.Provisional == nil) {
			t.Fatalf("points %+v: want each active participant to score, with provisional points", e)
		}
	}
}

// BenchmarkActivities5000 measures what one leaderboard read loads for a
// challenge of 5 000 participants over 12 weeks, 5 activities a week each
// (300 000 activities), as SC-API-082 asks: the raw activities, as before,
// the totals (per week for the runs, per sport for the rest), without and
// with the elevation gains (SC-API-169), and the groups of a challenge with a
// points category or an overall ranking (per week and sport, SC-API-136 and
// SC-API-688).
// Run on demand:
//
//	go test -tags integration -run '^$' -bench Activities5000 -benchtime 10x ./internal/leaderboard/
func BenchmarkActivities5000(b *testing.B) {
	pool := testdb.New(b)
	gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		b.Fatal(err)
	}
	loc, err := time.LoadLocation("America/Toronto")
	if err != nil {
		b.Fatal(err)
	}
	start := scoring.StartOfDay(2026, 3, 2, loc)
	end := scoring.StartOfDay(2026, 5, 25, loc)
	var challengeID string
	if err := pool.QueryRow(b.Context(), `WITH u AS (
			INSERT INTO users (auth_subject, pseudo) SELECT 'bench|' || g, 'bench_' || g FROM generate_series(1, 5000) g RETURNING id)
		INSERT INTO challenges (title, visibility, timezone, starts_at, ends_at, created_by)
		SELECT 'Bench', 'public', 'America/Toronto', $1, $2, (SELECT id FROM u LIMIT 1) RETURNING id`, start, end).Scan(&challengeID); err != nil {
		b.Fatal(err)
	}
	if _, err := pool.Exec(b.Context(), `INSERT INTO participants (challenge_id, user_id, joined_at) SELECT $1::uuid, id, $2::timestamptz FROM users`, challengeID, start); err != nil {
		b.Fatal(err)
	}
	// 5 activities a week per participant: 3 runs, a ride and a yoga session.
	// The runs and rides have an elevation gain.
	if _, err := pool.Exec(b.Context(), `INSERT INTO activities (user_id, sport_code, started_at, duration_seconds, distance_meters, elevation_gain_meters)
		SELECT u.id, s.sport, $1::timestamptz + (w * 7 + s.day) * interval '1 day' + interval '7 hours', 1800,
			CASE WHEN s.sport = 'yoga' THEN NULL ELSE 5000 + w * 100 END,
			CASE WHEN s.sport = 'yoga' THEN NULL ELSE 50 + w END
		FROM users u, generate_series(0, 11) w,
			(VALUES ('run', 0), ('run', 2), ('run', 4), ('ride', 1), ('yoga', 3)) AS s(sport, day)`, start); err != nil {
		b.Fatal(err)
	}
	if _, err := pool.Exec(b.Context(), `ANALYZE`); err != nil {
		b.Fatal(err)
	}
	repo := NewRepository(gdb)
	w := scoring.Window{Start: start, End: end, Location: loc}
	// As Activities read them before SC-API-082, through GORM.
	b.Run("raw activities", func(b *testing.B) {
		for b.Loop() {
			var rows []struct {
				UserID          string
				SportCode       string
				StartedAt       time.Time
				DurationSeconds int
				DistanceMeters  *int
			}
			err := gdb.WithContext(b.Context()).Raw(`SELECT a.user_id, a.sport_code, a.started_at, a.duration_seconds, a.distance_meters
				FROM participants p JOIN activities a ON a.user_id = p.user_id
				WHERE p.challenge_id = @id AND p.status = 'active' AND a.deleted_at IS NULL AND a.started_at >= @from AND a.started_at < @to`,
				map[string]any{"id": challengeID, "from": start, "to": end}).Scan(&rows).Error
			if err != nil {
				b.Fatal(err)
			}
			b.ReportMetric(float64(len(rows)), "rows")
		}
	})
	b.Run("totals per week", func(b *testing.B) {
		for b.Loop() {
			totalsOf, err := repo.ActivitiesOf(b.Context(), []Scope{{ChallengeID: challengeID, Window: w, WeeklySport: "run"}})
			if err != nil {
				b.Fatal(err)
			}
			totals := totalsOf[challengeID]
			b.ReportMetric(float64(len(totals)), "rows")
		}
	})
	b.Run("totals per week with elevation", func(b *testing.B) {
		for b.Loop() {
			totalsOf, err := repo.ActivitiesOf(b.Context(), []Scope{{ChallengeID: challengeID, Window: w, WeeklySport: "run", Elevation: true}})
			if err != nil {
				b.Fatal(err)
			}
			b.ReportMetric(float64(len(totalsOf[challengeID])), "rows")
		}
	})
	b.Run("points groups per week and sport", func(b *testing.B) {
		for b.Loop() {
			groupsOf, err := repo.ActivitiesOf(b.Context(), []Scope{{ChallengeID: challengeID, Window: w, WeeklySport: "run", Points: &PointsRead{MinSessionSeconds: 1200}}})
			if err != nil {
				b.Fatal(err)
			}
			groups := groupsOf[challengeID]
			b.ReportMetric(float64(len(groups)), "rows")
		}
	})
	b.Run("every sport per week", func(b *testing.B) {
		for b.Loop() {
			sumsOf, err := repo.ActivitiesOf(b.Context(), []Scope{{ChallengeID: challengeID, Window: w, WeeklySport: "run", EveryWeek: true}})
			if err != nil {
				b.Fatal(err)
			}
			b.ReportMetric(float64(len(sumsOf[challengeID])), "rows")
		}
	})
}

// BenchmarkActivities5000CrossFit measures the WOD ranking of one leaderboard
// read of a CrossFit challenge of 5 000 participants, half of them in each
// division, over 12 weeks: 5 CrossFit activities a week each, a For Time WOD
// on each of those days, every WOD entered (300 000 activities, 300 000
// results): a maximum, nobody having left. It reads the WODs and their
// results, then ranks the men, the women and the scratch, every week locked.
// Run on demand:
//
//	go test -tags integration -run '^$' -bench Activities5000CrossFit -benchtime 10x ./internal/leaderboard/
func BenchmarkActivities5000CrossFit(b *testing.B) {
	pool := testdb.New(b)
	gdb, err := db.NewGorm(pool, slog.New(slog.DiscardHandler))
	if err != nil {
		b.Fatal(err)
	}
	loc, err := time.LoadLocation("America/Toronto")
	if err != nil {
		b.Fatal(err)
	}
	start := scoring.StartOfDay(2026, 3, 2, loc)
	end := scoring.StartOfDay(2026, 5, 25, loc)
	var challengeID string
	if err := pool.QueryRow(b.Context(), `WITH u AS (
			INSERT INTO users (auth_subject, pseudo) SELECT 'bench|' || g, 'bench_' || g FROM generate_series(1, 5000) g RETURNING id)
		INSERT INTO challenges (title, visibility, timezone, starts_at, ends_at, created_by, reference_sport)
		SELECT 'Bench', 'public', 'America/Toronto', $1, $2, (SELECT id FROM u LIMIT 1), 'crossfit' RETURNING id`, start, end).Scan(&challengeID); err != nil {
		b.Fatal(err)
	}
	for _, statement := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO participants (challenge_id, user_id, joined_at, division)
			SELECT $1::uuid, id, $2::timestamptz, CASE WHEN row_number() OVER (ORDER BY id) % 2 = 0 THEN 'men' ELSE 'women' END FROM users`, []any{challengeID, start}},
		{`INSERT INTO wods (challenge_id, day, created_by, format, parts)
			SELECT id, '2026-03-02'::date + week * 7 + day, created_by, 'for_time', '[]' FROM challenges, generate_series(0, 11) week, generate_series(0, 4) day`, nil},
		{`INSERT INTO activities (user_id, sport_code, started_at, duration_seconds)
			SELECT u.id, 'crossfit', (w.day + time '07:00') AT TIME ZONE 'America/Toronto', 3600 FROM users u, wods w`, nil},
		// The values differ between users and WODs, some of them equal.
		{`INSERT INTO wod_results (activity_id, user_id, wod_id, rx, time_seconds)
			SELECT a.id, a.user_id, w.id, abs(hashtext(a.id::text)) % 3 > 0, 300 + abs(hashtext(a.id::text)) % 1200
			FROM activities a
			JOIN wods w ON w.day = (a.started_at AT TIME ZONE 'America/Toronto')::date`, nil},
		{`ANALYZE`, nil},
	} {
		if _, err := pool.Exec(b.Context(), statement.sql, statement.args...); err != nil {
			b.Fatal(err)
		}
	}
	repo := NewRepository(gdb)
	window := scoring.Window{Start: start, End: end, Location: loc, Now: end.AddDate(0, 0, 1)}
	participants, err := repo.Participants(b.Context(), challengeID)
	if err != nil {
		b.Fatal(err)
	}
	workouts, err := repo.Workouts(b.Context(), challengeID, window)
	if err != nil {
		b.Fatal(err)
	}
	b.Run("wods and results", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			byChallenge, err := repo.WODsOf(b.Context(), []Scope{{ChallengeID: challengeID, Window: window}})
			if err != nil {
				b.Fatal(err)
			}
			rows := 0
			for _, workout := range byChallenge[challengeID] {
				rows += len(workout.Results)
			}
			b.ReportMetric(float64(rows), "rows")
		}
	})
	b.Run("three wod rankings", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			rankings := scoring.WOD{Workouts: workouts}.Score(window, participants)
			b.ReportMetric(float64(len(rankings[scoring.RankingScratch])), "ranked")
		}
	})
}

// TestCatalogueIsReadOnce: a first read that fails is tried again, a
// successful one is kept.
func TestCatalogueIsReadOnce(t *testing.T) {
	pool := testdb.New(t)
	gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	repo := NewRepository(gdb)
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := repo.catalogue(cancelled); err == nil {
		t.Fatal("catalogue read with a cancelled context")
	}
	factors, caps, err := repo.catalogue(t.Context())
	if err != nil || factors["ride"] != 30 || caps["walk"] != 900 {
		t.Fatalf("ride %d, walk %d, %v after a failed read; want 30, 900", factors["ride"], caps["walk"], err)
	}
	seed{t, pool}.exec("UPDATE sports SET distance_factor = 0.5 WHERE code = 'ride'")
	if factors, _, err = repo.catalogue(t.Context()); err != nil || factors["ride"] != 30 {
		t.Fatalf("ride %d, %v on the second read, want the 30 kept", factors["ride"], err)
	}
}

// TestActivitiesOfKeepsEachChallengeInItsWindow checks that one query over
// challenges with their own windows, weeks, time zones and participants
// gives each the totals it gets alone.
func TestActivitiesOfKeepsEachChallengeInItsWindow(t *testing.T) {
	pool := testdb.New(t)
	gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s := seed{t: t, pool: pool}
	both, onlySpring, quitter, gone := s.user("both"), s.user("spring"), s.user("quitter"), s.user("gone")
	tor, paris := toronto(t), time.FixedZone("Paris", 2*3600)
	challenge := func(start time.Time, weeks int, members ...string) (string, scoring.Window) {
		end := start.AddDate(0, 0, 7*weeks)
		var id string
		if err := pool.QueryRow(t.Context(), `INSERT INTO challenges (title, visibility, timezone, starts_at, ends_at, created_by)
			VALUES ('C', 'public', 'UTC', $1, $2, $3) RETURNING id`, start, end, both).Scan(&id); err != nil {
			t.Fatal(err)
		}
		for _, u := range members {
			s.exec("INSERT INTO participants (challenge_id, user_id, joined_at) VALUES ($1, $2, $3)", id, u, start)
		}
		return id, scoring.Window{Start: start, End: end, Location: start.Location()}
	}
	spring, springW := challenge(time.Date(2026, 3, 2, 0, 0, 0, 0, tor), 3, both, onlySpring, quitter, gone)
	summer, summerW := challenge(time.Date(2026, 3, 16, 0, 0, 0, 0, paris), 2, both)
	s.exec("UPDATE participants SET status = 'abandoned', abandoned_at = now() WHERE user_id = $1", quitter)
	s.exec("UPDATE users SET anonymized_at = now() WHERE id = $1", gone)
	km := func(m int) *int { return &m }
	for day := range 35 {
		at := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC).AddDate(0, 0, day)
		s.activity(both, "run", at, 600, km(1000+day), false)
		s.activity(onlySpring, "ride", at, 300, km(2000), false)
		s.activity(quitter, "run", at, 300, km(9000), false)
		s.activity(quitter, "ride", at.Add(time.Hour), 300, km(9000), false)
		s.activity(gone, "run", at, 300, km(9000), false)
	}

	repo := NewRepository(gdb)
	scopes := []Scope{{ChallengeID: spring, Window: springW, WeeklySport: "run"}, {ChallengeID: summer, Window: summerW, WeeklySport: "run"}}
	together, err := repo.ActivitiesOf(t.Context(), scopes)
	if err != nil {
		t.Fatal(err)
	}
	for _, sc := range scopes {
		alone, err := repo.ActivitiesOf(t.Context(), []Scope{sc})
		if err != nil {
			t.Fatal(err)
		}
		if len(alone[sc.ChallengeID]) == 0 || !reflect.DeepEqual(together[sc.ChallengeID], alone[sc.ChallengeID]) {
			t.Fatalf("%s together = %+v, want it alone %+v", sc.ChallengeID, together[sc.ChallengeID], alone[sc.ChallengeID])
		}
	}
	// 3 weeks of runs for both in spring, plus the rides of onlySpring, and
	// the 3 weeks of runs of the quitter, whom the elimination judges in the
	// weeks locked before they left (README §2.3), but not their rides; 2
	// weeks of runs in summer; nothing of the deleted account.
	if got := len(together[spring]); got != 7 {
		t.Fatalf("spring: %d totals %+v, want 3 weekly runs of both and of the quitter, and 1 ride total", got, together[spring])
	}
	for _, a := range together[spring] {
		if a.UserID == gone || (a.UserID == quitter && a.SportCode != "run") {
			t.Fatalf("spring total %+v, want none of the deleted account, the weekly sport only of the quitter", a)
		}
	}
	if got := len(together[summer]); got != 2 {
		t.Fatalf("summer: %d totals %+v, want 2 weekly runs", got, together[summer])
	}
	for _, a := range together[summer] {
		if a.UserID != both || !summerW.Contains(a.StartedAt) {
			t.Fatalf("summer total %+v, want both's, in its window", a)
		}
	}

	participants, err := repo.ParticipantsOf(t.Context(), []string{spring, summer})
	if err != nil {
		t.Fatal(err)
	}
	if len(participants[spring]) != 3 || len(participants[summer]) != 1 {
		t.Fatalf("participants = %+v, want 3 in spring (one abandoned, the deleted account left out), 1 in summer", participants)
	}
}

// TestActivitiesOfGroupsThePointsCategoryPerWeek: in one query, a challenge
// with a points category gets every sport per participant, week and sport,
// with its longest sessions and the count of those of the minimum, its
// abandoned participants included; one without gets a total per sport, as
// before. A deleted account is in neither.
func TestActivitiesOfGroupsThePointsCategoryPerWeek(t *testing.T) {
	pool := testdb.New(t)
	gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s := seed{t: t, pool: pool}
	runner, quitter, gone := s.user("runner"), s.user("quitter"), s.user("gone")
	loc := toronto(t)
	start := time.Date(2026, 6, 1, 0, 0, 0, 0, loc)
	end := start.AddDate(0, 0, 14)
	at := func(day, hour int) time.Time { return time.Date(2026, 6, day, hour, 0, 0, 0, loc) }
	var withPoints, without string
	for _, id := range []*string{&withPoints, &without} {
		if err := pool.QueryRow(t.Context(), `INSERT INTO challenges (title, visibility, timezone, starts_at, ends_at, created_by)
			VALUES ('C', 'public', 'America/Toronto', $1, $2, $3) RETURNING id`, start, end, runner).Scan(id); err != nil {
			t.Fatal(err)
		}
		s.exec("INSERT INTO participants (challenge_id, user_id, joined_at) VALUES ($1, $2, $3), ($1, $4, $3)", *id, runner, start, gone)
		s.exec("INSERT INTO participants (challenge_id, user_id, status, joined_at, abandoned_at) VALUES ($1, $2, 'abandoned', $3, $4)", *id, quitter, start, at(9, 0))
	}
	s.exec("UPDATE users SET anonymized_at = now() WHERE id = $1", gone)
	km := func(m int) *int { return &m }
	s.activity(runner, "run", at(2, 7), 1800, km(5000), false)
	s.activity(runner, "run", at(3, 7), 1199, km(6000), false) // under the minimum, the longest distance
	s.activity(runner, "run", at(4, 7), 1200, km(2000), false) // the minimum exactly
	s.activity(runner, "run", at(5, 7), 3600, km(9000), true)  // deleted
	s.activity(runner, "ride", at(3, 8), 3600, km(20000), false)
	s.activity(runner, "yoga", at(6, 8), 2700, nil, false)
	s.activity(runner, "run", at(9, 7), 1300, km(8000), false)
	s.activity(quitter, "run", at(2, 9), 2000, km(4000), false)
	s.activity(gone, "run", at(2, 9), 9000, km(40000), false)

	w := scoring.Window{Start: start.UTC(), End: end.UTC(), Location: loc}
	week1, week2 := start.UTC(), start.AddDate(0, 0, 7).UTC()
	got, err := NewRepository(gdb).ActivitiesOf(t.Context(), []Scope{
		// A run challenge weighs the ride by its factor, a ride challenge
		// does not (README §2.4).
		{ChallengeID: withPoints, Window: w, ReferenceSport: "run", Points: &PointsRead{MinSessionSeconds: 1200}},
		{ChallengeID: without, Window: w, ReferenceSport: "ride"},
	})
	if err != nil {
		t.Fatal(err)
	}
	group := func(user, sport string, started time.Time, seconds int, meters *int, longest int, longestMeters *int, sessions int) scoring.Activity {
		return scoring.Activity{
			UserID: user, SportCode: sport, StartedAt: started, DurationSeconds: seconds, DistanceMeters: meters,
			LongestSeconds: longest, LongestMeters: longestMeters, Sessions: sessions,
		}
	}
	want := map[string][]scoring.Activity{
		withPoints: {
			group(runner, "run", week1, 4199, km(13000), 1800, km(6000), 2),
			group(runner, "ride", week1, 3600, km(6000), 3600, km(6000), 1), // 20 km at 0.3
			group(runner, "yoga", week1, 2700, nil, 2700, nil, 1),
			group(runner, "run", week2, 1300, km(8000), 1300, km(8000), 1),
			group(quitter, "run", week1, 2000, km(4000), 2000, km(4000), 1),
		},
		without: {
			group(runner, "run", week1, 5499, km(21000), 0, nil, 0),
			group(runner, "ride", week1, 3600, km(20000), 0, nil, 0),
			group(runner, "yoga", week1, 2700, nil, 0, nil, 0),
		},
	}
	// The runs carry their session of the lowest pace: 1199 s for 6000 m in
	// week 1; the other sports none.
	for i, fastest := range [][2]int{{1199, 6000}, {0, 0}, {0, 0}, {1300, 8000}, {2000, 4000}} {
		if fastest[1] > 0 {
			want[withPoints][i].FastestSeconds, want[withPoints][i].FastestMeters = fastest[0], km(fastest[1])
		}
	}
	for id, groups := range want {
		if !sameActivities(got[id], groups) {
			t.Fatalf("challenge %s: %+v, want %+v", id, got[id], groups)
		}
	}
}

// TestActivitiesOfSumsEverySportPerWeek: a challenge with an overall
// ranking gets every sport per participant, week and sport, an activity
// across the end of a week in the week it starts in, its abandoned
// participants included, even after they left; a deleted account never.
func TestActivitiesOfSumsEverySportPerWeek(t *testing.T) {
	pool := testdb.New(t)
	gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	seeder := seed{t: t, pool: pool}
	runner, quitter, gone := seeder.user("runner"), seeder.user("quitter"), seeder.user("gone")
	loc := toronto(t)
	start := time.Date(2026, 6, 1, 0, 0, 0, 0, loc)
	end := start.AddDate(0, 0, 14)
	at := func(day, hour int) time.Time { return time.Date(2026, 6, day, hour, 0, 0, 0, loc) }
	var id string
	if err := pool.QueryRow(t.Context(), `INSERT INTO challenges (title, visibility, timezone, starts_at, ends_at, created_by)
		VALUES ('C', 'public', 'America/Toronto', $1, $2, $3) RETURNING id`, start, end, runner).Scan(&id); err != nil {
		t.Fatal(err)
	}
	seeder.exec("INSERT INTO participants (challenge_id, user_id, joined_at) VALUES ($1, $2, $3), ($1, $4, $3)", id, runner, start, gone)
	seeder.exec("INSERT INTO participants (challenge_id, user_id, status, joined_at, abandoned_at) VALUES ($1, $2, 'abandoned', $3, $4)", id, quitter, start, at(5, 0))
	seeder.exec("UPDATE users SET anonymized_at = now() WHERE id = $1", gone)
	km := func(meters int) *int { return &meters }
	seeder.activity(runner, "run", at(2, 7), 1800, km(5000), false)
	// Two rides of 3001.5 m each at 0.3: 6004 m rounded per activity, not
	// 6003 m rounded on their sum (README §2.4).
	seeder.activity(runner, "ride", at(3, 8), 3600, km(10005), false)
	seeder.activity(runner, "ride", at(4, 8), 1800, km(10005), false)
	seeder.activity(runner, "run", at(7, 23), 7200, km(9000), false) // until 01:00 in week 2
	seeder.activity(runner, "run", at(6, 7), 3600, km(9000), true)   // deleted
	seeder.activity(runner, "yoga", at(9, 8), 2700, nil, false)
	seeder.activity(quitter, "run", at(2, 9), 2000, km(4000), false)
	seeder.activity(quitter, "ride", at(10, 9), 1000, km(8000), false) // after they left
	seeder.activity(gone, "run", at(2, 9), 9000, km(40000), false)

	period := scoring.Window{Start: start.UTC(), End: end.UTC(), Location: loc}
	got, err := NewRepository(gdb).Activities(t.Context(), id, period, "run", "", 0, false, true)
	if err != nil {
		t.Fatal(err)
	}
	week1, week2 := start.UTC(), start.AddDate(0, 0, 7).UTC()
	sum := func(user, sport string, started time.Time, seconds int, meters *int) scoring.Activity {
		return scoring.Activity{UserID: user, SportCode: sport, StartedAt: started, DurationSeconds: seconds, DistanceMeters: meters}
	}
	want := []scoring.Activity{
		sum(runner, "run", week1, 9000, km(14000)),
		sum(runner, "ride", week1, 5400, km(6004)),
		sum(runner, "yoga", week2, 2700, nil),
		sum(quitter, "run", week1, 2000, km(4000)),
		sum(quitter, "ride", week2, 1000, km(2400)),
	}
	if !sameActivities(got, want) {
		t.Fatalf("%+v, want %+v", got, want)
	}

	// For one participant alone (SC-API-746).
	alone, err := NewRepository(gdb).ActivitiesOf(t.Context(), []Scope{{ChallengeID: id, Window: period, ReferenceSport: "run", EveryWeek: true, UserID: quitter}})
	if err != nil {
		t.Fatal(err)
	}
	if !sameActivities(alone[id], want[3:]) {
		t.Fatalf("%+v, want %+v", alone[id], want[3:])
	}
}

// TestActivitiesOfReadsTheFastestRun: the groups of the runs carry the
// session of the lowest pace, which ranks: a short and fast run beats a
// long one, a ride and a run without distance are left out, and 269.5 s/km
// rounds to 270.
func TestActivitiesOfReadsTheFastestRun(t *testing.T) {
	pool := testdb.New(t)
	gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s := seed{t: t, pool: pool}
	quick, steady, rider := s.user("quick"), s.user("steady"), s.user("rider")
	loc := toronto(t)
	start := time.Date(2026, 6, 1, 0, 0, 0, 0, loc)
	var id string
	if err := pool.QueryRow(t.Context(), `INSERT INTO challenges (title, visibility, timezone, starts_at, ends_at, created_by)
		VALUES ('C', 'public', 'America/Toronto', $1, $2, $3) RETURNING id`, start, start.AddDate(0, 0, 7), quick).Scan(&id); err != nil {
		t.Fatal(err)
	}
	s.exec("INSERT INTO participants (challenge_id, user_id, joined_at) VALUES ($1, $2, $5), ($1, $3, $5), ($1, $4, $5)", id, quick, steady, rider, start)
	km := func(m int) *int { return &m }
	at := start.Add(time.Hour)
	s.activity(quick, "run", at, 3000, km(10000), false) // long, 300 s/km
	s.activity(quick, "run", at, 539, km(2000), false)   // short, 269.5 s/km
	s.activity(quick, "run", at, 100, nil, false)        // no distance
	s.activity(quick, "run", at, 100, km(0), false)
	s.activity(steady, "run", at, 3000, km(10000), false)
	s.activity(rider, "ride", at, 600, km(10000), false) // 60 s/km, not a run
	w := scoring.Window{Start: start.UTC(), End: start.AddDate(0, 0, 7).UTC(), Location: loc, Now: start.AddDate(0, 0, 7).UTC()}
	got, err := NewRepository(gdb).Activities(t.Context(), id, w, "run", "", 1200, false, false)
	if err != nil {
		t.Fatal(err)
	}
	participants := []scoring.Participant{{UserID: quick}, {UserID: steady}, {UserID: rider}}
	b := scoring.Points{Criteria: []string{scoring.CriterionFastestRun}, Podium: 5}.Breakdown(w, participants, got)
	q, st, r := b[quick][0].Criteria[0], b[steady][0].Criteria[0], b[rider][0].Criteria[0]
	if q.Rank != 1 || q.Value != 270 || st.Rank != 2 || st.Value != 300 || r.Rank != 0 {
		t.Fatalf("fastest run %+v %+v %+v, want quick 1st at 270 s/km, steady 2nd at 300, rider unranked", q, st, r)
	}
}

// TestActivitiesOfSumsTheElevationGains: with a cumulative elevation
// category, each total carries the sum of the elevation gains of its
// activities (nil when none has one), deleted activities and deleted
// accounts left out; without, none is read.
func TestActivitiesOfSumsTheElevationGains(t *testing.T) {
	pool := testdb.New(t)
	gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s := seed{t: t, pool: pool}
	climber, gone := s.user("climber"), s.user("gone")
	loc := toronto(t)
	start := time.Date(2026, 6, 1, 0, 0, 0, 0, loc)
	end := start.AddDate(0, 0, 14)
	at := func(day, hour int) time.Time { return time.Date(2026, 6, day, hour, 0, 0, 0, loc) }
	var withElevation, without string
	for _, id := range []*string{&withElevation, &without} {
		if err := pool.QueryRow(t.Context(), `INSERT INTO challenges (title, visibility, timezone, starts_at, ends_at, created_by)
			VALUES ('C', 'public', 'America/Toronto', $1, $2, $3) RETURNING id`, start, end, climber).Scan(id); err != nil {
			t.Fatal(err)
		}
		s.exec("INSERT INTO participants (challenge_id, user_id, joined_at) VALUES ($1, $2, $3), ($1, $4, $3)", *id, climber, start, gone)
	}
	climb := func(user, sport string, started time.Time, distance, elevation *int, deleted bool) {
		var deletedAt *time.Time
		if deleted {
			deletedAt = &started
		}
		s.exec(`INSERT INTO activities (user_id, sport_code, started_at, duration_seconds, distance_meters, elevation_gain_meters, deleted_at)
			VALUES ($1, $2, $3, 3600, $4, $5, $6)`, user, sport, started, distance, elevation, deletedAt)
	}
	m := func(v int) *int { return &v }
	climb(climber, "run", at(2, 7), m(10000), m(250), false)
	climb(climber, "run", at(9, 7), m(8000), m(150), false) // week 2, same total
	climb(climber, "run", at(4, 7), m(5000), nil, false)    // no elevation gain
	climb(climber, "run", at(5, 7), m(5000), m(900), true)  // deleted
	climb(climber, "ride", at(3, 7), m(40000), m(600), false)
	climb(climber, "swim", at(3, 9), m(1500), nil, false) // a sport without elevation gain
	climb(gone, "run", at(2, 9), m(10000), m(3000), false)
	s.exec("UPDATE users SET anonymized_at = now() WHERE id = $1", gone)

	w := scoring.Window{Start: start.UTC(), End: end.UTC(), Location: loc}
	got, err := NewRepository(gdb).ActivitiesOf(t.Context(), []Scope{
		// The ride distance weighed in a run challenge, its elevation gain
		// real; real in a ride challenge (README §2.4).
		{ChallengeID: withElevation, Window: w, ReferenceSport: "run", Elevation: true},
		{ChallengeID: without, Window: w, ReferenceSport: "ride"},
	})
	if err != nil {
		t.Fatal(err)
	}
	total := func(sport string, seconds int, distance, elevation *int) scoring.Activity {
		return scoring.Activity{UserID: climber, SportCode: sport, StartedAt: w.Start, DurationSeconds: seconds, DistanceMeters: distance, ElevationMeters: elevation}
	}
	want := map[string][]scoring.Activity{
		withElevation: {
			total("run", 3*3600, m(23000), m(400)),
			total("ride", 3600, m(12000), m(600)),
			total("swim", 3600, m(1500), nil),
		},
		without: {
			total("run", 3*3600, m(23000), nil),
			total("ride", 3600, m(40000), nil),
			total("swim", 3600, m(1500), nil),
		},
	}
	for id, totals := range want {
		if !sameActivities(got[id], totals) {
			t.Fatalf("challenge %s: %+v, want %+v", id, got[id], totals)
		}
	}
	entries := scoring.Elevation{}.Score(w, []scoring.Participant{{UserID: climber}}, got[withElevation])
	if len(entries) != 1 || entries[0].Value != 1000 {
		t.Fatalf("elevation ranking %+v, want 1000 m", entries)
	}
}

func TestWODsOfReadsTheResultsThatCount(t *testing.T) {
	pool := testdb.New(t)
	gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s := seed{t: t, pool: pool}
	loc := toronto(t)
	start := time.Date(2026, 6, 1, 0, 0, 0, 0, loc)
	end := start.AddDate(0, 0, 14)
	at := func(day, hour int) time.Time { return time.Date(2026, 6, day, hour, 0, 0, 0, loc) }
	man, woman, plain, quitter, gone, eraser, early, stranger := s.user("man"), s.user("woman"), s.user("plain"),
		s.user("quitter"), s.user("gone"), s.user("eraser"), s.user("early"), s.user("stranger")
	var crossfit, other string
	for _, id := range []*string{&crossfit, &other} {
		if err := pool.QueryRow(t.Context(), `INSERT INTO challenges (title, visibility, timezone, starts_at, ends_at, created_by)
			VALUES ('C', 'public', 'America/Toronto', $1, $2, $3) RETURNING id`, start, end, man).Scan(id); err != nil {
			t.Fatal(err)
		}
	}
	s.exec(`INSERT INTO participants (challenge_id, user_id, joined_at, division) VALUES
		($1, $2, $3, 'men'), ($1, $4, $3, 'women'), ($1, $5, $3, NULL), ($1, $6, $3, 'men'), ($1, $7, $3, NULL), ($1, $8, $3, NULL)`,
		crossfit, man, start, woman, plain, gone, eraser, early)
	s.exec("INSERT INTO participants (challenge_id, user_id, status, joined_at, abandoned_at, division) VALUES ($1, $2, 'abandoned', $3, $4, 'men')",
		crossfit, quitter, start, at(5, 0))
	s.exec("INSERT INTO participants (challenge_id, user_id, joined_at, division) VALUES ($1, $2, $3, 'men'), ($1, $4, $3, NULL)", other, man, start, stranger)
	// An AMRAP and an EMOM have a duration, an EMOM and a Tabata a variant.
	addWOD := func(challengeID string, day int, format, variant string) (wod string) {
		if err := pool.QueryRow(t.Context(), `INSERT INTO wods (challenge_id, day, created_by, format, variant, duration_seconds, parts)
			VALUES ($1, $2, $3, $4::text, NULLIF($5, ''), CASE WHEN $4::text IN ('amrap', 'emom') THEN 600 END, '[]') RETURNING id`,
			challengeID, time.Date(2026, 6, day, 0, 0, 0, 0, time.UTC), man, format, variant).Scan(&wod); err != nil {
			t.Fatal(err)
		}
		return wod
	}
	result := func(user, wod string, started time.Time, seconds, rounds, reps *int, rx bool) {
		var activity string
		if err := pool.QueryRow(t.Context(), `INSERT INTO activities (user_id, sport_code, started_at, duration_seconds)
			VALUES ($1, $2, $3, 3600) RETURNING id`, user, scoring.CrossFitSport, started).Scan(&activity); err != nil {
			t.Fatal(err)
		}
		s.exec(`INSERT INTO wod_results (activity_id, user_id, wod_id, time_seconds, rounds, reps, rx)
			VALUES ($1, $2, $3, $4, $5, $6, $7)`, activity, user, wod, seconds, rounds, reps, rx)
	}
	n := func(v int) *int { return &v }
	wod1 := addWOD(crossfit, 2, "for_time", "")
	wod3 := addWOD(crossfit, 3, "amrap", "")
	wod2 := addWOD(crossfit, 9, "for_time", "") // no result yet: still read
	wodElsewhere := addWOD(other, 2, "emom", "max_reps")
	result(man, wod1, at(2, 7), n(300), nil, nil, true)
	result(woman, wod1, at(2, 7), nil, nil, n(50), false)                // not finished within the cap
	result(quitter, wod1, at(2, 9), n(200), nil, nil, true)              // abandoned since: read
	result(gone, wod1, at(2, 9), n(100), nil, nil, true)                 // deleted account
	result(eraser, wod1, at(2, 9), n(100), nil, nil, true)               // deleted activity
	result(early, wod1, start.Add(-time.Second), n(100), nil, nil, true) // before the window
	result(plain, wod1, end, n(100), nil, nil, true)                     // at the end: out
	result(stranger, wod1, at(2, 9), n(100), nil, nil, true)             // not a participant here
	result(plain, wod3, at(3, 7), nil, n(5), n(7), true)
	result(man, wodElsewhere, at(2, 7), nil, nil, n(80), false) // another challenge: there only
	// A For Time with a start interval counts by set times, read in order,
	// a set not finished null.
	wodSets := addWOD(crossfit, 4, "for_time", "")
	s.exec("UPDATE wods SET start_interval_seconds = 210 WHERE id = $1", wodSets)
	result(woman, wodSets, at(4, 7), nil, nil, n(1), true)
	s.exec("UPDATE wod_results SET reps = NULL, set_times = '{180,NULL,200}' WHERE wod_id = $1", wodSets)
	s.exec("UPDATE users SET anonymized_at = now(), pseudo = NULL WHERE id = $1", gone)
	s.exec("UPDATE activities SET deleted_at = started_at WHERE user_id = $1", eraser)

	repo := NewRepository(gdb)
	w := scoring.Window{Start: start.UTC(), End: end.UTC(), Location: loc, Now: end}
	got, err := repo.WODsOf(t.Context(), []Scope{{ChallengeID: crossfit, Window: w}, {ChallengeID: other, Window: w}})
	if err != nil {
		t.Fatal(err)
	}
	byUser := func(scores ...scoring.WODResult) []scoring.WODResult {
		slices.SortFunc(scores, func(a, b scoring.WODResult) int { return strings.Compare(a.UserID, b.UserID) })
		return scores
	}
	want := map[string][]scoring.Workout{
		crossfit: {
			{ID: wod1, Day: at(2, 0).UTC(), Counting: scoring.ScoreTime, Results: byUser(
				scoring.WODResult{UserID: man, Rx: true, TimeSeconds: 300},
				scoring.WODResult{UserID: woman, Reps: 50},
				scoring.WODResult{UserID: quitter, Rx: true, TimeSeconds: 200},
			)},
			{ID: wod3, Day: at(3, 0).UTC(), Counting: scoring.ScoreRoundsReps, Results: []scoring.WODResult{{UserID: plain, Rx: true, Rounds: 5, Reps: 7}}},
			{ID: wodSets, Day: at(4, 0).UTC(), Counting: scoring.ScoreSetTimes, Results: []scoring.WODResult{{UserID: woman, Rx: true, SetTimes: []*int{n(180), nil, n(200)}}}},
			{ID: wod2, Day: at(9, 0).UTC(), Counting: scoring.ScoreTime},
		},
		other: {{ID: wodElsewhere, Day: at(2, 0).UTC(), Counting: scoring.ScoreReps, Results: []scoring.WODResult{{UserID: man, Reps: 80}}}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("WODsOf =\n%+v\nwant\n%+v", got, want)
	}
	// The division of each participation comes with the participants.
	participants, err := repo.ParticipantsOf(t.Context(), []string{crossfit})
	if err != nil {
		t.Fatal(err)
	}
	divisions := make(map[string]string)
	for _, p := range participants[crossfit] {
		divisions[p.UserID] = p.Division
	}
	if want := map[string]string{man: "men", woman: "women", plain: "", quitter: "men", eraser: "", early: ""}; !reflect.DeepEqual(divisions, want) {
		t.Errorf("divisions = %v, want %v", divisions, want)
	}
}

func TestTypedWOD(t *testing.T) {
	pool := testdb.New(t)
	gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s := seed{t: t, pool: pool}
	loc := toronto(t)
	start := time.Date(2026, 6, 1, 0, 0, 0, 0, loc)
	creator := s.user("creator")
	var crossfit, other string
	for _, id := range []*string{&crossfit, &other} {
		if err := pool.QueryRow(t.Context(), `INSERT INTO challenges (title, visibility, timezone, starts_at, ends_at, created_by)
			VALUES ('C', 'public', 'America/Toronto', $1, $2, $3) RETURNING id`, start, start.AddDate(0, 0, 14), creator).Scan(id); err != nil {
			t.Fatal(err)
		}
	}
	typed := func(challengeID string, day int, format string, variant *string, duration *int) string {
		var wod string
		if err := pool.QueryRow(t.Context(), `INSERT INTO wods (challenge_id, day, created_by, format, variant, duration_seconds, parts)
			VALUES ($1, $2, $3, $4, $5, $6, '[]') RETURNING id`,
			challengeID, time.Date(2026, 6, day, 0, 0, 0, 0, time.UTC), creator, format, variant, duration).Scan(&wod); err != nil {
			t.Fatal(err)
		}
		return wod
	}
	maxReps, tenMinutes := "max_reps", 600
	forTime := typed(crossfit, 2, "for_time", nil, nil)
	emom := typed(crossfit, 4, "emom", &maxReps, &tenMinutes)
	elsewhere := typed(other, 2, "for_time", nil, nil)
	var maxWOD, intervals string
	kilograms, everyThreeMinutes := "kg", 180
	if err := pool.QueryRow(t.Context(), `INSERT INTO wods (challenge_id, day, created_by, format, max_unit, parts)
		VALUES ($1, '2026-06-05', $2, 'max', $3, '[]') RETURNING id`, crossfit, creator, kilograms).Scan(&maxWOD); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(t.Context(), `INSERT INTO wods (challenge_id, day, created_by, format, start_interval_seconds, parts)
		VALUES ($1, '2026-06-06', $2, 'for_time', $3, '[]') RETURNING id`, crossfit, creator, everyThreeMinutes).Scan(&intervals); err != nil {
		t.Fatal(err)
	}

	repo := NewRepository(gdb)
	for _, tt := range []struct {
		name, challengeID, wodID string
		want                     TypedWOD
		found                    bool
	}{
		{"without variant", crossfit, forTime, TypedWOD{Day: time.Date(2026, 6, 2, 0, 0, 0, 0, loc), Format: "for_time"}, true},
		{"with variant", crossfit, emom, TypedWOD{Day: time.Date(2026, 6, 4, 0, 0, 0, 0, loc), Format: "emom", Variant: maxReps}, true},
		{"max with its unit", crossfit, maxWOD, TypedWOD{Day: time.Date(2026, 6, 5, 0, 0, 0, 0, loc), Format: "max", MaxUnit: kilograms}, true},
		{"regular starts", crossfit, intervals, TypedWOD{Day: time.Date(2026, 6, 6, 0, 0, 0, 0, loc), Format: "for_time", StartIntervalSeconds: &everyThreeMinutes}, true},
		{"of another challenge", crossfit, elsewhere, TypedWOD{}, false},
		{"unknown", crossfit, "00000000-0000-0000-0000-000000000000", TypedWOD{}, false},
	} {
		got, found, err := repo.TypedWOD(t.Context(), tt.challengeID, tt.wodID, scoring.Window{Location: loc})
		if got.Day.Equal(tt.want.Day) {
			got.Day = tt.want.Day // the same instant, in another location
		}
		if err != nil || !reflect.DeepEqual(got, tt.want) || found != tt.found {
			t.Errorf("%s: %+v, %v, %v; want %+v, %v", tt.name, got, found, err, tt.want, tt.found)
		}
	}
}

// sameActivities reports whether a and b hold the same activities, in any
// order.
func sameActivities(a, b []scoring.Activity) bool {
	if len(a) != len(b) {
		return false
	}
	used := make([]bool, len(b))
	for _, x := range a {
		found := false
		for j, y := range b {
			if !used[j] && reflect.DeepEqual(x, y) {
				used[j], found = true, true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// readActivities is the repository, keeping what ActivitiesOf gives.
type readActivities struct {
	*Repository
	read map[string][]scoring.Activity
}

func (r *readActivities) ActivitiesOf(ctx context.Context, scopes []Scope) (map[string][]scoring.Activity, error) {
	out, err := r.Repository.ActivitiesOf(ctx, scopes)
	r.read = out
	return out, err
}

// TestGetPointsOfAnAccountDeletedBeforeTheFreeze: the points are never
// stored, so an account deleted before the results are frozen leaves every
// weekly ranking, locked weeks included: the next one takes its place and
// its points, and none of its activities is read.
func TestGetPointsOfAnAccountDeletedBeforeTheFreeze(t *testing.T) {
	pool := testdb.New(t)
	gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s := seed{t: t, pool: pool}
	a, b, c := s.user("a"), s.user("b"), s.user("c")
	loc := toronto(t)
	start := time.Date(2026, 6, 1, 0, 0, 0, 0, loc)
	end := start.AddDate(0, 0, 14)
	at := func(day, hour int) time.Time { return time.Date(2026, 6, day, hour, 0, 0, 0, loc) }
	var challengeID string
	if err := pool.QueryRow(t.Context(), `INSERT INTO challenges (title, visibility, timezone, starts_at, ends_at, created_by)
		VALUES ('Points', 'public', 'America/Toronto', $1, $2, $3) RETURNING id`, start, end, a).Scan(&challengeID); err != nil {
		t.Fatal(err)
	}
	s.exec("INSERT INTO participants (challenge_id, user_id, joined_at) VALUES ($1, $2, $5), ($1, $3, $5), ($1, $4, $5)", challengeID, a, b, c, start)
	// Week 1, locked at 7 am on June 8: a 1st, b 2nd, c 3rd.
	s.activity(a, "run", at(2, 7), 3600, nil, false)
	s.activity(b, "run", at(2, 8), 2400, nil, false)
	s.activity(c, "run", at(2, 9), 1800, nil, false)

	ch := Challenge{
		ID: challengeID, Timezone: "America/Toronto", StartsAt: start.UTC(), EndsAt: end.UTC(),
		Categories: []Category{
			{Type: CategoryCumulativeTime},
			{Type: CategoryPoints, Criteria: []string{scoring.CriterionLongestDuration}, Podium: 5, MinSessionSeconds: 1200},
		},
	}
	repo := &readActivities{Repository: NewRepository(gdb)}
	fake := clock.NewFake(at(10, 12))
	svc := NewService(staticChallenge(ch), fakeProfiles{}, repo, fake, 24*time.Hour)
	points := func() []scoring.Entry {
		t.Helper()
		board, err := svc.Get(t.Context(), auth.Actor{ID: b}, challengeID)
		if err != nil {
			t.Fatal(err)
		}
		var out []scoring.Entry
		for _, r := range board.Categories[1].Entries {
			out = append(out, r.Entry)
		}
		return out
	}
	zero := 0
	before := []scoring.Entry{
		{UserID: a, Rank: 1, Value: 10, Provisional: &zero},
		{UserID: b, Rank: 2, Value: 8, Provisional: &zero},
		{UserID: c, Rank: 3, Value: 6, Provisional: &zero},
	}
	if got := points(); !reflect.DeepEqual(got, before) {
		t.Fatalf("points before the deletion %+v, want %+v", got, before)
	}

	s.exec("UPDATE users SET anonymized_at = now(), pseudo = NULL WHERE id = $1", a)
	// Read once the ranking kept has expired.
	fake.Set(at(10, 12).Add(keptFor))
	after := []scoring.Entry{
		{UserID: b, Rank: 1, Value: 10, Provisional: &zero},
		{UserID: c, Rank: 2, Value: 8, Provisional: &zero},
	}
	if got := points(); !reflect.DeepEqual(got, after) {
		t.Fatalf("points after the deletion %+v, want %+v", got, after)
	}
	for _, act := range repo.read[challengeID] {
		if act.UserID == a {
			t.Fatalf("activity %+v of the deleted account read", act)
		}
	}

	// The breakdown follows: b is first of week 1, the deleted account has
	// none.
	got, err := svc.Breakdown(t.Context(), auth.Actor{ID: b}, challengeID, b)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Weeks) != 2 || got.Weeks[0].Criteria[0].Rank != 1 || got.Weeks[0].Points != 10 || got.Acquired != 10 {
		t.Fatalf("breakdown of b %+v, want first of week 1 with 10 points", got)
	}
	_, err = svc.Breakdown(t.Context(), auth.Actor{ID: b}, challengeID, a)
	var appErr *apperr.Error
	if !errors.As(err, &appErr) || appErr.Code != apperr.CodeNotFound {
		t.Fatalf("breakdown of the deleted account = %v, want 404 not_found", err)
	}
}

// TestResultsFromTheDatabase: the frozen results of several challenges are
// read at once, by challenge; one not finalized yet gives nothing, and an
// account deleted since moves the others up.
func TestResultsFromTheDatabase(t *testing.T) {
	pool := testdb.New(t)
	gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s := seed{t: t, pool: pool}
	start := time.Date(2026, 6, 1, 0, 0, 0, 0, toronto(t))
	end := start.AddDate(0, 0, 14)
	runner, gone := s.user("runner"), s.user("gone")
	newChallenge := func(title string) (string, string) {
		t.Helper()
		var id, category string
		if err := pool.QueryRow(t.Context(), `INSERT INTO challenges (title, visibility, timezone, starts_at, ends_at, created_by)
			VALUES ($1, 'public', 'America/Toronto', $2, $3, $4) RETURNING id`, title, start, end, runner).Scan(&id); err != nil {
			t.Fatal(err)
		}
		if err := pool.QueryRow(t.Context(), "INSERT INTO categories (challenge_id, type, position) VALUES ($1, 'cumulative_time', 1) RETURNING id", id).Scan(&category); err != nil {
			t.Fatal(err)
		}
		return id, category
	}
	frozenID, frozenCategory := newChallenge("Frozen")
	pendingID, _ := newChallenge("Pending")
	s.exec(`INSERT INTO result_snapshot (category_id, challenge_id, category_type, payload, created_at) VALUES ($1, $2, 'cumulative_time', $3, $4)`,
		frozenCategory, frozenID, `{"entries":[{"user_id":"`+gone+`","rank":1,"value":9000},{"user_id":"`+runner+`","rank":2,"value":3600}]}`, end)
	s.exec("UPDATE users SET anonymized_at = now() WHERE id = $1", gone)

	svc := NewService(staticChallenge{}, fakeProfiles{}, NewRepository(gdb), clock.NewFake(end), 24*time.Hour)
	categories := []Category{{Type: CategoryCumulativeTime}}
	got, err := svc.Results(t.Context(), runner, []Challenge{{ID: frozenID, Categories: categories}, {ID: pendingID, Categories: categories}})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]Place{frozenID: {{Type: CategoryCumulativeTime, Entry: scoring.Entry{UserID: runner, Rank: 1, Value: 3600}, RankedCount: 1}}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Results() = %+v, want %+v", got, want)
	}
}

// TestPageFromTheDatabase: the leaderboard is cut after the podium, live
// and once frozen, from the same ranking Get computes; a cursor given before
// an activity changed the order is refused.
func TestPageFromTheDatabase(t *testing.T) {
	pool := testdb.New(t)
	gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s := seed{t: t, pool: pool}
	start := time.Date(2026, 6, 1, 0, 0, 0, 0, toronto(t))
	end := start.AddDate(0, 0, 14)
	runners := []string{s.user("r1"), s.user("r2"), s.user("r3"), s.user("r4"), s.user("r5"), s.user("r6")}
	var challengeID, timeCategory string
	if err := pool.QueryRow(t.Context(), `INSERT INTO challenges (title, visibility, timezone, starts_at, ends_at, created_by)
		VALUES ('Summer', 'public', 'America/Toronto', $1, $2, $3) RETURNING id`, start, end, runners[0]).Scan(&challengeID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(t.Context(), "INSERT INTO categories (challenge_id, type, position) VALUES ($1, 'cumulative_time', 1) RETURNING id", challengeID).Scan(&timeCategory); err != nil {
		t.Fatal(err)
	}
	for i, r := range runners {
		s.exec("INSERT INTO participants (challenge_id, user_id, joined_at) VALUES ($1, $2, $3)", challengeID, r, start)
		s.activity(r, "run", start.Add(time.Duration(i+1)*time.Hour), 6000-600*i, nil, false)
	}
	c := Challenge{
		ID: challengeID, Timezone: "America/Toronto", StartsAt: start.UTC(), EndsAt: end.UTC(),
		Categories: []Category{{Type: CategoryCumulativeTime}},
	}
	fake := clock.NewFake(start.AddDate(0, 0, 3))
	svc := NewService(staticChallenge(c), fakeProfiles{}, NewRepository(gdb), fake, 24*time.Hour)
	me := auth.Actor{ID: runners[5]}
	pageOf := func(req PageRequest) (CategoryPage, error) {
		t.Helper()
		got, err := svc.Page(t.Context(), me, challengeID, req)
		if err != nil {
			return CategoryPage{}, err
		}
		return got.Categories[0], nil
	}
	check := func(name string, page CategoryPage, podium, entries []string, next bool) {
		t.Helper()
		if !reflect.DeepEqual(usersOf(page.Podium), podium) || !reflect.DeepEqual(usersOf(page.Entries), entries) || (page.Next != nil) != next || page.Me == nil || page.Me.UserID != runners[5] {
			t.Fatalf("%s: %+v, want podium %v, entries %v, a next page %t and my line", name, page, podium, entries, next)
		}
	}

	first, err := pageOf(PageRequest{Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	check("live, first page", first, runners[:3], runners[3:5], true)
	second, err := pageOf(PageRequest{Category: CategoryCumulativeTime, Limit: 2, After: first.Next})
	if err != nil {
		t.Fatal(err)
	}
	check("live, last page", second, runners[:3], runners[5:], false)

	// r6 runs again and moves up: the cursor given before is refused.
	s.activity(runners[5], "run", start.Add(30*time.Hour), 9000, nil, false)
	// The cursor stays valid while the ranking is kept, not after.
	if _, err := pageOf(PageRequest{Category: CategoryCumulativeTime, Limit: 2, After: first.Next}); err != nil {
		t.Fatalf("within the cache: %v, want the page", err)
	}
	fake.Set(start.AddDate(0, 0, 3).Add(keptFor))
	var e *apperr.Error
	if _, err := pageOf(PageRequest{Category: CategoryCumulativeTime, Limit: 2, After: first.Next}); !errors.As(err, &e) || e.Code != apperr.CodeCursorInvalid {
		t.Fatalf("err = %v, want cursor_invalid", err)
	}

	// Frozen: the same cut of the snapshot.
	entries := ""
	for i, r := range runners {
		if i > 0 {
			entries += ","
		}
		entries += `{"user_id":"` + r + `","rank":` + strconv.Itoa(i+1) + `,"value":` + strconv.Itoa(9000-i) + `,"abandoned":false}`
	}
	s.exec(`INSERT INTO result_snapshot (category_id, challenge_id, category_type, payload, created_at) VALUES ($1, $2, 'cumulative_time', $3, $4)`,
		timeCategory, challengeID, `{"entries":[`+entries+`]}`, end.Add(8*time.Hour))
	fake.Set(end.AddDate(0, 0, 2))
	frozen, err := pageOf(PageRequest{Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	check("frozen, first page", frozen, runners[:3], runners[3:5], true)
	last, err := pageOf(PageRequest{Category: CategoryCumulativeTime, Limit: 2, After: frozen.Next})
	if err != nil {
		t.Fatal(err)
	}
	check("frozen, last page", last, runners[:3], runners[5:], false)
}

// TestATransactionNeverReadsTheCache: the preview of an admin correction
// reads the ranking in its transaction, never the one kept, and does not
// keep it either: once rolled back, the kept one is still served.
func TestATransactionNeverReadsTheCache(t *testing.T) {
	pool := testdb.New(t)
	gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s := seed{t: t, pool: pool}
	loc := toronto(t)
	start := time.Date(2026, 6, 1, 0, 0, 0, 0, loc)
	runner := s.user("runner")
	var challengeID string
	if err := pool.QueryRow(t.Context(), `INSERT INTO challenges (title, visibility, timezone, starts_at, ends_at, created_by)
		VALUES ('Summer', 'public', 'America/Toronto', $1, $2, $3) RETURNING id`, start, start.AddDate(0, 0, 14), runner).Scan(&challengeID); err != nil {
		t.Fatal(err)
	}
	s.exec("INSERT INTO participants (challenge_id, user_id, joined_at) VALUES ($1, $2, $3)", challengeID, runner, start)
	s.activity(runner, "run", start.Add(time.Hour), 3600, nil, false)
	c := Challenge{
		ID: challengeID, Timezone: "America/Toronto", StartsAt: start.UTC(), EndsAt: start.AddDate(0, 0, 14).UTC(),
		Categories: []Category{{Type: CategoryCumulativeTime}},
	}
	svc := NewService(staticChallenge(c), fakeProfiles{}, NewRepository(gdb), clock.NewFake(start.AddDate(0, 0, 3)), 24*time.Hour)
	actor := auth.Actor{ID: runner}
	seconds := func(ctx context.Context) int {
		t.Helper()
		board, err := svc.Get(ctx, actor, challengeID)
		if err != nil {
			t.Fatal(err)
		}
		return board.Categories[0].Entries[0].Value
	}
	if got := seconds(t.Context()); got != 3600 {
		t.Fatalf("first read: %d s, want 3600", got)
	}

	errRollback := errors.New("rollback")
	err = db.InTx(t.Context(), gdb, func(ctx context.Context) error {
		tx, _ := db.Tx(ctx)
		if err := tx.Exec("UPDATE activities SET duration_seconds = 7200 WHERE user_id = ?", runner).Error; err != nil {
			return err
		}
		if got := seconds(ctx); got != 7200 {
			t.Errorf("in the transaction: %d s, want the 7200 it wrote", got)
		}
		return errRollback
	})
	if !errors.Is(err, errRollback) {
		t.Fatal(err)
	}
	// Rolled back: the kept ranking is served, not the preview.
	if got := seconds(t.Context()); got != 3600 {
		t.Fatalf("after the rollback: %d s, want 3600", got)
	}
}

// TestActivitiesOfRanksTheLongestSessionOnTheWeighedDistance: the longest
// session by distance is weighed in a run challenge, real in a ride
// challenge, and the fastest run keeps its real distance (README §2.4).
func TestActivitiesOfRanksTheLongestSessionOnTheWeighedDistance(t *testing.T) {
	pool := testdb.New(t)
	gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	seeder := seed{t: t, pool: pool}
	rider, runner := seeder.user("rider"), seeder.user("runner")
	loc := toronto(t)
	start := time.Date(2026, 6, 1, 0, 0, 0, 0, loc)
	end := start.AddDate(0, 0, 7)
	var runChallenge, rideChallenge string
	for _, id := range []*string{&runChallenge, &rideChallenge} {
		if err := pool.QueryRow(t.Context(), `INSERT INTO challenges (title, visibility, timezone, starts_at, ends_at, created_by)
			VALUES ('C', 'public', 'America/Toronto', $1, $2, $3) RETURNING id`, start, end, rider).Scan(id); err != nil {
			t.Fatal(err)
		}
		seeder.exec("INSERT INTO participants (challenge_id, user_id, joined_at) VALUES ($1, $2, $4), ($1, $3, $4)", *id, rider, runner, start)
	}
	km := func(meters int) *int { return &meters }
	at := start.Add(time.Hour)
	seeder.activity(rider, "ride", at, 4000, km(30000), false)
	seeder.activity(runner, "run", at, 3000, km(10000), false)
	window := scoring.Window{Start: start.UTC(), End: end.UTC(), Location: loc, Now: end.UTC()}
	got, err := NewRepository(gdb).ActivitiesOf(t.Context(), []Scope{
		{ChallengeID: runChallenge, Window: window, ReferenceSport: "run", Points: &PointsRead{MinSessionSeconds: 1}},
		{ChallengeID: rideChallenge, Window: window, ReferenceSport: "ride", Points: &PointsRead{MinSessionSeconds: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	participants := []scoring.Participant{{UserID: rider}, {UserID: runner}}
	for _, tt := range []struct {
		name      string
		challenge string
		rider     int
		runner    int
	}{
		{"weighed in a run challenge: the ride loses", runChallenge, 2, 1},
		{"real in a ride challenge: the ride wins", rideChallenge, 1, 2},
	} {
		t.Run(tt.name, func(t *testing.T) {
			breakdown := scoring.Points{Criteria: []string{scoring.CriterionLongestDistance}, Podium: 5}.Breakdown(window, participants, got[tt.challenge])
			if ofRider, ofRunner := breakdown[rider][0].Criteria[0], breakdown[runner][0].Criteria[0]; ofRider.Rank != tt.rider || ofRunner.Rank != tt.runner {
				t.Fatalf("longest distance ranks rider %+v, runner %+v, want %d and %d", ofRider, ofRunner, tt.rider, tt.runner)
			}
		})
	}
	for _, activity := range got[runChallenge] {
		if activity.SportCode == "run" && (activity.FastestMeters == nil || *activity.FastestMeters != 10000) {
			t.Fatalf("fastest run %+v, want its real 10000 m", activity)
		}
	}
}

// TestActivitiesOfCapsTheWalkingTime: README §2.4 bis. In a run challenge a
// walk counts at most its distance at 4 km/h, capped and rounded per
// activity, in the totals, the longest session and the count of sessions;
// a hike and a walk challenge count the real duration, and the distance
// stays real.
func TestActivitiesOfCapsTheWalkingTime(t *testing.T) {
	pool := testdb.New(t)
	gdb, err := db.NewGorm(pool, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	seeder := seed{t: t, pool: pool}
	walker, hiker := seeder.user("walker"), seeder.user("hiker")
	loc := toronto(t)
	start := time.Date(2026, 6, 1, 0, 0, 0, 0, loc)
	end := start.AddDate(0, 0, 7)
	var runPoints, walkPoints, runTotals string
	for _, id := range []*string{&runPoints, &walkPoints, &runTotals} {
		if err := pool.QueryRow(t.Context(), `INSERT INTO challenges (title, visibility, timezone, starts_at, ends_at, created_by)
			VALUES ('C', 'public', 'America/Toronto', $1, $2, $3) RETURNING id`, start, end, walker).Scan(id); err != nil {
			t.Fatal(err)
		}
		seeder.exec("INSERT INTO participants (challenge_id, user_id, joined_at) VALUES ($1, $2, $4), ($1, $3, $4)", *id, walker, hiker, start)
	}
	metersOf := func(meters int) *int { return &meters }
	at := start.Add(time.Hour)
	seeder.activity(walker, "walk", at, 14400, metersOf(9000), false)                   // 8 100 s retained
	seeder.activity(walker, "walk", at.Add(time.Hour), 3600, metersOf(5000), false)     // under the cap: 3 600 s
	seeder.activity(walker, "walk", at.Add(2*time.Hour), 14400, metersOf(10005), false) // 9 004.5 s: 9 005 s
	seeder.activity(walker, "walk", at.Add(3*time.Hour), 1500, metersOf(1000), false)   // 900 s, under 20 min
	seeder.activity(walker, "walk", at.Add(4*time.Hour), 600, nil, false)               // without distance: its 600 s
	seeder.activity(hiker, "hike", at, 14400, metersOf(9000), false)
	seeder.activity(hiker, "run", at.Add(time.Hour), 3600, metersOf(1000), false) // the fastest run: its real duration
	window := scoring.Window{Start: start.UTC(), End: end.UTC(), Location: loc, Now: end.UTC()}
	points := &PointsRead{MinSessionSeconds: 1200}
	got, err := NewRepository(gdb).ActivitiesOf(t.Context(), []Scope{
		{ChallengeID: runPoints, Window: window, ReferenceSport: "run", Points: points},
		{ChallengeID: walkPoints, Window: window, ReferenceSport: "walk", Points: points},
		{ChallengeID: runTotals, Window: window, ReferenceSport: "run"},
	})
	if err != nil {
		t.Fatal(err)
	}
	type totals struct{ duration, distance, longest, sessions int }
	for _, tt := range []struct {
		name      string
		challenge string
		walk      totals
	}{
		{"run challenge: the walk capped", runPoints, totals{22205, 25005, 9005, 3}},
		{"walk challenge: the real duration", walkPoints, totals{34500, 25005, 14400, 4}},
		{"totals alone: the walk capped", runTotals, totals{22205, 25005, 0, 0}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var walk, hike *scoring.Activity
			for index, activity := range got[tt.challenge] {
				switch activity.SportCode {
				case "walk":
					walk = &got[tt.challenge][index]
				case "hike":
					hike = &got[tt.challenge][index]
				}
			}
			if walk == nil || hike == nil {
				t.Fatalf("activities %+v, want a walk and a hike", got[tt.challenge])
			}
			if read := (totals{walk.DurationSeconds, *walk.DistanceMeters, walk.LongestSeconds, walk.Sessions}); read != tt.walk {
				t.Fatalf("walk %+v, want %+v", read, tt.walk)
			}
			if hike.DurationSeconds != 14400 {
				t.Fatalf("hike %d s, want its real 14400 s", hike.DurationSeconds)
			}
			for _, activity := range got[tt.challenge] {
				if activity.SportCode == "run" && tt.walk.sessions > 0 && activity.FastestSeconds != 3600 {
					t.Fatalf("fastest run %d s, want its real 3600 s", activity.FastestSeconds)
				}
			}
		})
	}
}
