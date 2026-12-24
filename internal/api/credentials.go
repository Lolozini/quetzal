package api

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/lolozini/quetzal/internal/auth"
	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/store"
)

// Share one account budget across sessions, API keys, and sensitive operations.
func (s *Server) allowSensitiveAuth(w http.ResponseWriter, u *models.User) bool {
	key := strconv.FormatUint(uint64(u.ID), 10)
	if !s.SensitiveAuthLimiter.Allow(key) {
		tooManyRequests(w, s.SensitiveAuthLimiter.RetryAfter(key))
		return false
	}
	return true
}

// writeRefusal answers what a change made under store.AsCaller came back with: a
// refusal of the handler's own, or the store's.
func writeRefusal(w http.ResponseWriter, err error) {
	var refused *httpErr
	switch {
	case errors.As(err, &refused):
		writeErr(w, refused.code, refused.err)
	case errors.Is(err, store.ErrCredentialsChanged):
		writeCredentialError(w, err)
	default:
		writeError(w, http.StatusInternalServerError, err.Error())
	}
}

func writeCredentialError(w http.ResponseWriter, err error) {
	if errors.Is(err, auth.ErrBusy) {
		tooManyRequests(w, 1)
		return
	}
	if errors.Is(err, store.ErrCredentialsChanged) {
		writeCode(w, http.StatusUnauthorized, "credentials_changed", "credentials changed; authenticate again")
		return
	}
	writeError(w, http.StatusInternalServerError, "credential operation failed")
}
