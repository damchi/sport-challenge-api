// Package sport serves the catalogue of sports: whether each sport has a
// distance and an elevation gain, and what its distance counts.
package sport

// Sport is a row of the sports table (reference data from the migrations).
type Sport struct {
	Code         string `gorm:"primaryKey"`
	DistanceMode string
	// ElevationAllowed tells whether an activity of the sport may have an
	// elevation gain; never for a sport without distance.
	ElevationAllowed bool
	// DistanceFactor is what 1 km of the sport counts in the cumulative
	// distance (README §2.4): 0.3 for ride, 1 for the others.
	DistanceFactor float64
}
