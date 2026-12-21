package exercise

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"

	"github.com/damchi/sport-challenge-api/internal/platform/db"
)

var (
	errExerciseExists   = errors.New("exercise already exists")
	errTooManyExercises = errors.New("too many exercises")
	errAccountDeleted   = errors.New("account deleted")
)

// nameIndex is the unique index of a name per user, regardless of case.
const nameIndex = "creator_exercises_user_name_key"

// Repository stores the exercises users create in creator_exercises.
type Repository struct {
	db *gorm.DB
}

// NewRepository returns a Repository on gdb.
func NewRepository(gdb *gorm.DB) *Repository {
	return &Repository{db: gdb}
}

// Create inserts exercise, in one transaction that first locks the row of
// its user: two creations of the same user wait for each other, so that
// neither passes the bound the other reaches, and the deletion of the
// account (which locks the row FOR UPDATE) is waited for and seen.
func (r *Repository) Create(ctx context.Context, exercise CreatorExercise, limit int) (CreatorExercise, error) {
	err := db.WithTx(ctx, r.db, func(tx *gorm.DB) error {
		var anonymized []bool
		if err := tx.Raw("SELECT anonymized_at IS NOT NULL FROM users WHERE id = ? FOR NO KEY UPDATE", exercise.UserID).Scan(&anonymized).Error; err != nil {
			return fmt.Errorf("lock user: %w", err)
		}
		if len(anonymized) == 0 || anonymized[0] {
			return errAccountDeleted
		}
		var count int64
		if err := tx.Raw("SELECT count(*) FROM creator_exercises WHERE user_id = ?", exercise.UserID).Scan(&count).Error; err != nil {
			return fmt.Errorf("count exercises: %w", err)
		}
		if count >= int64(limit) {
			return errTooManyExercises
		}
		// created_at is read back as stored (to the microsecond), as List
		// gives it.
		var inserted []struct {
			ID        string
			CreatedAt time.Time
		}
		err := tx.Raw(`INSERT INTO creator_exercises (user_id, name, unit, takes_load, takes_height, created_at)
			VALUES (?, ?, ?, ?, ?, ?) RETURNING id, created_at`,
			exercise.UserID, exercise.Name, exercise.Unit, exercise.TakesLoad, exercise.TakesHeight, exercise.CreatedAt,
		).Scan(&inserted).Error
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == nameIndex {
			return errExerciseExists
		}
		if err != nil {
			return fmt.Errorf("insert exercise: %w", err)
		}
		if len(inserted) != 1 {
			return errors.New("insert exercise: no id returned")
		}
		exercise.ID, exercise.CreatedAt = inserted[0].ID, inserted[0].CreatedAt
		return nil
	})
	if err != nil {
		return CreatorExercise{}, fmt.Errorf("create exercise: %w", err)
	}
	return exercise, nil
}

// EraseUser deletes the exercises of userID, in the transaction of the
// account deletion that ctx carries. The WODs keep their copy of them.
func (r *Repository) EraseUser(ctx context.Context, userID string) error {
	if err := db.Conn(ctx, r.db).Exec("DELETE FROM creator_exercises WHERE user_id = ?", userID).Error; err != nil {
		return fmt.Errorf("delete exercises: %w", err)
	}
	return nil
}

// List returns the exercises of userID, the most recent first.
func (r *Repository) List(ctx context.Context, userID string) ([]CreatorExercise, error) {
	var rows []struct {
		ID          string
		Name        string
		Unit        string
		TakesLoad   bool
		TakesHeight bool
		CreatedAt   time.Time
	}
	err := db.Conn(ctx, r.db).Raw(`SELECT id, name, unit, takes_load, takes_height, created_at
		FROM creator_exercises WHERE user_id = ? ORDER BY created_at DESC, id DESC`, userID).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list exercises: %w", err)
	}
	exercises := make([]CreatorExercise, 0, len(rows))
	for _, row := range rows {
		exercises = append(exercises, CreatorExercise{
			ID: row.ID, UserID: userID, Name: row.Name, Unit: Unit(row.Unit),
			TakesLoad: row.TakesLoad, TakesHeight: row.TakesHeight, CreatedAt: row.CreatedAt,
		})
	}
	return exercises, nil
}
