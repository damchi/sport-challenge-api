package scoring

// Distance is the cumulative distance category: the distance of every
// activity that has one, whatever its sport, in equivalent meters: each
// activity weighed by the factor of its sport in the challenge and rounded
// (DistanceFactors, WeighMeters, README §2.4) before it reaches the scorer.
// An activity without distance does not count.
type Distance struct{}

var _ Scorer = Distance{}

// Score ranks the participants by cumulative distance in the window. The
// distances are whole meters: the sum is exact.
func (Distance) Score(w Window, participants []Participant, activities []Activity) []Entry {
	totals := make(map[string]int)
	for _, a := range activities {
		if a.DistanceMeters == nil || !w.Contains(a.StartedAt) {
			continue
		}
		totals[a.UserID] += *a.DistanceMeters
	}
	return Rank(participants, totals)
}
