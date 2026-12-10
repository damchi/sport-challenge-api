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
	List(ctx context.Context, challengeID, before string) ([]WOD, error)
	Sessions(ctx context.Context, challengeID string) ([]challenge.WODSession, error)
	Delete(ctx context.Context, challengeID, id string, authorize func(ctx context.Context) error, decide func(stored StoredWOD, parts []StoredPart) error) error
	Update(ctx context.Context, challengeID, id string, countingFrom *time.Time, authorize func(ctx context.Context) error, decide func(stored StoredWOD, parts []StoredPart) (changed WOD, movedWeek bool, err error)) (WOD, error)
	Targets(ctx context.Context, ids []string) ([]Target, error)
	PeekTargets(ctx context.Context, ids []string) ([]Target, error)
	EnteredElsewhere(ctx context.Context, userID, activityID string, wodIDs, partIDs []string) (bool, error)
	DeleteReplacedScores(ctx context.Context, activityID string, partIDs []string) error
	DeleteScores(ctx context.Context, activityID string) error
	InsertScores(ctx context.Context, scores []StoredScore) error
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
// not_crossfit_challenge), the WOD (ValidateNew: 400, 422 week_locked) and one
// WOD per day (409 wod_day_taken). The rights are checked first without the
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
		for index := range built.Parts {
			// A new part has no score, in a week Validate found not locked.
			built.Parts[index].Editable = true
		}
		return built, nil
	})
	if errors.Is(err, errDayTaken) {
		return WOD{}, apperr.New(apperr.CodeWODDayTaken, err)
	}
	if err != nil {
		return WOD{}, fmt.Errorf("create wod: %w", err)
	}
	return wod, nil
}

// newWOD is the WOD draft, already validated, describes for challenge
// challengeID, created by userID, each part with the id of its draft.
func newWOD(challengeID, userID string, draft Draft) WOD {
	built := WOD{
		ChallengeID: challengeID, Day: draft.Day, Title: draft.Title, Description: draft.Description, CreatedBy: userID,
		Format: draft.Format, Variant: draft.Variant, DurationSeconds: draft.DurationSeconds, TimeCapSeconds: draft.TimeCapSeconds,
	}
	for index, part := range draft.Parts {
		built.Parts = append(built.Parts, Part{
			ID: part.ID, Position: index + 1, Description: part.Description, ScoreType: scoreType(part.ScoreType), TimeCapSeconds: part.TimeCapSeconds, LoadUnit: part.LoadUnit,
		})
	}
	return built
}

// Delete deletes WOD wodID of challenge challengeID on behalf of actorID.
// Checks, in this order: the rights (WriteRefusal: 404, 403, 422
// not_crossfit_challenge), the WOD itself (404 wod_not_found, one of another
// challenge included), then DeleteRefusal (422 week_locked, wod_scored) on
// its results and scores read under the lock of its row. The rights are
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
	}, func(stored StoredWOD, parts []StoredPart) error { return DeleteRefusal(window, stored, parts) })
	if errors.Is(err, errWODNotFound) {
		return apperr.New(apperr.CodeWODNotFound, err)
	}
	if err != nil {
		return fmt.Errorf("delete wod: %w", err)
	}
	return nil
}

// Update replaces WOD wodID of challenge challengeID with draft on behalf of
// actorID, its parts matched by their ids. Checks, in this order: the rights
// as Create does, the WOD itself as Delete does (404 wod_not_found), the draft
// (Validate: 400 validation_failed, 422 week_locked for a day of a locked
// week), FormatRemovalRefusal (400 validation_failed on format), ChangeRefusal
// (400 validation_failed for an unknown or repeated part id, 422 week_locked,
// then wod_scored and wod_part_scored once a result or a score counts, then 400
// validation_failed for a new past day) under the same locks as Delete, and
// one WOD per day (409 wod_day_taken). Moved to another week,
// the WOD loses the scores and results that no longer count, and changed, the
// results that no longer count and that it makes invalid (README §2.5). The
// rights are checked again once the week lock is held, and the draft judged
// then, for the reason Create gives. Its week not locked, the WOD is Editable,
// and a part unless a score of it counts.
func (s *Service) Update(ctx context.Context, actorID, challengeID, wodID string, draft Draft) (WOD, error) {
	found, window, err := s.writable(ctx, s.challenges.WithMembership, actorID, challengeID)
	if err != nil {
		return WOD{}, fmt.Errorf("update wod: %w", err)
	}
	// Before its week locks, no author who left is ranked in it: nil.
	wod, err := s.repo.Update(ctx, found.ID, wodID, nil, func(ctx context.Context) (err error) {
		_, window, err = s.writable(ctx, s.challenges.LockWithMembership, actorID, challengeID)
		return err
	}, func(stored StoredWOD, parts []StoredPart) (WOD, bool, error) {
		checked, err := Validate(draft, window)
		if err != nil {
			return WOD{}, false, err
		}
		if err := FormatRemovalRefusal(stored.Format, checked); err != nil {
			return WOD{}, false, err
		}
		if err := ChangeRefusal(window, stored, parts, checked); err != nil {
			return WOD{}, false, err
		}
		// its creator is not written
		return newWOD(found.ID, "", checked), weekOf(window, checked.Day) != weekOf(window, stored.Day), nil
	})
	switch {
	case errors.Is(err, errWODNotFound):
		return WOD{}, apperr.New(apperr.CodeWODNotFound, err)
	case errors.Is(err, errDayTaken):
		return WOD{}, apperr.New(apperr.CodeWODDayTaken, err)
	case err != nil:
		return WOD{}, fmt.Errorf("update wod: %w", err)
	}
	wod.Editable = true
	for i := range wod.Parts {
		wod.Parts[i].Editable = !wod.Parts[i].Counted
	}
	return wod, nil
}

// List returns the WODs of challenge challengeID that actor sees
// (ReadRefusal: 404), by day, each WOD and each of its parts telling whether
// it is Editable at the clock's now: those of the next weeks to its creators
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
	wods, err := s.repo.List(ctx, c.ID, before)
	if err != nil {
		return nil, fmt.Errorf("list wods: %w", err)
	}
	for i := range wods {
		locked := weekLocked(w, wods[i].Day)
		wods[i].Editable = !locked
		for j := range wods[i].Parts {
			wods[i].Parts[j].Editable = !locked && !wods[i].Parts[j].Counted
		}
	}
	return wods, nil
}

// Days returns the local days (YYYY-MM-DD) of the WODs of challenge
// challengeID, in the transaction ctx carries. It checks no rule: the admin
// settings of the challenge (challenge.Service.AdminUpdate) do.
func (s *Service) Days(ctx context.Context, challengeID string) ([]string, error) {
	wods, err := s.repo.List(ctx, challengeID, "")
	if err != nil {
		return nil, fmt.Errorf("wod days: %w", err)
	}
	days := make([]string, len(wods))
	for i, wod := range wods {
		days[i] = wod.Day
	}
	return days, nil
}

// Sessions returns the sessions that carry a score of a WOD of challenge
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

// RecordScores replaces the scores of activity activityID of userID with
// scores, possibly none, in the transaction of ctx (README §2.5), which
// already holds the week lock, shared, and the activity: those left out are
// removed, except those of a deleted challenge
// (Repository.DeleteReplacedScores), their WODs not locked: a change of one
// that still sees them is only refused (Q10). A part targeted twice gives 400
// validation_failed on scores.<i>.part_id, the second. Then, in this order:
// judge gets the parts, one per score in its order, nil for a part not found,
// and may refuse: first read unlocked (Repository.PeekTargets), so that a
// refusal locks no WOD, then again with their WODs FOR SHARE
// (Repository.Targets), so that none is deleted nor changed until the
// transaction ends, judged as they are now (judge, called twice, has no side
// effect); each
// score is checked against its part (ValidateScore: 400 validation_failed on
// scores.<i>.<field>); another part of one of their WODs that userID scored
// on another activity gives 422 wod_already_entered (Q3: a WOD on a single
// activity), checked under the lock of its WOD and under the advisory lock
// of the activities of userID, which activity.Repository holds; then
// the former scores are deleted and the new ones inserted, a part userID
// scored on another activity giving 409 score_already_entered. It checks no
// actor: only activity.Service calls it, for the author (Record, Update) or an
// admin (AdminRecord, AdminUpdate), whose transaction holds the week lock alone.
func (s *Service) RecordScores(ctx context.Context, activityID, userID string, scores []ScoreEntry, judge func(targets []*Target) error) error {
	if len(scores) == 0 {
		return s.repo.DeleteReplacedScores(ctx, activityID, nil)
	}
	ids := make([]string, len(scores))
	for i, e := range scores {
		if slices.Contains(ids[:i], e.PartID) {
			return apperr.InvalidFields(nil, fmt.Sprintf("scores.%d.part_id", i))
		}
		ids[i] = e.PartID
	}
	peeked, err := s.repo.PeekTargets(ctx, ids)
	if err != nil {
		return fmt.Errorf("record scores: %w", err)
	}
	if err := judge(targetsOf(peeked, ids, partID)); err != nil {
		return err
	}
	found, err := s.repo.Targets(ctx, ids)
	if err != nil {
		return fmt.Errorf("record scores: %w", err)
	}
	targets := targetsOf(found, ids, partID)
	if err := judge(targets); err != nil {
		return err
	}
	rows := make([]StoredScore, len(scores))
	wodIDs := make([]string, len(scores))
	for i, e := range scores {
		if targets[i] == nil {
			return fmt.Errorf("record scores: part %d not found, yet not refused", i)
		}
		score, err := ValidateScore(targets[i].Part, e.ScoreDraft)
		if err != nil {
			return entryFields(err, fmt.Sprintf("scores.%d.", i))
		}
		rows[i] = StoredScore{ActivityID: activityID, UserID: userID, WODPartID: e.PartID, ScoreType: string(targets[i].ScoreType), Score: score}
		wodIDs[i] = targets[i].WODID
	}
	elsewhere, err := s.repo.EnteredElsewhere(ctx, userID, activityID, wodIDs, ids)
	if err != nil {
		return fmt.Errorf("record scores: %w", err)
	}
	if elsewhere {
		return apperr.New(apperr.CodeWODAlreadyEntered, nil)
	}
	if err := s.repo.DeleteReplacedScores(ctx, activityID, ids); err != nil {
		return fmt.Errorf("record scores: %w", err)
	}
	err = s.repo.InsertScores(ctx, rows)
	if errors.Is(err, errScoreEntered) {
		return apperr.New(apperr.CodeScoreAlreadyEntered, err)
	}
	if err != nil {
		return fmt.Errorf("record scores: %w", err)
	}
	return nil
}

// RecordResults replaces the results of activity activityID of userID with
// results, possibly none, in the transaction of ctx, as RecordScores does
// for scores (README §2.5): those left out are removed, except those of a
// deleted challenge; a WOD targeted twice gives 400 validation_failed on
// wod_results.<i>.wod_id, the second; judge gets the WODs, one per result in its
// order, nil for one not found, read unlocked then FOR SHARE (WODTargets);
// each result is checked against its WOD (ValidateResult: validation_failed
// on wod_results.<i>.<field>, on wod_results.<i>.wod_id for a WOD without a format);
// a WOD userID carries on another activity, by a result or by scores of its
// parts, gives 422 wod_already_entered (Q3), checked under the lock of the
// WOD and that of the activities of userID, which activity.Repository holds.
// It checks no actor: only activity.Service calls it, as it calls
// RecordScores.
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
		if err := ValidateResult(*targets[index], entry.ResultDraft); err != nil {
			return entryFields(err, fmt.Sprintf("wod_results.%d.", index))
		}
		rows[index] = StoredResult{ActivityID: activityID, UserID: userID, WODID: entry.WODID, Rx: entry.Rx, ResultDraft: entry.ResultDraft}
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

// targetsOf gives the target of found, a part or a WOD of id idOf, each of
// ids targets, in their order, nil for one not found.
func targetsOf[T any](found []T, ids []string, idOf func(T) string) []*T {
	targets := make([]*T, len(ids))
	for index, id := range ids {
		if at := slices.IndexFunc(found, func(target T) bool { return idOf(target) == id }); at >= 0 {
			targets[index] = &found[at]
		}
	}
	return targets
}

// partID and wodID are the ids of a target, for targetsOf.
func partID(target Target) string { return target.ID }
func wodID(target WOD) string     { return target.ID }

// DeleteScores deletes every score and every result of activity activityID,
// which is being deleted, in the transaction of ctx: those of a deleted
// challenge too, or they would refuse its WOD on another activity once it is
// restored. It checks no actor: only activity.Service calls it, for the
// author (Delete) or an admin (AdminDelete).
func (s *Service) DeleteScores(ctx context.Context, activityID string) error {
	if err := s.repo.DeleteScores(ctx, activityID); err != nil {
		return fmt.Errorf("delete scores: %w", err)
	}
	return nil
}

// entryFields names the fields of validation_failed err, as ValidateScore or
// ValidateResult names them, after prefix: scores.<i>. or wod_results.<i>.; any
// other error is returned as is.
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
