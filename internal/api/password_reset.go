package api

import (
	"context"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/lolozini/quetzal/internal/auth"
	"github.com/lolozini/quetzal/internal/mailtmpl"
	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/store"
)

const passwordResetTTL = time.Hour

// hashToken (hex SHA-256) is shared with API keys; see apikeys.go.

// publicURL returns the configured external base URL of the panel (empty if
// unset). It is used to build absolute links in email; deliberately not derived
// from request headers so a spoofed Host can't poison reset links.
func (s *Server) publicURL() string {
	v, _ := s.Store.GetSetting(store.SettingPublicURL)
	return strings.TrimSpace(v)
}

// handleForgotPassword starts a self-service password reset. To avoid leaking
// which accounts exist, it always responds 200 regardless of whether the
// identifier matched, and everything that depends on a match (the account
// lookup, the token write, the email) runs in the background so the response
// time doesn't reveal a hit. Requires SMTP + public URL configured.
func (s *Server) handleForgotPassword(w http.ResponseWriter, r *http.Request) {
	ip := s.authAddress(r)
	if !s.AuthIPLimiter.Allow(ip) {
		tooManyRequests(w, s.AuthIPLimiter.RetryAfter(ip))
		return
	}
	var req struct {
		Identifier string `json:"identifier"` // username or email
	}
	if err := decodeJSON(r, &req); err != nil {
		writeCode(w, http.StatusBadRequest, "invalid_body", "invalid body")
		return
	}
	// Uniform response no matter what happens past here.
	defer writeJSON(w, http.StatusOK, map[string]bool{"ok": true})

	id := strings.TrimSpace(req.Identifier)
	if id == "" {
		return
	}
	// Past this point the work differs between a hit and a miss (a committed
	// write transaction on a hit), so none of it may delay the reply.
	go s.startPasswordReset(id)
}

// startPasswordReset resolves the identifier and, when it names an account
// with an email address and mail is configured, stores a fresh reset token and
// mails the link. It runs in the background; see handleForgotPassword.
func (s *Server) startPasswordReset(id string) {
	u := s.lookupResetUser(id)
	if u == nil || strings.TrimSpace(u.Email) == "" {
		return
	}
	// So many mails an hour to one account, whichever way it was named. Counted
	// by account and not by what was typed: that may read as the name of one
	// without naming it, and used up what its owner had for no mail at all.
	if !s.ForgotLimiter.Allow(strconv.FormatUint(uint64(u.ID), 10)) {
		log.Printf("password reset for %q: no other mail this hour", u.Username)
		return
	}
	cfg, _ := s.Store.GetSMTPConfig()
	base := s.publicURL()
	if len(cfg) == 0 || base == "" {
		log.Printf("password reset for %q requested but SMTP/public_url is not configured", u.Username)
		return
	}
	token, err := auth.NewToken()
	if err != nil {
		log.Printf("password reset: token: %v", err)
		return
	}
	// One active token at a time.
	if err := s.Store.CreatePasswordReset(&models.PasswordReset{
		UserID:    u.ID,
		TokenHash: hashToken(token),
		ExpiresAt: time.Now().Add(passwordResetTTL),
	}, u); err != nil {
		log.Printf("password reset: store: %v", err)
		return
	}
	// The token rides in the URL *fragment*, not the query: fragments are never
	// sent to the server, so the token can't land in apiserver or upstream proxy
	// access logs. The SPA reads it client-side and POSTs it in the request body.
	link := strings.TrimRight(base, "/") + "/#reset=" + token
	s.sendResetEmail(cfg, u, link)
}

// lookupResetUser resolves a reset identifier as a username first, then email.
func (s *Server) lookupResetUser(id string) *models.User {
	if u, err := s.Store.GetUserByUsername(id); err == nil {
		return u
	}
	if u, err := s.Store.GetUserByEmail(id); err == nil {
		return u
	}
	return nil
}

func (s *Server) sendResetEmail(cfg map[string]string, u *models.User, link string) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	m, err := mailtmpl.PasswordReset(u.Lang, u.Username, link, passwordResetTTL, s.publicURL())
	if err != nil {
		log.Printf("password reset: render: %v", err)
		return
	}
	if err := s.Mailer(ctx, cfg, []string{u.Email}, m); err != nil {
		log.Printf("password reset: send to user %d: %v", u.ID, err)
	}
}

// handleResetPassword completes a reset: it validates the token, sets the new
// password, then invalidates the token and all the user's sessions so a stolen
// session can't ride along after the password changes.
func (s *Server) handleResetPassword(w http.ResponseWriter, r *http.Request) {
	ip := s.authAddress(r)
	if !s.AuthIPLimiter.Allow(ip) {
		tooManyRequests(w, s.AuthIPLimiter.RetryAfter(ip))
		return
	}
	var req struct {
		Token    string `json:"token"`
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeCode(w, http.StatusBadRequest, "invalid_body", "invalid body")
		return
	}
	if strings.TrimSpace(req.Token) == "" {
		writeCode(w, http.StatusBadRequest, "reset_token_invalid", "invalid or expired reset token")
		return
	}
	if len(req.Password) < 8 {
		writeCode(w, http.StatusBadRequest, "password_too_short", "password must be >=8 chars")
		return
	}
	pr, err := s.Store.GetPasswordResetByHash(hashToken(strings.TrimSpace(req.Token)))
	if err != nil || time.Now().After(pr.ExpiresAt) {
		writeCode(w, http.StatusBadRequest, "reset_token_invalid", "invalid or expired reset token")
		return
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		writeCredentialError(w, err)
		return
	}
	if err := s.Store.ResetPassword(pr, hash); err != nil {
		if err == store.ErrNotFound {
			writeCode(w, http.StatusBadRequest, "reset_token_invalid", "invalid or expired reset token")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// There is no session here: the link stood for the account, so the entry
	// goes under it.
	if u, err := s.Store.GetUser(pr.UserID); err == nil {
		s.audit(r.WithContext(context.WithValue(r.Context(), userCtxKey, u)), 0, "user.password-reset", u.Username)
	}
	w.WriteHeader(http.StatusNoContent)
}
