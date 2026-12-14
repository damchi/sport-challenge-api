package scoring

// Distance is the cumulative distance category: the real distance of every
// activity that has one, whatever its sport, in meters (1 km counts 1 km,
// README §2.4). An activity without distance does not count.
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
