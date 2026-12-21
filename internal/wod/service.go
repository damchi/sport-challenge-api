package wod

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/damchi/sport-challenge-api/internal/challenge"
	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/platform/auth"
	"github.com/damchi/sport-challenge-api/internal/platform/clock"
	"github.com/damchi/sport-challenge-api/internal/scoring"
)

// repository is what the service needs from the storage (Repository).
type repository interface {
	Create(ctx context.Context, build func(ctx context.Context) (WOD, error)) (WOD, error)
	CreateInOrder(ctx context.Context, wods []WOD) error
	List(ctx context.Context, challengeID, readerID, before string) ([]WOD, error)
	ByID(ctx context.Context, challengeID, wodID string) (WOD, bool, error)
	Days(ctx context.Context, challengeID string) ([]string, error)
	Sessions(ctx context.Context, challengeID string) ([]challenge.WODSession, error)
	Delete(ctx context.Context, challengeID, id string, authorize func(ctx context.Context) error, decide func(stored StoredWOD) error) error
	Update(ctx context.Context, challengeID, id string, countingFrom *time.Time, authorize func(ctx context.Context) error, decide func(stored StoredWOD) (changed WOD, movedWeek bool, err error)) (WOD, error)
	DeleteResults(ctx context.Context, activityID string) error
	WODTargets(ctx context.Context, ids []string) ([]WOD, error)
	PeekWODTargets(ctx context.Context, ids []string) ([]WOD, error)
	CarriedElsewhere(ctx context.Context, userID, activityID string, wodIDs []string) (bool, error)
	DeleteReplacedResults(ctx context.Context, activityID string, wodIDs []string) error
	InsertResults(ctx context.Context, results []StoredResult) error
}

// Challenges reads a challenge and the membership of a user in it (module
// challenge, challenge.Service.WithMembership): 404 challenge_not_found for
// a missing or deleted one, no rule checked. LockWithMembership locks the
// account (account_deleted) and the challenge until the transaction ends.
type Challenges interface {
	WithMembership(ctx context.Context, actorID, id string) (challenge.Challenge, challenge.Membership, error)
	LockWithMembership(ctx context.Context, actorID, id string) (challenge.Challenge, challenge.Membership, error)
}

// Service holds the use cases of the WODs.
type Service struct {
	challenges Challenges
	repo       repository
	clock      clock.Clock
}

// NewService returns a Service.
func NewService(challenges Challenges, repo repository, c clock.Clock) *Service {
	return &Service{challenges: challenges, repo: repo, clock: c}
}

// Create adds the WOD draft to challenge challengeID on behalf of actorID.
// Checks, in this order: the rights (WriteRefusal: 404, 403, 422
// not_crossfit_challenge) and the WOD (ValidateNew: 400, 422 week_locked);
// a day takes several WODs (Q-M). The rights are checked first without the
// week lock, so that a refusal does not wait for it, then again with the
// challenge, locked, and the clock read once it is held: an admin who changes
// the days of the challenge at the same time (challenge.Service.AdminUpdate)
// sees the WOD, or the WOD is judged on the new days; the removal of the
// creator or the deletion of the challenge waits for the write, or refuses it.
func (s *Service) Create(ctx context.Context, actorID, challengeID string, draft Draft) (WOD, error) {
	if _, _, err := s.writable(ctx, s.challenges.WithMembership, actorID, challengeID); err != nil {
		return WOD{}, fmt.Errorf("create wod: %w", err)
	}
	wod, err := s.repo.Create(ctx, func(ctx context.Context) (WOD, error) {
		current, window, err := s.writable(ctx, s.challenges.LockWithMembership, actorID, challengeID)
		if err != nil {
			return WOD{}, err
		}
		checked, err := ValidateNew(draft, window)
		if err != nil {
			return WOD{}, err
		}
		built := newWOD(current.ID, actorID, checked)
		built.Editable = true
		return built, nil
	})
	if err != nil {
		return WOD{}, fmt.Errorf("create wod: %w", err)
	}
	return wod, nil
}

// CreateWithChallenge validates and writes drafts, the WODs of challenge c
// being created, in the transaction ctx carries (README §2.1, Q-AA): each as
// Create would, by the creator of c; a refused one names its place and its
// field (wods.<i>.), and those of a day keep the order of drafts (Q-M).
// The right to write them is that of creating c (its creator is the actor):
// called by challenge.Service.Create only.
func (s *Service) CreateWithChallenge(ctx context.Context, c challenge.Challenge, drafts []challenge.WODDraft) error {
	window, err := s.window(c)
	if err != nil {
		return err
	}
	wods := make([]WOD, len(drafts))
	for index, draft := range drafts {
		checked, err := ValidateNew(Draft(draft), window)
		if err != nil {
			return entryFields(err, fmt.Sprintf("wods.%d.", index))
		}
		wods[index] = newWOD(c.ID, c.CreatedBy, checked)
	}
	return s.repo.CreateInOrder(ctx, wods)
}

// newWOD is the WOD draft, already validated, describes for challenge
// challengeID, created by userID.
func newWOD(challengeID, userID string, draft Draft) WOD {
	return WOD{
		ChallengeID: challengeID, Day: draft.Day, Title: draft.Title,
		CoachNote: draft.CoachNote, CreatedBy: userID,
		Format: draft.Format, Variant: draft.Variant, DurationSeconds: draft.DurationSeconds, TimeCapSeconds: draft.TimeCapSeconds,
		MaxUnit: draft.MaxUnit, Parts: draft.Parts, StartIntervalSeconds: draft.StartIntervalSeconds,
	}
}

// Delete deletes WOD wodID of challenge challengeID on behalf of actorID.
// Checks, in this order: the rights (WriteRefusal: 404, 403, 422
// not_crossfit_challenge), the WOD itself (404 wod_not_found, one of another
// challenge included), then DeleteRefusal (422 week_locked, wod_scored) on
// its results read under the lock of its row. The rights are
// checked again, with the challenge, locked, and the clock read once the week
// lock is held, as Create does.
func (s *Service) Delete(ctx context.Context, actorID, challengeID, wodID string) error {
	found, window, err := s.writable(ctx, s.challenges.WithMembership, actorID, challengeID)
	if err != nil {
		return fmt.Errorf("delete wod: %w", err)
	}
	err = s.repo.Delete(ctx, found.ID, wodID, func(ctx context.Context) (err error) {
		_, window, err = s.writable(ctx, s.challenges.LockWithMembership, actorID, challengeID)
		return err
	}, func(stored StoredWOD) error { return DeleteRefusal(window, stored) })
	if errors.Is(err, errWODNotFound) {
		return apperr.New(apperr.CodeWODNotFound, err)
	}
	if err != nil {
		return fmt.Errorf("delete wod: %w", err)
	}
	return nil
}

// Update replaces WOD wodID of challenge challengeID with draft on behalf of
// actorID. Checks, in this order: the rights
// as Create does, the WOD itself as Delete does (404 wod_not_found), the draft
// (Validate: 400 validation_failed, 422 week_locked for a day of a locked
// week), ChangeRefusal (422 week_locked, then wod_scored once a result counts, then 400
// validation_failed for a new past day) under the same locks as Delete. Moved to another week, it loses the
// results that no longer count, and changed, the results that no longer
// count and that it makes invalid (README §2.5). The rights are checked
// again once the week lock is held, and the draft judged then, for the
// reason Create gives. Its week not locked, the WOD is Editable, and it tells whether one of its results counts.
func (s *Service) Update(ctx context.Context, actorID, challengeID, wodID string, draft Draft) (WOD, error) {
	found, window, err := s.writable(ctx, s.challenges.WithMembership, actorID, challengeID)
	if err != nil {
		return WOD{}, fmt.Errorf("update wod: %w", err)
	}
	// Before its week locks, no author who left is ranked in it: nil.
	wod, err := s.repo.Update(ctx, found.ID, wodID, nil, func(ctx context.Context) (err error) {
		_, window, err = s.writable(ctx, s.challenges.LockWithMembership, actorID, challengeID)
		return err
	}, func(stored StoredWOD) (WOD, bool, error) {
		checked, err := Validate(draft, window)
		if err != nil {
			return WOD{}, false, err
		}
		if err := ChangeRefusal(window, stored, checked); err != nil {
			return WOD{}, false, err
		}
		changed := newWOD(found.ID, "", checked) // its creator is not written
		// Its week not locked, only an active author counts (countingResult),
		// and the results it deletes do not count.
		changed.HasCountingResult = stored.ResultCounted
		return changed, weekOf(window, checked.Day) != weekOf(window, stored.Day), nil
	})
	switch {
	case errors.Is(err, errWODNotFound):
		return WOD{}, apperr.New(apperr.CodeWODNotFound, err)
	case err != nil:
		return WOD{}, fmt.Errorf("update wod: %w", err)
	}
	wod.Editable = true
	return wod, nil
}

// List returns the WODs of challenge challengeID that actor sees
// (ReadRefusal: 404), by day, each WOD telling whether one of its results
// counts, the activity of the result of actor, and whether it is Editable,
// at the clock's now: those of the next weeks to its creators
// and the admins only (visibleBefore); none for a challenge that is not a
// CrossFit one.
func (s *Service) List(ctx context.Context, actor auth.Actor, challengeID string) ([]WOD, error) {
	c, m, err := s.challenges.WithMembership(ctx, actor.ID, challengeID)
	if err != nil {
		return nil, fmt.Errorf("list wods: %w", err)
	}
	ahead, err := ReadRefusal(m, actor.Admin, c.Visibility)
	if err != nil {
		return nil, err
	}
	// Not a CrossFit challenge: it has no WOD (decision of 2026-12-01,
	// SC-API-261).
	if c.ReferenceSport != scoring.CrossFitSport {
		return nil, nil
	}
	w, err := s.window(c)
	if err != nil {
		return nil, err
	}
	before := ""
	if !ahead {
		before = visibleBefore(w)
	}
	wods, err := s.repo.List(ctx, c.ID, actor.ID, before)
	if err != nil {
		return nil, fmt.Errorf("list wods: %w", err)
	}
	for i := range wods {
		wods[i].Editable = !weekLocked(w, wods[i].Day)
		wods[i].HasCountingResult = countingResult(w, wods[i].Day, wods[i].Authors)
	}
	return wods, nil
}

// Days returns the local days (YYYY-MM-DD) of the WODs of challenge
// challengeID, in the transaction ctx carries. It checks no rule: the admin
// settings of the challenge (challenge.Service.AdminUpdate) do.
func (s *Service) Days(ctx context.Context, challengeID string) ([]string, error) {
	days, err := s.repo.Days(ctx, challengeID)
	if err != nil {
		return nil, fmt.Errorf("wod days: %w", err)
	}
	return days, nil
}

// Sessions returns the sessions that carry a result of a WOD of challenge
// challengeID, as Days does its days.
func (s *Service) Sessions(ctx context.Context, challengeID string) ([]challenge.WODSession, error) {
	sessions, err := s.repo.Sessions(ctx, challengeID)
	if err != nil {
		return nil, fmt.Errorf("wod sessions: %w", err)
	}
	return sessions, nil
}

// writable returns challenge challengeID, read by read (WithMembership, or
// LockWithMembership in the transaction of a write), and its window at the
// clock's now, once actorID may write its WODs (WriteRefusal: 404, 403, 422
// not_crossfit_challenge).
func (s *Service) writable(ctx context.Context, read func(ctx context.Context, actorID, id string) (challenge.Challenge, challenge.Membership, error), actorID, challengeID string) (challenge.Challenge, scoring.Window, error) {
	found, membership, err := read(ctx, actorID, challengeID)
	if err != nil {
		return challenge.Challenge{}, scoring.Window{}, fmt.Errorf("read challenge: %w", err)
	}
	if err := WriteRefusal(membership, found.Visibility, found.ReferenceSport == scoring.CrossFitSport); err != nil {
		return challenge.Challenge{}, scoring.Window{}, err
	}
	window, err := s.window(found)
	return found, window, err
}

// window is the window of challenge c at the clock's now.
func (s *Service) window(c challenge.Challenge) (scoring.Window, error) {
	loc, err := time.LoadLocation(c.Timezone)
	if err != nil {
		return scoring.Window{}, fmt.Errorf("challenge time zone %q: %w", c.Timezone, err)
	}
	return scoring.Window{Start: c.StartsAt, End: c.EndsAt, Location: loc, Now: s.clock.Now()}, nil
}

// RecordResults replaces the results of activity activityID of userID with
// results, possibly none, in the transaction of ctx (README §2.5), which
// already holds the week lock, shared, and the activity: those left out are
// removed, except those of a deleted challenge
// (Repository.DeleteReplacedResults), their WODs not locked: a change of one
// that still sees them is only refused. A WOD targeted twice gives 400
// validation_failed on wod_results.<i>.wod_id, the second. Then, in this
// order: judge gets the WODs, one per result in its order, nil for one not
// found, and may refuse: first read unlocked (Repository.PeekWODTargets), so
// that a refusal locks no WOD, then again FOR SHARE (Repository.WODTargets),
// so that none is deleted nor changed until the transaction ends, judged as
// they are now (judge, called twice, has no side effect); each result is
// checked against its WOD (ValidateResult: validation_failed on
// wod_results.<i>.<field>); a WOD userID carries on another activity gives 422
// wod_already_entered (Q3: a WOD on a single activity), checked under the
// lock of the WOD and that of the activities of userID, which
// activity.Repository holds. It checks no actor: only activity.Service calls
// it, for the author (Record, Update) or an admin (AdminRecord, AdminUpdate).
func (s *Service) RecordResults(ctx context.Context, activityID, userID string, results []ResultEntry, judge func(targets []*WOD) error) error {
	if len(results) == 0 {
		return s.repo.DeleteReplacedResults(ctx, activityID, nil)
	}
	ids := make([]string, len(results))
	for index, entry := range results {
		if slices.Contains(ids[:index], entry.WODID) {
			return apperr.InvalidFields(nil, fmt.Sprintf("wod_results.%d.wod_id", index))
		}
		ids[index] = entry.WODID
	}
	peeked, err := s.repo.PeekWODTargets(ctx, ids)
	if err != nil {
		return fmt.Errorf("record results: %w", err)
	}
	if err := judge(targetsOf(peeked, ids, wodID)); err != nil {
		return err
	}
	found, err := s.repo.WODTargets(ctx, ids)
	if err != nil {
		return fmt.Errorf("record results: %w", err)
	}
	targets := targetsOf(found, ids, wodID)
	if err := judge(targets); err != nil {
		return err
	}
	rows := make([]StoredResult, len(results))
	for index, entry := range results {
		if targets[index] == nil {
			return fmt.Errorf("record results: wod of result %d not found, yet not refused", index)
		}
		target := *targets[index]
		// Rx/Scaled for every way of counting but a Max (Q-T); stored false for a Max.
		if (entry.Rx == nil) != (Scoring(target.Format, valueOf(target.Variant), target.StartIntervalSeconds) == scoring.ScoreMax) {
			return apperr.InvalidFields(nil, fmt.Sprintf("wod_results.%d.rx", index))
		}
		if err := ValidateResult(target, entry.ResultDraft); err != nil {
			return entryFields(err, fmt.Sprintf("wod_results.%d.", index))
		}
		rows[index] = StoredResult{ActivityID: activityID, UserID: userID, WODID: entry.WODID, Rx: entry.Rx != nil && *entry.Rx, ResultDraft: entry.ResultDraft}
	}
	elsewhere, err := s.repo.CarriedElsewhere(ctx, userID, activityID, ids)
	if err != nil {
		return fmt.Errorf("record results: %w", err)
	}
	if elsewhere {
		return apperr.New(apperr.CodeWODAlreadyEntered, nil)
	}
	if err := s.repo.DeleteReplacedResults(ctx, activityID, ids); err != nil {
		return fmt.Errorf("record results: %w", err)
	}
	err = s.repo.InsertResults(ctx, rows)
	if errors.Is(err, errResultEntered) {
		return apperr.New(apperr.CodeWODAlreadyEntered, err)
	}
	if err != nil {
		return fmt.Errorf("record results: %w", err)
	}
	return nil
}

// targetsOf gives the target of found, a WOD of id idOf, each of ids
// targets, in their order, nil for one not found.
func targetsOf[T any](found []T, ids []string, idOf func(T) string) []*T {
	targets := make([]*T, len(ids))
	for index, id := range ids {
		if at := slices.IndexFunc(found, func(target T) bool { return idOf(target) == id }); at >= 0 {
			targets[index] = &found[at]
		}
	}
	return targets
}

// wodID is the id of a target, for targetsOf.
func wodID(target WOD) string { return target.ID }

// DeleteResults deletes every result of activity activityID, which is being
// deleted, in the transaction of ctx: those of a deleted challenge too, or
// they would refuse its WOD on another activity once it is restored. It
// checks no actor: only activity.Service calls it, for the author (Delete)
// or an admin (AdminDelete).
func (s *Service) DeleteResults(ctx context.Context, activityID string) error {
	if err := s.repo.DeleteResults(ctx, activityID); err != nil {
		return fmt.Errorf("delete results: %w", err)
	}
	return nil
}

// entryFields names the fields of validation_failed err, as ValidateResult
// names them, after prefix: wod_results.<i>.; any other error is returned as
// is.
func entryFields(err error, prefix string) error {
	var e *apperr.Error
	if !errors.As(err, &e) || e.Code != apperr.CodeValidationFailed {
		return err
	}
	fields := strings.Split(e.Params[apperr.FieldsParam], ",")
	for index, field := range fields {
		fields[index] = prefix + field
	}
	return apperr.InvalidFields(err, fields...)
}
