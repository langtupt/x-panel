package httpapi

import (
	"net/http"

	"xpanel/apps/api/internal/accounts"
	"xpanel/apps/api/internal/audit"
)

// GET /api/tunnel
func (s *Server) handleTunnel(w http.ResponseWriter, r *http.Request) {
	out, err := s.accounts.Tunnel(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) tunnelStarted(w http.ResponseWriter, r *http.Request, action string, out *accounts.TunnelStart, err error) {
	if err != nil {
		s.fail(w, err)
		return
	}
	if out.Task == nil { // the administrator has to choose an account first
		writeJSON(w, http.StatusOK, out)
		return
	}
	s.audit.Record(r.Context(), audit.Entry{ActorID: &currentUser(r).ID, Action: action, TargetType: "task", TargetID: &out.Task.ID, IP: clientIP(r)})
	writeJSON(w, http.StatusAccepted, out)
}

// POST /api/tunnel {token, account_id}: turn on; {} repairs and updates
func (s *Server) handleTunnelUp(w http.ResponseWriter, r *http.Request) {
	var in accounts.TunnelInput
	if !decode(w, r, &in) {
		return
	}
	out, err := s.accounts.StartTunnel(r.Context(), currentUser(r), in)
	s.tunnelStarted(w, r, "tunnel.on", out, err)
}

// DELETE /api/tunnel
func (s *Server) handleTunnelDown(w http.ResponseWriter, r *http.Request) {
	out, err := s.accounts.StopTunnel(r.Context(), currentUser(r))
	s.tunnelStarted(w, r, "tunnel.off", out, err)
}

// POST /api/tunnel/hosts {hosts, panel, replace} -> {conflicts}; nothing was
// changed when there are any
func (s *Server) handleTunnelPublish(w http.ResponseWriter, r *http.Request) {
	var in accounts.TunnelPublish
	if !decode(w, r, &in) {
		return
	}
	conflicts, err := s.accounts.PublishTunnel(r.Context(), in)
	if err != nil {
		s.fail(w, err)
		return
	}
	if len(conflicts) == 0 {
		s.audit.Record(r.Context(), audit.Entry{ActorID: &currentUser(r).ID, Action: "tunnel.publish", IP: clientIP(r),
			Meta: map[string]any{"hosts": in.Hosts, "panel": in.Panel, "replace": in.Replace}})
	}
	writeJSON(w, http.StatusOK, map[string]any{"conflicts": conflicts})
}

// POST /api/tunnel/hosts/remove {hosts}
func (s *Server) handleTunnelUnpublish(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Hosts []string `json:"hosts"`
	}
	if !decode(w, r, &in) {
		return
	}
	if err := s.accounts.UnpublishTunnel(r.Context(), in.Hosts); err != nil {
		s.fail(w, err)
		return
	}
	s.audit.Record(r.Context(), audit.Entry{ActorID: &currentUser(r).ID, Action: "tunnel.unpublish", IP: clientIP(r),
		Meta: map[string]any{"hosts": in.Hosts}})
	w.WriteHeader(http.StatusNoContent)
}
