package wod

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/damchi/sport-challenge-api/internal/platform/db"
)

// dayKey is the constraint of one WOD per challenge and day (Q3).
const dayKey = "wods_challenge_day_key"

// errDayTaken reports that the challenge already has a WOD that day.
var errDayTaken = errors.New("wod day taken")

// Repository stores the WODs.
type Repository struct {
	db *gorm.DB
}

// NewRepository returns a Repository on gdb.
func NewRepository(gdb *gorm.DB) *Repository {
	return &Repository{db: gdb}
}

// Create inserts w and its parts in one transaction and returns them with
// their ids. A day the challenge already has a WOD on, even taken by a
// creation running at the same time, gives errDayTaken.
func (r *Repository) Create(ctx context.Context, w WOD) (WOD, error) {
	err := db.InTx(ctx, r.db, func(ctx context.Context) error {
		tx := db.Conn(ctx, r.db)
		// RETURNING fills the id the database sets; not the day, which would
		// come back as an instant.
		err := tx.Clauses(clause.Returning{Columns: []clause.Column{{Name: "id"}}}).Create(&w).Error
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == dayKey {
			return errDayTaken
		}
		if err != nil {
			return fmt.Errorf("insert wod: %w", err)
		}
		for i := range w.Parts {
			w.Parts[i].WODID = w.ID
		}
		if err := tx.Clauses(clause.Returning{Columns: []clause.Column{{Name: "id"}}}).Create(&w.Parts).Error; err != nil {
			return fmt.Errorf("insert wod parts: %w", err)
		}
		return nil
	})
	if err != nil {
		return WOD{}, fmt.Errorf("create wod: %w", err)
	}
	return w, nil
}
