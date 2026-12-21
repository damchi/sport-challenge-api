package exercise

import "time"

// CreatorExercise is an exercise a user added to their list (README §2.5,
// Q-AC). A WOD keeps a copy of it, never a reference.
type CreatorExercise struct {
	ID          string
	UserID      string
	Name        string
	Unit        Unit
	TakesLoad   bool
	TakesHeight bool
	CreatedAt   time.Time
}
