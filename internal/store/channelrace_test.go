package store

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/lolozini/quetzal/internal/models"
)

// The limit on global channels holds when several are made at once: they have
// no server whose row would put the requests one behind the other.
func TestGlobalChannelsAreCountedOneAtATime(t *testing.T) {
	s := newTestStore(t)
	for i := range models.MaxGlobalChannels - 1 {
		c := &models.NotificationChannel{Name: fmt.Sprintf("c%d", i), Type: models.ChannelWebhook}
		if err := s.CreateChannel(c, map[string]string{"url": "https://hooks.example.com/q"}); err != nil {
			t.Fatal(err)
		}
	}
	const together = 12
	// Connections opened beforehand, so that the requests do start together.
	hold := make(chan struct{})
	var warm sync.WaitGroup
	for range together {
		warm.Add(1)
		go func() {
			defer warm.Done()
			_ = s.db.Transaction(func(tx *gorm.DB) error {
				var one int
				tx.Raw("SELECT 1").Scan(&one)
				<-hold
				return nil
			})
		}()
	}
	time.Sleep(300 * time.Millisecond)
	close(hold)
	warm.Wait()

	for round := range 20 {
		start := make(chan struct{})
		var wg sync.WaitGroup
		errs := make([]error, together)
		for i := range together {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				c := &models.NotificationChannel{Name: fmt.Sprintf("late%d", i), Type: models.ChannelWebhook}
				errs[i] = s.CreateChannel(c, map[string]string{"url": "https://hooks.example.com/q"})
			}()
		}
		close(start)
		wg.Wait()
		made := 0
		for _, err := range errs {
			switch {
			case err == nil:
				made++
			case !errors.Is(err, ErrTooManyChannels):
				t.Errorf("create: %v", err)
			}
		}
		var n int64
		if err := s.db.Model(&models.NotificationChannel{}).Where("server_id = 0").Count(&n).Error; err != nil {
			t.Fatal(err)
		}
		if made != 1 || n != models.MaxGlobalChannels {
			t.Fatalf("round %d: %d of %d made at once got in, for %d global channels; want 1 and %d", round, made, together, n, models.MaxGlobalChannels)
		}
		if err := s.db.Where("name LIKE ?", "late%").Delete(&models.NotificationChannel{}).Error; err != nil {
			t.Fatal(err)
		}
	}
}
