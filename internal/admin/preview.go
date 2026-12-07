package admin

import (
	"cmp"
	"maps"
	"slices"
	"time"

	"github.com/damchi/sport-challenge-api/internal/leaderboard"
	"github.com/damchi/sport-challenge-api/internal/scoring"
)

// What a change does to the frozen results of a challenge (resultsChange).
const (
	ResultsRefrozen = "refrozen"
	ResultsReopened = "reopened"
	ResultsFrozen   = "frozen"
)

// SportChange is the reference sport of a challenge before and after a
// change.
type SportChange struct {
	Before, After string
}

// WeekChange is a week whose outcome a change moves: Locked after the
// change, it is judged again (its eliminations or acquired points change);
// otherwise recomputed (its provisional points or elimination minimum).
type WeekChange struct {
	Number int
	Locked bool
}

// PointsChange is a participant whose points of a week of the points
// category change: Before and After are 0 when not ranked in it;
// Provisional when the week is not locked after the change.
type PointsChange struct {
	User          UserRef
	Division      string // of the WOD ranking, "" in the points category
	Week          int
	Before, After int
	Provisional   bool
}

// ChallengeState is what a preview compares of a challenge, read in the
// transaction of a change, deleted or not: its title, reference sport and
// dates, whether its results are frozen, and its eliminations, earliest
// week first.
type ChallengeState struct {
	Title          string
	ReferenceSport string
	StartsAt       time.Time
	EndsAt         time.Time
	Frozen         bool
	Eliminations   []EliminationRow
}

// reading is a challenge as read before or after a change: its state, and
// its rankings and weeks when it is ranked (a deleted challenge is not).
type reading struct {
	state ChallengeState
	board *leaderboard.Leaderboard
	weeks *leaderboard.Weeks
}

// preview tells what a change does to challenge id, read before and after
// it, at now. A deleted challenge (lc deletes) is told by its title, status
// and reference sport alone: nothing of it is judged again. The weeks and
// the points need its rankings on both sides: none for a restore.
func preview(id string, before, after reading, now time.Time, lc lifecycle) ChallengePreview {
	p := ChallengePreview{
		ChallengeID:    id,
		Before:         before.board,
		After:          after.board,
		Title:          after.state.Title,
		Status:         statusAt(now, after.state.StartsAt, after.state.EndsAt),
		ReferenceSport: SportChange{Before: before.state.ReferenceSport, After: after.state.ReferenceSport},
	}
	if lc == deletes {
		return p
	}
	p.Eliminations = eliminationChanges(before.state.Eliminations, after.state.Eliminations)
	p.Results = resultsChange(before.state.Frozen, after.state.Frozen)
	if before.board != nil && after.board != nil && before.weeks != nil && after.weeks != nil {
		p.Points = pointsChanges(*before.board, *after.board, *before.weeks, *after.weeks)
		p.Weeks = weekChanges(before, after, p.Points)
	}
	return p
}

// resultsChange is what a change does to the frozen results, frozen before
// and after it or not: "" when frozen on neither side.
func resultsChange(before, after bool) string {
	switch {
	case before && after:
		return ResultsRefrozen
	case before:
		return ResultsReopened
	case after:
		return ResultsFrozen
	default:
		return ""
	}
}

// weekChanges lists, by number, the weeks whose outcome differs between
// before and after: their points or eliminations (judged in a locked week
// only, so a week locked before and not after, its first day moved later,
// loses them), or, for the week in progress, the elimination minimums.
// points are the points that change (pointsChanges).
func weekChanges(before, after reading, points []PointsChange) []WeekChange {
	// The last week begun has points even once over, before it locks (no
	// week in progress then).
	last := max(before.weeks.Locked, before.weeks.Current, after.weeks.Locked, after.weeks.Current)
	for _, pc := range points {
		last = max(last, pc.Week)
	}
	var out []WeekChange
	for n := 1; n <= last; n++ {
		locked := n <= after.weeks.Locked
		changed := slices.ContainsFunc(points, func(pc PointsChange) bool { return pc.Week == n }) ||
			eliminationsDiffer(before.state.Eliminations, after.state.Eliminations, n) ||
			(!locked && n == after.weeks.Current && !maps.Equal(minimums(*before.board), minimums(*after.board)))
		if changed {
			out = append(out, WeekChange{Number: n, Locked: locked})
		}
	}
	return out
}

// eliminationsDiffer tells whether the eliminations judged in week n differ
// between before and after: another participant, distance or minimum.
func eliminationsDiffer(before, after []EliminationRow, n int) bool {
	of := func(rows []EliminationRow) map[string][2]int {
		out := map[string][2]int{}
		for _, e := range rows {
			if e.WeekNumber == n {
				out[e.User.ID] = [2]int{e.DistanceMeters, e.RequiredMeters}
			}
		}
		return out
	}
	return !maps.Equal(of(before), of(after))
}

// minimums gives, by participant, the elimination minimum of the week in
// progress in board (absent without one: not judged in week 1, or eliminated).
func minimums(board leaderboard.Leaderboard) map[string]int {
	out := map[string]int{}
	for _, cat := range board.Categories {
		if cat.Type != leaderboard.CategoryElimination {
			continue
		}
		for _, e := range cat.Entries {
			if e.Progress != nil && e.Progress.MinimumMeters != nil {
				out[e.UserID] = *e.Progress.MinimumMeters
			}
		}
	}
	return out
}

// pointsChanges lists, by week, participant ID then ranking (the points
// category or the division, then the scratch), the points of a week that
// differ between before and after, each participant named as in the
// rankings (after the change first).
func pointsChanges(beforeBoard, afterBoard leaderboard.Leaderboard, before, after leaderboard.Weeks) []PointsChange {
	names := namesOf(beforeBoard)
	for id, n := range namesOf(afterBoard) {
		names[id] = n
	}
	points := pointsOf(before, after)
	order := []string{"", scoring.DivisionMen, scoring.DivisionWomen, scoring.RankingScratch}
	var out []PointsChange
	for _, k := range slices.SortedFunc(maps.Keys(points), func(a, b pointsKey) int {
		return cmp.Or(cmp.Compare(a.week, b.week), cmp.Compare(a.user, b.user), cmp.Compare(slices.Index(order, a.division), slices.Index(order, b.division)))
	}) {
		was, is := points[k][0], points[k][1]
		if was == is {
			continue
		}
		ref := UserRef{ID: k.user}
		if name, ok := names[k.user]; ok {
			ref.Pseudo, ref.FirstName, ref.LastName = name.Pseudo, name.FirstName, name.LastName
		}
		out = append(out, PointsChange{User: ref, Division: k.division, Week: k.week, Before: was, After: is, Provisional: k.week > after.Locked})
	}
	return out
}

// pointsKey is the points of a participant in a week, of the points
// category (division "") or of a ranking of the WOD.
type pointsKey struct {
	week           int
	user, division string
}

// pointsOf gives every points of the points category and of the WOD, before
// then after; 0 on a side where not ranked.
func pointsOf(before, after leaderboard.Weeks) map[pointsKey][2]int {
	out := map[pointsKey][2]int{}
	for side, w := range []leaderboard.Weeks{before, after} {
		add := func(division string, points map[string]map[int]int) {
			for user, weeks := range points {
				for n, p := range weeks {
					k := pointsKey{n, user, division}
					v := out[k]
					v[side] = p
					out[k] = v
				}
			}
		}
		add("", w.Points)
		for division, points := range w.WOD {
			add(division, points)
		}
	}
	return out
}

// namesOf gives the name of every participant ranked in board, by ID.
func namesOf(board leaderboard.Leaderboard) map[string]leaderboard.Name {
	out := map[string]leaderboard.Name{}
	for _, cat := range board.Categories {
		for _, e := range cat.Entries {
			out[e.UserID] = e.Name
		}
	}
	return out
}
