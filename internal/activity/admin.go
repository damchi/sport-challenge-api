package activity

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"time"

	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/platform/auth"
)

// AdminWrite is an admin change of an activity, checked and ready to write
// in the transaction that prepared it (AdminRecord, AdminUpdate,
// AdminDelete).
type AdminWrite struct {
	// Touched are the challenges whose rankings the activity is part of
	// before the change and after it (Touched), in the order of the
	// participations of its author: those the caller recomputes.
	Touched []string
	// Write makes the change, with no week lock nor end of challenge.
	Write func(ctx context.Context) (AdminChange, error)
}

// AdminChange is what an admin change of an activity wrote, for the
// journal: its fields and WOD results before (Old, nil when created) and
// after (New, nil when deleted) (journalValues); the changed ones only for a
// replacement.
type AdminChange struct {
	ActivityID string
	Old        map[string]any
	New        map[string]any
}

// The admin use cases below change the activity of anyone as actor, an
// admin (AdminRefusal, 404 not_found otherwise), in any week, locked ones
// and those of a finished challenge included (README §2.12), with the
// validations of an entry (Validate, overlap), WOD results included
// (recordWODs), even in a challenge the author left once the week was locked,
// where they still count. Each one runs in the transaction ctx carries
// (admin.Corrections, which took the week lock first): it checks the change
// and locks the row of the account of the activity, before reading where it
// counts, then gives the write to make.
// The caller records the change and recomputes the challenges touched in
// the same transaction.

// ErrRecordedBefore is what AdminRecord gives when its idempotency key gave
// an activity recorded before: nothing is written, the caller writes no
// journal line and recomputes nothing.
var ErrRecordedBefore = errors.New("activity recorded before with this idempotency key")

// AdminRecord prepares the recording of draft for userID, whose profile
// must be complete (422 profile_incomplete): an unknown or deleted account
// answers 404 user_not_found. The source is manual, as an entry by the
// account: the journal tells them apart. idempotencyKey, if any, is that of
// the account, as for Record: an activity of userID recorded before with it
// gives ErrRecordedBefore, or 404 activity_not_found once deleted, before any
// challenge is ranked (draft and the profile are checked first). The WOD results of draft are
// recorded with it.
func (s *Service) AdminRecord(ctx context.Context, actor auth.Actor, userID string, idempotencyKey *string, draft Draft) (AdminWrite, error) {
	draft, err := s.adminDraft(ctx, actor, draft)
	if err != nil {
		return AdminWrite{}, err
	}
	if err := s.lockAccount(ctx, userID, apperr.CodeUserNotFound); err != nil {
		return AdminWrite{}, err
	}
	complete, err := s.profiles.ProfileComplete(ctx, userID)
	if err != nil {
		return AdminWrite{}, fmt.Errorf("check profile: %w", err)
	}
	if !complete {
		return AdminWrite{}, apperr.New(apperr.CodeProfileIncomplete, nil)
	}
	if idempotencyKey != nil {
		_, recorded, err := s.repo.ByKey(ctx, userID, *idempotencyKey)
		if err != nil {
			return AdminWrite{}, storageError(err)
		}
		if recorded {
			return AdminWrite{}, ErrRecordedBefore
		}
	}
	ps, err := s.participations.Participations(ctx, userID)
	if err != nil {
		return AdminWrite{}, fmt.Errorf("read participations: %w", err)
	}
	a := draftActivity(draft)
	a.UserID, a.Source, a.IdempotencyKey = userID, SourceManual, idempotencyKey
	return AdminWrite{
		Touched: Touched(ps, a),
		Write: func(ctx context.Context) (AdminChange, error) {
			// Nothing to decide: no week lock applies (anyActivity).
			stored, created, err := s.repo.Record(ctx, a, func(context.Context) error { return nil }, func(ctx context.Context, stored Activity) error {
				return s.recordWODs(ctx, stored, draft, ps, false)
			})
			if err != nil {
				return AdminChange{}, storageError(err)
			}
			// Not while the caller holds the week lock, which every other
			// recording waits for: a guard for the journal.
			if !created {
				return AdminChange{}, ErrRecordedBefore
			}
			values, err := s.journalValues(ctx, stored)
			if err != nil {
				return AdminChange{}, err
			}
			return AdminChange{ActivityID: stored.ID, New: values}, nil
		},
	}, nil
}

// AdminUpdate prepares the replacement of activity id with draft, as Update
// replaces it: a missing or deleted activity, or that of a deleted account,
// answers 404 activity_not_found. Its WOD results are replaced with those of
// draft, as Update replaces them (recordWODs). The challenges touched are
// those of its current start and of the new one.
func (s *Service) AdminUpdate(ctx context.Context, actor auth.Actor, id string, draft Draft) (AdminWrite, error) {
	draft, err := s.adminDraft(ctx, actor, draft)
	if err != nil {
		return AdminWrite{}, err
	}
	current, ps, err := s.adminTarget(ctx, id)
	if err != nil {
		return AdminWrite{}, err
	}
	a := draftActivity(draft)
	return AdminWrite{
		Touched: Touched(ps, current, a),
		Write: func(ctx context.Context) (AdminChange, error) {
			before, err := s.journalValues(ctx, current)
			if err != nil {
				return AdminChange{}, err
			}
			stored, err := s.repo.Update(ctx, current.UserID, id, a, anyActivity, func(ctx context.Context, stored Activity) error {
				return s.recordWODs(ctx, stored, draft, ps, true)
			})
			if err != nil {
				return AdminChange{}, storageError(err)
			}
			after, err := s.journalValues(ctx, stored)
			if err != nil {
				return AdminChange{}, err
			}
			old, changed := changedFields(before, after)
			return AdminChange{ActivityID: id, Old: old, New: changed}, nil
		},
	}, nil
}

// AdminDelete prepares the deletion of activity id, as Delete marks it
// deleted, its WOD results deleted with it: a missing or deleted activity,
// or that of a deleted account, answers 404 activity_not_found.
func (s *Service) AdminDelete(ctx context.Context, actor auth.Actor, id string) (AdminWrite, error) {
	if err := AdminRefusal(actor.Admin); err != nil {
		return AdminWrite{}, err
	}
	current, ps, err := s.adminTarget(ctx, id)
	if err != nil {
		return AdminWrite{}, err
	}
	return AdminWrite{
		Touched: Touched(ps, current),
		Write: func(ctx context.Context) (AdminChange, error) {
			before, err := s.journalValues(ctx, current)
			if err != nil {
				return AdminChange{}, err
			}
			err = s.repo.Delete(ctx, current.UserID, id, s.clock.Now(), func(ctx context.Context, _ Activity) error {
				return s.wods.DeleteResults(ctx, id)
			})
			if err != nil {
				return AdminChange{}, storageError(err)
			}
			return AdminChange{ActivityID: id, Old: before}, nil
		},
	}, nil
}

// AdminPlaces returns as, activities of account userID, each with what it
// brings now to every challenge where it counts, whether its week is
// locked (Contributions, IsLocked), and its WOD results, those of a deleted
// challenge left out (pageResults), as their author sees them, for actor, an
// admin (AdminRefusal, 404 not_found otherwise). The participations of userID
// and the results are read once, and only when as holds an activity.
func (s *Service) AdminPlaces(ctx context.Context, actor auth.Actor, userID string, as []Activity) ([]Recorded, error) {
	if err := AdminRefusal(actor.Admin); err != nil {
		return nil, err
	}
	if len(as) == 0 {
		return nil, nil
	}
	return s.placed(ctx, userID, as)
}

// placed is AdminPlaces for as, at least one activity of userID, once the
// actor may read them.
func (s *Service) placed(ctx context.Context, userID string, as []Activity) ([]Recorded, error) {
	ps, err := s.participations.Participations(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("read participations: %w", err)
	}
	results, err := s.pageResults(ctx, as, nil)
	if err != nil {
		return nil, err
	}
	now := s.clock.Now()
	out := make([]Recorded, len(as))
	for i, a := range as {
		out[i] = Recorded{Activity: a, Contributions: Contributions(a, ps), Locked: IsLocked(now, a, ps), Results: results[a.ID]}
	}
	return out, nil
}

// adminDraft refuses actor unless an admin (AdminRefusal), then validates
// draft as an entry (validate).
func (s *Service) adminDraft(ctx context.Context, actor auth.Actor, draft Draft) (Draft, error) {
	if err := AdminRefusal(actor.Admin); err != nil {
		return Draft{}, err
	}
	return s.validate(ctx, draft)
}

// adminTarget reads activity id, locks the row of its account, then reads
// the participations of that account. The activity cannot change meanwhile:
// the transaction holds the week lock alone, which every activity write
// takes shared, and the account deletion that would erase it is held back
// by the lock of its row.
func (s *Service) adminTarget(ctx context.Context, id string) (Activity, []Participation, error) {
	current, err := s.repo.Get(ctx, id)
	if err != nil {
		return Activity{}, nil, storageError(err)
	}
	if err := s.lockAccount(ctx, current.UserID, apperr.CodeActivityNotFound); err != nil {
		return Activity{}, nil, err
	}
	ps, err := s.participations.Participations(ctx, current.UserID)
	if err != nil {
		return Activity{}, nil, fmt.Errorf("read participations: %w", err)
	}
	return current, ps, nil
}

// lockAccount locks the row of account userID (Repository.LockAccount),
// before any read of where its activities count, in the order of an account
// deletion: an unknown or deleted account answers missing, with no other
// detail.
func (s *Service) lockAccount(ctx context.Context, userID string, missing apperr.Code) error {
	err := s.repo.LockAccount(ctx, userID)
	if errors.Is(err, errAccountDeleted) {
		return apperr.New(missing, nil)
	}
	if err != nil {
		return fmt.Errorf("lock account: %w", err)
	}
	return nil
}

// anyActivity decides an admin change: no week lock applies.
func anyActivity(context.Context, Activity) error { return nil }

// journalFields are the fields entered of a, as the journal keeps them: a
// field not entered is nil.
func journalFields(a Activity) map[string]any {
	return map[string]any{
		"sport_code":            a.SportCode,
		"sport_label":           deref(a.SportLabel),
		"started_at":            a.StartedAt.UTC().Format(time.RFC3339Nano),
		"duration_seconds":      a.DurationSeconds,
		"distance_meters":       deref(a.DistanceMeters),
		"elevation_gain_meters": deref(a.ElevationGainMeters),
	}
}

// journalValues are the journal fields of a (journalFields) with its WOD
// results, as the transaction of ctx reads them (Repository.Results): those
// of a deleted challenge left out, as the lists leave them out. Each result
// keeps the way its WOD counts at that instant (scoring, variant and unit of
// a max), for a WOD whose type changes or that is deleted afterwards.
func (s *Service) journalValues(ctx context.Context, a Activity) (map[string]any, error) {
	results, err := s.repo.Results(ctx, []string{a.ID}, nil)
	if err != nil {
		return nil, fmt.Errorf("read results: %w", err)
	}
	entered := make([]map[string]any, len(results))
	for index, result := range results {
		result = s.scored(result)
		entered[index] = map[string]any{
			"wod_id": result.WODID, "scoring": result.Scoring, "variant": deref(result.Variant), "rx": deref(result.Rx),
			"time_seconds": deref(result.TimeSeconds), "rounds": deref(result.Rounds), "reps": deref(result.Reps), "max_value": deref(result.MaxValue),
			"max_unit": deref(result.MaxUnit),
		}
		// Only for set times: the entries of the other ways keep their fields.
		if result.SetTimes != nil {
			entered[index]["set_times"] = result.SetTimes
		}
	}
	values := journalFields(a)
	values["wod_results"] = entered
	return values, nil
}

// changedFields keeps the fields of before and after whose values differ.
func changedFields(before, after map[string]any) (map[string]any, map[string]any) {
	old, changed := map[string]any{}, map[string]any{}
	for k := range after {
		if !reflect.DeepEqual(before[k], after[k]) {
			old[k], changed[k] = before[k], after[k]
		}
	}
	return old, changed
}

// deref is the value of p, nil for none.
func deref[T any](p *T) any {
	if p == nil {
		return nil
	}
	return *p
}
