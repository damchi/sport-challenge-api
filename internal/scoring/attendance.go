package scoring

// CrossFitSport is the sport whose sessions the attendance category counts.
const CrossFitSport = "crossfit"

// Attendance is the attendance category of a CrossFit challenge: the
// number of CrossFit sessions, with or without a WOD and without a minimum
// duration, in one mixed ranking. The other sports do not count.
type Attendance struct{}

var _ Scorer = Attendance{}

// Score ranks the participants by CrossFit sessions started in the window.
func (Attendance) Score(w Window, participants []Participant, activities []Activity) []Entry {
	totals := make(map[string]int)
	for _, a := range activities {
		if a.SportCode == CrossFitSport && w.Contains(a.StartedAt) {
			totals[a.UserID] += a.Sessions
		}
	}
	return Rank(participants, totals)
}
