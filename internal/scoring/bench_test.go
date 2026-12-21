package scoring

import (
	"strconv"
	"testing"
	"time"
)

// benchChallenge is a challenge of 5,000 participants over weeks weeks, one
// group of sessions per participant, week and sport (3 sports): 780,000
// groups over 52 weeks, as the repository gives them to the points category.
// Its window is read at the end, every week locked.
func benchChallenge(b *testing.B, weeks int) (Window, []Participant, []Activity) {
	b.Helper()
	loc, err := time.LoadLocation("America/Toronto")
	if err != nil {
		b.Fatal(err)
	}
	const users = 5000
	start := StartOfDay(2026, 1, 5, loc)
	w := Window{Start: start, End: StartOfDay(2026, 1, 5+7*weeks, loc), Location: loc}
	w.Now = w.End.Add(24 * time.Hour)
	participants := make([]Participant, users)
	activities := make([]Activity, 0, users*weeks*3)
	for u := range users {
		id := strconv.Itoa(u)
		participants[u] = Participant{UserID: id}
		for n := range weeks {
			at := StartOfDay(2026, 1, 5+7*n+u%7, loc).Add(time.Duration(u%20) * time.Hour)
			for i, sport := range []string{"run", "ride", "swim"} {
				meters := 1000 + u%5000 + 100*n + i
				activities = append(activities, Activity{
					UserID: id, SportCode: sport, StartedAt: at, DurationSeconds: 1800 + u%600,
					DistanceMeters: &meters, LongestSeconds: 1800 + u%600, LongestMeters: &meters, Sessions: 1 + u%3,
				})
			}
		}
	}
	return w, participants, activities
}

// BenchmarkScore5000 measures the scoring of one leaderboard read of a large
// challenge, the database aside (BenchmarkActivities5000, module
// leaderboard): the points and elimination categories cut the weeks, the
// cumulative time does not and is the reference.
func BenchmarkScore5000(b *testing.B) {
	w, participants, activities := benchChallenge(b, 52)
	benchScorers(b, w, participants, activities)
}

// BenchmarkScore5000Abandoned is BenchmarkScore5000 where half of the
// participants left halfway: each week checks when they left against its
// lock (RankedAfterLeaving), which must not cost more than the scoring.
func BenchmarkScore5000Abandoned(b *testing.B) {
	w, participants, activities := benchChallenge(b, 52)
	leftAt := w.Start.AddDate(0, 0, 7*26)
	for index := range participants {
		if index%2 == 0 {
			participants[index].Abandoned, participants[index].AbandonedAt = true, &leftAt
		}
	}
	benchScorers(b, w, participants, activities)
}

// benchScorers measures each scorer of a large challenge on one read.
func benchScorers(b *testing.B, w Window, participants []Participant, activities []Activity) {
	b.Helper()
	scorers := []struct {
		name   string
		scorer Scorer
	}{
		{"cumulative time", Duration{}},
		{"points", Points{
			Criteria: []string{CriterionLongestDuration, CriterionLongestDistance, CriterionSessionCount}, Podium: 10,
		}},
		{"elimination", Elimination{Sport: "run", StepMeters: 100}},
	}
	for _, s := range scorers {
		b.Run(s.name, func(b *testing.B) {
			for b.Loop() {
				s.scorer.Score(w, participants, activities)
			}
		})
	}
}

// BenchmarkWeekRankings5000 measures what the overall ranking adds to one
// leaderboard read (README §5.5), over 12 and 52 weeks: for each kind of
// category, its final ranking (Score) against the rankings of its weeks
// (WeekRankingsOf), then the overall ranking of the three with all their
// weeks.
func BenchmarkWeekRankings5000(b *testing.B) {
	points := Points{Criteria: []string{CriterionLongestDuration, CriterionLongestDistance, CriterionSessionCount}, Podium: 10}
	scorers := []struct {
		name   string
		scorer Scorer
	}{
		{"cumulative time", Duration{}},
		{"points", points},
		{"elimination", Elimination{Sport: "run", StepMeters: 100}},
	}
	for _, duration := range []int{12, 52} {
		b.Run(strconv.Itoa(duration)+" weeks", func(b *testing.B) {
			w, participants, activities := benchChallenge(b, duration)
			for _, category := range scorers {
				b.Run(category.name+", final", func(b *testing.B) {
					for b.Loop() {
						category.scorer.Score(w, participants, activities)
					}
				})
				b.Run(category.name+", every week", func(b *testing.B) {
					for b.Loop() {
						WeekRankingsOf(category.scorer, w, participants, activities)
					}
				})
			}
			b.Run("overall of the three, every week", func(b *testing.B) {
				finals := make([][]Entry, len(scorers))
				weeks := make([][][]Entry, len(scorers))
				for index, category := range scorers {
					finals[index] = category.scorer.Score(w, participants, activities)
					weeks[index] = WeekRankingsOf(category.scorer, w, participants, activities)
				}
				for b.Loop() {
					Overall(participants, finals, weeks)
				}
			})
		})
	}
}
