package guard

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"

	"xpanel/apps/agent/internal/accounts"
	"xpanel/apps/agent/internal/cron"
	"xpanel/apps/agent/internal/firewall"
	"xpanel/apps/agent/internal/nginxctl"
	"xpanel/apps/agent/internal/run"
	"xpanel/pkg/agentproto"
)

const (
	maxPerHour  = 30  // automatic actions other than bans
	maxBansHour = 200 //
	lightMax    = 24 * 3600
	strongMax   = 7 * 24 * 3600
	strongStd   = 6 * 3600
	nginxFile   = "/etc/nginx/conf.d/xpanel-guard.conf"
	table       = "xpanel_guard"
)

var (
	domainRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]{0,251}[a-z0-9])?$`)
	unitRe   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9:_.@-]{0,200}\.(service|timer|socket)$`)
	senderRe = regexp.MustCompile(`^[A-Za-z0-9._%+=-]{1,64}@[A-Za-z0-9.-]{1,253}$`)
	queueRe  = regexp.MustCompile(`^[A-Za-z0-9]{5,30}$`)
)

func undoable(kind string) bool { return kind != agentproto.GuardKillProcess }

func newID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func hourly(l []time.Time, now time.Time) []time.Time {
	var out []time.Time
	for _, t := range l {
		if now.Sub(t) < time.Hour {
			out = append(out, t)
		}
	}
	return out
}

func (g *Guard) paused() bool {
	g.recent, g.bans = hourly(g.recent, g.now()), hourly(g.bans, g.now())
	return len(g.recent) >= maxPerHour || len(g.bans) >= maxBansHour
}

// exhausted limits what is done without a person in an hour. Bans have their
// own allowance, so that a botnet cannot use up the rest, and stopping a
// process a sensor flagged is never refused.
func (g *Guard) exhausted(a agentproto.GuardAction) bool {
	g.paused() // drops old entries
	switch {
	case a.Kind == agentproto.GuardBanIP:
		return len(g.bans) >= maxBansHour
	case a.Kind == agentproto.GuardKillProcess && a.By == "reflex":
		return false
	}
	return len(g.recent) >= maxPerHour
}

// Act is the API's entry: an administrator's decision or the AI's.
func (g *Guard) Act(ctx context.Context, a agentproto.GuardAction) (agentproto.GuardAction, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	a.At, a.Expires, a.Undone, a.Result, a.ID = time.Time{}, nil, nil, "", ""
	switch a.By {
	case "admin":
	case "ai":
		if !g.active() {
			return a, errors.New("bộ bảo vệ đang tắt")
		}
		if g.cfg.Mode == agentproto.GuardObserve || agentproto.GuardStrong(a.Kind) && g.cfg.Mode != agentproto.GuardAuto {
			return a, errors.New("chế độ hiện tại cần quản trị viên duyệt hành động này")
		}
	default:
		return a, errors.New("không rõ ai quyết định hành động")
	}
	done, err := g.do(ctx, a)
	g.save()
	if err != nil {
		return a, err
	}
	return *done, nil
}

// do checks the limits and carries out one action. Callers hold g.mu.
func (g *Guard) do(ctx context.Context, a agentproto.GuardAction) (*agentproto.GuardAction, error) {
	now := g.now()
	auto := a.By != "admin"
	if auto && g.exhausted(a) {
		if e := g.emit(agentproto.GuardEvent{Kind: "paused", Severity: "high", Key: "paused",
			Detail: "quá nhiều hành động tự động trong một giờ: tạm dừng tự xử lý, chờ quản trị viên"}); e != nil {
			g.log.Error("guard paused itself")
		}
		return nil, errors.New("đã quá số hành động tự động trong một giờ")
	}
	for _, b := range g.actions {
		if b.Undone == nil && undoable(b.Kind) && sameTarget(*b, a) {
			return nil, errors.New("hành động này đang có hiệu lực")
		}
	}
	switch {
	case a.Kind == agentproto.GuardStopUnit, a.Kind == agentproto.GuardDisableKey:
		a.Seconds = 0 // never comes back by itself
	case agentproto.GuardStrong(a.Kind):
		if a.Seconds <= 0 {
			a.Seconds = strongStd
		}
		a.Seconds = min(a.Seconds, strongMax)
	default:
		if a.Seconds <= 0 {
			a.Seconds = 3600
		}
		a.Seconds = min(a.Seconds, lightMax)
	}
	a.ID, a.At, a.Reason = newID(), now, clip(clean(a.Reason), 300)
	if a.Seconds > 0 && undoable(a.Kind) {
		t := now.Add(time.Duration(a.Seconds) * time.Second)
		a.Expires = &t
	}
	before := health(ctx)
	if err := g.apply(ctx, &a); err != nil {
		g.log.Warn("guard action refused or failed", "kind", a.Kind, "by", a.By, "err", err)
		return nil, err
	}
	g.actions[a.ID] = &a
	if auto {
		if a.Kind == agentproto.GuardBanIP {
			g.bans = append(g.bans, now)
		} else if a.Kind != agentproto.GuardKillProcess || a.By != "reflex" {
			g.recent = append(g.recent, now)
		}
	}
	g.log.Warn("guard action", "id", a.ID, "kind", a.Kind, "by", a.By, "user", a.User, "ip", a.IP, "domain", a.Domain, "pid", a.PID, "unit", a.Unit)
	if undoable(a.Kind) && a.Kind != agentproto.GuardBanIP {
		if bad := worse(before, health(ctx)); bad != "" {
			err := g.undo(ctx, &a)
			return nil, fmt.Errorf("đã hoàn tác vì %s ngừng hoạt động (%v)", bad, err)
		}
	}
	return &a, nil
}

func sameTarget(a, b agentproto.GuardAction) bool {
	return a.Kind == b.Kind && a.IP == b.IP && a.User == b.User && a.Domain == b.Domain && a.PID == b.PID && a.Unit == b.Unit &&
		a.Sender == b.Sender && a.Key == b.Key
}

// health tells which essential services run.
func health(ctx context.Context) map[string]bool {
	out := map[string]bool{}
	for _, u := range []string{"nginx", "ssh", "postgresql"} {
		out[u] = run.Cmd(ctx, "systemctl", "is-active", "--quiet", u) == nil
	}
	return out
}

func worse(before, after map[string]bool) string {
	for u, ok := range before {
		if ok && !after[u] {
			return u
		}
	}
	return ""
}

func (g *Guard) apply(ctx context.Context, a *agentproto.GuardAction) error {
	switch a.Kind {
	case agentproto.GuardBanIP:
		if why := g.protected(a.IP); why != "" {
			return fmt.Errorf("không chặn %s: %s", a.IP, why)
		}
		return firewall.Ban(ctx, agentproto.FirewallBanParams{IP: a.IP, Seconds: a.Seconds, Reason: "guard: " + a.Reason})
	case agentproto.GuardLimitSite:
		if !domainRe.MatchString(a.Domain) {
			return errors.New("tên miền không hợp lệ")
		}
		if _, err := os.Stat(filepath.Join(logDir, a.Domain+".access.log")); err != nil {
			return errors.New("không có website này trên máy chủ")
		}
		return g.syncLimits(ctx, a, "")
	case agentproto.GuardKillProcess:
		return g.kill(a)
	case agentproto.GuardBlockEgress:
		if _, err := accounts.Managed(a.User); err != nil {
			return err
		}
		return g.syncEgress(ctx, a, "")
	case agentproto.GuardStopCron:
		if _, err := accounts.Managed(a.User); err != nil {
			return err
		}
		return cron.SetActive(ctx, a.User, false)
	case agentproto.GuardHoldMail:
		if !senderRe.MatchString(a.Sender) {
			return errors.New("người gửi không hợp lệ")
		}
		n, err := holdMail(ctx, a.Sender, true)
		a.Result = fmt.Sprintf("đã giữ %d thư", n)
		return err
	case agentproto.GuardDisableKey:
		return g.disableKey(a)
	case agentproto.GuardStopUnit:
		return g.stopUnit(ctx, a)
	}
	return errors.New("hành động không có trong danh mục")
}

// Undo reverts one action (an administrator's request).
func (g *Guard) Undo(ctx context.Context, p agentproto.GuardRef) (agentproto.GuardAction, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	a, ok := g.actions[p.ID]
	if !ok || a.Undone != nil || !undoable(a.Kind) {
		return agentproto.GuardAction{}, errors.New("hành động không còn hiệu lực hoặc không hoàn tác được")
	}
	err := g.undo(ctx, a)
	g.save()
	return *a, err
}

func (g *Guard) undo(ctx context.Context, a *agentproto.GuardAction) error {
	var err error
	switch a.Kind {
	case agentproto.GuardBanIP:
		_, err = firewall.Unban(ctx, agentproto.FirewallBanParams{IP: a.IP})
	case agentproto.GuardLimitSite:
		err = g.syncLimits(ctx, nil, a.ID)
	case agentproto.GuardBlockEgress:
		err = g.syncEgress(ctx, nil, a.ID)
	case agentproto.GuardStopCron:
		if _, e := accounts.Managed(a.User); e == nil && !accounts.Locked(a.User) {
			err = cron.SetActive(ctx, a.User, true)
		}
	case agentproto.GuardHoldMail:
		_, err = holdMail(ctx, a.Sender, false)
	case agentproto.GuardDisableKey:
		err = restoreKey(a)
	case agentproto.GuardStopUnit:
		err = restoreUnit(ctx, a)
	}
	if err != nil {
		return err
	}
	t := g.now()
	a.Undone = &t
	g.log.Warn("guard action undone", "id", a.ID, "kind", a.Kind)
	return nil
}

// expire undoes actions whose time is over and keeps repeating ones going.
func (g *Guard) expire(ctx context.Context) {
	for _, a := range g.actions {
		if a.Undone != nil || !undoable(a.Kind) {
			continue
		}
		if a.Expires == nil || g.now().Before(*a.Expires) {
			if a.Kind == agentproto.GuardHoldMail && !off() {
				_, _ = holdMail(ctx, a.Sender, true) // mail queued since
			}
			continue
		}
		if a.Kind == agentproto.GuardBanIP {
			a.Undone = a.Expires // the firewall lifts it by itself
			continue
		}
		if err := g.undo(ctx, a); err != nil {
			g.log.Error("guard undo", "id", a.ID, "kind", a.Kind, "err", err)
		}
	}
}

// restore puts rules that live in memory back after a restart.
func (g *Guard) restore(ctx context.Context) {
	if err := g.syncEgress(ctx, nil, ""); err != nil {
		g.log.Error("guard egress", "err", err)
	}
	if err := g.syncLimits(ctx, nil, ""); err != nil {
		g.log.Error("guard limits", "err", err)
	}
}

// targets lists what is under kind now, plus add, without the action skip.
func (g *Guard) targets(kind string, add *agentproto.GuardAction, skip string, field func(agentproto.GuardAction) string) []string {
	seen := map[string]bool{}
	for _, a := range g.actions {
		if a.Kind == kind && a.Undone == nil && a.ID != skip {
			seen[field(*a)] = true
		}
	}
	if add != nil {
		seen[field(*add)] = true
	}
	var out []string
	for t := range seen {
		out = append(out, t)
	}
	sort.Strings(out)
	return out
}

// limitConf gives every visitor of the listed websites 5 requests a second,
// after a burst large enough for one page with its images.
func limitConf(domains []string) string {
	if len(domains) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("# Managed by X-Panel (guard): websites under attack.\nmap $server_name $xp_guard_key {\n    default \"\";\n")
	for _, d := range domains {
		fmt.Fprintf(&b, "    %s $binary_remote_addr;\n", d)
	}
	b.WriteString("}\nlimit_req_zone $xp_guard_key zone=xp_guard:10m rate=5r/s;\nlimit_req zone=xp_guard burst=60 nodelay;\n")
	return b.String()
}

func (g *Guard) syncLimits(ctx context.Context, add *agentproto.GuardAction, skip string) error {
	conf := limitConf(g.targets(agentproto.GuardLimitSite, add, skip, func(a agentproto.GuardAction) string { return a.Domain }))
	old, _ := os.ReadFile(nginxFile)
	if string(old) == conf {
		return nil
	}
	put := func(s string) error {
		if s == "" {
			if err := os.Remove(nginxFile); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			return nil
		}
		return os.WriteFile(nginxFile, []byte(s), 0o644)
	}
	if err := put(conf); err != nil {
		return err
	}
	err := run.Cmd(ctx, "nginx", "-t")
	if err == nil {
		err = nginxctl.Reload(ctx)
	}
	if err != nil {
		_ = put(string(old))
		_ = nginxctl.Reload(ctx)
	}
	return err
}

// egressRules rejects connections the listed accounts open to other
// machines. Answers to visitors and connections inside the server go on.
func egressRules(uids []string) string {
	s := fmt.Sprintf("add table inet %[1]s\ndelete table inet %[1]s\n", table)
	if len(uids) == 0 {
		return s
	}
	return s + fmt.Sprintf(`table inet %s {
	chain output {
		type filter hook output priority -1; policy accept;
		oifname "lo" accept
		ct direction reply accept
		meta skuid { %s } counter reject
	}
}
`, table, strings.Join(uids, ", "))
}

func (g *Guard) syncEgress(ctx context.Context, add *agentproto.GuardAction, skip string) error {
	var uids []string
	for _, name := range g.targets(agentproto.GuardBlockEgress, add, skip, func(a agentproto.GuardAction) string { return a.User }) {
		if u, err := accounts.Managed(name); err == nil {
			uids = append(uids, u.Uid)
		}
	}
	return run.CmdStdin(ctx, egressRules(uids), "nft", "-f", "-")
}

// kill stops a process and everything it started. Allowed for processes of
// hosting accounts, and for others only while a sensor flags them.
func (g *Guard) kill(a *agentproto.GuardAction) error {
	users := hostingUsers()
	all := readProcs("/proc", users)
	p, ok := all[a.PID]
	if !ok || a.PID <= 1 {
		return errors.New("tiến trình không còn chạy")
	}
	if a.Start == "" || p.Start != a.Start {
		return errors.New("số hiệu tiến trình đã thuộc về chương trình khác")
	}
	if a.User != "" && p.User != a.User {
		return errors.New("tiến trình không thuộc tài khoản này")
	}
	if p.User == "" {
		if kind, sev, _ := classify(p, all); kind == "" || sev != "high" || systemExe(p.Exe) && !shellComm.MatchString(filepath.Base(p.Exe)) {
			return errors.New("không dừng tiến trình của hệ thống")
		}
	}
	dir := filepath.Join(stateDir, "held", a.ID)
	keepBinary(dir, p)
	n := 0
	// Freeze first, so the tree cannot respawn itself while it is stopped.
	ids := tree(a.PID, all)
	for _, sig := range []syscall.Signal{syscall.Signal(19), syscall.SIGKILL} { // SIGSTOP
		if len(ids) == 1 && sig != syscall.SIGKILL {
			continue
		}
		for _, id := range ids {
			q, ok := readProc("/proc", id)
			if !ok || q.Start != all[id].Start || p.User != "" && users[q.UID] != p.User {
				continue
			}
			if killPID(id, sig) == nil && sig == syscall.SIGKILL {
				n++
			}
		}
	}
	a.User, a.Result = p.User, fmt.Sprintf("đã dừng %d tiến trình: %s", n, clip(clean(p.Cmd), 200))
	if n == 0 {
		return errors.New("không dừng được tiến trình")
	}
	return nil
}

// keepBinary saves the program as evidence (up to 20 MB, never executable).
func keepBinary(dir string, p Proc) {
	if systemExe(p.Exe) {
		return
	}
	src, err := os.Open(fmt.Sprintf("/proc/%d/exe", p.PID))
	if err != nil {
		return
	}
	defer src.Close()
	if os.MkdirAll(dir, 0o700) != nil {
		return
	}
	dst, err := os.OpenFile(filepath.Join(dir, "program"), os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		return
	}
	defer dst.Close()
	_, _ = io.Copy(dst, io.LimitReader(src, 20<<20))
}

// holdMail holds (or releases) every queued message of one sender.
func holdMail(ctx context.Context, sender string, hold bool) (int, error) {
	out, err := run.With(ctx, run.Opts{Timeout: 30 * time.Second}, "postqueue", "-j")
	if err != nil {
		return 0, err
	}
	ids := queueIDs(out, sender, hold)
	if len(ids) == 0 {
		return 0, nil
	}
	flag := "-h"
	if !hold {
		flag = "-H"
	}
	_, err = run.With(ctx, run.Opts{Stdin: strings.Join(ids, "\n") + "\n"}, "postsuper", flag, "-")
	return len(ids), err
}

func queueIDs(out, sender string, hold bool) []string {
	var ids []string
	for _, l := range strings.Split(out, "\n") {
		var m struct {
			Queue  string `json:"queue_name"`
			ID     string `json:"queue_id"`
			Sender string `json:"sender"`
		}
		if unmarshal(l, &m) && m.Sender == sender && (m.Queue == "hold") != hold && queueRe.MatchString(m.ID) {
			ids = append(ids, m.ID)
		}
	}
	return ids
}

// splitKey takes "sshkey:<user>:SHA256:…" apart.
func splitKey(key string) (user, fp string, ok bool) {
	rest, ok := strings.CutPrefix(key, "sshkey:")
	if !ok {
		return "", "", false
	}
	return strings.Cut(rest, ":")
}

func homeOf(name string) (string, error) {
	for _, u := range readPasswd("/etc/passwd") {
		if u.name == name && u.gecos != accounts.Marker {
			return u.home, nil
		}
	}
	return "", errors.New("không có tài khoản này")
}

func (g *Guard) disableKey(a *agentproto.GuardAction) error {
	user, fp, ok := splitKey(a.Key)
	if !ok {
		return errors.New("SSH key không hợp lệ")
	}
	if g.base == nil {
		return errors.New("chưa có mốc so sánh")
	}
	if _, known := g.base.Items[a.Key]; known {
		return errors.New("không vô hiệu key đã có từ trước")
	}
	home, err := homeOf(user)
	if err != nil {
		return err
	}
	held := map[string][]string{}
	for _, f := range keyFiles(home) {
		lines, err := editKeys(home, f, func(l string) bool { k, ok := parseKey(l); return ok && k.fp == fp }, nil)
		if err != nil {
			return err
		}
		if len(lines) > 0 {
			held[f] = lines
		}
	}
	if len(held) == 0 {
		return errors.New("key này không còn")
	}
	return writeJSON(filepath.Join(stateDir, "held", a.ID, "keys.json"), held)
}

// editKeys removes the lines drop matches and appends add. The file is
// opened below home without following links out of it.
func editKeys(home, path string, drop func(string) bool, add []string) ([]string, error) {
	root, err := os.OpenRoot(home)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	rel, err := filepath.Rel(home, path)
	if err != nil {
		return nil, err
	}
	f, err := root.OpenFile(rel, os.O_RDWR, 0)
	if errors.Is(err, fs.ErrNotExist) && len(add) == 0 {
		return nil, nil
	}
	if errors.Is(err, fs.ErrNotExist) {
		f, err = root.OpenFile(rel, os.O_RDWR|os.O_CREATE, 0o600)
	}
	if errors.Is(err, fs.ErrPermission) {
		// Intruders make the file immutable.
		_ = run.Cmd(context.Background(), "chattr", "-i", "-a", path)
		f, err = root.OpenFile(rel, os.O_RDWR, 0)
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 4<<20))
	if err != nil {
		return nil, err
	}
	var keep, removed []string
	for _, l := range strings.Split(strings.TrimRight(string(b), "\n"), "\n") {
		if drop != nil && drop(l) {
			removed = append(removed, l)
		} else if l != "" {
			keep = append(keep, l)
		}
	}
	if len(removed) == 0 && len(add) == 0 {
		return nil, nil
	}
	out := strings.Join(append(keep, add...), "\n") + "\n"
	if _, err := f.WriteAt([]byte(out), 0); err != nil {
		return nil, err
	}
	return removed, f.Truncate(int64(len(out)))
}

func restoreKey(a *agentproto.GuardAction) error {
	user, _, _ := splitKey(a.Key)
	home, err := homeOf(user)
	if err != nil {
		return err
	}
	held := map[string][]string{}
	if !readJSON(filepath.Join(stateDir, "held", a.ID, "keys.json"), &held) {
		return errors.New("không còn bản lưu của key")
	}
	for f, lines := range held {
		if _, err := editKeys(home, f, nil, lines); err != nil {
			return err
		}
	}
	return nil
}

func (g *Guard) stopUnit(ctx context.Context, a *agentproto.GuardAction) error {
	path := "/etc/systemd/system/" + a.Unit
	if !unitRe.MatchString(a.Unit) || a.Unit == "xpanel-agent.service" || a.Unit == "xpanel-api.service" || ours(path) {
		return errors.New("dịch vụ không hợp lệ")
	}
	if g.base == nil {
		return errors.New("chưa có mốc so sánh")
	}
	if _, known := g.base.Items["unit:"+path]; known {
		return errors.New("không dừng dịch vụ đã có từ trước")
	}
	if st, err := os.Lstat(path); err != nil || !st.Mode().IsRegular() {
		return errors.New("không phải dịch vụ mới được thêm vào máy")
	}
	dir := filepath.Join(stateDir, "held", a.ID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	_ = run.Cmd(ctx, "systemctl", "disable", "--now", a.Unit)
	// The kernel may refuse to move an immutable file.
	_ = run.Cmd(ctx, "chattr", "-i", path)
	if err := move(path, filepath.Join(dir, "unit")); err != nil {
		return err
	}
	return run.Cmd(ctx, "systemctl", "daemon-reload")
}

func restoreUnit(ctx context.Context, a *agentproto.GuardAction) error {
	path := "/etc/systemd/system/" + a.Unit
	if _, err := os.Lstat(path); err == nil {
		return errors.New("đã có dịch vụ trùng tên")
	}
	if err := move(filepath.Join(stateDir, "held", a.ID, "unit"), path); err != nil {
		return err
	}
	if err := os.Chmod(path, 0o644); err != nil {
		return err
	}
	if err := run.Cmd(ctx, "systemctl", "daemon-reload"); err != nil {
		return err
	}
	return run.Cmd(ctx, "systemctl", "enable", "--now", a.Unit)
}

// move works across filesystems.
func move(from, to string) error {
	if os.Rename(from, to) == nil {
		return nil
	}
	b, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	if err := os.WriteFile(to, b, 0o600); err != nil {
		return err
	}
	return os.Remove(from)
}
