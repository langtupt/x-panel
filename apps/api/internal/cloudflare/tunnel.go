package cloudflare

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// Tunnel is a cloudflared tunnel configured through the API.
type Tunnel struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Target is what a proxied CNAME points to for a name to use the tunnel.
func (t Tunnel) Target() string { return t.ID + ".cfargotunnel.com" }

func tunnelPath(account, id string) string {
	p := "/accounts/" + url.PathEscape(account) + "/cfd_tunnel"
	if id != "" {
		p += "/" + url.PathEscape(id)
	}
	return p
}

// tunnelErr names the permission tunnels need, which differs from DNS.
func tunnelErr(err error) error {
	var e *Error
	if errors.As(err, &e) && (e.Status == http.StatusUnauthorized || e.Status == http.StatusForbidden) {
		return fmt.Errorf("API token thiếu quyền Account → Cloudflare Tunnel → Edit: %s", e.Message)
	}
	return err
}

// IsNotFound reports whether Cloudflare no longer has the object.
func IsNotFound(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Status == http.StatusNotFound
}

// CheckTunnels makes sure the token may work with the account's tunnels.
func (c *Client) CheckTunnels(ctx context.Context, account string) error {
	_, err := c.call(ctx, http.MethodGet, tunnelPath(account, "")+"?per_page=1&is_deleted=false", nil, nil)
	return tunnelErr(err)
}

func (c *Client) CreateTunnel(ctx context.Context, account, name string) (Tunnel, error) {
	var t Tunnel
	_, err := c.call(ctx, http.MethodPost, tunnelPath(account, ""), map[string]string{"name": name, "config_src": "cloudflare"}, &t)
	if err == nil && t.ID == "" {
		err = errors.New("Cloudflare không trả về mã tunnel")
	}
	return t, tunnelErr(err)
}

// TunnelToken is the secret cloudflared connects with.
func (c *Client) TunnelToken(ctx context.Context, account, id string) (string, error) {
	var tok string
	_, err := c.call(ctx, http.MethodGet, tunnelPath(account, id)+"/token", nil, &tok)
	return tok, tunnelErr(err)
}

// DeleteTunnel also drops connections Cloudflare still remembers, which would
// otherwise keep it from being deleted.
func (c *Client) DeleteTunnel(ctx context.Context, account, id string) error {
	if _, err := c.call(ctx, http.MethodDelete, tunnelPath(account, id)+"/connections", nil, nil); err != nil && !IsNotFound(err) {
		return tunnelErr(err)
	}
	_, err := c.call(ctx, http.MethodDelete, tunnelPath(account, id), nil, nil)
	if IsNotFound(err) {
		return nil
	}
	return tunnelErr(err)
}

// SetTunnelHosts makes the tunnel send exactly hosts to service. Rules for
// other services, added in Cloudflare's dashboard, and every other setting of
// the tunnel are kept.
func (c *Client) SetTunnelHosts(ctx context.Context, account, id, service string, hosts []string) error {
	path := tunnelPath(account, id) + "/configurations"
	var cur struct {
		Config map[string]json.RawMessage `json:"config"`
	}
	if _, err := c.call(ctx, http.MethodGet, path, nil, &cur); err != nil && !IsNotFound(err) {
		return tunnelErr(err)
	}
	var old []json.RawMessage
	if raw, ok := cur.Config["ingress"]; ok {
		if err := json.Unmarshal(raw, &old); err != nil {
			return errors.New("Cloudflare trả lời không đúng định dạng")
		}
	}
	ingress, err := mergeIngress(old, service, hosts)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(ingress)
	if err != nil {
		return err
	}
	if cur.Config == nil {
		cur.Config = map[string]json.RawMessage{}
	}
	cur.Config["ingress"] = raw
	_, err = c.call(ctx, http.MethodPut, path, map[string]any{"config": cur.Config}, nil)
	return tunnelErr(err)
}

// mergeIngress keeps rules that are not ours. The first match wins, so exact
// names come before wildcards; the rule without a name must be last.
func mergeIngress(old []json.RawMessage, service string, hosts []string) ([]json.RawMessage, error) {
	type rule struct {
		Hostname string `json:"hostname,omitempty"`
		Path     string `json:"path,omitempty"`
		Service  string `json:"service"`
	}
	ours := map[string]bool{}
	for _, h := range hosts {
		ours[h] = true
	}
	var exact, wild []json.RawMessage
	last := json.RawMessage(`{"service":"http_status:404"}`)
	for _, raw := range old {
		var r rule
		if err := json.Unmarshal(raw, &r); err != nil {
			return nil, errors.New("Cloudflare trả lời không đúng định dạng")
		}
		switch {
		case r.Service == service:
		case r.Hostname == "" && r.Path == "":
			last = raw
		case ours[strings.ToLower(r.Hostname)] && r.Path == "":
		case strings.HasPrefix(r.Hostname, "*") || r.Hostname == "":
			wild = append(wild, raw)
		default:
			exact = append(exact, raw)
		}
	}
	for _, h := range hosts {
		raw, err := json.Marshal(rule{Hostname: h, Service: service})
		if err != nil {
			return nil, err
		}
		if strings.HasPrefix(h, "*") {
			wild = append(wild, raw)
		} else {
			exact = append(exact, raw)
		}
	}
	return append(append(exact, wild...), last), nil
}

// CNAMEsTo lists the names of a zone that point to target.
func (c *Client) CNAMEsTo(ctx context.Context, zoneID, target string) ([]Record, error) {
	var out []Record
	for page := 1; page <= maxPages; page++ {
		var l []Record
		q := url.Values{"type": {"CNAME"}, "content": {target}, "per_page": {"100"}, "page": {fmt.Sprint(page)}}
		pages, err := c.call(ctx, http.MethodGet, "/zones/"+url.PathEscape(zoneID)+"/dns_records?"+q.Encode(), nil, &l)
		if err != nil {
			return nil, err
		}
		for _, r := range l {
			if r.Type == "CNAME" && strings.EqualFold(r.Content, target) {
				out = append(out, r)
			}
		}
		if page >= pages {
			break
		}
	}
	return out, nil
}
