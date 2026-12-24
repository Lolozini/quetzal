package store

import (
	"errors"
	"testing"

	"github.com/lolozini/quetzal/internal/models"
)

// What writes over a suspended server's data is refused on the row itself,
// unless an administrator asks for it.
func TestASuspendedServersDataIsLeftAlone(t *testing.T) {
	st := newTestStore(t)
	for i, c := range []struct {
		name string
		do   func(id uint, even bool) error
	}{
		{"reinstall", func(id uint, even bool) error {
			return st.ReinstallServer(id, ServerReinstall{Install: true, Wipe: true, EvenSuspended: even})
		}},
		{"restore", func(id uint, even bool) error {
			return st.CreateRestore(&models.Backup{ServerID: id, Direction: models.DirRestore, Phase: models.BackupPending, EvenSuspended: even})
		}},
		{"import", func(id uint, even bool) error {
			return st.CreateDatabaseImport(&models.Backup{ServerID: id, Direction: models.DirDatabaseImport, Phase: models.BackupPending, EvenSuspended: even})
		}},
	} {
		slug := "s" + string(rune('a'+i))
		srv := &models.Server{Slug: slug, Namespace: slug, DesiredState: models.StateSuspended}
		if err := st.CreateServer(srv); err != nil {
			t.Fatal(err)
		}
		if err := c.do(srv.ID, false); !errors.Is(err, ErrServerSuspended) {
			t.Errorf("%s: %v, want ErrServerSuspended", c.name, err)
		}
		if got, _ := st.GetServer(srv.ID); got.InstallWipe {
			t.Errorf("%s: a wipe is armed", c.name)
		}
		if err := c.do(srv.ID, true); err != nil {
			t.Errorf("%s by an administrator: %v", c.name, err)
		}
	}
}
