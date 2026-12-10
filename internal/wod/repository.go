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

// scoreKey is the constraint of one score per part and user (Q3).
const scoreKey = "wod_scores_wod_part_user_key"

// errScoreEntered reports that the user already scored the part.
var errScoreEntered = errors.New("score already entered")

// resultKey is the constraint of one result per WOD and user (Q3).
const resultKey = "wod_results_wod_user_key"

// errResultEntered reports that the user already entered a result of the WOD.
var errResultEntered = errors.New("result already entered")

// errWODNotFound reports that the challenge has no such WOD.
var errWODNotFound = errors.New("wod not found")

// countedPart tells whether a score of part p of WOD w counts (StoredPart):
// its author is an active participant of the challenge of w.
const countedPart = `EXISTS (SELECT 1 FROM wod_scores ws
	JOIN participants pa ON pa.challenge_id = w.challenge_id AND pa.user_id = ws.user_id AND pa.status = 'active'
	WHERE ws.wod_part_id = p.id) AS counted`

// countsSince tells whether the score s of participation pa counts
// (Repository.Update): its author is active, or left at or after @counts_from;
// with @counts_from NULL, it is NULL for one who left, which counts as false.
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
// in order and whether a score of each counts, in one query; only those of a day
// before before (YYYY-MM-DD), unless it is "".
func (r *Repository) List(ctx context.Context, challengeID, before string) ([]WOD, error) {
	var rows []struct {
		ID, Day                             string
		Title, Description, Format, Variant *string
		DurationSeconds, WODTimeCapSeconds  *int
		PartID, PartDescription, ScoreType  string
		Position                            int
		TimeCapSeconds                      *int
		LoadUnit                            *string
		Counted                             bool
	}
	q := db.Conn(ctx, r.db).Table("wods w").
		Select(`w.id, to_char(w.day, 'YYYY-MM-DD') AS day, w.title, w.description,
			w.format, w.variant, w.duration_seconds, w.time_cap_seconds AS wod_time_cap_seconds,
			p.id AS part_id, p.position, p.description AS part_description, p.score_type, p.time_cap_seconds, p.load_unit,
			`+countedPart).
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
			wods = append(wods, WOD{
				ID: row.ID, ChallengeID: challengeID, Day: row.Day, Title: row.Title, Description: row.Description,
				Format: row.Format, Variant: row.Variant, DurationSeconds: row.DurationSeconds, TimeCapSeconds: row.WODTimeCapSeconds,
			})
		}
		w := &wods[len(wods)-1]
		w.Parts = append(w.Parts, Part{
			ID: row.PartID, WODID: row.ID, Position: row.Position, Description: row.PartDescription,
			ScoreType: scoreType(row.ScoreType), TimeCapSeconds: row.TimeCapSeconds, LoadUnit: row.LoadUnit, Counted: row.Counted,
		})
	}
	return wods, nil
}

// Sessions returns the starts of the activities, not deleted, that carry a
// score of a WOD of challenge challengeID, each once per WOD with its day and
// the participation of its author in the challenge, in the transaction ctx
// carries, if any.
func (r *Repository) Sessions(ctx context.Context, challengeID string) ([]challenge.WODSession, error) {
	var sessions []challenge.WODSession
	err := db.Conn(ctx, r.db).Raw(`SELECT DISTINCT to_char(w.day, 'YYYY-MM-DD') AS day, a.started_at,
			COALESCE(pa.status = 'active', false) AS active, pa.abandoned_at AS left_at
		FROM wods w
		JOIN wod_parts p ON p.wod_id = w.id
		JOIN wod_scores s ON s.wod_part_id = p.id
		JOIN activities a ON a.id = s.activity_id AND a.deleted_at IS NULL
		LEFT JOIN participants pa ON pa.challenge_id = w.challenge_id AND pa.user_id = s.user_id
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
// no challenge. decide gets the day of the WOD, YYYY-MM-DD, whether one of its
// results counts (StoredWOD.ResultCounted), and its parts in order, each
// telling only whether it is Counted. A WOD of another challenge gives
// errWODNotFound, as a missing one does.
func (r *Repository) Delete(ctx context.Context, challengeID, id string, authorize func(ctx context.Context) error, decide func(stored StoredWOD, parts []StoredPart) error) error {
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
		var parts []StoredPart
		err = tx.Raw(`SELECT `+countedPart+` FROM wods w JOIN wod_parts p ON p.wod_id = w.id
			WHERE w.id = ? ORDER BY p.position`, id).Scan(&parts).Error
		if err != nil {
			return fmt.Errorf("read wod scores: %w", err)
		}
		if err := decide(locked[0], parts); err != nil {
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
// counts, as a score does (countedPart): its author is an active participant.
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
// as Delete is: decide sees a score or a result written at the same time and
// the stored WOD, and refuses the change with an error. A part with the
// id of a stored one is that part, which keeps its scores unless its type
// changes, but those its new time cap makes invalid; one without is new; those
// left out are deleted with their scores.
// A score counts for StoredPart.CountedLongestSeconds and CountedStopped when
// its author is active or left at or after countingFrom; with nil, only an
// active author counts. Those that do not count go: when decide tells the WOD
// changes week, its scores and results, so that none is separated from its
// session; otherwise, the results w makes invalid (deleteStaleResults,
// README §2.5).
// It returns w with the ids of its parts and whether each is Counted. A WOD of
// another challenge gives errWODNotFound, a day the challenge already has a
// WOD on errDayTaken.
func (r *Repository) Update(ctx context.Context, challengeID, id string, countingFrom *time.Time, authorize func(ctx context.Context) error, decide func(stored StoredWOD, parts []StoredPart) (changed WOD, movedWeek bool, err error)) (WOD, error) {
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
		if locked[0].ResultCounted, err = resultCounted(tx, challengeID, id); err != nil {
			return err
		}
		var stored []StoredPart
		err = tx.Raw(`SELECT p.id, p.description, p.score_type, p.time_cap_seconds, p.load_unit,
			count(s.wod_part_id) > 0 AS scored, max(s.time_seconds) AS longest_seconds, max(pa.abandoned_at) AS latest_departure,
			COALESCE(bool_or(s.score_type = 'time' AND s.reps IS NOT NULL), false) AS stopped,
			max(s.time_seconds) FILTER (WHERE `+countsSince+`) AS counted_longest_seconds,
			COALESCE(bool_or(s.score_type = 'time' AND s.reps IS NOT NULL) FILTER (WHERE `+countsSince+`), false) AS counted_stopped,
			`+countedPart+`
			FROM wods w JOIN wod_parts p ON p.wod_id = w.id LEFT JOIN wod_scores s ON s.wod_part_id = p.id
			LEFT JOIN participants pa ON pa.challenge_id = w.challenge_id AND pa.user_id = s.user_id
			WHERE w.id = @id GROUP BY w.id, p.id ORDER BY p.position`,
			map[string]any{"id": id, "counts_from": countingFrom}).Scan(&stored).Error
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
		if movedWeek {
			err = tx.Exec(`DELETE FROM wod_scores s USING wod_parts p WHERE p.id = s.wod_part_id AND p.wod_id = @id
				AND NOT EXISTS (SELECT 1 FROM participants pa WHERE pa.challenge_id = @challenge AND pa.user_id = s.user_id AND (`+countsSince+`))`,
				map[string]any{"id": id, "challenge": challengeID, "counts_from": countingFrom}).Error
			if err != nil {
				return fmt.Errorf("delete scores that no longer count: %w", err)
			}
		}
		if err := deleteStaleResults(tx, challengeID, w, movedWeek, countingFrom); err != nil {
			return err
		}
		// The positions are checked once every part has its own.
		if err := tx.Exec("SET CONSTRAINTS wod_parts_wod_position_key DEFERRED").Error; err != nil {
			return fmt.Errorf("defer wod part positions: %w", err)
		}
		for _, part := range stored {
			index := slices.IndexFunc(w.Parts, func(kept Part) bool { return kept.ID == part.ID })
			switch {
			case index < 0: // its scores go with it (ON DELETE CASCADE)
				err = tx.Exec("DELETE FROM wod_parts WHERE id = ?", part.ID).Error
			case part.Scored && string(w.Parts[index].ScoreType) != part.ScoreType:
				err = tx.Exec("DELETE FROM wod_scores WHERE wod_part_id = ?", part.ID).Error
			case part.Scored && !fitsCap(part.LongestSeconds, part.Stopped, w.Parts[index].TimeCapSeconds):
				// Those that no longer count only, decide refusing the others;
				// the scores fitsCap rejects, as ValidateScore does.
				w.Parts[index].Counted = part.Counted
				err = tx.Exec(`DELETE FROM wod_scores WHERE wod_part_id = @part AND score_type = 'time'
					AND (time_seconds > CAST(@cap AS int) OR (CAST(@cap AS int) IS NULL AND reps IS NOT NULL))`,
					map[string]any{"part": part.ID, "cap": w.Parts[index].TimeCapSeconds}).Error
			default:
				w.Parts[index].Counted = part.Counted
			}
			if err != nil {
				return fmt.Errorf("delete wod part or scores: %w", err)
			}
		}
		for i := range w.Parts {
			p := &w.Parts[i]
			p.WODID = w.ID
			if p.ID != "" {
				err = tx.Model(p).Where("wod_id = ?", w.ID).Select("position", "description", "score_type", "time_cap_seconds", "load_unit").Updates(p).Error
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

// deleteStaleResults deletes the results of WOD changed, of challenge
// challengeID, that do not count (countsSince, from countingFrom) and that its
// change separates from their sessions, moved to another week, or makes
// invalid for its format, variant, duration and time cap (ValidateResult):
// a reinstatement does not bring them back (README §2.5). Those that count
// are refused by the caller beforehand.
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

// Targets returns the parts of ids a score targets, with their WODs, in
// the transaction of ctx, the rows of those WODs and parts locked FOR SHARE
// until it ends, by WOD id then position: they are locked in that order, so
// that no stronger lock taken in the same order makes a cycle. A deletion of
// one of those WODs (Delete) waits for that transaction, or ended before and
// its parts are not found; a change of a part waited for is read as it is
// now. A part unknown, or of a challenge deleted or that is no longer a
// CrossFit one, is left out; the order of ids is not kept. The caller takes
// the week lock shared first (db.ShareWeekLock), as Delete does, before
// reading the clock and the participations it judges the scores with.
func (r *Repository) Targets(ctx context.Context, ids []string) ([]Target, error) {
	return r.targets(ctx, ids, true)
}

// PeekTargets returns the parts of ids as Targets does, locking none: what
// the author of the scores is judged on first, so that a refusal locks no
// WOD (wod.Service.RecordScores).
func (r *Repository) PeekTargets(ctx context.Context, ids []string) ([]Target, error) {
	return r.targets(ctx, ids, false)
}

// targetsSQL reads the parts a score targets, with their WODs, by WOD id then
// position; lockedTargetsSQL locks their rows FOR SHARE in that order.
const (
	targetsSQL = `SELECT p.id, p.wod_id, p.position, p.description, p.score_type, p.time_cap_seconds, p.load_unit,
			w.challenge_id, to_char(w.day, 'YYYY-MM-DD') AS day
		FROM wods w
		JOIN wod_parts p ON p.wod_id = w.id
		JOIN challenges c ON c.id = w.challenge_id
		WHERE p.id = ANY(CAST(? AS uuid[])) AND c.deleted_at IS NULL AND c.reference_sport = ?
		ORDER BY w.id, p.position`
	lockedTargetsSQL = targetsSQL + `
		FOR SHARE OF w, p`
)

// targets reads the parts of ids for Targets and PeekTargets, their rows and
// those of their WODs locked FOR SHARE when locked.
func (r *Repository) targets(ctx context.Context, ids []string, locked bool) ([]Target, error) {
	query := targetsSQL
	if locked {
		query = lockedTargetsSQL
	}
	var out []Target
	if err := db.Conn(ctx, r.db).Raw(query, db.UUIDs(ids), scoring.CrossFitSport).Scan(&out).Error; err != nil {
		return nil, fmt.Errorf("read wod parts: %w", err)
	}
	return out, nil
}

// EnteredElsewhere reports, in the transaction of ctx, whether userID scored
// on another activity than activityID a part of one of the WODs of wodIDs,
// or entered a result of one of them there (Q3); an activity marked deleted
// carries none, they are deleted with it. Scores are not counted when one of
// partIDs is among their parts: InsertScores refuses it then, 409 taking
// precedence. The caller locked those WODs (Targets) and serializes the
// writes of the scores and results of userID, so that two of them never both
// see none.
func (r *Repository) EnteredElsewhere(ctx context.Context, userID, activityID string, wodIDs, partIDs []string) (bool, error) {
	var found []bool
	err := db.Conn(ctx, r.db).Raw(`SELECT COALESCE((SELECT NOT bool_or(p.id = ANY(CAST(@parts AS uuid[])))
			FROM wod_parts p
			JOIN wod_scores s ON s.wod_part_id = p.id AND s.user_id = @user
			WHERE p.wod_id = ANY(CAST(@wods AS uuid[])) AND s.activity_id <> @activity), false)
		OR EXISTS (SELECT 1 FROM wod_results
			WHERE wod_id = ANY(CAST(@wods AS uuid[])) AND user_id = @user AND activity_id <> @activity)`,
		map[string]any{"user": userID, "activity": activityID, "wods": db.UUIDs(wodIDs), "parts": db.UUIDs(partIDs)}).Scan(&found).Error
	if err != nil {
		return false, fmt.Errorf("read wods entered: %w", err)
	}
	return len(found) > 0 && found[0], nil
}

// DeleteReplacedScores deletes, in the transaction of ctx, the scores of
// activity activityID that a change of it replaces: those of a deleted
// challenge stay, to come back with it if it is restored (README §2.5), except
// those of partIDs, written again: their challenge, not locked, may have been
// deleted since Targets read it.
func (r *Repository) DeleteReplacedScores(ctx context.Context, activityID string, partIDs []string) error {
	err := db.Conn(ctx, r.db).Exec(`DELETE FROM wod_scores s
		USING wod_parts p, wods w, challenges c
		WHERE s.activity_id = ? AND p.id = s.wod_part_id AND w.id = p.wod_id AND c.id = w.challenge_id
			AND (c.deleted_at IS NULL OR p.id = ANY(CAST(? AS uuid[])))`, activityID, db.UUIDs(partIDs)).Error
	if err != nil {
		return fmt.Errorf("delete replaced wod scores: %w", err)
	}
	return nil
}

// DeleteScores deletes the scores and the results of activity activityID, if
// any, those of a deleted challenge included, in the transaction of ctx.
func (r *Repository) DeleteScores(ctx context.Context, activityID string) error {
	if err := db.Conn(ctx, r.db).Exec("DELETE FROM wod_scores WHERE activity_id = ?", activityID).Error; err != nil {
		return fmt.Errorf("delete wod scores: %w", err)
	}
	if err := db.Conn(ctx, r.db).Exec("DELETE FROM wod_results WHERE activity_id = ?", activityID).Error; err != nil {
		return fmt.Errorf("delete wod results: %w", err)
	}
	return nil
}

// InsertScores inserts scores in the transaction of ctx; the caller locked
// their parts (Targets). A part its user already scored, even by an
// insertion running at the same time, gives errScoreEntered.
func (r *Repository) InsertScores(ctx context.Context, scores []StoredScore) error {
	err := db.Conn(ctx, r.db).Create(&scores).Error
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == scoreKey {
		return errScoreEntered
	}
	if err != nil {
		return fmt.Errorf("insert wod scores: %w", err)
	}
	return nil
}

// WODTargets returns the WODs of ids a result targets, in the transaction of
// ctx, their rows locked FOR SHARE until it ends, by id, as Targets does for
// the parts a score targets: a WOD unknown, or of a challenge deleted or not
// a CrossFit one, is left out; the order of ids is not kept.
func (r *Repository) WODTargets(ctx context.Context, ids []string) ([]WOD, error) {
	return r.wodTargets(ctx, ids, true)
}

// PeekWODTargets returns the WODs of ids as WODTargets does, locking none
// (wod.Service.RecordResults).
func (r *Repository) PeekWODTargets(ctx context.Context, ids []string) ([]WOD, error) {
	return r.wodTargets(ctx, ids, false)
}

// wodTargetsSQL reads the WODs a result targets, by id; lockedWODTargetsSQL
// locks their rows FOR SHARE in that order, as lockedTargetsSQL does.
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
// or by scores of its parts (Q3); an activity marked deleted carries none,
// its results and scores deleted with it (DeleteScores).
// The caller locked those WODs (WODTargets) and serializes the writes of the
// results and scores of userID, so that two of them never both see none.
func (r *Repository) CarriedElsewhere(ctx context.Context, userID, activityID string, wodIDs []string) (bool, error) {
	var found bool
	err := db.Conn(ctx, r.db).Raw(`SELECT EXISTS (SELECT 1 FROM wod_results
			WHERE wod_id = ANY(CAST(@wods AS uuid[])) AND user_id = @user AND activity_id <> @activity)
		OR EXISTS (SELECT 1 FROM wod_parts p
			JOIN wod_scores s ON s.wod_part_id = p.id AND s.user_id = @user
			WHERE p.wod_id = ANY(CAST(@wods AS uuid[])) AND s.activity_id <> @activity)`,
		map[string]any{"user": userID, "activity": activityID, "wods": db.UUIDs(wodIDs)}).Scan(&found).Error
	if err != nil {
		return false, fmt.Errorf("read wods carried: %w", err)
	}
	return found, nil
}

// DeleteReplacedResults deletes, in the transaction of ctx, the results of
// activity activityID that a change of it replaces, as DeleteReplacedScores
// does for scores: those of a deleted challenge stay (README §2.5), except
// those of wodIDs, written again.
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
