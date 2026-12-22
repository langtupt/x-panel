package httpapi

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"xpanel/apps/api/internal/accounts"
	"xpanel/apps/api/internal/audit"
)

// GET /api/guard (admin) -> settings, agent status, incidents, actions
func (s *Server) handleGuard(w http.ResponseWriter, r *http.Request) {
	out, err := s.accounts.Guard(r.Context(), currentUser(r))
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// PUT /api/guard (admin)
func (s *Server) handleSaveGuard(w http.ResponseWriter, r *http.Request) {
	var in accounts.GuardSettingsInput
	if !decode(w, r, &in) {
		return
	}
	out, err := s.accounts.SaveGuard(r.Context(), currentUser(r), clientIP(r), in)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.audit.Record(r.Context(), audit.Entry{ActorID: &currentUser(r).ID, Action: "guard.settings", IP: clientIP(r),
		Meta: map[string]any{"enabled": in.Enabled, "mode": in.Mode, "ai": in.AIEnabled, "provider": in.Provider, "trusted": len(in.Trusted)}})
	writeJSON(w, http.StatusOK, out)
}

// POST /api/guard/switch {off} (admin): emergency stop
func (s *Server) handleGuardSwitch(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Off bool `json:"off"`
	}
	if !decode(w, r, &in) {
		return
	}
	if err := s.accounts.GuardSwitch(r.Context(), currentUser(r), in.Off); err != nil {
		s.fail(w, err)
		return
	}
	s.audit.Record(r.Context(), audit.Entry{ActorID: &currentUser(r).ID, Action: "guard.switch", IP: clientIP(r), Meta: map[string]any{"off": in.Off}})
	w.WriteHeader(http.StatusNoContent)
}

// POST /api/guard/test-ai (admin)
func (s *Server) handleGuardTestAI(w http.ResponseWriter, r *http.Request) {
	out, err := s.accounts.TestGuardAI(r.Context(), currentUser(r))
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"answer": out})
}

// GET /api/guard/incidents/{id} (admin)
func (s *Server) handleGuardIncident(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	out, err := s.accounts.GuardIncident(r.Context(), currentUser(r), id)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// POST /api/guard/incidents/{id}/{investigate|close|false_positive|accept} (admin)
func (s *Server) handleGuardIncidentAction(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	action := chi.URLParam(r, "action")
	out, err := s.accounts.GuardIncidentAction(r.Context(), currentUser(r), id, action)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.audit.Record(r.Context(), audit.Entry{ActorID: &currentUser(r).ID, Action: "guard.incident", TargetType: "guard_incident", TargetID: &id, IP: clientIP(r),
		Meta: map[string]any{"action": action}})
	writeJSON(w, http.StatusOK, out)
}

// POST /api/guard/actions/{id}/{approve|reject|undo} (admin)
func (s *Server) handleGuardAction(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	action := chi.URLParam(r, "action")
	out, err := s.accounts.GuardAction(r.Context(), currentUser(r), id, action)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.audit.Record(r.Context(), audit.Entry{ActorID: &currentUser(r).ID, Action: "guard.action", TargetType: "guard_action", TargetID: &id, IP: clientIP(r),
		Meta: map[string]any{"action": action, "kind": out.Kind}})
	writeJSON(w, http.StatusOK, out)
}
