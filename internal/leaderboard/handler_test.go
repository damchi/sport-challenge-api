package leaderboard

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/damchi/sport-challenge-api/internal/api"
	"github.com/damchi/sport-challenge-api/internal/api/apitest"
	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/platform/auth"
	"github.com/damchi/sport-challenge-api/internal/platform/clock"
	"github.com/damchi/sport-challenge-api/internal/platform/httpx"
	"github.com/damchi/sport-challenge-api/internal/scoring"
)

const (
	challengeID = "8a0c2f4e-1b3d-4e5f-9a7b-6c8d0e2f4a6b"
	ann         = "11111111-1111-4111-8111-111111111111"
	bob         = "22222222-2222-4222-8222-222222222222"
	gone        = "33333333-3333-4333-8333-333333333333"
)

// adminToken is the access token acceptingVerifier grants the admin
// permission to; it accepts any other one without it.
const adminToken = "admin.access.token"

type acceptingVerifier struct{}

func (acceptingVerifier) Verify(_ context.Context, raw string) (auth.Claims, error) {
	return auth.Claims{Subject: "email|123", Admin: raw == adminToken}, nil
}

type leaderboardOnly struct {
	*Handler
	apitest.Others
}

// get serves GET target as cmd/api does (authentication, contract
// validation, handler) and checks the response against the contract.
func get(t *testing.T, svc *Service, target string, withToken bool) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	token := ""
	if withToken {
		token = "some.access.token"
	}
	return getAs(t, svc, target, token)
}

// getAs is get with token as the access token, none if empty.
func getAs(t *testing.T, svc *Service, target, token string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	spec, err := api.GetSpec()
	if err != nil {
		t.Fatal(err)
	}
	validate, err := httpx.RequestValidator(spec, logger, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := httpx.NewRouter(logger)
	r.Use(auth.Protect(nil,
		auth.Authenticate(acceptingVerifier{}, logger),
		auth.CurrentUser(func(context.Context, auth.Claims, string) (string, error) { return ann, nil }, logger),
	))
	api.RegisterHandlersWithOptions(r, api.NewStrictHandlerWithOptions(leaderboardOnly{Handler: NewHandler(svc)}, nil, api.StrictGinServerOptions{
		RequestErrorHandlerFunc:  httpx.BadRequestHandler(logger, nil),
		HandlerErrorFunc:         httpx.ErrorHandler(logger),
		ResponseErrorHandlerFunc: httpx.ErrorHandler(logger),
	}), api.GinServerOptions{
		ErrorHandler: httpx.InvalidParamHandler(logger, nil),
		Middlewares:  []api.MiddlewareFunc{api.MiddlewareFunc(validate)},
	})

	req := httptest.NewRequest(http.MethodGet, target, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	apitest.ValidateResponse(t, httptest.NewRequest(http.MethodGet, target, nil), rec)

	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("body %q is not JSON: %v", rec.Body.String(), err)
	}
	return rec, got
}

func errorCode(body map[string]any) any {
	e, _ := body["error"].(map[string]any)
	return e["code"]
}

// handlerService ranks a challenge of 2 weeks, one week in: ann is on her
// way, bob was eliminated, gone abandoned.
func handlerService(t *testing.T, challenges *fakeChallenges) *Service {
	t.Helper()
	c := twoWeeks(t)
	loc := toronto(t)
	run := func(user string, day, distance int) scoring.Activity {
		return scoring.Activity{
			UserID: user, SportCode: "run", StartedAt: time.Date(2026, 6, day, 7, 0, 0, 0, loc).UTC(),
			DurationSeconds: 1800, DistanceMeters: meters(distance), LongestSeconds: 1800, Sessions: 1,
		}
	}
	repo := &fakeRepo{
		participants: []scoring.Participant{{UserID: ann}, {UserID: bob}, {UserID: gone, Abandoned: true}},
		activities:   []scoring.Activity{run(ann, 2, 5000), run(ann, 9, 4000), run(bob, 2, 5000), run(gone, 2, 9000)},
	}
	if challenges.c.ID == "" {
		challenges.c = c
	}
	// Week 2 is running, a day and a half from its end.
	now := c.EndsAt.Add(-36 * time.Hour)
	profiles := fakeProfiles{names: map[string]Name{ann: annName, bob: bobName}}
	return NewService(challenges, profiles, repo, clock.NewFake(now), 24*time.Hour)
}

func TestGetLeaderboardAnswersEveryCategory(t *testing.T) {
	svc := handlerService(t, &fakeChallenges{})
	rec, body := get(t, svc, "/api/v1/challenges/"+challengeID+"/leaderboard", true)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d (%s), want 200", rec.Code, rec.Body)
	}
	if body["computed_at"] == nil {
		t.Fatalf("body %v has no computed_at", body)
	}
	categories := body["categories"].([]any)
	if len(categories) != 3 {
		t.Fatalf("%d categories, want 3", len(categories))
	}

	timeCategory := categories[0].(map[string]any)
	if timeCategory["type"] != "cumulative_time" {
		t.Fatalf("first category %v, want cumulative_time", timeCategory["type"])
	}
	// Ann and Bob; the one who abandoned is listed, not counted.
	if timeCategory["ranked_count"] != 2.0 {
		t.Fatalf("ranked_count = %v, want 2", timeCategory["ranked_count"])
	}
	entries := timeCategory["entries"].([]any)
	first := entries[0].(map[string]any)
	if first["rank"] != 1.0 || first["value"] != 3600.0 || first["abandoned"] != false || first["elimination"] != nil {
		t.Fatalf("first entry %v, want rank 1, 3600 s, not abandoned, no elimination", first)
	}
	user := first["user"].(map[string]any)
	if user["id"] != ann || user["pseudo"] != "Ann" || user["first_name"] != "Ann" || user["last_name"] != "Archer" || user["avatar"] != nil {
		t.Fatalf("user %v, want ann with her pseudo, her names and no avatar", user)
	}
	// Never the e-mail of another user.
	if _, ok := user["email"]; ok {
		t.Fatalf("user %v carries an e-mail", user)
	}
	// Abandoned: last, with no rank, no value.
	last := entries[len(entries)-1].(map[string]any)
	if last["abandoned"] != true || last["rank"] != nil || last["value"] != nil || last["user"].(map[string]any)["pseudo"] != nil {
		t.Fatalf("last entry %v, want an abandoned one with no rank, no value, no pseudo", last)
	}

	elimination := categories[2].(map[string]any)["entries"].([]any)
	annLine := elimination[0].(map[string]any)["elimination"].(map[string]any)
	if annLine["status"] != "in_progress" || annLine["minimum_meters"] != 7000.0 || annLine["distance_meters"] != 4000.0 || annLine["eliminated_week"] != nil || annLine["week_ends_at"] == nil || annLine["progress_meters"] != nil {
		t.Fatalf("ann's progress %v, want in progress, 4000 of 7000 m, no elimination, no total progress (cumulative distance)", annLine)
	}
}

// TestGetLeaderboardAnswersTheCategoriesOfTheChallenge: 1, 2 or 3
// categories, the answer holds those of the challenge, in their order, and
// matches the contract.
func TestGetLeaderboardAnswersTheCategoriesOfTheChallenge(t *testing.T) {
	all := twoWeeks(t).Categories
	tests := []struct {
		name       string
		categories []Category
		want       []string
	}{
		{"cumulative time only", all[:1], []string{"cumulative_time"}},
		{"with the distance", all[:2], []string{"cumulative_time", "cumulative_distance"}},
		{"with the elimination", []Category{all[0], all[2]}, []string{"cumulative_time", "elimination"}},
		{"every category", all, []string{"cumulative_time", "cumulative_distance", "elimination"}},
		{"with the points", append(all, Category{Type: CategoryPoints, Criteria: []string{scoring.CriterionLongestDuration}, Podium: 5, MinSessionSeconds: 1200}), []string{
			"cumulative_time", "cumulative_distance", "elimination", "points",
		}},
		{"with the elevation", []Category{all[0], {Type: CategoryElevation}}, []string{"cumulative_time", "cumulative_elevation"}},
		{"a crossfit challenge", []Category{{Type: CategoryWOD}}, []string{"wod", "wod", "wod"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := twoWeeks(t)
			c.Categories = tt.categories
			svc := handlerService(t, &fakeChallenges{c: c})
			rec, body := get(t, svc, "/api/v1/challenges/"+challengeID+"/leaderboard", true)
			if rec.Code != http.StatusOK {
				t.Fatalf("status %d (%s), want 200", rec.Code, rec.Body)
			}
			categories := body["categories"].([]any)
			got := make([]string, len(categories))
			for i, cat := range categories {
				got[i], _ = cat.(map[string]any)["type"].(string)
			}
			if !slices.Equal(got, tt.want) {
				t.Fatalf("categories %v, want %v", got, tt.want)
			}
			last := tt.want[len(tt.want)-1]
			if rec, _ := get(t, svc, "/api/v1/challenges/"+challengeID+"/leaderboard?category="+last+"&limit=1", true); rec.Code != http.StatusOK {
				t.Fatalf("%s alone: status %d (%s), want 200", last, rec.Code, rec.Body)
			}
		})
	}
}

// TestGetLeaderboardAnswersProvisionalPoints: in the points category, the
// points of the running week are apart, null for an abandoned participant;
// the other categories have none.
func TestGetLeaderboardAnswersProvisionalPoints(t *testing.T) {
	c := twoWeeks(t)
	c.Categories = []Category{{Type: CategoryCumulativeTime}, {Type: CategoryPoints, Criteria: []string{scoring.CriterionLongestDuration}, Podium: 5, MinSessionSeconds: 1200}}
	svc := handlerService(t, &fakeChallenges{c: c})
	rec, body := get(t, svc, "/api/v1/challenges/"+challengeID+"/leaderboard", true)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d (%s), want 200", rec.Code, rec.Body)
	}
	categories := body["categories"].([]any)
	for _, e := range categories[0].(map[string]any)["entries"].([]any) {
		if v, ok := e.(map[string]any)["provisional_points"]; !ok || v != nil {
			t.Fatalf("time entry %v, want null provisional points", e)
		}
	}
	// Week 1 is locked, ann and bob equal in it; week 2 runs, ann alone in it.
	want := map[string][3]any{ann: {1.0, 10.0, 10.0}, bob: {1.0, 10.0, 0.0}, gone: {nil, nil, nil}}
	for _, e := range categories[1].(map[string]any)["entries"].([]any) {
		entry := e.(map[string]any)
		id := entry["user"].(map[string]any)["id"].(string)
		if got := [3]any{entry["rank"], entry["value"], entry["provisional_points"]}; got != want[id] {
			t.Fatalf("points of %s: rank, value, provisional %v, want %v", id, got, want[id])
		}
	}
}

func TestGetLeaderboardHidesAChallengeTheActorMayNotRead(t *testing.T) {
	// A page asked for, even of a category the challenge may not have, is
	// still not found: nothing is checked before the rights.
	for _, query := range []string{"", "?limit=10", "?category=points&limit=10", "?category=wod&division=women&limit=10", "?category=overall&limit=10", "?category=cumulative_distance&week=1"} {
		svc := handlerService(t, &fakeChallenges{err: apperr.New(apperr.CodeChallengeNotFound, nil)})
		rec, body := get(t, svc, "/api/v1/challenges/"+challengeID+"/leaderboard"+query, true)
		if rec.Code != http.StatusNotFound || errorCode(body) != "challenge_not_found" {
			t.Fatalf("%q: status %d (%s), want 404 challenge_not_found", query, rec.Code, rec.Body)
		}
	}
}

// TestGetLeaderboardPassesTheAdminPermission: the actor asked for the
// challenge carries the admin permission of the token, and only then.
func TestGetLeaderboardPassesTheAdminPermission(t *testing.T) {
	for token, admin := range map[string]bool{adminToken: true, "some.access.token": false} {
		challenges := &fakeChallenges{}
		rec, _ := getAs(t, handlerService(t, challenges), "/api/v1/challenges/"+challengeID+"/leaderboard", token)
		if rec.Code != http.StatusOK || challenges.actor != (auth.Actor{ID: ann, Admin: admin}) {
			t.Fatalf("token %s: status %d, actor %+v, want 200 and admin %v", token, rec.Code, challenges.actor, admin)
		}
	}
}

func TestGetLeaderboardRefusesBadRequests(t *testing.T) {
	svc := handlerService(t, &fakeChallenges{})
	tests := []struct {
		name      string
		target    string
		withToken bool
		wantCode  int
		wantError string
	}{
		{name: "no token", target: "/api/v1/challenges/" + challengeID + "/leaderboard", wantCode: http.StatusUnauthorized, wantError: "unauthenticated"},
		{name: "challenge id not a UUID", target: "/api/v1/challenges/nope/leaderboard", withToken: true, wantCode: http.StatusBadRequest, wantError: "validation_failed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec, body := get(t, svc, tt.target, tt.withToken)
			if rec.Code != tt.wantCode || errorCode(body) != tt.wantError {
				t.Fatalf("status %d (%s), want %d %s", rec.Code, rec.Body, tt.wantCode, tt.wantError)
			}
		})
	}
}

// pagedService ranks five participants in the cumulative time, ann last of
// the ranked ones, and one who abandoned.
func pagedService(t *testing.T) *Service {
	t.Helper()
	c := twoWeeks(t)
	c.Categories = []Category{{Type: CategoryCumulativeTime}, {Type: CategoryCumulativeDistance}}
	ids := []string{
		"44444444-4444-4444-8444-444444444441", "44444444-4444-4444-8444-444444444442",
		"44444444-4444-4444-8444-444444444443", "44444444-4444-4444-8444-444444444444", ann,
	}
	var participants []scoring.Participant
	var activities []scoring.Activity
	for i, id := range ids {
		participants = append(participants, scoring.Participant{UserID: id})
		activities = append(activities, scoring.Activity{UserID: id, SportCode: "run", StartedAt: c.StartsAt, DurationSeconds: 1000 - 100*i, DistanceMeters: meters(5000)})
	}
	participants = append(participants, scoring.Participant{UserID: gone, Abandoned: true})
	repo := &fakeRepo{participants: participants, activities: activities}
	return NewService(&fakeChallenges{c: c}, fakeProfiles{}, repo, clock.NewFake(c.StartsAt.Add(24*time.Hour)), 24*time.Hour)
}

// TestGetLeaderboardPages: with a limit, the podium, a page after it, my
// line and the cursor of the next page, which gives that category alone;
// every answer matches the contract.
func TestGetLeaderboardPages(t *testing.T) {
	svc := pagedService(t)
	base := "/api/v1/challenges/" + challengeID + "/leaderboard"
	userOf := func(e any) any { return e.(map[string]any)["user"].(map[string]any)["id"] }

	rec, body := get(t, svc, base+"?limit=1", true)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d (%s), want 200", rec.Code, rec.Body)
	}
	categories := body["categories"].([]any)
	if len(categories) != 2 {
		t.Fatalf("%d categories, want both", len(categories))
	}
	timeCat := categories[0].(map[string]any)
	podium, entries := timeCat["podium"].([]any), timeCat["entries"].([]any)
	if len(podium) != 3 || len(entries) != 1 || timeCat["next_cursor"] == nil || userOf(timeCat["me"]) != ann || timeCat["ranked_count"] != 5.0 {
		t.Fatalf("time category %v, want 3 on the podium, 1 line, a cursor and my line", timeCat)
	}
	// The distance: all equal, everyone on the podium, nothing after.
	distance := categories[1].(map[string]any)
	if len(distance["podium"].([]any)) != 5 || len(distance["entries"].([]any)) != 1 || distance["next_cursor"] != nil {
		t.Fatalf("distance category %v, want the 5 equal ones on the podium, then the abandoned one, and the end", distance)
	}

	cursor := timeCat["next_cursor"].(string)
	rec, body = get(t, svc, base+"?category=cumulative_time&limit=5&cursor="+cursor, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("next page: status %d (%s), want 200", rec.Code, rec.Body)
	}
	categories = body["categories"].([]any)
	next := categories[0].(map[string]any)
	if len(categories) != 1 || len(next["entries"].([]any)) != 2 || userOf(next["entries"].([]any)[0]) != ann || next["next_cursor"] != nil {
		t.Fatalf("next page %v, want the time alone: ann then the abandoned one, and the end", body)
	}

	rec, body = get(t, svc, base, true)
	if rec.Code != http.StatusOK || body["categories"].([]any)[0].(map[string]any)["podium"] != nil {
		t.Fatalf("without limit: status %d, %v, want no podium", rec.Code, body)
	}
}

// TestGetLeaderboardOverall: the overall ranking comes with the categories, or
// alone with category=overall, each line with its medals, as in the contract.
func TestGetLeaderboardOverall(t *testing.T) {
	service := pagedService(t)
	base := "/api/v1/challenges/" + challengeID + "/leaderboard"

	// Everyone has the gold of the distance; the first three of the time
	// take its medals, ann is fifth of it.
	rec, body := get(t, service, base+"?limit=1", true)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d (%s), want 200", rec.Code, rec.Body)
	}
	overall := body["overall"].(map[string]any)
	podium, me := overall["podium"].([]any), overall["me"].(map[string]any)
	if len(body["categories"].([]any)) != 2 || len(podium) != 3 || len(overall["entries"].([]any)) != 1 || overall["ranked_count"] != 5.0 || overall["next_cursor"] == nil {
		t.Fatalf("body %v, want both categories and the overall ranking: 3 on the podium, 1 line and a cursor", body)
	}
	if first := podium[0].(map[string]any); first["rank"] != 1.0 || first["gold"] != 2.0 || first["silver"] != 0.0 || first["bronze"] != 0.0 {
		t.Fatalf("first line %v, want rank 1 with 2 golds", first)
	}
	if _, valued := me["value"]; valued || me["rank"] != 4.0 || me["gold"] != 1.0 || me["user"].(map[string]any)["id"] != ann {
		t.Fatalf("me %v, want ann at rank 4 with 1 gold and no value", me)
	}
	// Each medal with its category and week 1, in progress: from gold to
	// bronze, then in category order; the gold of the distance, a tie, on
	// every line.
	medal := func(category, place string) any {
		return map[string]any{"category": category, "week": 1.0, "place": place}
	}
	for _, test := range []struct {
		name string
		line any
		want []any
	}{
		{"first", podium[0], []any{medal("cumulative_time", "gold"), medal("cumulative_distance", "gold")}},
		{"second", podium[1], []any{medal("cumulative_distance", "gold"), medal("cumulative_time", "silver")}},
		{"me", me, []any{medal("cumulative_distance", "gold")}},
	} {
		if got := test.line.(map[string]any)["medals"]; !reflect.DeepEqual(got, test.want) {
			t.Errorf("medals of the %s line = %v, want %v", test.name, got, test.want)
		}
	}

	rec, body = get(t, service, base+"?category=overall&limit=5&cursor="+overall["next_cursor"].(string), true)
	if rec.Code != http.StatusOK {
		t.Fatalf("next page: status %d (%s), want 200", rec.Code, rec.Body)
	}
	next := body["overall"].(map[string]any)
	entries := next["entries"].([]any)
	if len(body["categories"].([]any)) != 0 || len(entries) != 2 || next["next_cursor"] != nil {
		t.Fatalf("next page %v, want the overall ranking alone: ann, the abandoned one, and the end", body)
	}
	if last := entries[1].(map[string]any); last["abandoned"] != true || last["rank"] != nil || last["gold"] != 0.0 || !reflect.DeepEqual(last["medals"], []any{}) {
		t.Fatalf("last line %v, want an abandoned one with no rank nor medal", last)
	}

	// Without limit: every line, no podium nor cursor.
	if rec, body = get(t, service, base+"?category=overall", true); rec.Code != http.StatusOK {
		t.Fatalf("whole: status %d (%s), want 200", rec.Code, rec.Body)
	}
	whole := body["overall"].(map[string]any)
	if len(body["categories"].([]any)) != 0 || len(whole["entries"].([]any)) != 6 || whole["podium"] != nil || whole["next_cursor"] != nil {
		t.Fatalf("whole %v, want the 6 lines of the overall ranking alone, no podium nor cursor", body)
	}

	// A reader who abandoned has their line: no rank, no medal.
	abandonedReader := pagedService(t)
	participants := abandonedReader.repo.(*fakeRepo).participants
	participants[slices.IndexFunc(participants, func(participant scoring.Participant) bool { return participant.UserID == ann })].Abandoned = true
	_, body = get(t, abandonedReader, base+"?category=overall&limit=1", true)
	if me := body["overall"].(map[string]any)["me"].(map[string]any); me["abandoned"] != true || me["rank"] != nil || me["gold"] != 0.0 || me["silver"] != 0.0 || me["bronze"] != 0.0 || !reflect.DeepEqual(me["medals"], []any{}) {
		t.Fatalf("me %v, want ann abandoned, without rank nor medal", me)
	}

	if _, body = get(t, service, base+"?category=cumulative_time", true); body["overall"] != nil {
		t.Fatalf("overall %v with another category, want null", body["overall"])
	}

	// A CrossFit challenge has no overall ranking.
	crossFitChallenge := twoWeeks(t)
	crossFitChallenge.Categories = []Category{{Type: CategoryWOD}}
	crossFitService := handlerService(t, &fakeChallenges{c: crossFitChallenge})
	if rec, body = get(t, crossFitService, base, true); rec.Code != http.StatusOK || body["overall"] != nil {
		t.Fatalf("CrossFit: status %d, overall %v, want 200 and null", rec.Code, body["overall"])
	}
	if rec, body = get(t, crossFitService, base+"?category=overall", true); rec.Code != http.StatusBadRequest || errorCode(body) != "validation_failed" {
		t.Fatalf("CrossFit, category=overall: status %d (%s), want 400 validation_failed", rec.Code, rec.Body)
	}
}

// TestToOverallRefusesALineWithoutMedals: a line without medals, wherever it
// is in the overall ranking, gives an error and never a panic; with its
// medals, it is answered as before.
func TestToOverallRefusesALineWithoutMedals(t *testing.T) {
	withMedals := Ranked{Entry: scoring.Entry{UserID: ann, Rank: 1, Value: 1}, Medals: &Medals{Gold: 1}}
	withoutMedals := Ranked{Entry: scoring.Entry{UserID: bob, Rank: 2}}
	fourthPlace := Ranked{Entry: scoring.Entry{UserID: bob, Rank: 2, Value: 1}, Medals: &Medals{Gold: 1, Won: []Medal{{Category: CategoryPoints, Place: 4}}}}
	tests := []struct {
		name    string
		overall CategoryPage
		wantErr bool
	}{
		{"every line with its medals", CategoryPage{Podium: []Ranked{withMedals}, Entries: []Ranked{withMedals}, Me: &withMedals}, false},
		{"a line of the entries without medals", CategoryPage{Entries: []Ranked{withMedals, withoutMedals}}, true},
		{"a line of the podium without medals", CategoryPage{Podium: []Ranked{withoutMedals}}, true},
		{"the reader's line without medals", CategoryPage{Me: &withoutMedals}, true},
		{"a medal off the podium", CategoryPage{Entries: []Ranked{fourthPlace}}, true},
		{"a medal of a week before the first", CategoryPage{Entries: []Ranked{{Entry: scoring.Entry{UserID: bob, Rank: 1}, Medals: &Medals{Gold: 1, Won: []Medal{{Category: CategoryPoints, Week: -1, Place: 1}}}}}}, true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := toOverall(test.overall)
			if (err != nil) != test.wantErr {
				t.Fatalf("toOverall() error = %v, want an error: %t", err, test.wantErr)
			}
			if !test.wantErr && (got.Entries[0].Gold != 1 || *got.Entries[0].Rank != 1 || got.Me.Gold != 1 || (*got.Podium)[0].Gold != 1) {
				t.Fatalf("toOverall() = %+v, want ann's gold on every line", got)
			}
		})
	}
}

// TestToOverallEntriesMedals: each medal gives its week, null for a final
// one, in the order of the line; a participant who abandoned keeps their
// medals, without rank.
func TestToOverallEntriesMedals(t *testing.T) {
	won := []Medal{
		{Category: CategoryCumulativeTime, Week: 1, Place: 1},
		{Category: CategoryCumulativeDistance, Week: 2, Place: 1},
		{Category: CategoryCumulativeTime, Place: 1},
		{Category: CategoryCumulativeTime, Week: 1, Place: 2},
	}
	tests := []struct {
		name     string
		line     Ranked
		wantRank *int
		want     []api.OverallMedal
	}{
		{
			"a week medal",
			Ranked{Entry: scoring.Entry{UserID: ann, Rank: 1}, Medals: &Medals{Gold: 1, Won: won[:1]}},
			new(1),
			[]api.OverallMedal{{Category: api.OverallMedalCategoryCumulativeTime, Week: new(1), Place: api.Gold}},
		},
		{
			"a final medal",
			Ranked{Entry: scoring.Entry{UserID: ann, Rank: 1}, Medals: &Medals{Gold: 1, Won: won[2:3]}},
			new(1),
			[]api.OverallMedal{{Category: api.OverallMedalCategoryCumulativeTime, Place: api.Gold}},
		},
		{
			"an abandoned medallist",
			Ranked{Entry: scoring.Entry{UserID: ann, Abandoned: true}, Medals: &Medals{Gold: 1, Won: won[1:2]}},
			nil,
			[]api.OverallMedal{{Category: api.OverallMedalCategoryCumulativeDistance, Week: new(2), Place: api.Gold}},
		},
		{
			"medals in the order of the line",
			Ranked{Entry: scoring.Entry{UserID: ann, Rank: 1}, Medals: &Medals{Gold: 3, Silver: 1, Won: won}},
			new(1),
			[]api.OverallMedal{
				{Category: api.OverallMedalCategoryCumulativeTime, Week: new(1), Place: api.Gold},
				{Category: api.OverallMedalCategoryCumulativeDistance, Week: new(2), Place: api.Gold},
				{Category: api.OverallMedalCategoryCumulativeTime, Place: api.Gold},
				{Category: api.OverallMedalCategoryCumulativeTime, Week: new(1), Place: api.Silver},
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := toOverallEntries([]Ranked{test.line})
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got[0].Rank, test.wantRank) || got[0].Abandoned != test.line.Abandoned || !reflect.DeepEqual(got[0].Medals, test.want) {
				t.Fatalf("toOverallEntries() = %+v, want rank %v and medals %+v", got[0], test.wantRank, test.want)
			}
		})
	}
}

// TestContractGivesTheWholeOverallRanking: the rankings of an admin correction
// carry the overall ranking whole, its medals on each line; none in a
// CrossFit challenge.
func TestContractGivesTheWholeOverallRanking(t *testing.T) {
	board, err := pagedService(t).Get(t.Context(), auth.Actor{ID: ann}, challengeID)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Contract(board)
	if err != nil {
		t.Fatal(err)
	}
	if got.Overall == nil || len(got.Overall.Entries) != 6 || got.Overall.RankedCount != 5 || got.Overall.Podium != nil || got.Overall.Me != nil || got.Overall.NextCursor != nil {
		t.Fatalf("overall %+v, want its 6 lines, 5 ranked, no podium, line of mine nor cursor", got.Overall)
	}
	if first := got.Overall.Entries[0]; first.Rank == nil || *first.Rank != 1 || first.Gold != 2 || len(first.Medals) != 2 || first.Medals[0].Week == nil || *first.Medals[0].Week != 1 {
		t.Fatalf("first line %+v, want rank 1 with the 2 golds of week 1", first)
	}
	if last := got.Overall.Entries[5]; !last.Abandoned || last.Rank != nil {
		t.Fatalf("last line %+v, want the abandoned one, without rank", last)
	}

	crossFitChallenge := twoWeeks(t)
	crossFitChallenge.Categories = []Category{{Type: CategoryWOD}}
	crossFitBoard, err := handlerService(t, &fakeChallenges{c: crossFitChallenge}).Get(t.Context(), auth.Actor{ID: ann}, challengeID)
	if err != nil {
		t.Fatal(err)
	}
	if got, err = Contract(crossFitBoard); err != nil || got.Overall != nil {
		t.Fatalf("overall %+v, err %v, want none in a CrossFit challenge", got.Overall, err)
	}
}

func TestGetLeaderboardPageRefusals(t *testing.T) {
	base := "/api/v1/challenges/" + challengeID + "/leaderboard"
	_, first := get(t, pagedService(t), base+"?limit=1", true)
	cursor := first["categories"].([]any)[0].(map[string]any)["next_cursor"].(string)
	overallCursor := first["overall"].(map[string]any)["next_cursor"].(string)
	tests := []struct {
		name       string
		query      string
		wantCode   string
		wantFields string
	}{
		{"limit 0", "?limit=0", "validation_failed", "limit"},
		{"limit 101", "?limit=101", "validation_failed", "limit"},
		{"unknown category", "?category=fastest", "validation_failed", "category"},
		{"category not in the challenge", "?category=points&limit=5", "validation_failed", "category"},
		{"cursor without limit nor category", "?cursor=" + cursor, "validation_failed", "category,limit"},
		{"cursor without category", "?limit=5&cursor=" + cursor, "validation_failed", "category"},
		{"cursor that does not decode", "?category=cumulative_time&limit=5&cursor=%25%25", "validation_failed", "cursor"},
		{"cursor without position", "?category=cumulative_time&limit=5&cursor=bnVsbA", "validation_failed", "cursor"},
		{"cursor of another category", "?category=cumulative_distance&limit=5&cursor=" + cursor, "validation_failed", "cursor"},
		{"cursor of a category for the overall ranking", "?category=overall&limit=5&cursor=" + cursor, "validation_failed", "cursor"},
		{"cursor of the overall ranking for a category", "?category=cumulative_time&limit=5&cursor=" + overallCursor, "validation_failed", "cursor"},
		{"cursor of a ranking that changed", "?category=cumulative_time&limit=5&cursor=" + cursor, "cursor_invalid", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := pagedService(t)
			if tt.wantCode == "cursor_invalid" {
				// The cursor was given before ann's time jumped to the top.
				svc.repo.(*fakeRepo).activities[4].DurationSeconds = 5000
			}
			rec, body := get(t, svc, base+tt.query, true)
			if rec.Code != http.StatusBadRequest || errorCode(body) != tt.wantCode {
				t.Fatalf("status %d, body %v, want 400 %s", rec.Code, body, tt.wantCode)
			}
			params, _ := body["error"].(map[string]any)["params"].(map[string]any)
			if tt.wantFields != "" && params["fields"] != tt.wantFields {
				t.Fatalf("fields %v, want %s", params["fields"], tt.wantFields)
			}
		})
	}
}

// wodService ranks the challenge of crossFit, its short ids replaced by UUIDs
// ("a", of the men, is the reader ann), with two additions: "e", of the men,
// has no score, and "a" alone scores the WOD of week 2, not locked yet.
func wodService(t *testing.T) *Service {
	t.Helper()
	challenge, repo, now := crossFit(t)
	ids := map[string]string{"a": ann, "b": bob, "c": gone, "d": "44444444-4444-4444-8444-444444444441", "e": "44444444-4444-4444-8444-444444444442"}
	repo.participants = append(repo.participants, scoring.Participant{UserID: "e", Division: scoring.DivisionMen})
	repo.workouts = append(repo.workouts, scoring.Workout{
		ID: "w2", Day: scoring.StartOfDay(2026, 6, 9, toronto(t)), Counting: scoring.ScoreReps,
		Results: []scoring.WODResult{{UserID: "a", Reps: 50}},
	})
	for index := range repo.participants {
		repo.participants[index].UserID = ids[repo.participants[index].UserID]
	}
	for _, workout := range repo.workouts {
		for index := range workout.Results {
			workout.Results[index].UserID = ids[workout.Results[index].UserID]
		}
	}
	return NewService(&fakeChallenges{c: challenge}, fakeProfiles{}, repo, clock.NewFake(now), 24*time.Hour)
}

// TestGetLeaderboardWOD: the three rankings of the WOD category, each with its
// division, my line and its pages (README §5.6); every answer matches the
// contract.
func TestGetLeaderboardWOD(t *testing.T) {
	svc := wodService(t)
	base := "/api/v1/challenges/" + challengeID + "/leaderboard"
	rankings := func(query string) []map[string]any {
		t.Helper()
		rec, body := get(t, svc, base+query, true)
		if rec.Code != http.StatusOK {
			t.Fatalf("%q: status %d (%s), want 200", query, rec.Code, rec.Body)
		}
		var out []map[string]any
		for _, category := range body["categories"].([]any) {
			out = append(out, category.(map[string]any))
		}
		return out
	}

	refused := func(query, field string) {
		t.Helper()
		rec, body := get(t, svc, base+query, true)
		refusal, _ := body["error"].(map[string]any)
		params, _ := refusal["params"].(map[string]any)
		if rec.Code != http.StatusBadRequest || errorCode(body) != "validation_failed" || params["fields"] != field {
			t.Errorf("%q: status %d (%s), want 400 validation_failed on %s", query, rec.Code, rec.Body, field)
		}
	}

	all := rankings("")
	if len(all) != 3 {
		t.Fatalf("categories %v, want the three rankings of the WOD alone", all)
	}
	for index, division := range []string{"men", "women", "scratch"} {
		ranking := all[index]
		if ranking["type"] != "wod" || ranking["division"] != division || (ranking["me"] == nil) != (division == "women") {
			t.Errorf("ranking %v, want the %s one, my line but in the women's", ranking, division)
		}
	}
	if me := all[0]["me"].(map[string]any); me["value"] != 18.0 || me["provisional_points"] != 25.0 {
		t.Errorf("my line %v, want 18 points acquired, behind the one who left once week 1 locked, and 25 provisional", me)
	}
	if got := rankings("?category=wod"); len(got) != 3 {
		t.Errorf("%d rankings with category=wod, want the three", len(got))
	}

	for division, podium := range map[string]int{"men": 1, "scratch": 3} {
		query := "?category=wod&division=" + division + "&limit=1"
		first := rankings(query)
		if len(first) != 1 || first[0]["division"] != division || len(first[0]["podium"].([]any)) != podium || first[0]["next_cursor"] == nil {
			t.Fatalf("%s, first page %v, want that ranking alone, %d on the podium and a cursor", division, first, podium)
		}
		cursor := first[0]["next_cursor"].(string)
		next := rankings(query + "&cursor=" + cursor)
		if lines := next[0]["entries"].([]any); len(lines) != 1 || lines[0].(map[string]any)["abandoned"] != true || next[0]["next_cursor"] != nil {
			t.Errorf("%s, next page %v, want the abandoned one and the end", division, next)
		}
		refused("?category=wod&limit=1&cursor="+cursor, "division")
		refused("?category=wod&division=women&limit=1&cursor="+cursor, "cursor")
	}
	refused("?division=men", "division")
	refused("?category=cumulative_time&division=men", "division")
	refused("?category=wod&division=kids", "division")

	// The whole rankings, as the admin previews give them.
	board, err := svc.Get(t.Context(), auth.Actor{ID: ann}, challengeID)
	if err != nil {
		t.Fatal(err)
	}
	whole, err := Contract(board)
	if err != nil || len(whole.Categories) != 3 || whole.Categories[1].Division == nil || *whole.Categories[1].Division != api.CategoryRankingDivisionWomen {
		t.Errorf("Contract() = %+v, %v, want the division of each WOD ranking alone", whole, err)
	}
}

// TestGetLeaderboardWeek: the rankings of a week of the WOD, locked or
// provisional, for a reader who is not a participant too, and the refusals.
func TestGetLeaderboardWeek(t *testing.T) {
	svc := wodService(t)
	challenges := svc.challenges.(*fakeChallenges)
	base := "/api/v1/challenges/" + challengeID + "/leaderboard"
	week := base + "?category=wod&week="
	ranked := func(target string) (map[string]any, []any) {
		t.Helper()
		rec, body := get(t, svc, target, true)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status %d (%s), want 200", target, rec.Code, rec.Body)
		}
		return body, body["categories"].([]any)
	}

	for _, want := range []struct {
		query               string
		number              float64
		locked              bool
		men, scratchEntries int
		myPoints            float64
	}{
		{"1", 1, true, 3, 5, 18},
		{"2", 2, false, 2, 4, 25}, // "d" left before week 2 locked
	} {
		body, rankings := ranked(week + want.query)
		shown, _ := body["week"].(map[string]any)
		if shown["number"] != want.number || shown["locked"] != want.locked || len(rankings) != 3 {
			t.Fatalf("week %s: %v, want the week, locked %v, and its three rankings", want.query, body, want.locked)
		}
		men, women, scratch := rankings[0].(map[string]any), rankings[1].(map[string]any), rankings[2].(map[string]any)
		if len(men["entries"].([]any)) != want.men || len(scratch["entries"].([]any)) != want.scratchEntries || women["me"] != nil {
			t.Errorf("week %s: %v, want %d men, %d in the scratch", want.query, rankings, want.men, want.scratchEntries)
		}
		if me := men["me"].(map[string]any); me["value"] != want.myPoints || me["provisional_points"] != nil {
			t.Errorf("week %s: my line %v, want %v points", want.query, me, want.myPoints)
		}
	}
	if body, _ := ranked(base + "?category=wod"); body["week"] != nil {
		t.Errorf("general rankings: week %v, want null", body["week"])
	}

	scratch := week + "1&division=scratch&limit=1"
	_, first := ranked(scratch)
	cursor, _ := first[0].(map[string]any)["next_cursor"].(string)
	if _, next := ranked(scratch + "&cursor=" + cursor); len(next) != 1 || next[0].(map[string]any)["next_cursor"] != nil {
		t.Errorf("next page %v, want the last one of the scratch", next)
	}

	refused := func(target, field string) {
		t.Helper()
		rec, body := get(t, svc, target, true)
		refusal, _ := body["error"].(map[string]any)
		params, _ := refusal["params"].(map[string]any)
		if rec.Code != http.StatusBadRequest || errorCode(body) != "validation_failed" || params["fields"] != field {
			t.Errorf("%s: status %d (%s), want 400 validation_failed on %s", target, rec.Code, rec.Body, field)
		}
	}
	refused(base+"?week=1", "week")
	refused(base+"?category=cumulative_time&week=1", "category")
	refused(week+"0", "week")
	refused(week+"3", "week")
	refused(week+"2&division=scratch&limit=1&cursor="+cursor, "cursor")
	refused(base+"?category=wod&division=scratch&limit=1&cursor="+cursor, "cursor")

	repo := svc.repo.(*fakeRepo)
	// ann left when "d" did, after week 1 locked and before week 2 did.
	repo.participants[0].Abandoned, repo.participants[0].AbandonedAt = true, repo.participants[3].AbandonedAt
	svc = NewService(challenges, fakeProfiles{}, repo, svc.clock, 24*time.Hour)
	_, rankings := ranked(week + "1&division=scratch")
	if me, _ := rankings[0].(map[string]any)["me"].(map[string]any); me["abandoned"] != false || me["value"] != 12.0 {
		t.Errorf("left after the lock: my line %v, want 12 points, not marked abandoned", me)
	}
	if _, rankings := ranked(week + "2&division=scratch"); rankings[0].(map[string]any)["me"] != nil {
		t.Errorf("left before the lock: %v, want no line of mine", rankings)
	}

	repo.participants = repo.participants[1:] // ann no longer takes part
	svc = NewService(challenges, fakeProfiles{}, repo, svc.clock, 24*time.Hour)
	if _, rankings := ranked(week + "1&division=scratch"); rankings[0].(map[string]any)["me"] != nil || len(rankings[0].(map[string]any)["entries"].([]any)) != 4 {
		t.Errorf("not a participant: %v, want the 4 others and no line of mine", rankings)
	}

	challenges.c = twoWeeks(t)
	svc = NewService(challenges, fakeProfiles{}, &fakeRepo{}, svc.clock, 24*time.Hour)
	refused(week+"1", "category")
	challenges.err = apperr.New(apperr.CodeChallengeNotFound, nil)
	if rec, body := get(t, svc, week+"1", true); rec.Code != http.StatusNotFound || errorCode(body) != "challenge_not_found" {
		t.Errorf("hidden challenge: status %d (%s)", rec.Code, rec.Body)
	}
}

// checkScores checks every line of ranking (podium, entries, me) shows a score
// when shown, and a null one otherwise: the key is always there.
func checkScores(t *testing.T, ranking map[string]any, shown bool) {
	t.Helper()
	lines := append(slices.Clone(ranking["podium"].([]any)), ranking["entries"].([]any)...)
	if len(lines) == 0 || ranking["me"] == nil {
		t.Fatalf("ranking %v, want lines and mine", ranking)
	}
	for _, line := range append(lines, ranking["me"]) {
		if score, ok := line.(map[string]any)["score"]; !ok || (score != nil) != shown {
			t.Errorf("line %v, want its score shown: %v", line, shown)
		}
	}
}

// TestGetWodLeaderboardUnscored: each ranking of a WOD gives its
// participants without a result, to every reader, whole whatever the limit,
// by display name, case and accents ignored (README §2.3); nobody once the
// week is locked; never in the leaderboard of the challenge.
func TestGetWodLeaderboardUnscored(t *testing.T) {
	const lockedWODID, wodID = "55555555-5555-4555-8555-555555555551", "55555555-5555-4555-8555-555555555553"
	const carl = "44444444-4444-4444-8444-444444444442"
	svc := wodService(t)
	repo, challenges := svc.repo.(*fakeRepo), svc.challenges.(*fakeChallenges)
	// Week 1 is locked; in week 2, ann has a result, bob (women), gone (no
	// division) and carl (men) none, the one who left is not listed.
	repo.addWOD(lockedWODID, TypedWOD{Day: repo.workouts[0].Day, Format: "for_time"}, nil)
	repo.addWOD(wodID, TypedWOD{Day: repo.workouts[1].Day, Format: "tabata", Variant: "total"}, []scoring.WODResult{{UserID: ann, Reps: 50}})
	svc.profiles = fakeProfiles{names: map[string]Name{
		ann: annName, bob: bobName,
		gone: {FirstName: pseudo("alice"), LastName: pseudo("Zed")},
		carl: {Pseudo: pseudo("carl"), FirstName: pseudo("Aaron")}, // the pseudo first
	}}
	base := "/api/v1/challenges/" + challengeID + "/wods/" + wodID + "/leaderboard"
	unscored := func(ranking map[string]any) []string {
		t.Helper()
		users, ok := ranking["unscored"].([]any)
		if !ok {
			t.Fatalf("ranking %v, want unscored", ranking)
		}
		ids := make([]string, len(users))
		for index, user := range users {
			ids[index] = user.(map[string]any)["id"].(string)
		}
		return ids
	}
	want := map[string][]string{"men": {carl}, "women": {bob}, "scratch": {gone, bob, carl}}

	for _, sees := range []bool{true, false} {
		challenges.c.ReadsActivities = sees
		rec, body := get(t, svc, base, true)
		if rec.Code != http.StatusOK {
			t.Fatalf("reads activities %v: status %d (%s), want 200", sees, rec.Code, rec.Body)
		}
		for _, category := range body["categories"].([]any) {
			ranking := category.(map[string]any)
			if got := unscored(ranking); !slices.Equal(got, want[ranking["division"].(string)]) {
				t.Errorf("reads activities %v, %s: unscored %v, want %v", sees, ranking["division"], got, want[ranking["division"].(string)])
			}
		}
	}
	_, page := get(t, svc, base+"?division=scratch&limit=1", true)
	if got := unscored(page["categories"].([]any)[0].(map[string]any)); !slices.Equal(got, want["scratch"]) {
		t.Errorf("limit 1: unscored %v, want all of %v", got, want["scratch"])
	}

	locked := "/api/v1/challenges/" + challengeID + "/wods/" + lockedWODID + "/leaderboard"
	_, body := get(t, svc, locked, true)
	for _, category := range body["categories"].([]any) {
		if got := unscored(category.(map[string]any)); len(got) != 0 {
			t.Errorf("locked week: unscored %v, want nobody", got)
		}
	}
	for _, query := range []string{"", "?category=wod&week=2"} {
		_, body = get(t, svc, "/api/v1/challenges/"+challengeID+"/leaderboard"+query, true)
		for _, category := range body["categories"].([]any) {
			if _, ok := category.(map[string]any)["unscored"]; ok {
				t.Errorf("leaderboard %q: %v, want no unscored", query, category)
			}
		}
	}
}

// TestToEntryScore: each value of a score goes to its own field.
func TestToEntryScore(t *testing.T) {
	timeSeconds, rounds, reps, rx, maxValue := 1, 2, 3, true, 4.5
	setTimes := []*int{&timeSeconds, nil}
	entry, err := toEntry(Ranked{Entry: scoring.Entry{UserID: ann, Rank: 1}, Score: &Score{
		Rx: &rx, TimeSeconds: &timeSeconds, Rounds: &rounds, Reps: &reps, MaxValue: &maxValue, SetTimes: setTimes,
	}})
	if err != nil {
		t.Fatal(err)
	}
	want := &api.WODScore{Rx: &rx, TimeSeconds: &timeSeconds, Rounds: &rounds, Reps: &reps, MaxValue: &maxValue, SetTimes: &setTimes}
	if !reflect.DeepEqual(entry.Score, want) {
		t.Errorf("score %+v, want %+v", entry.Score, want)
	}
}

// TestGetWodLeaderboard: the rankings of a typed WOD with its format, its
// variant and the way it counts, the results for the members and the admins
// alone (Q15), and the refusals (README §2.3, §5.6, Q-J).
func TestGetWodLeaderboard(t *testing.T) {
	const forTimeID, emomID, maxID, setsID = "66666666-6666-4666-8666-666666666661", "66666666-6666-4666-8666-666666666662", "66666666-6666-4666-8666-666666666663", "66666666-6666-4666-8666-666666666664"
	svc := wodService(t)
	repo, challenges := svc.repo.(*fakeRepo), svc.challenges.(*fakeChallenges)
	day := scoring.StartOfDay(2026, 6, 9, toronto(t))
	repo.addWOD(forTimeID, TypedWOD{Day: day, Format: "for_time"}, []scoring.WODResult{
		{UserID: ann, Rx: true, TimeSeconds: 300},
		{UserID: bob, Reps: 50},
	})
	const dora = "44444444-4444-4444-8444-444444444443"
	repo.participants = append(repo.participants, scoring.Participant{UserID: dora, Division: scoring.DivisionWomen})
	emomResults := []scoring.WODResult{}
	for index, userID := range []string{ann, bob, gone, "44444444-4444-4444-8444-444444444441", "44444444-4444-4444-8444-444444444442", dora} {
		emomResults = append(emomResults, scoring.WODResult{UserID: userID, Reps: 100 - index})
	}
	// Enough results past the podium for two pages.
	repo.addWOD(emomID, TypedWOD{Day: day, Format: "emom", Variant: "max_reps"}, emomResults)
	repo.addWOD(maxID, TypedWOD{Day: day, Format: "max", MaxUnit: "in"}, []scoring.WODResult{
		{UserID: ann, MaxValue: 100}, {UserID: bob, MaxValue: 102.5},
	})
	setTime := func(seconds int) *int { return &seconds }
	interval := 210
	repo.addWOD(setsID, TypedWOD{Day: day, Format: "for_time", StartIntervalSeconds: &interval}, []scoring.WODResult{
		{UserID: ann, SetTimes: []*int{setTime(140), setTime(143), setTime(150), nil, nil}},
		{UserID: bob, SetTimes: []*int{setTime(189), setTime(189), setTime(189), setTime(189), setTime(189)}},
	})
	base := "/api/v1/challenges/" + challengeID + "/wods/" + forTimeID + "/leaderboard"

	// An admin, a member, then a reader who is neither (an invited user, or
	// anyone for a public challenge): the same ranks and points, the results
	// for the first two. Who is which is the rule of challenge.ReadsActivities.
	for _, reader := range []struct {
		name, token string
		admin, sees bool
	}{
		{"admin", adminToken, true, true},
		{"member", "some.access.token", false, true},
		{"not a member", "some.access.token", false, false},
	} {
		challenges.c.ReadsActivities = reader.sees
		rec, body := getAs(t, svc, base+"?division=scratch&limit=1", reader.token)
		if rec.Code != http.StatusOK || challenges.actor.Admin != reader.admin {
			t.Fatalf("%s: status %d (%s), actor %+v; want 200", reader.name, rec.Code, rec.Body, challenges.actor)
		}
		if wod := body["wod"].(map[string]any); wod["format"] != "for_time" || wod["variant"] != nil || wod["scoring"] != "time" {
			t.Errorf("%s: wod %v, want for_time, no variant, counted by time", reader.name, wod)
		}
		ranking := body["categories"].([]any)[0].(map[string]any)
		podium := ranking["podium"].([]any)
		if ranking["division"] != "scratch" || len(podium) != 2 || podium[1].(map[string]any)["rank"] != 2.0 {
			t.Fatalf("%s: ranking %v, want ann then bob, at the cap, on the podium", reader.name, ranking)
		}
		me := ranking["me"].(map[string]any)
		if me["rank"] != 1.0 || me["provisional_points"] != nil {
			t.Errorf("%s: my line %v, want rank 1 and no provisional points", reader.name, me)
		}
		if score, _ := me["score"].(map[string]any); reader.sees && (score["time_seconds"] != 300.0 || score["rx"] != true || score["reps"] != nil) {
			t.Errorf("my score %v, want 300 s, Rx", score)
		}
		capped, _ := podium[1].(map[string]any)["score"].(map[string]any)
		if reader.sees && (capped["reps"] != 50.0 || capped["rx"] != false || capped["time_seconds"] != nil) {
			t.Errorf("bob's score %v, want 50 reps at the cap, Scaled", capped)
		}
		checkScores(t, ranking, reader.sees)
	}

	challenges.c.ReadsActivities = true
	emom := strings.Replace(base, forTimeID, emomID, 1)
	// Past the podium, a page of one line, then the last one, both as the
	// contract has them.
	_, first := get(t, svc, emom+"?division=scratch&limit=1", true)
	next, _ := first["categories"].([]any)[0].(map[string]any)["next_cursor"].(string)
	if next == "" {
		t.Fatalf("first page %v, want a next cursor", first)
	}
	for _, sees := range []bool{true, false} {
		challenges.c.ReadsActivities = sees
		rec, body := get(t, svc, emom+"?division=scratch&limit=1&cursor="+next, true)
		if rec.Code != http.StatusOK || body["categories"].([]any)[0].(map[string]any)["next_cursor"] != nil {
			t.Fatalf("next page, reads activities %v: status %d (%s), want the last one", sees, rec.Code, rec.Body)
		}
		checkScores(t, body["categories"].([]any)[0].(map[string]any), sees)
	}
	challenges.c.ReadsActivities = true
	_, general := get(t, svc, "/api/v1/challenges/"+challengeID+"/leaderboard?category=wod&division=scratch&limit=1", true)
	generalCursor, _ := general["categories"].([]any)[0].(map[string]any)["next_cursor"].(string)
	if generalCursor == "" {
		t.Fatalf("leaderboard of the challenge %v, want a next cursor", general)
	}
	if rec, body := get(t, svc, emom, true); rec.Code != http.StatusOK || len(body["categories"].([]any)) != 3 ||
		!reflect.DeepEqual(body["wod"], map[string]any{"format": "emom", "variant": "max_reps", "max_unit": nil, "scoring": "reps"}) {
		t.Errorf("emom: status %d (%s), want the three rankings of an emom max reps, counted by reps", rec.Code, rec.Body)
	}
	// A max: the highest value first, its unit, its value and no Rx (README §2.3, Q-O, Q-T).
	maxPage := strings.Replace(base, forTimeID, maxID, 1) + "?division=scratch"
	if rec, body := get(t, svc, maxPage, true); rec.Code != http.StatusOK ||
		!reflect.DeepEqual(body["wod"], map[string]any{"format": "max", "variant": nil, "max_unit": "in", "scoring": "max"}) {
		t.Errorf("max: status %d (%s), want a max in inches, counted by its value", rec.Code, rec.Body)
	} else {
		first := body["categories"].([]any)[0].(map[string]any)["entries"].([]any)[0].(map[string]any)
		want := map[string]any{"rx": nil, "time_seconds": nil, "rounds": nil, "reps": nil, "max_value": 102.5, "set_times": nil}
		if first["rank"] != 1.0 || first["value"] != 25.0 || !reflect.DeepEqual(first["score"], want) {
			t.Errorf("max: first line %v, want bob first, 25 points, 102.5 without Rx", first)
		}
	}
	// Set times: the 5 sets of bob ahead of the 3 of ann, faster; the times
	// to the members alone (README §2.3, Q15, Q-AG).
	setsPage := strings.Replace(base, forTimeID, setsID, 1) + "?division=scratch&limit=1"
	for _, sees := range []bool{true, false} {
		challenges.c.ReadsActivities = sees
		rec, body := get(t, svc, setsPage, true)
		if rec.Code != http.StatusOK || body["wod"].(map[string]any)["scoring"] != "set_times" {
			t.Fatalf("set times, reads activities %v: status %d (%s), want a WOD counted by set times", sees, rec.Code, rec.Body)
		}
		ranking := body["categories"].([]any)[0].(map[string]any)
		first := ranking["podium"].([]any)[0].(map[string]any)
		if first["rank"] != 1.0 || first["user"].(map[string]any)["id"] != bob {
			t.Errorf("set times: first line %v, want bob", first)
		}
		if score, _ := ranking["me"].(map[string]any)["score"].(map[string]any); sees &&
			!reflect.DeepEqual(score["set_times"], []any{140.0, 143.0, 150.0, nil, nil}) {
			t.Errorf("set times: my score %v, want my 3 sets and 2 not finished", score)
		}
		checkScores(t, ranking, sees)
	}
	challenges.c.ReadsActivities = true
	if _, body := get(t, svc, "/api/v1/challenges/"+challengeID+"/leaderboard", true); body["wod"] != nil {
		t.Errorf("leaderboard of the challenge: wod %v, want null", body["wod"])
	}
	if rec, body := get(t, svc, base, false); rec.Code != http.StatusUnauthorized || errorCode(body) != "unauthenticated" {
		t.Errorf("no token: status %d (%s)", rec.Code, rec.Body)
	}
	// June 7: week 2, that of the WOD, is not started.
	early := NewService(challenges, fakeProfiles{}, repo, clock.NewFake(time.Date(2026, 6, 7, 12, 0, 0, 0, toronto(t))), 24*time.Hour)
	for _, refusal := range []struct {
		name, target string
		svc          *Service
		status       int
		code         string
	}{
		{"unknown division", base + "?division=kids", svc, http.StatusBadRequest, "validation_failed"},
		{"limit 0", base + "?limit=0", svc, http.StatusBadRequest, "validation_failed"},
		{"limit 101", base + "?limit=101", svc, http.StatusBadRequest, "validation_failed"},
		{"cursor without division", base + "?limit=1&cursor=abc", svc, http.StatusBadRequest, "validation_failed"},
		{"cursor of the WOD category", emom + "?division=scratch&limit=1&cursor=" + generalCursor, svc, http.StatusBadRequest, "validation_failed"},
		{"WOD id not a UUID", strings.Replace(base, forTimeID, "nope", 1), svc, http.StatusBadRequest, "validation_failed"},
		{"unknown WOD", strings.Replace(base, forTimeID, challengeID, 1), svc, http.StatusNotFound, "not_found"},
		{"week not started", base, early, http.StatusNotFound, "not_found"},
	} {
		if rec, body := get(t, refusal.svc, refusal.target, true); rec.Code != refusal.status || errorCode(body) != refusal.code {
			t.Errorf("%s: status %d (%s), want %d %s", refusal.name, rec.Code, rec.Body, refusal.status, refusal.code)
		}
	}
	challenges.err = apperr.New(apperr.CodeChallengeNotFound, nil)
	if rec, body := get(t, svc, base, true); rec.Code != http.StatusNotFound || errorCode(body) != "challenge_not_found" {
		t.Errorf("hidden challenge: status %d (%s)", rec.Code, rec.Body)
	}
}

func TestGetParticipantPoints(t *testing.T) {
	challenges := &fakeChallenges{c: twoWeeks(t)}
	challenges.c.Categories = append(challenges.c.Categories, Category{
		Type: CategoryPoints, Criteria: []string{scoring.CriterionLongestDuration, scoring.CriterionSessionCount}, Podium: 5, MinSessionSeconds: 1200,
	})
	challenges.c.ReadsActivities = true
	svc := handlerService(t, challenges)
	rec, body := get(t, svc, "/api/v1/challenges/"+challengeID+"/participants/"+ann+"/points", true)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d (%s), want 200", rec.Code, rec.Body)
	}
	weeks, _ := body["weeks"].([]any)
	if body["user_id"] != ann || body["acquired_points"] != float64(20) || body["provisional_points"] != float64(20) || len(weeks) != 2 {
		t.Fatalf("body %v, want ann, 20 acquired in week 1, 20 provisional in week 2", body)
	}
	week1 := weeks[0].(map[string]any)
	criteria := week1["criteria"].([]any)
	if week1["locked"] != true || len(criteria) != 2 || criteria[0].(map[string]any)["criterion"] != "longest_duration" {
		t.Fatalf("week 1 %v, want locked, its two criteria in order", week1)
	}

	t.Run("a value of 0 has no rank", func(t *testing.T) {
		_, body := get(t, svc, "/api/v1/challenges/"+challengeID+"/participants/"+bob+"/points", true)
		week2 := body["weeks"].([]any)[1].(map[string]any)
		if c := week2["criteria"].([]any)[0].(map[string]any); c["rank"] != nil || c["points"] != float64(0) {
			t.Fatalf("bob in week 2 %v, want no rank and no points", c)
		}
	})
	t.Run("a non-member gets no value", func(t *testing.T) {
		outsider := &fakeChallenges{c: challenges.c}
		outsider.c.ReadsActivities = false
		_, body := get(t, handlerService(t, outsider), "/api/v1/challenges/"+challengeID+"/participants/"+ann+"/points", true)
		c := body["weeks"].([]any)[0].(map[string]any)["criteria"].([]any)[0].(map[string]any)
		if c["value"] != nil || c["points"] != float64(10) || c["rank"] != float64(1) {
			t.Fatalf("criterion %v, want rank 1, 10 points, no value", c)
		}
	})
	t.Run("hidden challenge", func(t *testing.T) {
		svc := handlerService(t, &fakeChallenges{err: apperr.New(apperr.CodeChallengeNotFound, nil)})
		rec, body := get(t, svc, "/api/v1/challenges/"+challengeID+"/participants/"+ann+"/points", true)
		if rec.Code != http.StatusNotFound || errorCode(body) != "challenge_not_found" {
			t.Fatalf("status %d (%s), want 404 challenge_not_found", rec.Code, rec.Body)
		}
	})
	t.Run("no points category", func(t *testing.T) {
		rec, body := get(t, handlerService(t, &fakeChallenges{}), "/api/v1/challenges/"+challengeID+"/participants/"+ann+"/points", true)
		if rec.Code != http.StatusNotFound || errorCode(body) != "not_found" {
			t.Fatalf("status %d (%s), want 404 not_found", rec.Code, rec.Body)
		}
	})
}

// TestGetLeaderboardGivesTheTotalProgress: in week 2 of a challenge ranked by
// total progress, ann (5 then 4 km) and bob (5 km then none) are under their
// base week: 0, never below (SC-API-558, SC-API-728).
func TestGetLeaderboardGivesTheTotalProgress(t *testing.T) {
	c := twoWeeks(t)
	c.Categories[2].ProgressRanking = true
	_, body := get(t, handlerService(t, &fakeChallenges{c: c}), "/api/v1/challenges/"+challengeID+"/leaderboard", true)
	entries := body["categories"].([]any)[2].(map[string]any)["entries"].([]any)
	for index, want := range []float64{0, 0} {
		if got := entries[index].(map[string]any)["elimination"].(map[string]any)["progress_meters"]; got != want {
			t.Errorf("entry %d: progress_meters = %v, want %v", index, got, want)
		}
	}
}

// TestOverallMedalWeekJSON: the week of a final medal is written null, never
// left out (api/openapi.yaml, OverallMedal.week).
func TestOverallMedalWeekJSON(t *testing.T) {
	week := 2
	for medal, want := range map[api.OverallMedal]string{
		{Category: api.OverallMedalCategory(CategoryCumulativeTime), Place: api.Gold}:              `"week":null`,
		{Category: api.OverallMedalCategory(CategoryCumulativeTime), Place: api.Gold, Week: &week}: `"week":2`,
	} {
		encoded, err := json.Marshal(medal)
		if err != nil || !strings.Contains(string(encoded), want) {
			t.Errorf("json %s, err %v, want %s", encoded, err, want)
		}
	}
}

// TestGetLeaderboardFlagsTheDoubleOrNothingWeek: in week 2, gone ran 500 m in
// week 1 (1 km minimum missed): in their double-or-nothing week, 2 km to run,
// ranked after the survivors ann and bob (README §2.3).
func TestGetLeaderboardFlagsTheDoubleOrNothingWeek(t *testing.T) {
	c := twoWeeks(t)
	c.Categories[2].FirstWeekMinMeters = 1000
	loc := toronto(t)
	run := func(user string, day, distance int) scoring.Activity {
		return scoring.Activity{
			UserID: user, SportCode: "run", StartedAt: time.Date(2026, 6, day, 7, 0, 0, 0, loc).UTC(),
			DurationSeconds: 1800, DistanceMeters: meters(distance), LongestSeconds: 1800, Sessions: 1,
		}
	}
	repo := &fakeRepo{
		participants: []scoring.Participant{{UserID: ann}, {UserID: bob}, {UserID: gone}},
		activities:   []scoring.Activity{run(ann, 2, 5000), run(ann, 9, 4000), run(bob, 2, 5000), run(gone, 2, 500), run(gone, 9, 600)},
	}
	profiles := fakeProfiles{names: map[string]Name{ann: annName, bob: bobName}}
	svc := NewService(&fakeChallenges{c: c}, profiles, repo, clock.NewFake(c.EndsAt.Add(-36*time.Hour)), 24*time.Hour)

	_, body := get(t, svc, "/api/v1/challenges/"+challengeID+"/leaderboard", true)
	entries := body["categories"].([]any)[2].(map[string]any)["entries"].([]any)
	for index, want := range []struct {
		user    string
		double  bool
		minimum float64
	}{{ann, false, 7000}, {bob, false, 7000}, {gone, true, 2000}} {
		entry := entries[index].(map[string]any)
		progress := entry["elimination"].(map[string]any)
		if entry["user"].(map[string]any)["id"] != want.user || progress["double_or_nothing"] != want.double || progress["minimum_meters"] != want.minimum {
			t.Errorf("entry %d: %v %v, want %s, double_or_nothing %v, minimum %v", index, entry["user"], progress, want.user, want.double, want.minimum)
		}
	}
}

func TestGetParticipantWeeks(t *testing.T) {
	weeksOf := func(svc *Service, user, category string) (*httptest.ResponseRecorder, map[string]any) {
		return get(t, svc, "/api/v1/challenges/"+challengeID+"/participants/"+user+"/weeks?category="+category, true)
	}
	// A non-participant of a public challenge sees the values too.
	outsider := &fakeChallenges{c: twoWeeks(t)}
	outsider.c.ReadsActivities = false
	svc := handlerService(t, outsider)

	t.Run("time of each week, summing to the value of the leaderboard", func(t *testing.T) {
		rec, body := weeksOf(svc, ann, "cumulative_time")
		if rec.Code != http.StatusOK {
			t.Fatalf("status %d (%s), want 200", rec.Code, rec.Body)
		}
		if scopes := svc.repo.(*fakeRepo).scopes; len(scopes) != 1 || scopes[0].UserID != ann || !scopes[0].EveryWeek {
			t.Fatalf("activities read for %+v, want ann alone, every week", scopes)
		}
		_, board := get(t, svc, "/api/v1/challenges/"+challengeID+"/leaderboard", true)
		value := board["categories"].([]any)[0].(map[string]any)["entries"].([]any)[0].(map[string]any)["value"]
		weeks := body["weeks"].([]any)
		week1, week2 := weeks[0].(map[string]any), weeks[1].(map[string]any)
		if body["total"] != float64(3600) || value != body["total"] || body["frozen"] != false || len(weeks) != 2 {
			t.Fatalf("body %v, want a total of 3600 s over 2 weeks, the value of the leaderboard (%v)", body, value)
		}
		if week1["value"] != float64(1800) || week1["locked"] != true || week2["locked"] != false || week1["elimination"] != nil {
			t.Fatalf("weeks %v, want 1800 s in week 1 locked, week 2 running, no elimination", weeks)
		}
	})
	t.Run("elimination: minimum, outcome and progress of each week", func(t *testing.T) {
		_, body := weeksOf(svc, ann, "elimination")
		weeks := body["weeks"].([]any)
		week1 := weeks[0].(map[string]any)["elimination"].(map[string]any)
		week2 := weeks[1].(map[string]any)["elimination"].(map[string]any)
		if body["total"] != float64(9000) || week1["outcome"] != "not_judged" || week1["minimum_meters"] != nil || week1["counts"] != false {
			t.Fatalf("body %v, want 9 km cumulated, week 1 not judged", body)
		}
		if week2["outcome"] != "in_progress" || week2["minimum_meters"] != float64(7000) || week2["counts"] != true || week2["progress_meters"] != nil {
			t.Fatalf("week 2 %v, want in progress at 7 km, counting, no progress in a challenge ranked by distance", week2)
		}
	})
	t.Run("one who abandoned without a lock has no week", func(t *testing.T) {
		_, body := weeksOf(svc, gone, "cumulative_distance")
		if body["abandoned"] != true || len(body["weeks"].([]any)) != 0 || body["total"] != float64(0) {
			t.Fatalf("body %v, want abandoned, no week", body)
		}
	})
	t.Run("frozen", func(t *testing.T) {
		svc := handlerService(t, &fakeChallenges{})
		frozenAt := svc.clock.Now().Add(48 * time.Hour)
		svc.clock = clock.NewFake(frozenAt.Add(time.Hour))
		repo := svc.repo.(*fakeRepo)
		// Frozen under a former rule, at another value than that of today,
		// which the weeks give (SC-API-803).
		repo.snapshots, repo.frozenAt = map[string]json.RawMessage{
			CategoryCumulativeDistance: json.RawMessage(`{"entries":[{"user_id":"` + ann + `","rank":1,"value":28000,"abandoned":false}]}`),
		}, frozenAt
		_, body := weeksOf(svc, ann, "cumulative_distance")
		weeks := body["weeks"].([]any)
		if body["frozen"] != true || body["computed_at"] != frozenAt.UTC().Format(time.RFC3339) || weeks[1].(map[string]any)["locked"] != true || body["total"] != float64(9000) {
			t.Fatalf("body %v, want frozen at %v, every week locked, 9 km", body, frozenAt)
		}
	})
	for _, tc := range []struct {
		name, user, category string
		challenges           *fakeChallenges
		status               int
		code                 string
	}{
		{name: "hidden challenge", user: ann, category: "elimination", challenges: &fakeChallenges{err: apperr.New(apperr.CodeChallengeNotFound, nil)}, status: http.StatusNotFound, code: "challenge_not_found"},
		{name: "category not in the challenge", user: ann, category: "cumulative_elevation", challenges: &fakeChallenges{}, status: http.StatusNotFound, code: "not_found"},
		{name: "not a participant", user: "00000000-0000-0000-0000-00000000000f", category: "cumulative_time", challenges: &fakeChallenges{}, status: http.StatusNotFound, code: "not_found"},
		{name: "points category", user: ann, category: "points", challenges: &fakeChallenges{}, status: http.StatusBadRequest, code: "validation_failed"},
		{name: "no category", user: ann, category: "", challenges: &fakeChallenges{}, status: http.StatusBadRequest, code: "validation_failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec, body := weeksOf(handlerService(t, tc.challenges), tc.user, tc.category)
			if rec.Code != tc.status || errorCode(body) != tc.code {
				t.Fatalf("status %d (%s), want %d %s", rec.Code, rec.Body, tc.status, tc.code)
			}
		})
	}
}

// TestGetLeaderboardCategoryWeek: with week, a category answers the ranking
// of that week with the week and its lock, and the overall ranking is null.
func TestGetLeaderboardCategoryWeek(t *testing.T) {
	svc := handlerService(t, &fakeChallenges{})
	base := "/api/v1/challenges/" + challengeID + "/leaderboard"
	for _, tt := range []struct {
		name, query string
		week        map[string]any
		annValue    float64
	}{
		{"week 1, locked", "?category=cumulative_distance&week=1", map[string]any{"number": 1.0, "locked": true}, 5000},
		{"week 2, provisional", "?category=cumulative_distance&week=2&limit=10", map[string]any{"number": 2.0, "locked": false}, 4000},
		{"elimination, progress of the week", "?category=elimination&week=2", map[string]any{"number": 2.0, "locked": false}, -1000},
	} {
		rec, body := get(t, svc, base+tt.query, true)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status %d (%s), want 200", tt.name, rec.Code, rec.Body)
		}
		categories := body["categories"].([]any)
		if !reflect.DeepEqual(body["week"], tt.week) || body["overall"] != nil || len(categories) != 1 {
			t.Fatalf("%s: week %v, overall %v, %d categories", tt.name, body["week"], body["overall"], len(categories))
		}
		if me := categories[0].(map[string]any)["me"].(map[string]any); me["value"] != tt.annValue || me["elimination"] != nil || me["provisional_points"] != nil {
			t.Errorf("%s: ann's line %v, want the distance of the week %v", tt.name, me, tt.annValue)
		}
	}
	if _, body := get(t, svc, base+"?category=cumulative_distance", true); body["week"] != nil {
		t.Errorf("without week: week %v, want null", body["week"])
	}
	for _, query := range []string{"?category=cumulative_distance&week=3", "?category=cumulative_distance&week=0", "?category=cumulative_distance&week=53", "?week=1", "?category=overall&week=1"} {
		if rec, body := get(t, svc, base+query, true); rec.Code != http.StatusBadRequest || errorCode(body) != "validation_failed" {
			t.Errorf("%s: status %d, %v, want 400 validation_failed", query, rec.Code, body)
		}
	}
}
