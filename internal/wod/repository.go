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

// List returns the WODs of challenge challengeID by day, each with its parts
// in order and whether each has a score, in one query; only those of a day
// before before (YYYY-MM-DD), unless it is "".
func (r *Repository) List(ctx context.Context, challengeID, before string) ([]WOD, error) {
	var rows []struct {
		ID, Day, Description               string
		Title                              *string
		PartID, PartDescription, ScoreType string
		Position                           int
		TimeCapSeconds                     *int
		LoadUnit                           *string
		Scored                             bool
	}
	q := db.Conn(ctx, r.db).Table("wods w").
		Select(`w.id, to_char(w.day, 'YYYY-MM-DD') AS day, w.title, w.description,
			p.id AS part_id, p.position, p.description AS part_description, p.score_type, p.time_cap_seconds, p.load_unit,
			EXISTS (SELECT 1 FROM wod_scores s WHERE s.wod_part_id = p.id) AS scored`).
		Joins("JOIN wod_parts p ON p.wod_id = w.id").
		Where("w.challenge_id = ?", challengeID)
	if before != "" {
		q = q.Where("w.day < ?", before)
	}
	if err := q.Order("w.day, p.position").Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("list wods: %w", err)
	}
	var wods []WOD
	for _, row := range rows {
		if len(wods) == 0 || wods[len(wods)-1].ID != row.ID {
			wods = append(wods, WOD{ID: row.ID, ChallengeID: challengeID, Day: row.Day, Title: row.Title, Description: row.Description})
		}
		w := &wods[len(wods)-1]
		w.Parts = append(w.Parts, Part{
			ID: row.PartID, WODID: row.ID, Position: row.Position, Description: row.PartDescription,
			ScoreType: row.ScoreType, TimeCapSeconds: row.TimeCapSeconds, LoadUnit: row.LoadUnit, Scored: row.Scored,
		})
	}
	return wods, nil
}
