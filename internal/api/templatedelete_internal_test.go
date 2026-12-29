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

// A template is deleted once it is known that no server uses it.
func TestATemplateIsKeptWhileItsServersCannotBeCounted(t *testing.T) {
	h, c := newUploadHarness(t)
	if err := h.st.DB().Model(&models.User{}).Where("username = ?", "alice").Update("is_admin", true).Error; err != nil {
		t.Fatal(err)
	}
	var silent atomic.Bool
	if err := h.st.DB().Callback().Query().Before("gorm:query").Register("test:servers", func(tx *gorm.DB) {
		if silent.Load() && strings.Contains(fmt.Sprint(tx.Statement.Clauses["WHERE"].Expression), "template_id") {
			_ = tx.AddError(errors.New("connection refused"))
		}
	}); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		silent bool
		status int
	}{{true, http.StatusInternalServerError}, {false, http.StatusConflict}} {
		silent.Store(step.silent)
		if code, out := send(t, c, http.MethodDelete, h.ts.URL+"/api/templates/minecraft-paper", nil, ""); code != step.status {
			t.Errorf("silent %v: delete = %d %v, want %d", step.silent, code, out, step.status)
		}
		if _, err := h.st.GetTemplateBySlug("minecraft-paper"); err != nil {
			t.Fatalf("silent %v: the template is gone: %v", step.silent, err)
		}
	}
}
