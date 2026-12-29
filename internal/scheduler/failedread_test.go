package scheduler

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/lolozini/quetzal/internal/models"
)

// One read of the database that fails does not end a chain that waits for its
// backup: the server it stopped is started again.
func TestAChainOutlivesAFailedRead(t *testing.T) {
	for _, table := range []string{"backups", "schedules"} {
		t.Run(table, func(t *testing.T) {
			st := testStore(t)
			srv := &models.Server{Slug: "s", Namespace: "ns", DesiredState: models.StateRunning}
			_ = st.CreateServer(srv)
			past := time.Now().Add(-time.Minute)
			sc := &models.Schedule{ServerID: srv.ID, Name: "cold", Cron: "0 4 1 1 *", Enabled: true, NextRun: &past,
				Tasks: []models.ScheduleTask{{Action: models.SchedStop}, {Action: models.SchedBackup}, {Action: models.SchedStart}}}
			_ = st.CreateSchedule(sc)
			m := &mockExec{st: st, pending: true}
			s := New(st, m)
			fail, polls := false, 0
			if err := st.DB().Callback().Query().Before("gorm:query").Register("test:read", func(tx *gorm.DB) {
				if fail && tx.Statement.Table == table {
					fail = false
					_ = tx.AddError(errors.New("terminating connection due to administrator command"))
				}
			}); err != nil {
				t.Fatal(err)
			}
			s.Sleep = func(context.Context, time.Duration) error {
				switch polls++; polls {
				case 1:
					fail = true
				case 2:
					b, _ := st.GetBackup(m.backups[0])
					b.Phase = models.BackupSucceeded
					_ = st.UpdateBackup(b)
				}
				return nil
			}
			runTick(s, context.Background())
			b, _ := st.GetBackup(m.backups[0])
			b.Phase = models.BackupSucceeded
			_ = st.UpdateBackup(b)
			for range 3 {
				runTick(s, context.Background())
			}
			got, _ := st.GetSchedule(sc.ID)
			if seq := strings.Join(m.sequence(), ","); seq != "stop,backup,start" {
				t.Fatalf("the chain did %s and ended with %q: the server stays stopped", seq, got.LastStatus)
			}
		})
	}
}

// Nor does one that fails as the chain comes back from a long delay.
func TestAChainComesBackThroughAFailedRead(t *testing.T) {
	st := testStore(t)
	srv := &models.Server{Slug: "s", Namespace: "ns", DesiredState: models.StateRunning}
	_ = st.CreateServer(srv)
	now := time.Now()
	past := now.Add(-time.Minute)
	sc := &models.Schedule{ServerID: srv.ID, Name: "pause", Cron: "0 4 1 1 *", Enabled: true, NextRun: &past,
		Tasks: []models.ScheduleTask{{Action: models.SchedStop}, {Action: models.SchedStart, TimeOffset: 600}}}
	_ = st.CreateSchedule(sc)
	m := &mockExec{st: st}
	s := New(st, m)
	s.Now = func() time.Time { return now }
	s.Sleep = func(context.Context, time.Duration) error { return nil }
	fail := false
	if err := st.DB().Callback().Query().Before("gorm:query").Register("test:read", func(tx *gorm.DB) {
		if fail && tx.Statement.Table == "servers" {
			fail = false
			_ = tx.AddError(errors.New("terminating connection due to administrator command"))
		}
	}); err != nil {
		t.Fatal(err)
	}
	runTick(s, context.Background())
	now = now.Add(11 * time.Minute)
	fail = true
	for range 3 {
		runTick(s, context.Background())
		now = now.Add(time.Minute)
	}
	got, _ := st.GetSchedule(sc.ID)
	if seq := strings.Join(m.sequence(), ","); fail || seq != "stop,start" {
		t.Fatalf("the chain did %s and ended with %q: the server stays stopped", seq, got.LastStatus)
	}
}
