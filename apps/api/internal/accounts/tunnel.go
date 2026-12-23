package accounts

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"xpanel/apps/api/internal/apperr"
	"xpanel/apps/api/internal/cloudflare"
	"xpanel/apps/api/internal/tasks"
	"xpanel/apps/api/internal/users"
	"xpanel/pkg/agentproto"
	"xpanel/pkg/validate"
)

// The Cloudflare Tunnel makes websites reachable without a public address or
// open ports (a server at home or in an office). It is off by default and
// only the administrator can turn it on; on any other server neither
// cloudflared nor any configuration of it exists.

const (
	TaskTunnelUp   = "tunnel.up"
	TaskTunnelDown = "tunnel.down"
	tunnelTarget   = "Cloudflare Tunnel"
)

// maxTunnelChange keeps one request well within the server's time limit: each
// name takes a few calls to Cloudflare.
const (
	maxTunnelChange  = 50
	tunnelChangeTime = 10 * time.Minute
)

// tunnelMu: a change reads Cloudflare's state, then writes it back.
var tunnelMu sync.Mutex

var errTunnelBusy = apperr.Conflict("đang có thay đổi khác với Cloudflare Tunnel, hãy thử lại sau")

// lockTunnel waits for something short, such as the regular tidying, but not
// for the tunnel being turned on or off. Unlock tunnelMu afterwards.
func (s *Service) lockTunnel(ctx context.Context) error {
	if err := s.tunnelIdle(ctx); err != nil {
		return err
	}
	for range 100 {
		if tunnelMu.TryLock() {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	return errTunnelBusy
}

type tunnelRow struct {
	token, accountID, accountName, tunnelID, tunnelName string
}

func (t *tunnelRow) target() string { return cloudflare.Tunnel{ID: t.tunnelID}.Target() }

type tunnelHost struct {
	name, zone string
	panel      bool
	replaced   []cloudflare.Record
}

type TunnelHost struct {
	Hostname string `json:"hostname"`
	Username string `json:"username,omitempty"`
	Panel    bool   `json:"panel"`
	On       bool   `json:"on"`
	Zone     string `json:"zone"`      // "" when it is not in the connected Cloudflare account
	Pending  bool   `json:"pending"`   // the zone is not active at Cloudflare yet
	Deep     bool   `json:"deep"`      // beyond Cloudflare's free certificate (a.b.example.com)
	DNSWrong bool   `json:"dns_wrong"` // turned on, but its DNS no longer points to the tunnel
}

type TunnelView struct {
	Configured bool                    `json:"configured"`
	Account    string                  `json:"account"`
	Name       string                  `json:"name"`
	Agent      agentproto.TunnelStatus `json:"agent"`
	Hosts      []TunnelHost            `json:"hosts"`
	Error      string                  `json:"error,omitempty"`
}

type TunnelInput struct {
	Token     string `json:"token"`
	AccountID string `json:"account_id"`
}

// TunnelStart is a queued task, or the accounts to choose from when the
// token reaches several.
type TunnelStart struct {
	Task     *tasks.Task          `json:"task,omitempty"`
	Accounts []cloudflare.Account `json:"accounts,omitempty"`
}

type TunnelPublish struct {
	Hosts   []string `json:"hosts"`
	Panel   string   `json:"panel"`   // publish the panel itself under this name
	Replace []string `json:"replace"` // names whose present DNS records may go
}

type TunnelConflict struct {
	Hostname string   `json:"hostname"`
	Current  []string `json:"current"`
}

func (s *Service) tunnelRow(ctx context.Context) (*tunnelRow, error) {
	var t tunnelRow
	var sealed string
	err := s.pool.QueryRow(ctx, `SELECT token, account_id, account_name, tunnel_id, tunnel_name FROM tunnel`).
		Scan(&sealed, &t.accountID, &t.accountName, &t.tunnelID, &t.tunnelName)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	t.token, err = s.secrets.Open(sealed)
	return &t, err
}

func (s *Service) tunnelHosts(ctx context.Context) ([]tunnelHost, error) {
	rows, err := s.pool.Query(ctx, `SELECT hostname, zone_id, panel, replaced FROM tunnel_hosts ORDER BY hostname`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (tunnelHost, error) {
		var h tunnelHost
		return h, r.Scan(&h.name, &h.zone, &h.panel, &h.replaced)
	})
}

func (s *Service) tunnelPanelHost(ctx context.Context) (string, error) {
	var name string
	err := s.pool.QueryRow(ctx, `SELECT hostname FROM tunnel_hosts WHERE panel`).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return name, err
}

// siteNames maps every name a website answers to, to its account.
func (s *Service) siteNames(ctx context.Context) (map[string]string, error) {
	rows, err := s.pool.Query(ctx, `SELECT n, u.username FROM sites s JOIN users u ON u.id = s.user_id,
		unnest(array_append(s.aliases, s.domain) ||
			CASE WHEN s.ssl_wildcard AND s.ssl_status = 'active' THEN ARRAY['*.' || s.domain] ELSE '{}'::text[] END) n`)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	var name, user string
	_, err = pgx.ForEachRow(rows, []any{&name, &user}, func() error { out[name] = user; return nil })
	return out, err
}

// deepName: Cloudflare's free certificate covers example.com and
// *.example.com only.
func deepName(name, zone string) bool {
	return strings.Count(name, ".")-strings.Count(zone, ".") > 1
}

func accountZones(zones []cloudflare.Zone, account string) []cloudflare.Zone {
	return slices.DeleteFunc(slices.Clone(zones), func(z cloudflare.Zone) bool { return z.Account.ID != account })
}

func (s *Service) Tunnel(ctx context.Context) (*TunnelView, error) {
	v := &TunnelView{Hosts: []TunnelHost{}}
	t, err := s.tunnelRow(ctx)
	if err != nil || t == nil {
		return v, err
	}
	v.Configured, v.Account, v.Name = true, t.accountName, t.tunnelName
	if err := s.agent.Call(ctx, agentproto.ActionTunnelStatus, nil, &v.Agent); err != nil {
		return nil, apperr.Agent(err)
	}
	on, err := s.tunnelHosts(ctx)
	if err != nil {
		return nil, err
	}
	names, err := s.siteNames(ctx)
	if err != nil {
		return nil, err
	}
	c := cloudflare.New(t.token)
	zones, zerr := c.Zones(ctx)
	if zerr != nil {
		v.Error = zerr.Error()
	}
	zones = accountZones(zones, t.accountID)

	// Where the names that are on point to now, one request per zone.
	points := map[string]bool{}
	checked := map[string]bool{}
	for _, h := range on {
		if checked[h.zone] || v.Error != "" {
			continue
		}
		recs, err := c.CNAMEsTo(ctx, h.zone, t.target())
		if err != nil {
			v.Error = err.Error()
			break
		}
		checked[h.zone] = true
		for _, r := range recs {
			points[strings.ToLower(r.Name)] = true
		}
	}
	add := func(h TunnelHost, zoneID string) {
		if z := cloudflare.ZoneOf(zones, strings.TrimPrefix(h.Hostname, "*.")); z != nil {
			h.Zone, h.Pending, h.Deep = z.Name, z.Status != "active", deepName(h.Hostname, z.Name)
		}
		h.DNSWrong = h.On && checked[zoneID] && !points[h.Hostname]
		v.Hosts = append(v.Hosts, h)
	}
	zoneOf := map[string]string{}
	for _, h := range on {
		zoneOf[h.name] = h.zone
		if user, ok := names[h.name]; !ok || h.panel {
			add(TunnelHost{Hostname: h.name, Panel: h.panel, On: true, Username: user}, h.zone)
			delete(names, h.name)
		}
	}
	for name, user := range names {
		_, isOn := zoneOf[name]
		add(TunnelHost{Hostname: name, Username: user, On: isOn}, zoneOf[name])
	}
	slices.SortFunc(v.Hosts, func(a, b TunnelHost) int {
		if a.Panel != b.Panel {
			if a.Panel {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Hostname, b.Hostname)
	})
	return v, nil
}

// StartTunnel checks the token and queues connecting this server. Without a
// token it repairs the present connection and updates cloudflared.
func (s *Service) StartTunnel(ctx context.Context, actor *users.User, in TunnelInput) (*TunnelStart, error) {
	if err := s.lockTunnel(ctx); err != nil {
		return nil, err
	}
	defer tunnelMu.Unlock()
	if err := s.tunnelIdle(ctx); err != nil {
		return nil, err
	}
	t, err := s.tunnelRow(ctx)
	if err != nil {
		return nil, err
	}
	in.Token = strings.TrimSpace(in.Token)
	if in.Token == "" && t == nil {
		return nil, apperr.Invalid("hãy nhập API token Cloudflare")
	}
	if in.Token != "" {
		if !cloudflare.ValidToken(in.Token) {
			return nil, apperr.Invalid("API token Cloudflare không hợp lệ")
		}
		c := cloudflare.New(in.Token)
		zones, err := c.Zones(ctx)
		if err != nil {
			return nil, apperr.Invalid("%v", err)
		}
		var accts []cloudflare.Account
		for _, z := range zones {
			if z.Account.ID != "" && !slices.Contains(accts, z.Account) {
				accts = append(accts, z.Account)
			}
		}
		if len(accts) == 0 {
			return nil, apperr.Invalid("API token này không truy cập được tên miền nào (cần quyền Zone → Zone → Read)")
		}
		if t != nil { // a tunnel cannot move to another account
			in.AccountID = t.accountID
		} else if in.AccountID == "" && len(accts) == 1 {
			in.AccountID = accts[0].ID
		} else if in.AccountID == "" {
			return &TunnelStart{Accounts: accts}, nil
		}
		i := slices.IndexFunc(accts, func(a cloudflare.Account) bool { return a.ID == in.AccountID })
		if i < 0 && t != nil {
			return nil, apperr.Conflict("API token thuộc tài khoản Cloudflare khác; hãy tắt tunnel trước khi chuyển tài khoản")
		} else if i < 0 {
			return nil, apperr.Invalid("API token không dùng được với tài khoản Cloudflare đã chọn")
		}
		if err := c.CheckTunnels(ctx, in.AccountID); err != nil {
			return nil, apperr.Invalid("%v", err)
		}
		sealed, err := s.seal(in.Token)
		if err != nil {
			return nil, err
		}
		suffix := make([]byte, 3)
		if _, err := rand.Read(suffix); err != nil {
			return nil, err
		}
		if _, err := s.pool.Exec(ctx, `INSERT INTO tunnel (token, account_id, account_name, tunnel_name) VALUES ($1,$2,$3,$4)
			ON CONFLICT (id) DO UPDATE SET token=$1, account_name=$3`,
			sealed, in.AccountID, accts[i].Name, "xpanel-"+hex.EncodeToString(suffix)); err != nil {
			return nil, err
		}
	}
	return s.queueTunnel(ctx, actor, TaskTunnelUp)
}

func (s *Service) StopTunnel(ctx context.Context, actor *users.User) (*TunnelStart, error) {
	if err := s.tunnelIdle(ctx); err != nil {
		return nil, err
	}
	if t, err := s.tunnelRow(ctx); err != nil {
		return nil, err
	} else if t == nil {
		return nil, apperr.Conflict("Cloudflare Tunnel đang tắt")
	}
	return s.queueTunnel(ctx, actor, TaskTunnelDown)
}

func (s *Service) tunnelIdle(ctx context.Context) error {
	for _, typ := range []string{TaskTunnelUp, TaskTunnelDown} {
		if open, err := s.tasks.HasOpen(ctx, typ, tunnelTarget); err != nil {
			return err
		} else if open {
			return errTunnelBusy
		}
	}
	return nil
}

func (s *Service) queueTunnel(ctx context.Context, actor *users.User, typ string) (*TunnelStart, error) {
	task, err := s.tasks.Enqueue(ctx, s.pool, &actor.ID, typ, tunnelTarget, struct{}{})
	if err != nil {
		return nil, err
	}
	s.tasks.Notify()
	return &TunnelStart{Task: task}, nil
}

func (s *Service) runTunnelUp(ctx context.Context, _ *tasks.Task, logf func(string, ...any)) error {
	tunnelMu.Lock()
	defer tunnelMu.Unlock()
	t, err := s.tunnelRow(ctx)
	if err != nil {
		return err
	}
	if t == nil {
		return errors.New("Cloudflare Tunnel đã được tắt")
	}
	c := cloudflare.New(t.token)
	var secret string
	if t.tunnelID != "" {
		if secret, err = c.TunnelToken(ctx, t.accountID, t.tunnelID); cloudflare.IsNotFound(err) {
			logf("Tunnel cũ không còn trên Cloudflare, tạo lại.")
			t.tunnelID = ""
		} else if err != nil {
			return err
		}
	}
	created := t.tunnelID == ""
	if created {
		logf("Tạo tunnel %s trên Cloudflare (%s)", t.tunnelName, t.accountName)
		tun, err := c.CreateTunnel(ctx, t.accountID, t.tunnelName)
		if err != nil {
			return err
		}
		if _, err := s.pool.Exec(context.WithoutCancel(ctx), `UPDATE tunnel SET tunnel_id=$1`, tun.ID); err != nil {
			return err
		}
		t.tunnelID = tun.ID
		if secret, err = c.TunnelToken(ctx, t.accountID, t.tunnelID); err != nil {
			return err
		}
	}
	panel, err := s.tunnelPanelHost(ctx)
	if err != nil {
		return err
	}
	logf("Cài cloudflared từ kho chính thức của Cloudflare và khởi động…")
	callCtx, cancel := context.WithTimeout(ctx, 25*time.Minute)
	defer cancel()
	var res agentproto.TaskLog
	if err := s.agent.Call(callCtx, agentproto.ActionTunnelUp, agentproto.TunnelParams{Token: secret, PanelHost: panel, Install: true}, &res); err != nil {
		return err
	}
	if l := strings.TrimSpace(res.Log); l != "" {
		logf("%s", l)
	}
	if failed := s.resyncWeb(ctx, logf); failed > 0 {
		logf("Cảnh báo: website của %d tài khoản trên chưa dùng được tunnel; xử lý lỗi rồi bấm Sửa chữa.", failed)
	}
	hosts, err := s.tunnelHosts(ctx)
	if err != nil {
		return err
	}
	if err := c.SetTunnelHosts(ctx, t.accountID, t.tunnelID, agentproto.TunnelService, hostNames(hosts)); err != nil {
		return err
	}
	if created && len(hosts) > 0 { // their DNS still names the lost tunnel
		logf("Trỏ lại DNS cho %d tên miền", len(hosts))
		if err := s.pointHosts(ctx, c, t, hosts); err != nil {
			return err
		}
	}
	logf("Chờ kết nối tới Cloudflare…")
	var st agentproto.TunnelStatus
	for range 30 {
		if err := s.agent.Call(ctx, agentproto.ActionTunnelStatus, nil, &st); err != nil {
			return err
		}
		if st.Connections > 0 {
			logf("Đã kết nối. Chọn tên miền cần đưa ra internet ở trang Cloudflare Tunnel.")
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
	return fmt.Errorf("cloudflared chưa kết nối được tới Cloudflare. Kiểm tra mạng và cho phép kết nối đi ra cổng 7844 (TCP và UDP)\n%s", st.Log)
}

// resyncWeb rewrites every account's websites; it returns how many failed.
func (s *Service) resyncWeb(ctx context.Context, logf func(string, ...any)) int {
	rows, err := s.pool.Query(ctx, `SELECT DISTINCT user_id FROM sites ORDER BY user_id`)
	var ids []int64
	if err == nil {
		ids, err = pgx.CollectRows(rows, pgx.RowTo[int64])
	}
	if err != nil {
		logf("LỖI: %v", err)
		return 1
	}
	if len(ids) > 0 {
		logf("Cập nhật cấu hình website của %d tài khoản", len(ids))
	}
	failed := 0
	for _, id := range ids {
		name, err := s.resyncAccount(ctx, id)
		if err != nil {
			failed++
			logf("Lỗi ở tài khoản %s: %v", name, err)
		}
	}
	return failed
}

func (s *Service) resyncAccount(ctx context.Context, id int64) (string, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	if err := s.users.WithTx(tx).LockForUpdate(ctx, id); err != nil {
		return fmt.Sprint(id), err
	}
	u, err := s.users.WithTx(tx).ByID(ctx, id)
	if errors.Is(err, users.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return fmt.Sprint(id), err
	}
	if _, err := s.syncWeb(ctx, tx, u); err != nil {
		return u.Username, err
	}
	return u.Username, tx.Commit(ctx)
}

func hostNames(hosts []tunnelHost) []string {
	out := []string{}
	for _, h := range hosts {
		out = append(out, h.name)
	}
	return out
}

// runTunnelDown undoes everything. Cloudflare refusing (a revoked token) does
// not keep the server from leaving the tunnel: what is left there is listed.
func (s *Service) runTunnelDown(ctx context.Context, _ *tasks.Task, logf func(string, ...any)) error {
	tunnelMu.Lock()
	defer tunnelMu.Unlock()
	t, err := s.tunnelRow(ctx)
	if err != nil || t == nil {
		return err
	}
	c := cloudflare.New(t.token)
	hosts, err := s.tunnelHosts(ctx)
	if err != nil {
		return err
	}
	for _, h := range hosts {
		if t.tunnelID == "" {
			break
		}
		if err := s.releaseDNS(ctx, c, t, h, true); err != nil {
			logf("Cảnh báo: hãy tự xóa bản ghi CNAME của %s trên Cloudflare (%v)", h.name, err)
		} else {
			logf("Đã gỡ DNS của %s", h.name)
		}
	}
	logf("Dừng cloudflared")
	if err := s.agent.Call(ctx, agentproto.ActionTunnelDown, nil, nil); err != nil {
		return err
	}
	if t.tunnelID != "" {
		if err := c.DeleteTunnel(ctx, t.accountID, t.tunnelID); err != nil {
			logf("Cảnh báo: hãy tự xóa tunnel %s trên Cloudflare (%v)", t.tunnelName, err)
		} else {
			logf("Đã xóa tunnel %s trên Cloudflare", t.tunnelName)
		}
	}
	s.resyncWeb(ctx, logf)
	callCtx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	if err := s.agent.Call(callCtx, agentproto.ActionTunnelPurge, nil, nil); err != nil {
		return err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	for _, q := range []string{`DELETE FROM tunnel_hosts`, `DELETE FROM tunnel`} {
		if _, err := tx.Exec(ctx, q); err != nil {
			return err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	logf("Đã tắt Cloudflare Tunnel. Máy chủ trở lại như trước khi bật.")
	return nil
}

// addressRecords are the ones a CNAME cannot stand beside.
func addressRecords(l []cloudflare.Record) []cloudflare.Record {
	return slices.DeleteFunc(l, func(r cloudflare.Record) bool { return r.Type != "A" && r.Type != "AAAA" && r.Type != "CNAME" })
}

func (t *tunnelRow) cname(name string) cloudflare.Record {
	on := true
	return cloudflare.Record{Type: "CNAME", Name: name, Content: t.target(), TTL: 1, Proxied: &on}
}

// pointsHere: also requires the proxy, without which the name does not resolve.
func (t *tunnelRow) pointsHere(l []cloudflare.Record) bool {
	return len(l) == 1 && l[0].Type == "CNAME" && strings.EqualFold(l[0].Content, t.target()) && l[0].Proxied != nil && *l[0].Proxied
}

// pointHosts makes the DNS of names that are already on point to the tunnel.
func (s *Service) pointHosts(ctx context.Context, c *cloudflare.Client, t *tunnelRow, hosts []tunnelHost) error {
	for _, h := range hosts {
		cur, err := c.Records(ctx, h.zone, h.name)
		if err != nil {
			return err
		}
		var del []string
		for _, r := range addressRecords(cur) {
			// Something the owner has put there since stays.
			if r.Type != "CNAME" || !strings.HasSuffix(strings.ToLower(r.Content), ".cfargotunnel.com") {
				del = nil
				break
			}
			del = append(del, r.ID)
		}
		if len(del) == 0 {
			continue
		}
		if err := c.Replace(ctx, h.zone, del, []cloudflare.Record{t.cname(h.name)}); err != nil {
			return err
		}
	}
	return nil
}

// releaseDNS removes the name's record if it is still ours and, if asked,
// puts back what it had replaced.
func (s *Service) releaseDNS(ctx context.Context, c *cloudflare.Client, t *tunnelRow, h tunnelHost, restore bool) error {
	cur, err := c.Records(ctx, h.zone, h.name)
	if err != nil {
		return err
	}
	var del []string
	for _, r := range addressRecords(cur) {
		if r.Type == "CNAME" && strings.EqualFold(r.Content, t.target()) {
			del = append(del, r.ID)
		}
	}
	if len(del) == 0 {
		return nil
	}
	var add []cloudflare.Record
	if restore {
		for _, r := range h.replaced {
			r.ID = ""
			add = append(add, r)
		}
	}
	return c.Replace(ctx, h.zone, del, add)
}

func (s *Service) tunnelReady(ctx context.Context) (*tunnelRow, error) {
	if err := s.tunnelIdle(ctx); err != nil {
		return nil, err
	}
	t, err := s.tunnelRow(ctx)
	if err != nil {
		return nil, err
	}
	if t == nil || t.tunnelID == "" {
		return nil, apperr.Conflict("Cloudflare Tunnel chưa được bật")
	}
	return t, nil
}

// PublishTunnel sends names through the tunnel. If some have other DNS
// records that were not confirmed for replacement, nothing is changed and
// those are returned.
func (s *Service) PublishTunnel(ctx context.Context, in TunnelPublish) ([]TunnelConflict, error) {
	if len(in.Hosts) > maxTunnelChange {
		return nil, apperr.Invalid("mỗi lần chọn tối đa %d tên miền", maxTunnelChange)
	}
	if err := s.lockTunnel(ctx); err != nil {
		return nil, err
	}
	defer tunnelMu.Unlock()
	t, err := s.tunnelReady(ctx)
	if err != nil {
		return nil, err
	}
	names, err := s.siteNames(ctx)
	if err != nil {
		return nil, err
	}
	on, err := s.tunnelHosts(ctx)
	if err != nil {
		return nil, err
	}
	var want []tunnelHost
	for _, h := range in.Hosts {
		h = strings.ToLower(strings.TrimSpace(h))
		if _, ok := names[h]; !ok {
			return nil, apperr.Invalid("không có website nào dùng tên miền %s", h)
		}
		if !slices.ContainsFunc(want, func(w tunnelHost) bool { return w.name == h }) {
			want = append(want, tunnelHost{name: h})
		}
	}
	panel := strings.ToLower(strings.TrimSpace(in.Panel))
	if panel != "" {
		if err := validate.Domain(panel); err != nil {
			return nil, apperr.Invalid("%s", err.Error())
		}
		if _, ok := names[panel]; ok {
			return nil, apperr.Conflict("tên miền %s đang được một website sử dụng", panel)
		}
		for _, h := range on {
			if h.panel && h.name != panel {
				return nil, apperr.Conflict("trang quản trị đang dùng tên miền %s, hãy gỡ tên miền đó trước", h.name)
			}
		}
		want = append(want, tunnelHost{name: panel, panel: true})
	}
	if len(want) == 0 {
		return nil, apperr.Invalid("chưa chọn tên miền nào")
	}

	c := cloudflare.New(t.token)
	zones, err := c.Zones(ctx)
	if err != nil {
		return nil, apperr.Invalid("%v", err)
	}
	zones = accountZones(zones, t.accountID)
	conflicts := []TunnelConflict{}
	done := map[string]bool{} // DNS already right
	for i := range want {
		h := &want[i]
		z := cloudflare.ZoneOf(zones, strings.TrimPrefix(h.name, "*."))
		if z == nil {
			return nil, apperr.Invalid("tên miền %s không nằm trong tài khoản Cloudflare đã kết nối", h.name)
		}
		h.zone = z.ID
		cur, err := c.Records(ctx, z.ID, h.name)
		if err != nil {
			return nil, apperr.Invalid("%v", err)
		}
		cur = addressRecords(cur)
		if done[h.name] = t.pointsHere(cur); done[h.name] || len(cur) == 0 {
			continue
		}
		h.replaced = cur
		if !slices.Contains(in.Replace, h.name) {
			cf := TunnelConflict{Hostname: h.name}
			for _, r := range cur {
				cf.Current = append(cf.Current, r.Type+" "+r.Content)
			}
			conflicts = append(conflicts, cf)
		}
	}
	if len(conflicts) > 0 {
		return conflicts, nil
	}

	// From here on the administrator closing the page must not leave it half
	// done: a DNS record could be gone without a note of what it was.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), tunnelChangeTime)
	defer cancel()

	// Ready to answer first, then DNS sends the visitors.
	if panel != "" {
		if err := s.agent.Call(ctx, agentproto.ActionTunnelUp, agentproto.TunnelParams{PanelHost: panel}, nil); err != nil {
			return nil, apperr.Agent(err)
		}
	}
	all := hostNames(on)
	for _, h := range want {
		if !slices.Contains(all, h.name) {
			all = append(all, h.name)
		}
	}
	if err := c.SetTunnelHosts(ctx, t.accountID, t.tunnelID, agentproto.TunnelService, all); err != nil {
		s.settleTunnel(ctx, c, t, panel != "")
		return nil, apperr.Invalid("%v", err)
	}
	for _, h := range want {
		var del []string
		for _, r := range h.replaced {
			del = append(del, r.ID)
		}
		// Never record our own CNAME (proxy switched off by hand) as the
		// state to go back to.
		h.replaced = slices.DeleteFunc(h.replaced, func(r cloudflare.Record) bool { return strings.EqualFold(r.Content, t.target()) })
		b, err := json.Marshal(append([]cloudflare.Record{}, h.replaced...))
		if err != nil {
			return nil, err
		}
		// Noted before DNS changes, so the old records are never lost.
		if _, err := s.pool.Exec(ctx, `INSERT INTO tunnel_hosts (hostname, panel, zone_id, replaced) VALUES ($1,$2,$3,$4)
			ON CONFLICT (hostname) DO UPDATE SET panel=$2, zone_id=$3,
				replaced = CASE WHEN $4::jsonb = '[]' THEN tunnel_hosts.replaced ELSE $4 END`, h.name, h.panel, h.zone, string(b)); err != nil {
			s.settleTunnel(ctx, c, t, panel != "")
			return nil, err
		}
		if done[h.name] {
			continue
		}
		if err := c.Replace(ctx, h.zone, del, []cloudflare.Record{t.cname(h.name)}); err != nil {
			// The answer may have been lost after Cloudflare did it. Only a
			// name that surely does not point here is forgotten again.
			cur, rerr := c.Records(ctx, h.zone, h.name)
			if rerr == nil && t.pointsHere(addressRecords(cur)) {
				continue
			}
			if rerr == nil && !slices.ContainsFunc(on, func(o tunnelHost) bool { return o.name == h.name }) {
				if _, derr := s.pool.Exec(ctx, `DELETE FROM tunnel_hosts WHERE hostname=$1`, h.name); derr != nil {
					s.log.Warn("cloudflare tunnel: undo", "err", derr)
				}
			}
			s.settleTunnel(ctx, c, t, panel != "")
			return nil, apperr.Invalid("%s: %v", h.name, err)
		}
	}
	return conflicts, nil
}

// settleTunnel puts the server and the tunnel's rules back to what the
// database says, after a change that was cut short.
func (s *Service) settleTunnel(ctx context.Context, c *cloudflare.Client, t *tunnelRow, panel bool) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	hosts, err := s.tunnelHosts(ctx)
	if err == nil {
		err = c.SetTunnelHosts(ctx, t.accountID, t.tunnelID, agentproto.TunnelService, hostNames(hosts))
	}
	if err == nil && panel {
		var name string
		if name, err = s.tunnelPanelHost(ctx); err == nil {
			err = s.agent.Call(ctx, agentproto.ActionTunnelUp, agentproto.TunnelParams{PanelHost: name}, nil)
		}
	}
	if err != nil {
		s.log.Warn("cloudflare tunnel: undo", "err", err)
	}
}

func (s *Service) UnpublishTunnel(ctx context.Context, names []string) error {
	if len(names) > maxTunnelChange {
		return apperr.Invalid("mỗi lần chọn tối đa %d tên miền", maxTunnelChange)
	}
	if err := s.lockTunnel(ctx); err != nil {
		return err
	}
	defer tunnelMu.Unlock()
	t, err := s.tunnelReady(ctx)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), tunnelChangeTime)
	defer cancel()
	return s.unpublish(ctx, t, names, true)
}

func (s *Service) unpublish(ctx context.Context, t *tunnelRow, names []string, restore bool) error {
	hosts, err := s.tunnelHosts(ctx)
	if err != nil {
		return err
	}
	c := cloudflare.New(t.token)
	left := []string{}
	panel := false
	var gone []string
	for _, h := range hosts {
		if !slices.Contains(names, h.name) {
			left = append(left, h.name)
			continue
		}
		if err := s.releaseDNS(ctx, c, t, h, restore); err != nil {
			return apperr.Invalid("%s: %v", h.name, err)
		}
		gone = append(gone, h.name)
		panel = panel || h.panel
	}
	if len(gone) == 0 {
		return nil
	}
	if err := c.SetTunnelHosts(ctx, t.accountID, t.tunnelID, agentproto.TunnelService, left); err != nil {
		return apperr.Invalid("%v", err)
	}
	if panel {
		if err := s.agent.Call(ctx, agentproto.ActionTunnelUp, agentproto.TunnelParams{}, nil); err != nil {
			return apperr.Agent(err)
		}
	}
	_, err = s.pool.Exec(context.WithoutCancel(ctx), `DELETE FROM tunnel_hosts WHERE hostname = ANY($1)`, gone)
	return err
}

// RunTunnel takes names out of the tunnel whose website has been deleted.
// While the feature is off this is one query on an empty table.
func (s *Service) RunTunnel(ctx context.Context) {
	every := 5 * time.Minute
	if d, err := time.ParseDuration(os.Getenv("XPANEL_TUNNEL_INTERVAL")); err == nil && d >= time.Second {
		every = d // tests
	}
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		if err := s.tidyTunnel(ctx); err != nil && ctx.Err() == nil {
			s.log.Warn("cloudflare tunnel", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (s *Service) tidyTunnel(ctx context.Context) error {
	if !tunnelMu.TryLock() {
		return nil
	}
	defer tunnelMu.Unlock()
	hosts, err := s.tunnelHosts(ctx)
	if err != nil || len(hosts) == 0 {
		return err
	}
	names, err := s.siteNames(ctx)
	if err != nil {
		return err
	}
	var gone []string
	for _, h := range hosts {
		if _, ok := names[h.name]; !ok && !h.panel {
			gone = append(gone, h.name)
		}
	}
	if len(gone) == 0 {
		return nil
	}
	t, err := s.tunnelReady(ctx)
	if err != nil {
		return nil // being turned on or off
	}
	return s.unpublish(ctx, t, gone, false)
}
