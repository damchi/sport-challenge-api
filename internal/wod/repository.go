package wod

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/damchi/sport-challenge-api/internal/platform/db"
	"github.com/damchi/sport-challenge-api/internal/scoring"
)

// dayKey is the constraint of one WOD per challenge and day (Q3).
const dayKey = "wods_challenge_day_key"

// errDayTaken reports that the challenge already has a WOD that day.
var errDayTaken = errors.New("wod day taken")

// errWODNotFound reports that the challenge has no such WOD.
var errWODNotFound = errors.New("wod not found")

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

// Delete deletes WOD id of challenge challengeID, and its parts, if decide
// allows it, in one transaction: the week lock taken shared first, as an
// activity write does (db.ShareWeekLock), then the row of the WOD FOR
// UPDATE, so that a score written at the same time, which locks it too,
// is either seen by decide or written after the deletion, never deleted
// by its cascade. decide gets its day, YYYY-MM-DD, and its parts in order,
// each telling only whether it is Scored. A WOD of another challenge gives
// errWODNotFound, as a missing one does.
func (r *Repository) Delete(ctx context.Context, challengeID, id string, decide func(day string, parts []StoredPart) error) error {
	return db.InTx(ctx, r.db, func(ctx context.Context) error {
		tx := db.Conn(ctx, r.db)
		if err := db.ShareWeekLock(tx); err != nil {
			return err
		}
		var days []string
		err := tx.Raw("SELECT to_char(day, 'YYYY-MM-DD') FROM wods WHERE id = ? AND challenge_id = ? FOR UPDATE", id, challengeID).Scan(&days).Error
		if err != nil {
			return fmt.Errorf("lock wod: %w", err)
		}
		if len(days) == 0 {
			return errWODNotFound
		}
		var scored []bool
		err = tx.Raw(`SELECT EXISTS (SELECT 1 FROM wod_scores s WHERE s.wod_part_id = p.id)
			FROM wod_parts p WHERE p.wod_id = ? ORDER BY p.position`, id).Scan(&scored).Error
		if err != nil {
			return fmt.Errorf("read wod scores: %w", err)
		}
		parts := make([]StoredPart, len(scored))
		for i, s := range scored {
			parts[i].Scored = s
		}
		if err := decide(days[0], parts); err != nil {
			return err
		}
		// The parts go with it (ON DELETE CASCADE).
		if err := tx.Exec("DELETE FROM wods WHERE id = ? AND challenge_id = ?", id, challengeID).Error; err != nil {
			return fmt.Errorf("delete wod row: %w", err)
		}
		return nil
	})
}

// Targets returns the parts of ids a score targets, with their WODs, in
// the transaction of ctx, the rows of those WODs and parts locked FOR SHARE
// until it ends, in the order of their ids so that no stronger lock taken in
// that order makes a cycle: a deletion of one of them (Delete) waits for that
// transaction, or ended before and its parts are not found; a change of a
// part waited for is read as it is now, its parts locked too. A part unknown, or of a
// challenge deleted or that is no longer a CrossFit one, is left out, and
// the rest come by WOD, not in the order of ids. The caller takes the week
// lock shared first (db.ShareWeekLock), as Delete does, before reading the
// clock and the participations it judges the scores with.
func (r *Repository) Targets(ctx context.Context, ids []string) ([]Target, error) {
	var out []Target
	err := db.Conn(ctx, r.db).Raw(`SELECT p.id, p.wod_id, p.position, p.description, p.score_type, p.time_cap_seconds, p.load_unit,
			w.challenge_id, to_char(w.day, 'YYYY-MM-DD') AS day
		FROM wods w
		JOIN wod_parts p ON p.wod_id = w.id
		JOIN challenges c ON c.id = w.challenge_id
		WHERE p.id = ANY(CAST(? AS uuid[])) AND c.deleted_at IS NULL AND c.reference_sport = ?
		ORDER BY w.id, p.position
		FOR SHARE OF w, p`, db.UUIDs(ids), scoring.CrossFitSport).Scan(&out).Error
	if err != nil {
		return nil, fmt.Errorf("read wod parts: %w", err)
	}
	return out, nil
}
