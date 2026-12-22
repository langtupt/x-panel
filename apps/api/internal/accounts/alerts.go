package accounts

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"xpanel/apps/api/internal/apperr"
	"xpanel/apps/api/internal/botapi"
	"xpanel/apps/api/internal/settings"
	"xpanel/apps/api/internal/users"
	"xpanel/pkg/agentproto"
)

// Alert kinds an account can receive through Telegram and Zalo. "expiry",
// "security" and "malware" also exist as e-mails.
var alertEvents = []string{"site", "disk", "ssl", "backup", "malware", "security", "expiry"}

type AlertChannel struct {
	Enabled  bool   `json:"enabled"`
	TokenSet bool   `json:"token_set"`
	ChatID   string `json:"chat_id"`
}

type AlertSettings struct {
	Telegram AlertChannel `json:"telegram"`
	Zalo     AlertChannel `json:"zalo"`
	Events   []string     `json:"events"`
}

type AlertChannelInput struct {
	Enabled bool    `json:"enabled"`
	Token   *string `json:"token"` // nil = unchanged, "" = remove
	ChatID  string  `json:"chat_id"`
}

type AlertSettingsInput struct {
	Telegram AlertChannelInput `json:"telegram"`
	Zalo     AlertChannelInput `json:"zalo"`
	Events   []string          `json:"events"`
}

type alertTarget struct {
	name  string // botapi channel
	on    bool
	token string // sealed
	chat  string
}

func (s *Service) alertTargets(ctx context.Context, userID int64) (targets []alertTarget, events []string, err error) {
	tg, za := alertTarget{name: botapi.Telegram}, alertTarget{name: botapi.Zalo}
	err = s.pool.QueryRow(ctx, `SELECT telegram_on, telegram_token, telegram_chat, zalo_on, zalo_token, zalo_chat, events
		FROM alert_channels WHERE user_id=$1`, userID).Scan(&tg.on, &tg.token, &tg.chat, &za.on, &za.token, &za.chat, &events)
	if errors.Is(err, pgx.ErrNoRows) {
		events, err = slices.Clone(alertEvents), nil
	}
	return []alertTarget{tg, za}, events, err
}

func (s *Service) AlertSettings(ctx context.Context, actor *users.User) (*AlertSettings, error) {
	t, events, err := s.alertTargets(ctx, actor.ID)
	if err != nil {
		return nil, err
	}
	view := func(t alertTarget) AlertChannel {
		return AlertChannel{Enabled: t.on, TokenSet: t.token != "", ChatID: t.chat}
	}
	return &AlertSettings{Telegram: view(t[0]), Zalo: view(t[1]), Events: events}, nil
}

var alertChannelNames = map[string]string{botapi.Telegram: "Telegram", botapi.Zalo: "Zalo Bot"}

// mergeChannel applies an update to a stored channel.
func (s *Service) mergeChannel(t *alertTarget, in AlertChannelInput) error {
	name := alertChannelNames[t.name]
	if in.Token != nil {
		tok := strings.TrimSpace(*in.Token)
		if tok != "" && !botapi.ValidToken(t.name, tok) {
			return apperr.Invalid("bot token %s không hợp lệ", name)
		}
		sealed, err := s.seal(tok)
		if err != nil {
			return err
		}
		t.token = sealed
	}
	t.chat = strings.TrimSpace(in.ChatID)
	if t.chat != "" && !botapi.ValidChat(t.name, t.chat) {
		return apperr.Invalid("chat ID %s không hợp lệ", name)
	}
	t.on = in.Enabled
	if t.on && (t.token == "" || t.chat == "") {
		return apperr.Invalid("nhập bot token và chat ID %s trước khi bật", name)
	}
	return nil
}

func (s *Service) SaveAlertSettings(ctx context.Context, actor *users.User, in AlertSettingsInput) (*AlertSettings, error) {
	t, _, err := s.alertTargets(ctx, actor.ID)
	if err != nil {
		return nil, err
	}
	if err := s.mergeChannel(&t[0], in.Telegram); err != nil {
		return nil, err
	}
	if err := s.mergeChannel(&t[1], in.Zalo); err != nil {
		return nil, err
	}
	events := []string{}
	for _, e := range in.Events {
		if !slices.Contains(alertEvents, e) {
			return nil, apperr.Invalid("loại cảnh báo không hợp lệ")
		}
		if !slices.Contains(events, e) {
			events = append(events, e)
		}
	}
	if _, err := s.pool.Exec(ctx, `INSERT INTO alert_channels
		(user_id, telegram_on, telegram_token, telegram_chat, zalo_on, zalo_token, zalo_chat, events)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
		ON CONFLICT (user_id) DO UPDATE SET telegram_on=$2, telegram_token=$3, telegram_chat=$4, zalo_on=$5, zalo_token=$6,
			zalo_chat=$7, events=$8, updated_at=now()`,
		actor.ID, t[0].on, t[0].token, t[0].chat, t[1].on, t[1].token, t[1].chat, events); err != nil {
		return nil, err
	}
	return s.AlertSettings(ctx, actor)
}

type AlertTestInput struct {
	Channel string  `json:"channel"`
	Token   *string `json:"token"` // nil = the saved one
	ChatID  string  `json:"chat_id"`
}

// alertToken returns the token typed in the form, or the saved one.
func (s *Service) alertToken(ctx context.Context, actor *users.User, in AlertTestInput) (string, error) {
	name, ok := alertChannelNames[in.Channel]
	if !ok {
		return "", apperr.Invalid("kênh cảnh báo không hợp lệ")
	}
	if in.Token != nil {
		tok := strings.TrimSpace(*in.Token)
		if !botapi.ValidToken(in.Channel, tok) {
			return "", apperr.Invalid("bot token %s không hợp lệ", name)
		}
		return tok, nil
	}
	targets, _, err := s.alertTargets(ctx, actor.ID)
	if err != nil {
		return "", err
	}
	for _, t := range targets {
		if t.name == in.Channel && t.token != "" {
			return s.secrets.Open(t.token)
		}
	}
	return "", apperr.Invalid("chưa có bot token %s", name)
}

// TestAlert sends a test message to a channel.
func (s *Service) TestAlert(ctx context.Context, actor *users.User, in AlertTestInput) error {
	tok, err := s.alertToken(ctx, actor, in)
	if err != nil {
		return err
	}
	chat := strings.TrimSpace(in.ChatID)
	if !botapi.ValidChat(in.Channel, chat) {
		return apperr.Invalid("chat ID %s không hợp lệ", alertChannelNames[in.Channel])
	}
	if err := botapi.Send(ctx, in.Channel, tok, chat, s.alertText(ctx, "", "Tin nhắn thử",
		"Kênh cảnh báo của tài khoản "+actor.Username+" đã hoạt động.")); err != nil {
		return apperr.Invalid("gửi thử thất bại: %v", err)
	}
	return nil
}

// AlertChats lists who recently wrote to the bot, to pick the chat ID from.
func (s *Service) AlertChats(ctx context.Context, actor *users.User, in AlertTestInput) ([]botapi.Chat, error) {
	tok, err := s.alertToken(ctx, actor, in)
	if err != nil {
		return nil, err
	}
	chats, err := botapi.Chats(ctx, in.Channel, tok)
	if err != nil {
		return nil, apperr.Invalid("không lấy được danh sách: %v", err)
	}
	return chats, nil
}

func (s *Service) alertText(ctx context.Context, kind, title, body string) string {
	icon := "🔔"
	switch kind {
	case "site", "malware", "backup":
		icon = "🚨"
	case "disk", "ssl", "security":
		icon = "⚠️"
	case "ok":
		icon = "✅"
	}
	text := icon + " " + title + "\n" + body
	if h, _ := settings.NewRepo(s.pool).Get(ctx, settings.PanelDomain); h != "" {
		text += "\n— X-Panel · " + h
	} else if h, err := os.Hostname(); err == nil {
		text += "\n— X-Panel · " + h
	}
	return text
}

// At most this many bot messages are being sent at once.
var alertSlots = make(chan struct{}, 8)

// pushAlert sends the notification to the bots of one account in the
// background: a slow bot server must never hold up the caller.
func (s *Service) pushAlert(ctx context.Context, userID int64, kind, title, body string, recovered bool) {
	targets, events, err := s.alertTargets(ctx, userID)
	if err != nil {
		s.log.Warn("alert channels", "err", err)
		return
	}
	if !slices.Contains(events, kind) {
		return
	}
	icon := kind
	if recovered {
		icon = "ok"
	}
	var text string
	for _, t := range targets {
		if !t.on {
			continue
		}
		tok, err := s.secrets.Open(t.token)
		if err != nil {
			s.log.Warn("alert token", "user_id", userID, "err", err)
			continue
		}
		if text == "" {
			text = s.alertText(ctx, icon, title, body)
		}
		go func() {
			alertSlots <- struct{}{}
			defer func() { <-alertSlots }()
			for attempt := 0; ; attempt++ {
				ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
				err := botapi.Send(ctx, t.name, tok, t.chat, text)
				cancel()
				if err == nil {
					return
				}
				var be *botapi.Error
				final := errors.As(err, &be) && be.Code < 500 && be.Code != http.StatusTooManyRequests
				if final || attempt == 2 {
					s.log.Warn("alert not delivered", "channel", t.name, "user_id", userID, "err", err)
					return
				}
				time.Sleep(time.Duration(5+20*attempt) * time.Second)
			}
		}()
	}
}

// record stores the in-panel notification of one account and sends it to its bots.
func (s *Service) record(ctx context.Context, userID int64, kind, title, body, link string, recovered bool) {
	if _, err := s.pool.Exec(ctx, `INSERT INTO notifications (user_id, kind, title, body, link) VALUES ($1,$2,$3,$4,$5)`,
		userID, kind, title, body, link); err != nil {
		s.log.Warn("notification", "err", err)
	}
	s.pushAlert(ctx, userID, kind, title, body, recovered)
}

// --- problem tracking ----------------------------------------------------

// alertFail counts one more failure of key and reports whether to tell now:
// after `need` failures in a row, then again every `repeat` (0 = never).
func (s *Service) alertFail(ctx context.Context, key string, userID *int64, need int, repeat time.Duration) bool {
	var fails int
	var alerted *time.Time
	if err := s.pool.QueryRow(ctx, `INSERT INTO alert_states (key, user_id) VALUES ($1,$2)
		ON CONFLICT (key) DO UPDATE SET fails=LEAST(alert_states.fails+1, 1000000), updated_at=now()
		RETURNING fails, alerted_at`, key, userID).Scan(&fails, &alerted); err != nil {
		s.log.Warn("alert state", "key", key, "err", err)
		return false
	}
	if fails < need || alerted != nil && (repeat == 0 || time.Since(*alerted) < repeat) {
		return false
	}
	_, err := s.pool.Exec(ctx, `UPDATE alert_states SET alerted_at=now() WHERE key=$1`, key)
	return err == nil
}

// alertClear forgets key and reports whether its problem had been told.
func (s *Service) alertClear(ctx context.Context, key string) bool {
	var told bool
	err := s.pool.QueryRow(ctx, `DELETE FROM alert_states WHERE key=$1 RETURNING alerted_at IS NOT NULL`, key).Scan(&told)
	return err == nil && told
}

// RunAlerts watches websites, disk space and certificates.
func (s *Service) RunAlerts(ctx context.Context) {
	interval := 3 * time.Minute
	// End-to-end tests check faster.
	if d, err := time.ParseDuration(os.Getenv("XPANEL_ALERT_INTERVAL")); err == nil && d >= time.Second {
		interval = d
	}
	// Right after a boot the websites may still be starting.
	wait := time.NewTimer(min(interval, time.Minute))
	defer wait.Stop()
	tick := time.NewTicker(interval)
	defer tick.Stop()
	select {
	case <-ctx.Done():
		return
	case <-wait.C:
	}
	for {
		for name, check := range map[string]func(context.Context) error{
			"sites": s.checkSites, "disk": s.checkDisk, "certificates": s.checkCertificates} {
			if err := check(ctx); err != nil && ctx.Err() == nil {
				s.log.Warn("alert check", "check", name, "err", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// inbox groups lines by the account that will read them, so an outage of the
// whole server is one message, not one per website.
type inbox map[int64][]string

func (b inbox) add(line string, owner int64, parent *int64) {
	b[owner] = append(b[owner], line)
	if parent != nil && *parent != owner {
		b[*parent] = append(b[*parent], line)
	}
}

func listLines(l []string) string {
	const most = 15
	if len(l) > most {
		return strings.Join(l[:most], "\n") + fmt.Sprintf("\n… và %d mục khác", len(l)-most)
	}
	return strings.Join(l, "\n")
}

func (s *Service) flush(ctx context.Context, b inbox, kind, title, link string, recovered bool) {
	for id, lines := range b {
		s.record(ctx, id, kind, title, listLines(lines), link, recovered)
	}
}

type probeSite struct {
	id     int64
	domain string
	https  bool
	owner  int64
	parent *int64
	down   string // reason, "" = up
}

// probeAddr is where this server's nginx listens. The panel never connects
// to addresses a customer's DNS chooses.
var probeAddr = "127.0.0.1"

var probeClient = &http.Client{
	Timeout: 20 * time.Second,
	Transport: &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			_, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, net.JoinHostPort(probeAddr, port))
		},
		// Expiring certificates have their own alert; self-signed ones are fine here.
		TLSClientConfig:   &tls.Config{InsecureSkipVerify: true},
		DisableKeepAlives: true,
	},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// probe asks the local nginx for the front page. A server error or no
// answer means down; redirects, 404 and login pages are answers.
func probe(ctx context.Context, domain string, https bool) string {
	scheme := "http"
	if https {
		scheme = "https"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, scheme+"://"+domain+"/", nil)
	if err != nil {
		return "tên miền không hợp lệ"
	}
	req.Header.Set("User-Agent", "X-Panel-Monitor")
	res, err := probeClient.Do(req)
	if err != nil {
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			return "không phản hồi (quá 20 giây)"
		}
		return "không kết nối được web server"
	}
	res.Body.Close()
	if res.StatusCode >= 500 {
		return fmt.Sprintf("lỗi HTTP %d", res.StatusCode)
	}
	return ""
}

// checkSites probes the websites whose owner or parent asked for "site"
// alerts; nobody else's websites get extra requests.
func (s *Service) checkSites(ctx context.Context) error {
	rows, err := s.pool.Query(ctx, `SELECT s.id, s.domain, s.ssl_status='active', u.id, u.parent_id
		FROM sites s JOIN users u ON u.id=s.user_id
		WHERE u.status='active' AND u.bw_blocked_month IS NULL AND EXISTS (
			SELECT 1 FROM alert_channels c WHERE c.user_id IN (u.id, u.parent_id)
				AND (c.telegram_on OR c.zalo_on) AND 'site' = ANY(c.events))
		ORDER BY s.domain`)
	if err != nil {
		return err
	}
	var list []*probeSite
	for rows.Next() {
		p := &probeSite{}
		if err := rows.Scan(&p.id, &p.domain, &p.https, &p.owner, &p.parent); err != nil {
			rows.Close()
			return err
		}
		list = append(list, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	var wg sync.WaitGroup
	slots := make(chan struct{}, 8)
	for _, p := range list {
		wg.Add(1)
		slots <- struct{}{}
		go func() {
			defer func() { <-slots; wg.Done() }()
			p.down = probe(ctx, p.domain, p.https)
		}()
	}
	wg.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	down, up := inbox{}, inbox{}
	keys := []string{}
	for _, p := range list {
		key := fmt.Sprintf("site:%d", p.id)
		keys = append(keys, key)
		if p.down != "" {
			// Two failures in a row: a reload or a deploy is not an outage.
			if s.alertFail(ctx, key, &p.owner, 2, 0) {
				down.add(p.domain+": "+p.down, p.owner, p.parent)
			}
		} else if s.alertClear(ctx, key) {
			up.add(p.domain, p.owner, p.parent)
		}
	}
	// Deleted, suspended or no longer watched websites.
	if _, err := s.pool.Exec(ctx, `DELETE FROM alert_states WHERE key LIKE 'site:%' AND NOT (key = ANY($1))`, keys); err != nil {
		return err
	}
	s.flush(ctx, down, "site", "Website không truy cập được", "/sites/", false)
	s.flush(ctx, up, "site", "Website đã hoạt động trở lại", "/sites/", true)
	return nil
}

const (
	diskAlertPct = 90
	diskClearPct = 85 // lower, so usage around the limit does not flap
)

// diskState turns a fill level into "full", "ok" or "" (in between: no change).
func diskState(used, total uint64) string {
	switch {
	case total == 0:
		return "ok"
	case used*100 >= total*diskAlertPct:
		return "full"
	case used*100 < total*diskClearPct:
		return "ok"
	}
	return ""
}

func (s *Service) admins(ctx context.Context) ([]int64, error) {
	rows, err := s.pool.Query(ctx, `SELECT id FROM users WHERE role='admin' AND status='active'`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}

func (s *Service) checkDisk(ctx context.Context) error {
	var info agentproto.SystemInfo
	if err := s.agent.Call(ctx, agentproto.ActionSystemInfo, nil, &info); err != nil {
		return err
	}
	admins, err := s.admins(ctx)
	if err != nil {
		return err
	}
	// Blocks reserved for root count as used: customers cannot write to them.
	used := info.DiskTotalMB - min(info.DiskAvailableMB, info.DiskTotalMB)
	switch diskState(used, info.DiskTotalMB) {
	case "full":
		if s.alertFail(ctx, "disk:server", nil, 1, 24*time.Hour) {
			for _, id := range admins {
				s.record(ctx, id, "disk", "Ổ đĩa máy chủ sắp đầy", fmt.Sprintf("Đã dùng %d%%, còn trống %.1f GB.",
					used*100/info.DiskTotalMB, float64(info.DiskAvailableMB)/1024), "/dashboard/", false)
			}
		}
	case "ok":
		if s.alertClear(ctx, "disk:server") {
			for _, id := range admins {
				s.record(ctx, id, "disk", "Ổ đĩa máy chủ đã đủ chỗ trống", fmt.Sprintf("Còn trống %.1f GB.",
					float64(info.DiskAvailableMB)/1024), "/dashboard/", true)
			}
		}
	}

	var quota agentproto.QuotaReport
	if err := s.agent.Call(ctx, agentproto.ActionQuotaReport, nil, &quota); err != nil || !quota.Enabled {
		return err
	}
	type account struct {
		id      int64
		name    string
		parent  *int64
		limitMB int
	}
	rows, err := s.pool.Query(ctx, `SELECT u.id, u.username, u.parent_id, p.disk_mb FROM users u JOIN packages p ON p.id=u.package_id
		WHERE u.role='user' AND u.linux_uid IS NOT NULL AND p.disk_mb > 0`)
	if err != nil {
		return err
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (a account, err error) {
		return a, r.Scan(&a.id, &a.name, &a.parent, &a.limitMB)
	})
	if err != nil {
		return err
	}
	full, ok := inbox{}, inbox{}
	for _, a := range list {
		mail, err := mailAllocMB(ctx, s.pool, a.name)
		if err != nil {
			return err
		}
		limit := filesQuotaMB(a.limitMB, mail)
		used := quota.Users[a.name].DiskUsedMB
		key := fmt.Sprintf("disk:%d", a.id)
		switch diskState(uint64(max(used, 0)), uint64(max(limit, 0))) {
		case "full":
			if s.alertFail(ctx, key, &a.id, 1, 7*24*time.Hour) {
				full.add(fmt.Sprintf("%s: %d/%d MB (%d%%)", a.name, used, limit, used*100/limit), a.id, a.parent)
			}
		case "ok":
			if s.alertClear(ctx, key) {
				ok.add(fmt.Sprintf("%s: %d/%d MB", a.name, used, limit), a.id, a.parent)
			}
		}
	}
	s.flush(ctx, full, "disk", "Tài khoản sắp hết dung lượng", "/stats/", false)
	s.flush(ctx, ok, "disk", "Tài khoản đã đủ dung lượng", "/stats/", true)
	return nil
}

// certStage is how urgent a certificate's expiry is: "" (fine), "14", "3" or "0" (expired).
func certStage(expires, now time.Time) string {
	left := expires.Sub(now)
	switch {
	case left <= 0:
		return "0"
	case left <= 3*24*time.Hour:
		return "3"
	case left <= 14*24*time.Hour:
		return "14"
	}
	return ""
}

func certLine(name string, expires, now time.Time) string {
	if !expires.After(now) {
		return name + ": đã hết hạn ngày " + expires.Format("02/01/2006")
	}
	return fmt.Sprintf("%s: còn %d ngày (%s)", name, int(expires.Sub(now).Hours()/24), expires.Format("02/01/2006"))
}

// panelCertName names the panel's certificate; Let's Encrypt ones have an
// empty subject and only list their names.
func panelCertName(p *agentproto.PanelSSLInfo) string {
	name := p.Subject
	if len(p.Names) > 0 {
		name = p.Names[0]
	}
	return strings.TrimSpace("Trang quản trị " + name)
}

// checkCertificates warns 14 and 3 days before a certificate ends, and when
// it has. Let's Encrypt ones renew at 30 days: reaching 14 means renewal fails.
func (s *Service) checkCertificates(ctx context.Context) error {
	now := time.Now()
	rows, err := s.pool.Query(ctx, `SELECT s.id, s.domain, s.ssl_type, s.ssl_expires_at, u.id, u.parent_id
		FROM sites s JOIN users u ON u.id=s.user_id
		WHERE s.ssl_status='active' AND s.ssl_expires_at < $1 AND u.status='active' ORDER BY s.domain`, now.Add(14*24*time.Hour))
	if err != nil {
		return err
	}
	type cert struct {
		id      int64
		domain  string
		typ     string
		expires time.Time
		owner   int64
		parent  *int64
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (c cert, err error) {
		return c, r.Scan(&c.id, &c.domain, &c.typ, &c.expires, &c.owner, &c.parent)
	})
	if err != nil {
		return err
	}
	due := inbox{}
	keys := []string{}
	for _, c := range list {
		// The stage is part of the key: each one is told once.
		key := fmt.Sprintf("ssl:%d:%d:%s", c.id, c.expires.Unix(), certStage(c.expires, now))
		keys = append(keys, key)
		if s.alertFail(ctx, key, &c.owner, 1, 0) {
			line := certLine(c.domain, c.expires, now)
			if c.typ == "letsencrypt" || c.typ == "" {
				line += ", tự gia hạn không thành công (xem Tác vụ)"
			}
			due.add(line, c.owner, c.parent)
		}
	}
	var panel agentproto.PanelSSLInfo
	if err := s.agent.Call(ctx, agentproto.ActionPanelSSLInfo, nil, &panel); err == nil && !panel.SelfSigned && !panel.NotAfter.IsZero() {
		if stage := certStage(panel.NotAfter, now); stage != "" {
			key := fmt.Sprintf("ssl:panel:%d:%s", panel.NotAfter.Unix(), stage)
			keys = append(keys, key)
			if s.alertFail(ctx, key, nil, 1, 0) {
				admins, err := s.admins(ctx)
				if err != nil {
					return err
				}
				for _, id := range admins {
					due[id] = append(due[id], certLine(panelCertName(&panel), panel.NotAfter, now))
				}
			}
		}
	} else if err != nil {
		keys = append(keys, "ssl:panel:unknown")
	}
	if _, err := s.pool.Exec(ctx, `DELETE FROM alert_states WHERE key LIKE 'ssl:%' AND NOT (key = ANY($1))`, keys); err != nil {
		return err
	}
	s.flush(ctx, due, "ssl", "Chứng chỉ SSL sắp hết hạn", "/ssl/", false)
	return nil
}

// backupResult reports a failed backup (at most once a day) and the first
// good one after it.
func (s *Service) backupResult(ctx context.Context, u *users.User, err error) {
	key := fmt.Sprintf("backup:%d", u.ID)
	b := inbox{}
	if err == nil {
		if s.alertClear(ctx, key) {
			b.add("Tài khoản "+u.Username+" đã sao lưu thành công.", u.ID, u.ParentID)
			s.flush(ctx, b, "backup", "Sao lưu đã hoạt động trở lại", "/backups/", true)
		}
		return
	}
	if s.alertFail(ctx, key, &u.ID, 1, 24*time.Hour) {
		msg := []rune(strings.TrimSpace(err.Error()))
		if len(msg) > 300 {
			msg = append(msg[:300], '…')
		}
		b.add("Tài khoản "+u.Username+": "+string(msg), u.ID, u.ParentID)
		s.flush(ctx, b, "backup", "Sao lưu thất bại", "/backups/", false)
	}
}
