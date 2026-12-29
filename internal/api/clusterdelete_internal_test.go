package api

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"gorm.io/gorm"

	"github.com/lolozini/quetzal/internal/models"
)

// A cluster is deleted once the transfers under way are known not to need it.
func TestAClusterIsKeptWhileItsTransfersCannotBeRead(t *testing.T) {
	h, c := newUploadHarness(t)
	if err := h.st.DB().Model(&models.User{}).Where("username = ?", "alice").Update("is_admin", true).Error; err != nil {
		t.Fatal(err)
	}
	edge := &models.Cluster{Slug: "edge", Name: "edge"}
	if err := h.st.DB().Create(edge).Error; err != nil {
		t.Fatal(err)
	}
	var silent atomic.Bool
	if err := h.st.DB().Callback().Query().Before("gorm:query").Register("test:transfers", func(tx *gorm.DB) {
		if silent.Load() && strings.Contains(fmt.Sprint(tx.Statement.Clauses["WHERE"].Expression), "transfer IS NOT NULL") {
			_ = tx.AddError(errors.New("connection refused"))
		}
	}); err != nil {
		t.Fatal(err)
	}
	url := fmt.Sprintf("%s/api/clusters/%d", h.ts.URL, edge.ID)
	silent.Store(true)
	if code, out := send(t, c, http.MethodDelete, url, nil, ""); code != http.StatusInternalServerError {
		t.Errorf("delete while the transfers cannot be read = %d %v, want 500", code, out)
	}
	if _, err := h.st.GetCluster(edge.ID); err != nil {
		t.Fatalf("the cluster is gone: %v", err)
	}
	silent.Store(false)
	if code, out := send(t, c, http.MethodDelete, url, nil, ""); code != http.StatusNoContent {
		t.Errorf("delete once they can = %d %v, want 204", code, out)
	}
}
