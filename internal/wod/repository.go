package wod

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/damchi/sport-challenge-api/internal/challenge"
	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/platform/db"
	"github.com/damchi/sport-challenge-api/internal/scoring"
)

// dayKey is the constraint of one WOD per challenge and day (Q3).
const dayKey = "wods_challenge_day_key"

// errDayTaken reports that the challenge already has a WOD that day.
var errDayTaken = errors.New("wod day taken")

// resultKey is the constraint of one result per WOD and user (Q3).
const resultKey = "wod_results_wod_user_key"

// errResultEntered reports that the user already entered a result of the WOD.
var errResultEntered = errors.New("result already entered")

// errWODNotFound reports that the challenge has no such WOD.
var errWODNotFound = errors.New("wod not found")

// countsSince tells whether the score s of participation pa counts
// (Repository.Update): its author is active, or left at or after @counts_from;
// with @counts_from NULL, it is NULL for one who left, which counts as false.
// countingResult is the same rule for the WOD list, in Go, on the authors
// list reads: both change together.
const countsSince = `pa.status = 'active' OR pa.abandoned_at >= CAST(@counts_from AS timestamptz)`

// Repository stores the WODs.
type Repository struct {
	db *gorm.DB
}

// NewRepository returns a Repository on gdb.
func NewRepository(gdb *gorm.DB) *Repository {
	return &Repository{db: gdb}
}

// Create inserts the WOD build gives, and its parts, in one transaction and
// returns them with their ids. The week lock is taken shared first, as Delete
// does, so that build, given the context of the transaction, reads the clock
// and the challenge and judges the week of the WOD while neither the worker
// nor an admin change can until the WOD is written; an error of build
// writes nothing. A day the challenge already has a WOD on, even taken by a
// creation running at the same time, gives errDayTaken.
func (r *Repository) Create(ctx context.Context, build func(ctx context.Context) (WOD, error)) (WOD, error) {
	var w WOD
	err := db.InTx(ctx, r.db, func(ctx context.Context) error {
		tx := db.Conn(ctx, r.db)
		if err := db.ShareWeekLock(tx); err != nil {
			return err
		}
		var err error
		if w, err = build(ctx); err != nil {
			return err
		}
		// RETURNING fills the id the database sets; not the day, which would
		// come back as an instant.
		err = tx.Clauses(clause.Returning{Columns: []clause.Column{{Name: "id"}}}).Create(&w).Error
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
// in order, in one query; only those of a day before before (YYYY-MM-DD),
// unless it is "".
func (r *Repository) List(ctx context.Context, challengeID, before string) ([]WOD, error) {
	return r.list(ctx, challengeID, func(q *gorm.DB) *gorm.DB {
		if before != "" {
			return q.Where("w.day < ?", before)
		}
		return q
	})
}

// ByID returns WOD wodID of challenge challengeID with its parts in order;
// false when the challenge has none of that id.
func (r *Repository) ByID(ctx context.Context, challengeID, wodID string) (WOD, bool, error) {
	wods, err := r.list(ctx, challengeID, func(q *gorm.DB) *gorm.DB { return q.Where("w.id = ?", wodID) })
	if err != nil || len(wods) == 0 {
		return WOD{}, false, err
	}
	return wods[0], true, nil
}

// Days returns the days (YYYY-MM-DD) of the WODs of challenge challengeID,
// in order, in the transaction ctx carries; their parts are not read (a WOD
// counts with or without them).
func (r *Repository) Days(ctx context.Context, challengeID string) ([]string, error) {
	var days []string
	if err := db.Conn(ctx, r.db).Raw(`SELECT to_char(day, 'YYYY-MM-DD') FROM wods WHERE challenge_id = ? ORDER BY day`, challengeID).
		Scan(&days).Error; err != nil {
		return nil, fmt.Errorf("list wod days: %w", err)
	}
	return days, nil
}

// list returns the WODs of challenge challengeID that filter keeps, by day,
// each with its parts in order and the authors of its results, in one query.
func (r *Repository) list(ctx context.Context, challengeID string, filter func(q *gorm.DB) *gorm.DB) ([]WOD, error) {
	var rows []struct {
		ID, Day, Format                 string
		Title, Description, Variant     *string
		DurationSeconds, TimeCapSeconds *int
		PartID, PartDescription         string
		Position                        int
		Name, Kind, CoachNote           *string
		Active                          bool
		LastLeftAt                      *time.Time
	}
	q := db.Conn(ctx, r.db).Table("wods w").
		Select(`w.id, to_char(w.day, 'YYYY-MM-DD') AS day, w.title, w.description,
			w.format, w.variant, w.duration_seconds, w.time_cap_seconds,
			p.id AS part_id, p.position, p.description AS part_description, p.name, p.kind, p.coach_note,
			authors.active, authors.last_left_at`).
		// An aggregate gives one row, with or without a result.
		Joins(`CROSS JOIN LATERAL (SELECT COALESCE(bool_or(pa.status = 'active'), false) AS active, max(pa.abandoned_at) AS last_left_at
			FROM wod_results r JOIN participants pa ON pa.challenge_id = w.challenge_id AND pa.user_id = r.user_id
			WHERE r.wod_id = w.id) authors`).
		Joins("JOIN wod_parts p ON p.wod_id = w.id").
		Where("w.challenge_id = ?", challengeID)
	if err := filter(q).Order("w.day, p.position").Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("list wods: %w", err)
	}
	var wods []WOD
	for _, row := range rows {
		if len(wods) == 0 || wods[len(wods)-1].ID != row.ID {
			wods = append(wods, WOD{
				ID: row.ID, ChallengeID: challengeID, Day: row.Day, Title: row.Title, Description: row.Description,
				Format: row.Format, Variant: row.Variant, DurationSeconds: row.DurationSeconds, TimeCapSeconds: row.TimeCapSeconds,
				Authors: ResultAuthors{Active: row.Active, LastLeftAt: row.LastLeftAt},
			})
		}
		w := &wods[len(wods)-1]
		w.Parts = append(w.Parts, Part{
			ID: row.PartID, WODID: row.ID, Position: row.Position, Description: row.PartDescription,
			Name: row.Name, Kind: row.Kind, CoachNote: row.CoachNote,
		})
	}
	return wods, nil
}

// Sessions returns the starts of the activities, not deleted, that carry a
// result of a WOD of challenge challengeID, each with the day of that WOD and
// the participation of its author in the challenge, in the transaction ctx
// carries, if any.
func (r *Repository) Sessions(ctx context.Context, challengeID string) ([]challenge.WODSession, error) {
	var sessions []challenge.WODSession
	err := db.Conn(ctx, r.db).Raw(`SELECT to_char(w.day, 'YYYY-MM-DD') AS day, a.started_at,
			COALESCE(pa.status = 'active', false) AS active, pa.abandoned_at AS left_at
		FROM wods w
		JOIN wod_results res ON res.wod_id = w.id
		JOIN activities a ON a.id = res.activity_id AND a.deleted_at IS NULL
		LEFT JOIN participants pa ON pa.challenge_id = w.challenge_id AND pa.user_id = res.user_id
		WHERE w.challenge_id = ?`, challengeID).Scan(&sessions).Error
	if err != nil {
		return nil, fmt.Errorf("read wod sessions: %w", err)
	}
	return sessions, nil
}

// Delete deletes WOD id of challenge challengeID, and its parts, if authorize
// then decide allow it, in one transaction: the week lock taken shared first,
// as an activity write does (db.ShareWeekLock), then what authorize locks (the
// account of a creator, then the challenge: challenge.Service.LockWithMembership),
// then the row of the WOD FOR UPDATE, so that a score written at the same
// time, which locks it too, is either seen by decide or written after the
// deletion, never deleted by its cascade. No other write makes a cycle with
// that order: an admin change of a challenge takes the week lock alone first,
// the worker takes it shared, then the accounts, then the challenge, an
// account deletion the account then its challenges, a change of the members
// or the deletion of a challenge its row and no WOD, and a score the WOD and
// no challenge. decide gets the day of the WOD, YYYY-MM-DD, and whether one of
// its results counts (StoredWOD.ResultCounted). A WOD of another challenge
// gives errWODNotFound, as a missing one does.
func (r *Repository) Delete(ctx context.Context, challengeID, id string, authorize func(ctx context.Context) error, decide func(stored StoredWOD) error) error {
	return db.InTx(ctx, r.db, func(ctx context.Context) error {
		tx := db.Conn(ctx, r.db)
		if err := db.ShareWeekLock(tx); err != nil {
			return err
		}
		if err := authorize(ctx); err != nil {
			return err
		}
		var locked []StoredWOD
		err := tx.Raw("SELECT to_char(day, 'YYYY-MM-DD') AS day FROM wods WHERE id = ? AND challenge_id = ? FOR UPDATE", id, challengeID).Scan(&locked).Error
		if err != nil {
			return fmt.Errorf("lock wod: %w", err)
		}
		if len(locked) == 0 {
			return errWODNotFound
		}
		if locked[0].ResultCounted, err = resultCounted(tx, challengeID, id); err != nil {
			return err
		}
		if err := decide(locked[0]); err != nil {
			return err
		}
		// The parts go with it (ON DELETE CASCADE).
		if err := tx.Exec("DELETE FROM wods WHERE id = ? AND challenge_id = ?", id, challengeID).Error; err != nil {
			return fmt.Errorf("delete wod row: %w", err)
		}
		return nil
	})
}

// resultCounted tells whether a result of WOD id of challenge challengeID
// counts (StoredWOD.ResultCounted): its author is an active participant.
// It is read once the WOD is locked FOR UPDATE, to see a result written
// meanwhile (RecordResults locks it FOR SHARE first, WODTargets).
func resultCounted(tx *gorm.DB, challengeID, id string) (bool, error) {
	var counted bool
	err := tx.Raw(`SELECT EXISTS (SELECT 1 FROM wod_results r
		JOIN participants pa ON pa.challenge_id = ? AND pa.user_id = r.user_id AND pa.status = 'active'
		WHERE r.wod_id = ?)`, challengeID, id).Scan(&counted).Error
	if err != nil {
		return false, fmt.Errorf("read wod results: %w", err)
	}
	return counted, nil
}

// Update replaces WOD id of challenge challengeID, its day, title,
// description and parts, with the WOD w decide gives from those stored, locked
// as Delete is: decide sees a result written at the same time, the stored WOD
// and its parts in order, and refuses the change with an error. A part with
// the id of a stored one is that part, one without is new, those left out are
// deleted.
// A result counts when its author is active or left at or after
// countingFrom; with nil, only an active author counts: decide sees those
// (StoredWOD.CountedResults). Those that do not count go: when the WOD
// changes week, so that none is separated from its session; otherwise, those
// w makes invalid (deleteStaleResults, README §2.5).
// It returns w with the ids of its parts. A WOD of another challenge gives
// errWODNotFound, a day the challenge already has a WOD on errDayTaken.
func (r *Repository) Update(ctx context.Context, challengeID, id string, countingFrom *time.Time, authorize func(ctx context.Context) error, decide func(stored StoredWOD, parts []PartDraft) (changed WOD, movedWeek bool, err error)) (WOD, error) {
	var w WOD
	err := db.InTx(ctx, r.db, func(ctx context.Context) error {
		tx := db.Conn(ctx, r.db)
		if err := db.ShareWeekLock(tx); err != nil {
			return err
		}
		if err := authorize(ctx); err != nil {
			return err
		}
		var locked []StoredWOD
		err := tx.Raw("SELECT to_char(day, 'YYYY-MM-DD') AS day, format, variant, duration_seconds, time_cap_seconds FROM wods WHERE id = ? AND challenge_id = ? FOR UPDATE", id, challengeID).Scan(&locked).Error
		if err != nil {
			return fmt.Errorf("lock wod: %w", err)
		}
		if len(locked) == 0 {
			return errWODNotFound
		}
		if locked[0].CountedResults, err = countedResults(tx, challengeID, id, countingFrom); err != nil {
			return err
		}
		locked[0].ResultCounted = len(locked[0].CountedResults) > 0
		var stored []PartDraft
		err = tx.Raw("SELECT id, description FROM wod_parts WHERE wod_id = ? ORDER BY position", id).Scan(&stored).Error
		if err != nil {
			return fmt.Errorf("read wod parts: %w", err)
		}
		var movedWeek bool
		if w, movedWeek, err = decide(locked[0], stored); err != nil {
			return err
		}
		w.ID, w.ChallengeID = id, challengeID
		columns := []string{"day", "title", "description", "format", "variant", "duration_seconds", "time_cap_seconds"}
		err = tx.Model(&w).Where("challenge_id = ?", w.ChallengeID).Select(columns).Updates(&w).Error
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == dayKey {
			return errDayTaken
		}
		if err != nil {
			return fmt.Errorf("update wod: %w", err)
		}
		if err := deleteStaleResults(tx, challengeID, w, movedWeek, countingFrom); err != nil {
			return err
		}
		// The positions are checked once every part has its own.
		if err := tx.Exec("SET CONSTRAINTS wod_parts_wod_position_key DEFERRED").Error; err != nil {
			return fmt.Errorf("defer wod part positions: %w", err)
		}
		for _, part := range stored {
			if !slices.ContainsFunc(w.Parts, func(kept Part) bool { return kept.ID == part.ID }) {
				if err := tx.Exec("DELETE FROM wod_parts WHERE id = ?", part.ID).Error; err != nil {
					return fmt.Errorf("delete wod part: %w", err)
				}
			}
		}
		for i := range w.Parts {
			p := &w.Parts[i]
			p.WODID = w.ID
			if p.ID != "" {
				err = tx.Model(p).Where("wod_id = ?", w.ID).Updates(map[string]any{
					"position": p.Position, "description": p.Description, "name": p.Name, "kind": p.Kind, "coach_note": p.CoachNote,
				}).Error
			} else {
				err = tx.Clauses(clause.Returning{Columns: []clause.Column{{Name: "id"}}}).Create(p).Error
			}
			if err != nil {
				return fmt.Errorf("write wod part %d: %w", p.Position, err)
			}
		}
		if err := tx.Exec("SET CONSTRAINTS wod_parts_wod_position_key IMMEDIATE").Error; err != nil {
			return fmt.Errorf("check wod part positions: %w", err)
		}
		return nil
	})
	if err != nil {
		return WOD{}, fmt.Errorf("store wod change: %w", err)
	}
	return w, nil
}

// countedResults are the results of WOD id of challenge challengeID that
// count (countsSince, from countingFrom), with the starts of their sessions,
// read once the WOD is locked FOR UPDATE, as resultCounted is (Update).
func countedResults(tx *gorm.DB, challengeID, id string, countingFrom *time.Time) ([]CountedResult, error) {
	var results []CountedResult
	err := tx.Raw(`SELECT r.time_seconds, r.rounds, r.reps, a.started_at FROM wod_results r
		JOIN activities a ON a.id = r.activity_id
		WHERE r.wod_id = @id
		AND EXISTS (SELECT 1 FROM participants pa WHERE pa.challenge_id = @challenge AND pa.user_id = r.user_id AND (`+countsSince+`))`,
		map[string]any{"id": id, "challenge": challengeID, "counts_from": countingFrom}).Scan(&results).Error
	if err != nil {
		return nil, fmt.Errorf("read results that count: %w", err)
	}
	return results, nil
}

// deleteStaleResults deletes the results of WOD changed, of challenge
// challengeID, that do not count (countsSince, from countingFrom) and that its
// change separates from their sessions, moved to another week, or makes
// invalid for its format, variant, duration and time cap (ValidateResult):
// a reinstatement does not bring them back (README §2.5). Those that count
// stay: the rules refuse such a change beforehand (ChangeRefusal,
// AdminChangeRefusal).
func deleteStaleResults(tx *gorm.DB, challengeID string, changed WOD, movedWeek bool, countingFrom *time.Time) error {
	var results []struct {
		UserID      string
		ResultDraft `gorm:"embedded"`
	}
	err := tx.Raw(`SELECT r.user_id, r.time_seconds, r.rounds, r.reps FROM wod_results r WHERE r.wod_id = @id
		AND NOT EXISTS (SELECT 1 FROM participants pa WHERE pa.challenge_id = @challenge AND pa.user_id = r.user_id AND (`+countsSince+`))`,
		map[string]any{"id": changed.ID, "challenge": challengeID, "counts_from": countingFrom}).Scan(&results).Error
	if err != nil {
		return fmt.Errorf("read results that no longer count: %w", err)
	}
	var stale []string
	for _, result := range results {
		invalid := movedWeek
		if !invalid {
			if invalid, err = invalidResult(changed, result.ResultDraft); err != nil {
				return err
			}
		}
		if invalid {
			stale = append(stale, result.UserID)
		}
	}
	if len(stale) == 0 {
		return nil
	}
	err = tx.Exec("DELETE FROM wod_results WHERE wod_id = ? AND user_id = ANY(CAST(? AS uuid[]))", changed.ID, db.UUIDs(stale)).Error
	if err != nil {
		return fmt.Errorf("delete results that no longer count: %w", err)
	}
	return nil
}

// invalidResult tells whether ValidateResult rejects result for wod; any
// other error than validation_failed, a WOD decide should have refused, is
// returned and undoes the change.
func invalidResult(wod WOD, result ResultDraft) (bool, error) {
	err := ValidateResult(wod, result)
	var appErr *apperr.Error
	if errors.As(err, &appErr) && appErr.Code == apperr.CodeValidationFailed {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("judge result: %w", err)
	}
	return false, nil
}

// DeleteResults deletes the results of activity activityID, if any, those
// of a deleted challenge included, in the transaction of ctx.
func (r *Repository) DeleteResults(ctx context.Context, activityID string) error {
	if err := db.Conn(ctx, r.db).Exec("DELETE FROM wod_results WHERE activity_id = ?", activityID).Error; err != nil {
		return fmt.Errorf("delete wod results: %w", err)
	}
	return nil
}

// WODTargets returns the WODs of ids a result targets, in the transaction of
// ctx, their rows locked FOR SHARE until it ends, by id: they are locked in
// that order, so that no stronger lock taken in the same order makes a
// cycle. A deletion of one of those WODs (Delete) waits for that transaction,
// or ended before and it is not found; a change waited for is read as it is
// now. A WOD unknown, or of a challenge deleted or not a CrossFit one, is
// left out; the order of ids is not kept. The caller takes the week lock
// shared first (db.ShareWeekLock), as Delete does, before reading the clock
// and the participations it judges the results with.
func (r *Repository) WODTargets(ctx context.Context, ids []string) ([]WOD, error) {
	return r.wodTargets(ctx, ids, true)
}

// PeekWODTargets returns the WODs of ids as WODTargets does, locking none
// (wod.Service.RecordResults).
func (r *Repository) PeekWODTargets(ctx context.Context, ids []string) ([]WOD, error) {
	return r.wodTargets(ctx, ids, false)
}

// wodTargetsSQL reads the WODs a result targets, by id; lockedWODTargetsSQL
// locks their rows FOR SHARE in that order.
const (
	wodTargetsSQL = `SELECT w.id, w.challenge_id, to_char(w.day, 'YYYY-MM-DD') AS day,
			w.format, w.variant, w.duration_seconds, w.time_cap_seconds
		FROM wods w
		JOIN challenges c ON c.id = w.challenge_id
		WHERE w.id = ANY(CAST(? AS uuid[])) AND c.deleted_at IS NULL AND c.reference_sport = ?
		ORDER BY w.id`
	lockedWODTargetsSQL = wodTargetsSQL + `
		FOR SHARE OF w`
)

// wodTargets reads the WODs of ids for WODTargets and PeekWODTargets, their
// rows locked FOR SHARE when locked.
func (r *Repository) wodTargets(ctx context.Context, ids []string, locked bool) ([]WOD, error) {
	query := wodTargetsSQL
	if locked {
		query = lockedWODTargetsSQL
	}
	var out []WOD
	if err := db.Conn(ctx, r.db).Raw(query, db.UUIDs(ids), scoring.CrossFitSport).Scan(&out).Error; err != nil {
		return nil, fmt.Errorf("read wods: %w", err)
	}
	return out, nil
}

// CarriedElsewhere reports, in the transaction of ctx, whether userID carries
// one of the WODs of wodIDs on another activity than activityID, by a result
// (Q3); an activity marked deleted carries none, its results deleted with it
// (DeleteResults). The caller locked those WODs (WODTargets) and serializes
// the writes of the results of userID, so that two of them never both see
// none.
func (r *Repository) CarriedElsewhere(ctx context.Context, userID, activityID string, wodIDs []string) (bool, error) {
	var found bool
	err := db.Conn(ctx, r.db).Raw(`SELECT EXISTS (SELECT 1 FROM wod_results
			WHERE wod_id = ANY(CAST(@wods AS uuid[])) AND user_id = @user AND activity_id <> @activity)`,
		map[string]any{"user": userID, "activity": activityID, "wods": db.UUIDs(wodIDs)}).Scan(&found).Error
	if err != nil {
		return false, fmt.Errorf("read wods carried: %w", err)
	}
	return found, nil
}

// DeleteReplacedResults deletes, in the transaction of ctx, the results of
// activity activityID that a change of it replaces: those of a deleted
// challenge stay, to come back with it if it is restored (README §2.5),
// except those of wodIDs, written again: their challenge, not locked, may
// have been deleted since WODTargets read it.
func (r *Repository) DeleteReplacedResults(ctx context.Context, activityID string, wodIDs []string) error {
	err := db.Conn(ctx, r.db).Exec(`DELETE FROM wod_results r
		USING wods w, challenges c
		WHERE r.activity_id = ? AND w.id = r.wod_id AND c.id = w.challenge_id
			AND (c.deleted_at IS NULL OR r.wod_id = ANY(CAST(? AS uuid[])))`, activityID, db.UUIDs(wodIDs)).Error
	if err != nil {
		return fmt.Errorf("delete replaced wod results: %w", err)
	}
	return nil
}

// InsertResults inserts results in the transaction of ctx; the caller locked
// their WODs (WODTargets). A WOD its user already entered, even by an
// insertion running at the same time, gives errResultEntered.
func (r *Repository) InsertResults(ctx context.Context, results []StoredResult) error {
	err := db.Conn(ctx, r.db).Create(&results).Error
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == resultKey {
		return errResultEntered
	}
	if err != nil {
		return fmt.Errorf("insert wod results: %w", err)
	}
	return nil
}
