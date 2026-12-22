package accounts

import (
	"context"
	"errors"
	"net"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"xpanel/apps/api/internal/apperr"
	"xpanel/apps/api/internal/cloudflare"
	"xpanel/apps/api/internal/users"
	"xpanel/pkg/agentproto"
)

// Every hosting account connects its own Cloudflare token: it can only ever
// change zones that token reaches, never another customer's.

type CloudflareStatus struct {
	Connected bool     `json:"connected"`
	Zones     []string `json:"zones"`
	Error     string   `json:"error,omitempty"`
}

func cloudflareOwner(actor *users.User) error {
	if actor.Role != users.RoleUser || actor.LinuxUID == nil {
		return apperr.Forbidden("Cloudflare do từng tài khoản hosting tự kết nối (dùng \"Đăng nhập thay\" để xem hộ)")
	}
	return nil
}

// cfToken returns the account's token, "" when it has not connected one.
func (s *Service) cfToken(ctx context.Context, userID int64) (string, error) {
	var sealed string
	err := s.pool.QueryRow(ctx, `SELECT token FROM cloudflare_accounts WHERE user_id=$1`, userID).Scan(&sealed)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return s.secrets.Open(sealed)
}

func (s *Service) cfClient(ctx context.Context, userID int64) (*cloudflare.Client, []cloudflare.Zone, error) {
	tok, err := s.cfToken(ctx, userID)
	if err != nil {
		return nil, nil, err
	}
	if tok == "" {
		return nil, nil, apperr.Invalid("tài khoản chưa kết nối Cloudflare (trang Tài khoản của tôi)")
	}
	c := cloudflare.New(tok)
	zones, err := c.Zones(ctx)
	if err != nil {
		return nil, nil, apperr.Invalid("%v", err)
	}
	return c, zones, nil
}

func (s *Service) CloudflareStatus(ctx context.Context, actor *users.User) (*CloudflareStatus, error) {
	if err := cloudflareOwner(actor); err != nil {
		return nil, err
	}
	st := &CloudflareStatus{Zones: []string{}}
	tok, err := s.cfToken(ctx, actor.ID)
	if err != nil || tok == "" {
		return st, err
	}
	st.Connected = true
	zones, err := cloudflare.New(tok).Zones(ctx)
	if err != nil {
		st.Error = err.Error()
	}
	for _, z := range zones {
		st.Zones = append(st.Zones, z.Name)
	}
	return st, nil
}

func (s *Service) ConnectCloudflare(ctx context.Context, actor *users.User, token string) (*CloudflareStatus, error) {
	if err := cloudflareOwner(actor); err != nil {
		return nil, err
	}
	token = strings.TrimSpace(token)
	if !cloudflare.ValidToken(token) {
		return nil, apperr.Invalid("API token Cloudflare không hợp lệ")
	}
	zones, err := cloudflare.New(token).Zones(ctx)
	if err != nil {
		return nil, apperr.Invalid("%v", err)
	}
	if len(zones) == 0 {
		return nil, apperr.Invalid("API token này không truy cập được tên miền nào")
	}
	sealed, err := s.seal(token)
	if err != nil {
		return nil, err
	}
	if _, err := s.pool.Exec(ctx, `INSERT INTO cloudflare_accounts (user_id, token) VALUES ($1,$2)
		ON CONFLICT (user_id) DO UPDATE SET token=$2, updated_at=now()`, actor.ID, sealed); err != nil {
		return nil, err
	}
	st := &CloudflareStatus{Connected: true, Zones: []string{}}
	for _, z := range zones {
		st.Zones = append(st.Zones, z.Name)
	}
	return st, nil
}

func (s *Service) DisconnectCloudflare(ctx context.Context, actor *users.User) error {
	if err := cloudflareOwner(actor); err != nil {
		return err
	}
	_, err := s.pool.Exec(ctx, `DELETE FROM cloudflare_accounts WHERE user_id=$1`, actor.ID)
	return err
}

// --- DNS records ---------------------------------------------------------

const (
	DNSOK       = "ok"       // already there
	DNSCreate   = "create"   // nothing in the way
	DNSConflict = "conflict" // something else is there: replaced only when asked
	DNSNoZone   = "no_zone"  // the domain is not in the connected Cloudflare account
)

type DNSPlanRow struct {
	MailDNSRecord
	Action string `json:"action"`
	// What a conflict would replace, as "TYPE value".
	Current []string `json:"current,omitempty"`

	zone   string
	del    []string
	record cloudflare.Record
}

func (r *DNSPlanRow) key() string { return r.Type + " " + r.Name }

// txtKind tells SPF, DKIM and DMARC values from other TXT records of the name.
func txtKind(v string) string {
	v = strings.ToLower(strings.TrimSpace(v))
	for _, p := range []string{"v=spf1", "v=dkim1", "v=dmarc1"} {
		if strings.HasPrefix(v, p) {
			return p
		}
	}
	return ""
}

// planRecord compares a wanted record with what the name holds now. Other
// addresses of this server (own) are not in the way.
func planRecord(want MailDNSRecord, cur []cloudflare.Record, own []string) DNSPlanRow {
	row := DNSPlanRow{MailDNSRecord: want, record: cloudflare.Record{Type: want.Type, Name: want.Name, Content: want.Value, TTL: 1}}
	same := false
	var clash []cloudflare.Record
	switch want.Type {
	case "A", "AAAA":
		proxied := false
		for _, c := range cur {
			switch c.Type {
			case "A", "AAAA", "CNAME":
			default:
				continue
			}
			behind := c.Proxied != nil && *c.Proxied
			if behind && want.dnsOnly { // Cloudflare's proxy does not carry mail
				clash = append(clash, c)
				continue
			}
			proxied = proxied || behind
			if c.Type == want.Type && c.Content == want.Value {
				same = true
			} else if !slices.Contains(own, c.Content) {
				clash = append(clash, c)
			}
		}
		// A website already behind Cloudflare's proxy stays behind it.
		row.record.Proxied = &proxied
	case "MX":
		prio := want.Priority
		row.record.Priority = &prio
		for _, c := range cur {
			if c.Type == "MX" && !strings.EqualFold(strings.TrimSuffix(c.Content, "."), want.Value) {
				clash = append(clash, c)
			} else if c.Type == "MX" {
				same = true
			}
		}
	case "TXT":
		row.record.Content = cloudflare.QuoteTXT(want.Value)
		kind := txtKind(want.Value)
		for _, c := range cur {
			if c.Type != "TXT" {
				continue
			}
			v := cloudflare.UnquoteTXT(c.Content)
			if v == want.Value {
				same = true
			} else if kind != "" && txtKind(v) == kind {
				clash = append(clash, c)
			}
		}
	}
	for _, c := range clash {
		row.del = append(row.del, c.ID)
		row.Current = append(row.Current, c.Type+" "+c.Content)
	}
	switch {
	case len(clash) > 0:
		row.Action = DNSConflict
		if same { // only the extra ones go
			row.record = cloudflare.Record{}
		}
	case same:
		row.Action = DNSOK
	default:
		row.Action = DNSCreate
	}
	return row
}

func (s *Service) planDNS(ctx context.Context, userID int64, want []MailDNSRecord) (*cloudflare.Client, []DNSPlanRow, error) {
	c, zones, err := s.cfClient(ctx, userID)
	if err != nil {
		return nil, nil, err
	}
	var info agentproto.SystemInfo
	if err := s.agent.Call(ctx, agentproto.ActionSystemInfo, nil, &info); err != nil {
		return nil, nil, apperr.Agent(err)
	}
	seen := map[string][]cloudflare.Record{}
	out := []DNSPlanRow{}
	for _, w := range want {
		z := cloudflare.ZoneOf(zones, w.Name)
		if z == nil {
			out = append(out, DNSPlanRow{MailDNSRecord: w, Action: DNSNoZone})
			continue
		}
		cur, ok := seen[w.Name]
		if !ok {
			if cur, err = c.Records(ctx, z.ID, w.Name); err != nil {
				return nil, nil, apperr.Invalid("%v", err)
			}
			seen[w.Name] = cur
		}
		row := planRecord(w, cur, info.IPAddresses)
		row.zone = z.ID
		out = append(out, row)
	}
	return c, out, nil
}

// applyDNS creates the missing records. Conflicting ones are replaced only
// when listed in replace ("TYPE name"), as the user confirmed them.
func (s *Service) applyDNS(ctx context.Context, userID int64, want []MailDNSRecord, replace []string) ([]DNSPlanRow, error) {
	c, plan, err := s.planDNS(ctx, userID, want)
	if err != nil {
		return nil, err
	}
	type change struct {
		del []string
		add []cloudflare.Record
	}
	changes := map[string]*change{}
	var order []string
	for _, r := range plan {
		if r.Action != DNSCreate && !(r.Action == DNSConflict && slices.Contains(replace, r.key())) {
			continue
		}
		ch := changes[r.zone]
		if ch == nil {
			ch = &change{}
			changes[r.zone] = ch
			order = append(order, r.zone)
		}
		for _, id := range r.del {
			ch.del = append(ch.del, id)
		}
		if r.record.Type != "" {
			ch.add = append(ch.add, r.record)
		}
	}
	for _, zone := range order {
		if err := c.Replace(ctx, zone, changes[zone].del, changes[zone].add); err != nil {
			return nil, apperr.Invalid("%v", err)
		}
	}
	_, plan, err = s.planDNS(ctx, userID, want)
	return plan, err
}

// publicIPv4 is the address websites are reached at.
func (s *Service) publicIPv4(ctx context.Context) (string, error) {
	var info agentproto.SystemInfo
	if err := s.agent.Call(ctx, agentproto.ActionSystemInfo, nil, &info); err != nil {
		return "", apperr.Agent(err)
	}
	return pickIPv4(info.IPAddresses), nil
}

// pickIPv4 prefers a public address over a private one (NAT).
func pickIPv4(ips []string) string {
	private := ""
	for _, a := range ips {
		ip := net.ParseIP(a)
		if ip == nil || ip.To4() == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
			continue
		}
		if !ip.IsPrivate() {
			return a
		}
		if private == "" {
			private = a
		}
	}
	return private
}

func (s *Service) siteRecords(ctx context.Context, actor *users.User, id int64) (*users.User, string, []MailDNSRecord, error) {
	site, owner, err := s.accessibleSite(ctx, s.sites, actor, id)
	if err != nil {
		return nil, "", nil, err
	}
	ip, err := s.publicIPv4(ctx)
	if err != nil {
		return nil, "", nil, err
	}
	if p := net.ParseIP(ip); p == nil || p.IsPrivate() {
		return nil, "", nil, apperr.Conflict("máy chủ không có IPv4 công khai (đang sau NAT): hãy tự tạo bản ghi A")
	}
	var want []MailDNSRecord
	for _, n := range append([]string{site.Domain}, site.Aliases...) {
		want = append(want, MailDNSRecord{Type: "A", Name: n, Value: ip})
	}
	if site.SSLWildcard {
		want = append(want, MailDNSRecord{Type: "A", Name: "*." + site.Domain, Value: ip})
	}
	return owner, site.Domain, want, nil
}

func (s *Service) SiteDNSPlan(ctx context.Context, actor *users.User, id int64) ([]DNSPlanRow, error) {
	owner, _, want, err := s.siteRecords(ctx, actor, id)
	if err != nil {
		return nil, err
	}
	_, plan, err := s.planDNS(ctx, owner.ID, want)
	return plan, err
}

func (s *Service) SiteDNSApply(ctx context.Context, actor *users.User, id int64, replace []string) (string, []DNSPlanRow, error) {
	owner, domain, want, err := s.siteRecords(ctx, actor, id)
	if err != nil {
		return "", nil, err
	}
	plan, err := s.applyDNS(ctx, owner.ID, want, replace)
	return domain, plan, err
}

// publishable leaves out a private server address (behind NAT).
func publishable(l []MailDNSRecord) []MailDNSRecord {
	return slices.DeleteFunc(slices.Clone(l), func(r MailDNSRecord) bool {
		ip := net.ParseIP(r.Value)
		return r.Type == "A" && (ip == nil || ip.IsPrivate())
	})
}

func (s *Service) MailDNSPlan(ctx context.Context, actor *users.User, id int64) ([]DNSPlanRow, error) {
	d, err := s.MailDomain(ctx, actor, id)
	if err != nil {
		return nil, err
	}
	_, plan, err := s.planDNS(ctx, d.UserID, publishable(d.DNS))
	return plan, err
}

func (s *Service) MailDNSApply(ctx context.Context, actor *users.User, id int64, replace []string) (string, []DNSPlanRow, error) {
	d, err := s.MailDomain(ctx, actor, id)
	if err != nil {
		return "", nil, err
	}
	plan, err := s.applyDNS(ctx, d.UserID, publishable(d.DNS), replace)
	return d.Domain.Domain, plan, err
}

// wildcardNames lists what a wildcard certificate of the site must cover.
// Names the wildcard already covers are left out: Let's Encrypt refuses them.
func wildcardNames(domain string, aliases []string) []string {
	out := []string{domain, "*." + domain}
	for _, a := range aliases {
		if host, ok := strings.CutSuffix(a, "."+domain); ok && !strings.Contains(host, ".") {
			continue
		}
		out = append(out, a)
	}
	return out
}

// checkWildcard makes sure every name can be proven through Cloudflare DNS.
func (s *Service) checkWildcard(ctx context.Context, userID int64, names []string) error {
	_, zones, err := s.cfClient(ctx, userID)
	if err != nil {
		return err
	}
	for _, n := range names {
		if cloudflare.ZoneOf(zones, strings.TrimPrefix(n, "*.")) == nil {
			return apperr.Invalid("tên miền %s không nằm trong tài khoản Cloudflare đã kết nối, chưa thể cấp wildcard", n)
		}
	}
	return nil
}
