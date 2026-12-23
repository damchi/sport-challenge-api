package scoring

// PaceCaps returns the pace caps a challenge applies to the time of each
// sport, in seconds per km by sport code (README §2.4 bis): those of the
// catalogue, and none in a challenge whose reference sport has a cap itself,
// where every sport counts its real duration. A sport missing from the
// result is not capped. The result may be catalogue itself: read it, never
// change it.
func PaceCaps(catalogue map[string]int, referenceSport string) map[string]int {
	if _, capped := catalogue[referenceSport]; capped {
		return nil
	}
	return catalogue
}

// CapSeconds returns the time one activity of seconds over meters counts
// under a pace cap of pace seconds per km: at most its distance at that
// pace, rounded to the second, half a second up (README §2.4 bis: each
// activity is capped, then the activities add up). Without distance, its
// duration. meters is positive or 0 and pace positive (sports_max_pace_check):
// the integer division rounds them down.
func CapSeconds(seconds int, meters *int, pace int) int {
	if meters == nil {
		return seconds
	}
	return min(seconds, (*meters*pace+500)/1000)
}
