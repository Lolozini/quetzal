package api

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"

	"github.com/lolozini/quetzal/internal/apierr"
	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/store"
)

const apiKeyPrefix = "qk_"

// hashToken returns the hex SHA-256 of a token (what we store for API keys,
// sessions and password reset links).
//
// SHA-256 and not argon2, deliberately, and scanners flag this: every input is
// 24 or 32 bytes straight from crypto/rand, never a password. A slow KDF earns
// its cost against guessable inputs; against 192 bits of randomness there is
// nothing to guess, and this runs on every authenticated request. Passwords are
// a different matter and go through auth.HashPassword (argon2id).
func hashToken(tok string) string {
	sum := sha256.Sum256([]byte(tok))
	return hex.EncodeToString(sum[:])
}

// sessionHash returns the hash of the caller's session token, matching what is
// stored in the sessions table. It returns "" when the caller authenticated some
// other way (an API key), so that no session is mistaken for theirs and spared.
func sessionHash(r *http.Request) string {
	tok := tokenFromRequest(r)
	if tok == "" || strings.HasPrefix(tok, apiKeyPrefix) {
		return ""
	}
	return hashToken(tok)
}

// callerOf is the account a request comes from, with what it came with, for the
// store to check again as it writes.
func callerOf(r *http.Request) store.Caller {
	c := store.Caller{Session: sessionHash(r)}
	if u := userFrom(r.Context()); u != nil {
		c.UserID = u.ID
	}
	if viaAPIKey(r) {
		c.APIKey = hashToken(tokenFromRequest(r))
	}
	return c
}

func (s *Server) handleListAPIKeys(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r.Context())
	ks, err := s.Store.ListAPIKeysForUser(u.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, ks)
}

func (s *Server) handleCreateAPIKey(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r.Context())
	var req struct {
		Name string `json:"name"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeCode(w, http.StatusBadRequest, "invalid_body", "invalid body")
		return
	}
	name, err := cleanServerName(req.Name)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	raw := make([]byte, 24)
	if _, err := rand.Read(raw); err != nil {
		writeError(w, http.StatusInternalServerError, "rng failed")
		return
	}
	token := apiKeyPrefix + hex.EncodeToString(raw)
	key := &models.APIKey{
		UserID: u.ID,
		Name:   name,
		Prefix: token[:len(apiKeyPrefix)+8],
		Hash:   hashToken(token),
	}
	if err := s.Store.CreateAPIKeyFrom(callerOf(r), key); err != nil {
		if errors.Is(err, store.ErrTooManyAPIKeys) {
			writeErr(w, http.StatusConflict, apierr.Newf("api_key_limit_reached", apierr.Params{"max": models.MaxAPIKeysPerUser},
				"this account already has %d API keys, the most it can hold; delete one first", models.MaxAPIKeysPerUser))
			return
		}
		writeRefusal(w, err)
		return
	}
	s.audit(r, 0, "apikey.create", key.Name)
	// The plaintext token is returned exactly once.
	writeJSON(w, http.StatusCreated, map[string]any{"key": key, "token": token})
}

func (s *Server) handleDeleteAPIKey(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r.Context())
	kid, ok := pathID(r, "kid")
	if !ok {
		writeCode(w, http.StatusBadRequest, "invalid_id", "invalid key id")
		return
	}
	key, err := s.Store.GetAPIKey(kid)
	if err != nil || key.UserID != u.ID {
		writeCode(w, http.StatusNotFound, "key_not_found", "key not found")
		return
	}
	if err := s.Store.DeleteAPIKey(key.ID); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r, 0, "apikey.delete", key.Name)
	w.WriteHeader(http.StatusNoContent)
}
