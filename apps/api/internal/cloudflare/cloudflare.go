// Package cloudflare manages DNS records with a zone-scoped API token.
package cloudflare

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
)

// Endpoint is overridden by XPANEL_CLOUDFLARE_ENDPOINT in tests.
var Endpoint = "https://api.cloudflare.com/client/v4"

func init() {
	if v := os.Getenv("XPANEL_CLOUDFLARE_ENDPOINT"); v != "" {
		Endpoint = strings.TrimRight(v, "/")
	}
}

var tokenRe = regexp.MustCompile(`^[A-Za-z0-9_-]{20,250}$`)

func ValidToken(t string) bool { return tokenRe.MatchString(t) }

type Client struct{ token string }

func New(token string) *Client { return &Client{token: token} }

type Account struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type Zone struct {
	ID      string  `json:"id"`
	Name    string  `json:"name"`
	Status  string  `json:"status"`
	Account Account `json:"account"`
}

type Record struct {
	ID       string `json:"id,omitempty"`
	Type     string `json:"type"`
	Name     string `json:"name"`
	Content  string `json:"content"`
	TTL      int    `json:"ttl,omitempty"`
	Priority *int   `json:"priority,omitempty"`
	Proxied  *bool  `json:"proxied,omitempty"`
}

// Error is a refusal by Cloudflare.
type Error struct {
	Status  int
	Message string
}

func (e *Error) Error() string {
	if e.Status == http.StatusUnauthorized || e.Status == http.StatusForbidden {
		return "Cloudflare từ chối API token (sai, đã thu hồi hoặc thiếu quyền Zone:Read, DNS:Edit): " + e.Message
	}
	return "Cloudflare báo lỗi: " + e.Message
}

var client = &http.Client{
	Timeout:       25 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func (c *Client) call(ctx context.Context, method, path string, in, out any) (pages int, err error) {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return 0, err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, Endpoint+path, body)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	res, err := client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return 0, fmt.Errorf("không kết nối được Cloudflare: %w", err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if err != nil {
		return 0, fmt.Errorf("không đọc được trả lời của Cloudflare: %w", err)
	}
	var r struct {
		Success bool `json:"success"`
		Errors  []struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"errors"`
		Result json.RawMessage `json:"result"`
		Info   struct {
			TotalPages int `json:"total_pages"`
		} `json:"result_info"`
	}
	if json.Unmarshal(raw, &r) != nil {
		return 0, &Error{Status: res.StatusCode, Message: fmt.Sprintf("HTTP %d", res.StatusCode)}
	}
	if !r.Success {
		var msgs []string
		for _, e := range r.Errors {
			msgs = append(msgs, fmt.Sprintf("%s (%d)", e.Message, e.Code))
		}
		if len(msgs) == 0 {
			msgs = []string{fmt.Sprintf("HTTP %d", res.StatusCode)}
		}
		return 0, &Error{Status: res.StatusCode, Message: strings.Join(msgs, "; ")}
	}
	if out != nil {
		if err := json.Unmarshal(r.Result, out); err != nil {
			return 0, errors.New("Cloudflare trả lời không đúng định dạng")
		}
	}
	return r.Info.TotalPages, nil
}

const maxPages = 20 // 1000 zones

// Zones lists the zones the token may use.
func (c *Client) Zones(ctx context.Context) ([]Zone, error) {
	out := []Zone{}
	for page := 1; page <= maxPages; page++ {
		var l []Zone
		pages, err := c.call(ctx, http.MethodGet, fmt.Sprintf("/zones?per_page=50&page=%d", page), nil, &l)
		if err != nil {
			return nil, err
		}
		out = append(out, l...)
		if page >= pages {
			break
		}
	}
	return out, nil
}

// ZoneOf returns the most specific zone holding name, nil if there is none.
func ZoneOf(zones []Zone, name string) *Zone {
	var best *Zone
	for i, z := range zones {
		if (name == z.Name || strings.HasSuffix(name, "."+z.Name)) && (best == nil || len(z.Name) > len(best.Name)) {
			best = &zones[i]
		}
	}
	return best
}

// Records returns every record with exactly this name.
func (c *Client) Records(ctx context.Context, zoneID, name string) ([]Record, error) {
	var l, out []Record
	q := url.Values{"name": {name}, "per_page": {"100"}}
	if _, err := c.call(ctx, http.MethodGet, "/zones/"+url.PathEscape(zoneID)+"/dns_records?"+q.Encode(), nil, &l); err != nil {
		return nil, err
	}
	for _, r := range l {
		if strings.EqualFold(r.Name, name) {
			out = append(out, r)
		}
	}
	return out, nil
}

// Replace deletes and creates records in one transaction: either all of it
// happens or none.
func (c *Client) Replace(ctx context.Context, zoneID string, del []string, add []Record) error {
	type ref struct {
		ID string `json:"id"`
	}
	in := struct {
		Deletes []ref    `json:"deletes,omitempty"`
		Posts   []Record `json:"posts,omitempty"`
	}{Posts: add}
	for _, id := range del {
		in.Deletes = append(in.Deletes, ref{id})
	}
	_, err := c.call(ctx, http.MethodPost, "/zones/"+url.PathEscape(zoneID)+"/dns_records/batch", in, nil)
	return err
}

// QuoteTXT formats a TXT value as quoted strings of at most 255 bytes.
func QuoteTXT(v string) string {
	var parts []string
	for len(v) > 255 {
		parts = append(parts, `"`+v[:255]+`"`)
		v = v[255:]
	}
	return strings.Join(append(parts, `"`+v+`"`), " ")
}

var txtJoin = regexp.MustCompile(`"\s+"`)

// UnquoteTXT is the value of a TXT record as resolvers see it.
func UnquoteTXT(v string) string {
	v = strings.TrimSpace(v)
	if len(v) >= 2 && strings.HasPrefix(v, `"`) && strings.HasSuffix(v, `"`) {
		return txtJoin.ReplaceAllString(v[1:len(v)-1], "")
	}
	return v
}
