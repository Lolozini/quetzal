package dbprovision

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/lolozini/quetzal/internal/models"
)

type fakeCleanups struct {
	left map[uint]models.DatabaseCleanup
}

func (f *fakeCleanups) DueDatabaseCleanups(now time.Time) ([]models.DatabaseCleanup, error) {
	var due []models.DatabaseCleanup
	for id := uint(1); id <= 9; id++ {
		if d, ok := f.left[id]; ok && !d.NextAttempt.After(now) {
			due = append(due, d)
		}
	}
	return due, nil
}
func (f *fakeCleanups) GetDatabaseHost(id uint) (*models.DatabaseHost, error) {
	return &models.DatabaseHost{ID: id, Host: map[uint]string{1: "mute", 2: "up"}[id], Port: 3306}, nil
}
func (f *fakeCleanups) DatabaseHostAdminPassword(*models.DatabaseHost) (string, error) {
	return "pw", nil
}
func (f *fakeCleanups) FinishDatabaseCleanup(id uint) error { delete(f.left, id); return nil }
func (f *fakeCleanups) PostponeDatabaseCleanup(id uint, next time.Time, msg string) error {
	d := f.left[id]
	d.Attempts++
	d.NextAttempt, d.LastError = next, msg
	f.left[id] = d
	return nil
}

// A database whose host did not answer when its server was deleted stayed
// there for good, with its account: nothing remembered it.
func TestADatabaseIsDroppedOnceItsHostAnswers(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	f := &fakeCleanups{left: map[uint]models.DatabaseCleanup{
		1: {ID: 1, HostID: 1, DatabaseName: "a"},
		2: {ID: 2, HostID: 1, DatabaseName: "b"},
		3: {ID: 3, HostID: 2, DatabaseName: "c"},
	}}
	mute := true
	var asked []string
	c := &Cleaner{Store: f, Now: func() time.Time { return now }, Timeout: time.Second,
		Deprovision: func(_ context.Context, conn Conn, db, _, _ string) error {
			asked = append(asked, db)
			if conn.Host == "mute" && mute {
				return errors.New("i/o timeout")
			}
			return nil
		}}
	c.Tick(context.Background())
	if len(asked) != 2 || asked[0] != "a" || asked[1] != "c" {
		t.Errorf("asked for %v, want a (its host fails, so not b) and c", asked)
	}
	if _, ok := f.left[3]; ok {
		t.Error("the dropped database is still queued")
	}
	if d := f.left[1]; d.Attempts != 1 || !d.NextAttempt.Equal(now.Add(time.Minute)) || d.LastError == "" {
		t.Errorf("the failed one = %+v, want it postponed by a minute", d)
	}
	mute = false
	now = now.Add(time.Minute)
	c.Tick(context.Background())
	if len(f.left) != 0 {
		t.Errorf("still queued once the host answers: %v", f.left)
	}
}

func TestAnInterruptedDropIsNotTheHostsFault(t *testing.T) {
	f := &fakeCleanups{left: map[uint]models.DatabaseCleanup{1: {ID: 1, HostID: 1}}}
	ctx, cancel := context.WithCancel(context.Background())
	c := NewCleaner(f)
	c.Deprovision = func(context.Context, Conn, string, string, string) error { cancel(); return context.Canceled }
	c.Tick(ctx)
	if d, ok := f.left[1]; !ok || d.Attempts != 0 {
		t.Errorf("after a shutdown: %+v (kept=%v), want it untouched", d, ok)
	}
}

func TestRetriesSpreadOutToAnHour(t *testing.T) {
	for attempts, want := range map[int]time.Duration{0: time.Minute, 1: 2 * time.Minute, 5: 32 * time.Minute, 6: time.Hour, 500: time.Hour} {
		if got := retryAfter(attempts); got != want {
			t.Errorf("after %d failures: %s, want %s", attempts, got, want)
		}
	}
}
