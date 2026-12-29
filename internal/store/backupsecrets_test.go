package store

import (
	"errors"
	"testing"

	"gorm.io/gorm"

	"github.com/lolozini/quetzal/internal/models"
)

// Saving the backup settings without their secrets keeps them, or fails.
func TestBackupSecretsOutliveAFailedRead(t *testing.T) {
	st := newTestStore(t)
	if err := st.SaveBackupConfig(&models.BackupConfig{Endpoint: "e", Bucket: "b", KeepLast: 3}, "ak", "sk", "pw"); err != nil {
		t.Fatal(err)
	}
	fail := true
	if err := st.DB().Callback().Query().Before("gorm:query").Register("test:config", func(tx *gorm.DB) {
		if fail && tx.Statement.Table == "backup_configs" {
			fail = false
			_ = tx.AddError(errors.New("connection reset"))
		}
	}); err != nil {
		t.Fatal(err)
	}
	err := st.SaveBackupConfig(&models.BackupConfig{Endpoint: "e", Bucket: "b", Region: "r", KeepLast: 3}, "", "", "")
	cfg, gerr := st.GetBackupConfig()
	if gerr != nil {
		t.Fatal(gerr)
	}
	if cfg.RepoPasswordEnc == "" || cfg.AccessKeyEnc == "" {
		t.Fatalf("save answered %v and the stored keys and repository password are gone", err)
	}
}
