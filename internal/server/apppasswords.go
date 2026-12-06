package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/vestigiumincaligne/polka/internal/auth"
)

func appPasswordJSON(ap auth.AppPassword) map[string]any {
	return map[string]any{
		"id":         ap.ID,
		"label":      ap.Label,
		"createdAt":  ap.CreatedAt,
		"lastUsedAt": ap.LastUsedAt,
	}
}

func (s *Server) handleAppPasswordsList(w http.ResponseWriter, r *http.Request) {
	u := s.currentUser(r)
	if u == nil {
		http.Error(w, "authentication required", http.StatusUnauthorized)
		return
	}
	list, err := s.users.ListAppPasswords(r.Context(), u.ID)
	if err != nil {
		s.apiError(w, err)
		return
	}
	out := make([]map[string]any, 0, len(list))
	for _, ap := range list {
		out = append(out, appPasswordJSON(ap))
	}
	writeJSON(w, map[string]any{"passwords": out})
}

func (s *Server) handleAppPasswordCreate(w http.ResponseWriter, r *http.Request) {
	u := s.currentUser(r)
	if u == nil {
		http.Error(w, "authentication required", http.StatusUnauthorized)
		return
	}
	var req struct {
		Label string `json:"label"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	ap, secret, err := s.users.CreateAppPassword(r.Context(), u.ID, req.Label)
	if err != nil {
		s.apiError(w, err)
		return
	}
	writeJSON(w, map[string]any{
		"password": appPasswordJSON(*ap),
		"secret":   secret,
	})
}

func (s *Server) handleAppPasswordDelete(w http.ResponseWriter, r *http.Request) {
	u := s.currentUser(r)
	if u == nil {
		http.Error(w, "authentication required", http.StatusUnauthorized)
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}
	if err := s.users.DeleteAppPassword(r.Context(), u.ID, id); err != nil {
		if errors.Is(err, auth.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		s.apiError(w, err)
		return
	}
	s.basic.invalidateUser(u.ID)
	writeJSON(w, map[string]any{"ok": true})
}
