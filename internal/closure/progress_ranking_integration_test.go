//go:build integration

package closure

import (
	"reflect"
	"testing"
)

// TestEliminationRankingRuleIsFrozen: the finalization freezes the survivors
// ranked by the rule of the challenge (README §2.3), total progress or
// cumulative distance, and a recompute keeps it. Next to a (5, 7, 9, 11 km:
// +6 km, 32 km), the climber runs 1, 3, 5, 20 km (+19 km, 29 km), each week
// over the week before.
func TestEliminationRankingRuleIsFrozen(t *testing.T) {
	for _, progress := range []bool{true, false} {
		f := newRecomputeFixture(t)
		climber := f.user("climber")
		f.exec(`INSERT INTO participants (challenge_id, user_id, joined_at) SELECT id, $2, starts_at FROM challenges WHERE id = $1`, f.id, climber)
		for week, meters := range []int{1000, 3000, 5000, 20000} {
			f.run(climber, f.inWeek(week+1), meters)
		}
		f.exec(`UPDATE challenges SET elimination_progress_ranking = $2 WHERE id = $1`, f.id, progress)
		want := []payloadEntry{{UserID: f.a, Rank: 1, Value: 32000}, {UserID: climber, Rank: 2, Value: 29000}}
		if progress {
			want = []payloadEntry{{UserID: climber, Rank: 1, Value: 29000, ProgressMeters: &[]int{19000}[0]}, {UserID: f.a, Rank: 2, Value: 32000, ProgressMeters: &[]int{6000}[0]}}
		}
		f.worker(4)
		if got := f.snapshots(f.id)[2].Payload.Entries[:2]; !reflect.DeepEqual(got, want) {
			t.Fatalf("progress ranking %t, finalization: survivors = %+v, want %+v", progress, got, want)
		}
		if err := f.recompute(f.locked(4), nil); err != nil {
			t.Fatal(err)
		}
		f.worker(4) // idempotent: nothing left to freeze
		if got := f.snapshots(f.id)[2].Payload.Entries[:2]; !reflect.DeepEqual(got, want) {
			t.Fatalf("progress ranking %t, recompute then worker: survivors = %+v, want %+v", progress, got, want)
		}
	}
}
