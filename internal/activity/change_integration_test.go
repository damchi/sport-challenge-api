//go:build integration

package activity

import (
	"errors"
	"testing"
	"time"

	"github.com/damchi/sport-challenge-api/internal/platform/apperr"
	"github.com/damchi/sport-challenge-api/internal/platform/clock"
)

// stored is a row of activities as Update and Delete leave it.
type stored struct {
	sportCode string
	startedAt time.Time
	distance  *int
	source    string
	key       *string
	deletedAt *time.Time
}

func (f fixture) stored(id string) stored {
	f.t.Helper()
	var s stored
	err := f.pool.QueryRow(f.t.Context(), "SELECT sport_code, started_at, distance_meters, source, idempotency_key, deleted_at FROM activities WHERE id = $1", id).
		Scan(&s.sportCode, &s.startedAt, &s.distance, &s.source, &s.key, &s.deletedAt)
	if err != nil {
		f.t.Fatal(err)
	}
	return s
}

// recorded records a run of the user in week 2 of challengeOf, with a key.
func (f fixture) recorded(svc *Service) Recorded {
	f.t.Helper()
	key := "first-key"
	rec, err := svc.Record(f.t.Context(), f.user, &key, run(toronto(f.t, 2026, 6, 10, 7)))
	if err != nil {
		f.t.Fatal(err)
	}
	return rec
}

func wantCode(t *testing.T, err error, code apperr.Code) {
	t.Helper()
	var appErr *apperr.Error
	if !errors.As(err, &appErr) || appErr.Code != code {
		t.Fatalf("error = %v, want %s", err, code)
	}
}

func TestUpdateStoresTheActivity(t *testing.T) {
	f := setupRecord(t)
	svc := f.service(challengeOf(t, "c1"))
	rec := f.recorded(svc)

	moved := toronto(t, 2026, 6, 11, 6)
	got, err := svc.Update(t.Context(), f.user, rec.ID, Draft{SportCode: "yoga", StartedAt: moved, DurationSeconds: 3600})
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != rec.ID || got.Source != SourceManual || got.IdempotencyKey == nil || len(got.Contributions) != 1 {
		t.Fatalf("Update() = %+v, want the activity, manual, its key, counting in c1", got)
	}
	s := f.stored(rec.ID)
	if s.sportCode != "yoga" || !s.startedAt.Equal(moved) || s.distance != nil || s.source != SourceManual || s.key == nil || *s.key != "first-key" || s.deletedAt != nil {
		t.Fatalf("stored %+v, want yoga at the new start, no distance, the source and the key kept", s)
	}
}

func TestDeleteMarksTheActivity(t *testing.T) {
	f := setupRecord(t)
	svc := f.service(challengeOf(t, "c1"))
	rec := f.recorded(svc)

	if err := svc.Delete(t.Context(), f.user, rec.ID); err != nil {
		t.Fatal(err)
	}
	if s := f.stored(rec.ID); s.deletedAt == nil || !s.deletedAt.Equal(recordNow) {
		t.Fatalf("deleted_at %v, want the clock's now", s.deletedAt)
	}
	// Its key stays taken: a creation sent again records nothing.
	key := "first-key"
	_, err := svc.Record(t.Context(), f.user, &key, run(toronto(t, 2026, 6, 10, 7)))
	wantCode(t, err, apperr.CodeActivityNotFound)
	if f.count() != 1 {
		t.Fatalf("%d rows, want 1", f.count())
	}

	// Deleted: gone for every change.
	wantCode(t, svc.Delete(t.Context(), f.user, rec.ID), apperr.CodeActivityNotFound)
	_, err = svc.Update(t.Context(), f.user, rec.ID, run(toronto(t, 2026, 6, 10, 9)))
	wantCode(t, err, apperr.CodeActivityNotFound)
}

func TestChangeActivityOfAnotherUser(t *testing.T) {
	f := setupRecord(t)
	svc := f.service(challengeOf(t, "c1"))
	rec := f.recorded(svc)
	var other string
	if err := f.pool.QueryRow(t.Context(), "INSERT INTO users (auth_subject, pseudo) VALUES ('email|other', 'other') RETURNING id").Scan(&other); err != nil {
		t.Fatal(err)
	}

	_, err := svc.Update(t.Context(), other, rec.ID, run(toronto(t, 2026, 6, 10, 9)))
	wantCode(t, err, apperr.CodeActivityNotFound)
	wantCode(t, svc.Delete(t.Context(), other, rec.ID), apperr.CodeActivityNotFound)
	if s := f.stored(rec.ID); !s.startedAt.Equal(rec.StartedAt) || s.deletedAt != nil {
		t.Fatalf("stored %+v, want it unchanged", s)
	}
}

func TestChangeActivityWeekLocked(t *testing.T) {
	f := setupRecord(t)
	svc := f.service(challengeOf(t, "c1"))
	rec := f.recorded(svc)

	// Into week 1, ended: refused in the transaction, nothing written.
	_, err := svc.Update(t.Context(), f.user, rec.ID, run(toronto(t, 2026, 6, 3, 7)))
	wantCode(t, err, apperr.CodeWeekLocked)
	if s := f.stored(rec.ID); !s.startedAt.Equal(rec.StartedAt) {
		t.Fatalf("started_at %s, want it unchanged", s.startedAt)
	}

	// Week 2 ends on Monday 2026-06-15 and locks at 7 am that day: from then
	// on, nothing changes.
	at := func(now time.Time) *Service {
		return NewService(NewRepository(f.gdb), fakeProfiles{complete: true}, catalogue, staticParticipations{challengeOf(t, "c1")}, nil, &recordedResults{}, clock.NewFake(now))
	}
	locked := at(toronto(t, 2026, 6, 15, 7))
	_, err = locked.Update(t.Context(), f.user, rec.ID, run(toronto(t, 2026, 6, 10, 9)))
	wantCode(t, err, apperr.CodeWeekLocked)
	wantCode(t, locked.Delete(t.Context(), f.user, rec.ID), apperr.CodeWeekLocked)
	if s := f.stored(rec.ID); s.deletedAt != nil || !s.startedAt.Equal(rec.StartedAt) {
		t.Fatalf("stored %+v, want it unchanged", s)
	}

	// Until 7 am, after the end of the week, it can still be changed (into a
	// run across the end of the week) and deleted.
	open := at(toronto(t, 2026, 6, 15, 7).Add(-time.Minute))
	across := toronto(t, 2026, 6, 15, 0).Add(-15 * time.Minute)
	if _, err := open.Update(t.Context(), f.user, rec.ID, run(across)); err != nil {
		t.Fatalf("update before 7 am: %v", err)
	}
	if s := f.stored(rec.ID); !s.startedAt.Equal(across) {
		t.Fatalf("started_at %s, want %s", s.startedAt, across)
	}
	if err := open.Delete(t.Context(), f.user, rec.ID); err != nil {
		t.Fatalf("delete before 7 am: %v", err)
	}
	if s := f.stored(rec.ID); s.deletedAt == nil {
		t.Fatalf("stored %+v, want it deleted", s)
	}
}

func TestChangeActivityAccountDeleted(t *testing.T) {
	f := setupRecord(t)
	svc := f.service()
	rec := f.recorded(svc)
	if _, err := f.pool.Exec(t.Context(), "UPDATE users SET anonymized_at = now() WHERE id = $1", f.user); err != nil {
		t.Fatal(err)
	}
	_, err := svc.Update(t.Context(), f.user, rec.ID, run(toronto(t, 2026, 6, 10, 9)))
	wantCode(t, err, apperr.CodeAccountDeleted)
	wantCode(t, svc.Delete(t.Context(), f.user, rec.ID), apperr.CodeAccountDeleted)
}

// TestChangeSportInLockedCrossFitWeek checks that in a locked week of a
// CrossFit challenge, a run does not become a CrossFit session, nor a session
// another sport (SC-API-463), while the run itself stays free there.
func TestChangeSportInLockedCrossFitWeek(t *testing.T) {
	f := setupRecord(t)
	crossFit := challengeOf(t, "c1")
	crossFit.ReferenceSport = "crossfit"
	at := func(now time.Time) *Service {
		return NewService(NewRepository(f.gdb), fakeProfiles{complete: true}, catalogue, staticParticipations{crossFit}, nil, &recordedResults{}, clock.NewFake(now))
	}
	// Week 1 locks on Monday 2026-06-08 at 7 am.
	inWeek1, open, locked := toronto(t, 2026, 6, 3, 7), at(toronto(t, 2026, 6, 8, 6)), at(toronto(t, 2026, 6, 8, 7))
	session := Draft{SportCode: "crossfit", StartedAt: inWeek1, DurationSeconds: 3600}

	ran, err := locked.Record(t.Context(), f.user, nil, run(inWeek1))
	if err != nil || len(ran.Contributions) != 0 || ran.Locked {
		t.Fatalf("Record(run) = %+v, %v; want it counting nowhere, not locked", ran, err)
	}
	_, err = locked.Update(t.Context(), f.user, ran.ID, session)
	wantCode(t, err, apperr.CodeWeekLocked)
	if s := f.stored(ran.ID); s.sportCode != "run" {
		t.Fatalf("sport %s, want the run unchanged", s.sportCode)
	}
	if _, err := locked.Update(t.Context(), f.user, ran.ID, run(inWeek1.Add(time.Hour))); err != nil {
		t.Fatalf("update of the run: %v", err)
	}
	if err := locked.Delete(t.Context(), f.user, ran.ID); err != nil {
		t.Fatalf("delete of the run: %v", err)
	}

	trained, err := open.Record(t.Context(), f.user, nil, Draft{SportCode: "crossfit", StartedAt: toronto(t, 2026, 6, 4, 7), DurationSeconds: 3600})
	if err != nil || len(trained.Contributions) != 1 {
		t.Fatalf("Record(session) = %+v, %v; want it counting in c1", trained, err)
	}
	_, err = locked.Update(t.Context(), f.user, trained.ID, run(toronto(t, 2026, 6, 4, 7)))
	wantCode(t, err, apperr.CodeWeekLocked)
	if s := f.stored(trained.ID); s.sportCode != "crossfit" {
		t.Fatalf("sport %s, want the session unchanged", s.sportCode)
	}
}
