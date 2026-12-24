package store

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/lolozini/quetzal/internal/models"
)

// A name is one account's, case aside, whichever way the account is made.
func TestANameIsOneAccounts(t *testing.T) {
	s := newTestStore(t)
	invited := func(name string) error {
		inv := &models.ServerInvite{ServerID: 1, Email: name + "@example.com", TokenHash: name, Permissions: []string{"view"}, ExpiresAt: time.Now().Add(time.Hour)}
		if err := s.SetServerInvite(inv); err != nil {
			t.Fatal(err)
		}
		err := s.RegisterFromInvite(inv, &models.User{Username: name, PasswordHash: "x"})
		if _, gone := s.GetServerInvite(1, inv.ID); err != nil && gone != nil {
			t.Errorf("the invitation was used up without an account: %v", gone)
		}
		return err
	}
	if err := s.CreateUser(&models.User{Username: "Alice", PasswordHash: "x"}); err != nil {
		t.Fatal(err)
	}
	if err := invited("alice"); !errors.Is(err, ErrDuplicate) {
		t.Errorf("an invitation taken as alice next to Alice: %v, want ErrDuplicate", err)
	}
	if err := invited("carol"); err != nil {
		t.Errorf("an invitation taken under a free name: %v", err)
	}

	// Asked for at once, in two ways of writing it.
	for round := range 10 {
		var wg sync.WaitGroup
		errs := make([]error, 2)
		for i, name := range []string{"bob%d", "BOB%d"} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				errs[i] = s.CreateUser(&models.User{Username: fmt.Sprintf(name, round), PasswordHash: "x"})
			}()
		}
		wg.Wait()
		if (errs[0] == nil) == (errs[1] == nil) {
			t.Errorf("both answered alike: %v, %v", errs[0], errs[1])
		}
	}
}
