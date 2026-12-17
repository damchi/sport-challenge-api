// Package exercise holds the exercises a WOD is built from (README §2.5,
// Q-AC).
package exercise

// Unit is the unit of the quantity of an exercise.
type Unit string

// The units of a quantity.
const (
	Reps     Unit = "reps"
	Meters   Unit = "meters"
	Calories Unit = "calories"
)

// Exercise is an exercise of the base catalogue.
type Exercise struct {
	// Code is stable: the apps translate it.
	Code string
	// Units are those its quantity may be given in, the default first.
	Units       []Unit
	TakesLoad   bool
	TakesHeight bool
}

// Catalogue returns the base exercises, the same for everyone, sorted by
// code. It is code rather than a table: the pure rules of a WOD read it
// without the database, and nothing else refers to it.
func Catalogue() []Exercise {
	return []Exercise{
		{Code: "air_bike", Units: []Unit{Calories, Meters}},
		{Code: "back_squat", Units: []Unit{Reps}, TakesLoad: true},
		{Code: "bar_muscle_up", Units: []Unit{Reps}},
		{Code: "box_jump", Units: []Unit{Reps}, TakesHeight: true},
		{Code: "deadlift", Units: []Unit{Reps}, TakesLoad: true},
		{Code: "double_under", Units: []Unit{Reps}},
		{Code: "dumbbell_bench_press", Units: []Unit{Reps}, TakesLoad: true},
		{Code: "ghd_sit_up", Units: []Unit{Reps}},
		{Code: "hang_power_clean", Units: []Unit{Reps}, TakesLoad: true},
		{Code: "row", Units: []Unit{Meters, Calories}},
		{Code: "run", Units: []Unit{Meters}},
		{Code: "shoulder_press", Units: []Unit{Reps}, TakesLoad: true},
		{Code: "shoulder_to_overhead", Units: []Unit{Reps}, TakesLoad: true},
		{Code: "strict_pull_up", Units: []Unit{Reps}},
		{Code: "thruster", Units: []Unit{Reps}, TakesLoad: true},
		{Code: "toes_to_bar", Units: []Unit{Reps}},
	}
}
