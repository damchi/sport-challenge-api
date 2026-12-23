package scoring

// FactorScale is the precision of the distance factors: hundredths (ride
// 0.3 is 30), so that the weighing is exact integer arithmetic, the same in
// Go and in SQL.
const FactorScale = 100

// DistanceFactors returns the factors a challenge applies to the distance
// of each sport, by sport code, in hundredths (README §2.4): those of the
// catalogue, and none in a challenge whose reference sport has a factor
// other than 1, where every sport counts its real distance. A sport missing
// from the result counts its real distance. The result may be catalogue
// itself: read it, never change it.
func DistanceFactors(catalogue map[string]int, referenceSport string) map[string]int {
	if factor, ok := catalogue[referenceSport]; ok && factor != FactorScale {
		return nil
	}
	return catalogue
}

// WeighMeters returns the equivalent distance of one activity of meters,
// factor in hundredths, rounded to the meter, half a meter up (README §2.4:
// each activity is rounded, then the activities add up). meters and factor
// are positive or 0: the integer division rounds them down.
func WeighMeters(meters, factor int) int {
	return (meters*factor + FactorScale/2) / FactorScale
}
