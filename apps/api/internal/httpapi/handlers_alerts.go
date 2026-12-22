package httpapi

import (
	"context"
	"net/http"

	"xpanel/apps/api/internal/accounts"
	"xpanel/apps/api/internal/audit"
	"xpanel/apps/api/internal/users"
)

// GET /api/me/alerts -> Telegram and Zalo Bot alert channels (tokens are never returned)
func (s *Server) handleAlertSettings(w http.ResponseWriter, r *http.Request) {
	out, err := s.accounts.AlertSettings(r.Context(), currentUser(r))
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// PUT /api/me/alerts
func (s *Server) handleSaveAlertSettings(w http.ResponseWriter, r *http.Request) {
	if !notImpersonating(w, r) {
		return
	}
	var in accounts.AlertSettingsInput
	if !decode(w, r, &in) {
		return
	}
	out, err := s.accounts.SaveAlertSettings(r.Context(), currentUser(r), in)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.audit.Record(r.Context(), audit.Entry{ActorID: &currentUser(r).ID, Action: "alerts.settings", IP: clientIP(r),
		Meta: map[string]any{"telegram": out.Telegram.Enabled, "zalo": out.Zalo.Enabled, "events": out.Events}})
	writeJSON(w, http.StatusOK, out)
}

// POST /api/me/alerts/test {channel, token?, chat_id}
func (s *Server) handleTestAlert(w http.ResponseWriter, r *http.Request) {
	var in accounts.AlertTestInput
	if !notImpersonating(w, r) || !decode(w, r, &in) {
		return
	}
	if err := s.accounts.TestAlert(r.Context(), currentUser(r), in); err != nil {
		s.fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// POST /api/me/alerts/chats {channel, token?} -> who recently wrote to the bot
func (s *Server) handleAlertChats(w http.ResponseWriter, r *http.Request) {
	var in accounts.AlertTestInput
	if !notImpersonating(w, r) || !decode(w, r, &in) {
		return
	}
	out, err := s.accounts.AlertChats(r.Context(), currentUser(r), in)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// GET /api/me/cloudflare (the hosting account itself)
func (s *Server) handleCloudflare(w http.ResponseWriter, r *http.Request) {
	out, err := s.accounts.CloudflareStatus(r.Context(), currentUser(r))
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// PUT /api/me/cloudflare {token}
func (s *Server) handleConnectCloudflare(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Token string `json:"token"`
	}
	if !notImpersonating(w, r) || !decode(w, r, &in) {
		return
	}
	out, err := s.accounts.ConnectCloudflare(r.Context(), currentUser(r), in.Token)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.audit.Record(r.Context(), audit.Entry{ActorID: &currentUser(r).ID, Action: "cloudflare.connect", IP: clientIP(r),
		Meta: map[string]any{"zones": len(out.Zones)}})
	writeJSON(w, http.StatusOK, out)
}

// DELETE /api/me/cloudflare
func (s *Server) handleDisconnectCloudflare(w http.ResponseWriter, r *http.Request) {
	if !notImpersonating(w, r) {
		return
	}
	if err := s.accounts.DisconnectCloudflare(r.Context(), currentUser(r)); err != nil {
		s.fail(w, err)
		return
	}
	s.audit.Record(r.Context(), audit.Entry{ActorID: &currentUser(r).ID, Action: "cloudflare.disconnect", IP: clientIP(r)})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) dnsPlan(w http.ResponseWriter, r *http.Request,
	plan func(context.Context, *users.User, int64) ([]accounts.DNSPlanRow, error)) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	out, err := plan(r.Context(), currentUser(r), id)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) dnsApply(w http.ResponseWriter, r *http.Request, target string,
	apply func(context.Context, *users.User, int64, []string) (string, []accounts.DNSPlanRow, error)) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var in struct {
		// Conflicting records the user agreed to replace, as "TYPE name".
		Replace []string `json:"replace"`
	}
	if !decode(w, r, &in) {
		return
	}
	domain, out, err := apply(r.Context(), currentUser(r), id, in.Replace)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.audit.Record(r.Context(), audit.Entry{ActorID: &currentUser(r).ID, Action: "cloudflare.dns", TargetType: target,
		TargetID: &id, IP: clientIP(r), Meta: map[string]any{"domain": domain, "replace": in.Replace}})
	writeJSON(w, http.StatusOK, out)
}

// GET /api/sites/{id}/dns -> Cloudflare records compared with what the site needs
func (s *Server) handleSiteDNSPlan(w http.ResponseWriter, r *http.Request) {
	s.dnsPlan(w, r, s.accounts.SiteDNSPlan)
}

// POST /api/sites/{id}/dns {replace: ["A example.com"]}
func (s *Server) handleSiteDNSApply(w http.ResponseWriter, r *http.Request) {
	s.dnsApply(w, r, "site", s.accounts.SiteDNSApply)
}

// GET /api/mail/domains/{id}/dns
func (s *Server) handleMailDNSPlan(w http.ResponseWriter, r *http.Request) {
	s.dnsPlan(w, r, s.accounts.MailDNSPlan)
}

// POST /api/mail/domains/{id}/dns {replace: ["MX example.com"]}
func (s *Server) handleMailDNSApply(w http.ResponseWriter, r *http.Request) {
	s.dnsApply(w, r, "mail_domain", s.accounts.MailDNSApply)
}
