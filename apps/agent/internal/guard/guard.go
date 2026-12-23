// Package guard watches the server for attacks and break-ins and stops the
// clear cases by itself, without the Internet, the panel or an AI. Whatever
// decides (a reflex, the AI through the API, an administrator), every action
// goes through do(), which enforces the limits that protect the server and
// its owner. There is deliberately no way to run a free command: logs, file
// names and process arguments are written by attackers.
package guard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"xpanel/apps/agent/internal/accounts"
	"xpanel/apps/agent/internal/run"
	"xpanel/pkg/agentproto"
	"xpanel/pkg/version"
)

const (
	ConfigFile = "/etc/xpanel/guard.json"
	OffFile    = "/etc/xpanel/guard.off"
	logDir     = "/var/log/nginx/xpanel"
	maxEvents  = 1000
)

// Variables for the tests.
var (
	stateDir = "/var/lib/xpanel/guard"
	root     = "/"
)

// Thresholds.
const (
	probesToBan   = 8                // exploit probes of one address
	probeWindow   = 10 * time.Minute //
	rejectedToBan = 1000             // rate-limited requests of one address in a minute; visitors can share one
	floodRequests = 6000             // requests to one website in a minute …
	floodSources  = 50               // … from this many addresses
	failsBefore   = 5                // failed SSH logins that make a success suspicious
	queueSpike    = 200              // queued messages of one sender
	cpuFor        = 5 * time.Minute  // a customer's process using a whole core
)

type state struct {
	Seq      int64             `json:"seq"`
	Reported map[string]string `json:"reported"` // baseline changes already told, by content
	KnownIPs map[string]int64  `json:"known_ips"`
	Cursor   string            `json:"cursor"` // journal position
}

type cpuUse struct {
	start string
	ticks uint64
	since time.Time
}

type Guard struct {
	log *slog.Logger
	now func() time.Time

	mu      sync.Mutex // everything below
	cfg     agentproto.GuardConfig
	base    *Baseline
	st      state
	events  []agentproto.GuardEvent
	actions map[string]*agentproto.GuardAction
	told    map[string]time.Time // recent events, against repeats
	errs    map[string]string
	checked time.Time
	recent  []time.Time // automatic actions of the last hour
	bans    []time.Time

	tail     tailer
	probes   *counter
	rejected *counter
	fails    *counter
	siteReq  map[string]map[string]int
	siteErr  map[string]int // requests refused or failed
	siteFrom time.Time
	cpu      map[int]cpuUse
	first    bool
	slow     sync.Mutex // one slow check at a time
	wake     chan struct{}
	saved    map[string]string // what each state file holds
	adopted  time.Time         // last time adopt ran
	busy     atomic.Int32      // panel actions that change the system are running
}

func New(log *slog.Logger) *Guard {
	g := &Guard{log: log, now: time.Now, actions: map[string]*agentproto.GuardAction{}, told: map[string]time.Time{},
		errs: map[string]string{}, tail: tailer{pos: map[string]int64{}}, probes: newCounter(probeWindow),
		rejected: newCounter(time.Minute), fails: newCounter(30 * time.Minute), siteReq: map[string]map[string]int{}, siteErr: map[string]int{},
		cpu: map[int]cpuUse{}, first: true, wake: make(chan struct{}, 1), saved: map[string]string{}}
	g.cfg = agentproto.GuardConfig{Mode: agentproto.GuardObserve}
	readJSON(ConfigFile, &g.cfg)
	readJSON(filepath.Join(stateDir, "state.json"), &g.st)
	var b Baseline
	if readJSON(filepath.Join(stateDir, "baseline.json"), &b) && b.Items != nil {
		g.base = &b
	}
	readJSON(filepath.Join(stateDir, "events.json"), &g.events)
	var acts []*agentproto.GuardAction
	readJSON(filepath.Join(stateDir, "actions.json"), &acts)
	for _, a := range acts {
		g.actions[a.ID] = a
	}
	if g.st.Reported == nil {
		g.st.Reported = map[string]string{}
	}
	if g.st.KnownIPs == nil {
		g.st.KnownIPs = map[string]int64{}
	}
	return g
}

func readJSON(path string, v any) bool {
	b, err := os.ReadFile(path)
	return err == nil && json.Unmarshal(b, v) == nil
}

func writeJSON(path string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (g *Guard) save() {
	acts := make([]*agentproto.GuardAction, 0, len(g.actions))
	for id, a := range g.actions {
		// Finished actions are kept a week (the panel has them for good).
		if a.Undone != nil && g.now().Sub(*a.Undone) > 7*24*time.Hour || a.Undone == nil && !undoable(a.Kind) && g.now().Sub(a.At) > 7*24*time.Hour {
			delete(g.actions, id)
			continue
		}
		acts = append(acts, a)
	}
	sort.Slice(acts, func(i, j int) bool { return acts[i].ID < acts[j].ID })
	for name, v := range map[string]any{"state.json": g.st, "events.json": g.events, "actions.json": acts} {
		b, _ := json.Marshal(v)
		if g.saved[name] == string(b) {
			continue
		}
		if err := writeJSON(filepath.Join(stateDir, name), v); err != nil {
			g.log.Error("guard state", "file", name, "err", err)
			continue
		}
		g.saved[name] = string(b)
	}
}

func off() bool { _, err := os.Stat(OffFile); return err == nil }

func (g *Guard) active() bool { return g.cfg.Enabled && !off() }

// Configure stores the settings; switching the guard on takes the baseline.
func (g *Guard) Configure(ctx context.Context, c agentproto.GuardConfig) (any, error) {
	switch c.Mode {
	case agentproto.GuardObserve, agentproto.GuardApprove, agentproto.GuardAuto:
	default:
		return nil, errors.New("chế độ không hợp lệ")
	}
	if len(c.Trusted) > 500 || len(c.AdminIPs) > 500 {
		return nil, errors.New("danh sách quá dài")
	}
	for _, s := range c.Trusted {
		if !validAddr(s) {
			return nil, fmt.Errorf("địa chỉ không hợp lệ: %q", s)
		}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := writeJSON(ConfigFile, c); err != nil {
		return nil, err
	}
	g.cfg = c
	if c.Enabled && g.base == nil {
		g.takeBaseline(ctx)
	}
	select {
	case g.wake <- struct{}{}:
	default:
	}
	return nil, nil
}

// takeBaseline records the quick items now; setuid programs and package
// files follow with the first slow check.
func (g *Guard) takeBaseline(ctx context.Context) {
	g.base = newBaseline(collectQuick("/"))
	// The server may have been broken into already: what is never normal is
	// not taken for granted, the first check reports it.
	for k := range g.base.Items {
		if k != "uid0:root" && strings.HasPrefix(k, "uid0:") || strings.HasPrefix(k, "preload:") {
			delete(g.base.Items, k)
		}
	}
	g.st.Reported = map[string]string{}
	// Addresses that signed in before count as known.
	out, _ := run.With(ctx, run.Opts{Timeout: 30 * time.Second}, "journalctl", "-q", "-o", "cat", "--since", "-30d", "-n", "200000",
		"_UID=0", "_COMM=sshd", "+", "_UID=0", "_COMM=sshd-session")
	for _, l := range strings.Split(out, "\n") {
		if e, ok := parseSSH(l); ok && e.ok {
			g.st.KnownIPs[e.ip] = g.now().Unix()
		}
	}
	g.saveBaseline()
	g.save()
}

func (g *Guard) saveBaseline() {
	if err := writeJSON(filepath.Join(stateDir, "baseline.json"), g.base); err != nil {
		g.log.Error("guard baseline", "err", err)
	}
}

func (g *Guard) Status() agentproto.GuardStatus {
	g.mu.Lock()
	defer g.mu.Unlock()
	s := agentproto.GuardStatus{Config: g.cfg, Off: off(), LastSeq: g.st.Seq, Paused: g.paused(), Active: []agentproto.GuardAction{}, SensorErrors: []string{}}
	if g.base != nil {
		t := g.base.At
		s.BaselineAt = &t
	}
	if !g.checked.IsZero() {
		t := g.checked
		s.LastCheck = &t
	}
	for _, a := range g.actions {
		if a.Undone == nil && undoable(a.Kind) {
			s.Active = append(s.Active, *a)
		}
	}
	sort.Slice(s.Active, func(i, j int) bool { return s.Active[i].At.After(s.Active[j].At) })
	for k, e := range g.errs {
		s.SensorErrors = append(s.SensorErrors, k+": "+e)
	}
	sort.Strings(s.SensorErrors)
	return s
}

func (g *Guard) Events(p agentproto.GuardEventsParams) agentproto.GuardEvents {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := agentproto.GuardEvents{Events: []agentproto.GuardEvent{}, Seq: g.st.Seq}
	for _, e := range g.events {
		if e.Seq > p.After && len(out.Events) < 200 {
			out.Events = append(out.Events, e)
		}
	}
	return out
}

// Switch is the emergency stop.
func (g *Guard) Switch(p agentproto.GuardSwitchParams) (any, error) { return nil, SetOff(p.Off) }

func SetOff(o bool) error {
	if o {
		return os.WriteFile(OffFile, nil, 0o600)
	}
	if err := os.Remove(OffFile); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// Accept makes a reported change part of the baseline.
func (g *Guard) Accept(p agentproto.GuardAcceptParams) (any, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	v, ok := g.st.Reported[p.Key]
	if !ok || g.base == nil {
		return nil, errors.New("thay đổi này không còn hoặc đã được chấp nhận")
	}
	g.base.Items[p.Key] = v
	delete(g.st.Reported, p.Key)
	g.saveBaseline()
	g.save()
	return nil, nil
}

// PanelAction runs fn, a panel action that installs or configures
// something: what it changed is not an attack. Keys, accounts and the preload
// file are never taken over this way: the panel does not touch them. What
// was already different before fn ran is not the panel's work either and
// stays to be reported.
func (g *Guard) PanelAction(fn func()) {
	g.mu.Lock()
	watching := g.base != nil
	g.mu.Unlock()
	before := map[string]string{}
	if watching {
		before = collectQuick(root)
	}
	g.busy.Add(1)
	defer func() { // also when fn panics
		g.mu.Lock()
		defer g.mu.Unlock()
		g.busy.Add(-1)
		if watching {
			g.adopt(before, "unit", "cron", "sshd", "startup")
		}
	}()
	fn()
}

// adopt takes what changed in these classes since before into the baseline,
// except what was already reported.
func (g *Guard) adopt(before map[string]string, classes ...string) {
	if g.base == nil {
		return
	}
	for k, v := range collectQuick(root) {
		class, _, _ := strings.Cut(k, ":")
		if old, ok := before[k]; ok && old == v {
			continue
		}
		if _, told := g.st.Reported[k]; !told && slices.Contains(classes, class) {
			g.base.Items[k] = v
		}
	}
	g.adopted = g.now()
	g.saveBaseline()
}

// emit records an event once per hour and key; it returns nil for repeats.
func (g *Guard) emit(e agentproto.GuardEvent) *agentproto.GuardEvent {
	k := e.Kind + "|" + e.Key
	now := g.now()
	if t, ok := g.told[k]; ok && now.Sub(t) < time.Hour {
		return nil
	}
	g.told[k] = now
	g.st.Seq++
	e.Seq, e.Time, e.Detail = g.st.Seq, now, clip(clean(e.Detail), 600)
	for k, v := range e.Evidence {
		e.Evidence[k] = clip(clean(v), 4000)
	}
	g.events = append(g.events, e)
	if len(g.events) > maxEvents {
		g.events = append([]agentproto.GuardEvent(nil), g.events[len(g.events)-maxEvents:]...)
	}
	g.log.Warn("guard", "kind", e.Kind, "severity", e.Severity, "key", e.Key, "user", e.User, "ip", e.IP)
	return &g.events[len(g.events)-1]
}

// clean drops control characters (terminal escapes, line tricks) but keeps
// line breaks and tabs.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 && r != '\n' && r != '\t' || r == 0x7f || r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069 {
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, ""))
}

// report records an event and acts on it at once when the mode allows it.
// The event of a repeat (the same thing within an hour) is not recorded
// again, but it is acted on: a miner restarted by cron is stopped every time.
func (g *Guard) report(ctx context.Context, ev agentproto.GuardEvent, a agentproto.GuardAction) {
	e := g.emit(ev)
	if g.cfg.Mode == agentproto.GuardObserve || agentproto.GuardStrong(a.Kind) && g.cfg.Mode != agentproto.GuardAuto {
		return
	}
	a.By = "reflex"
	if e == nil {
		if g.undoneLately(a) {
			return // a person decided otherwise
		}
		done, err := g.do(ctx, a)
		if err != nil {
			return // mostly: already in effect
		}
		ev.Key += "#again"
		ev.Detail = "lại xuất hiện: " + ev.Detail
		if e = g.emit(ev); e != nil {
			c := *done
			e.Action = &c
		}
		return
	}
	seq := e.Seq
	done, err := g.do(ctx, a)
	// do() may have added events: find ours again.
	for i := range g.events {
		if g.events[i].Seq == seq {
			if err != nil {
				a.Result = "không thực hiện: " + err.Error()
				g.events[i].Action = &a
			} else {
				c := *done
				g.events[i].Action = &c
			}
		}
	}
}

func (g *Guard) undoneLately(a agentproto.GuardAction) bool {
	for _, b := range g.actions {
		if b.Undone != nil && (b.Expires == nil || b.Undone.Before(*b.Expires)) && g.now().Sub(*b.Undone) < time.Hour && sameTarget(*b, a) {
			return true
		}
	}
	return false
}

// Run is the sensor loop.
func (g *Guard) Run(ctx context.Context) {
	fast, slow := 10*time.Second, 5*time.Minute
	if d, err := time.ParseDuration(os.Getenv("XPANEL_GUARD_INTERVAL")); err == nil && d >= time.Second {
		fast, slow = d, 5*d // end-to-end tests
	}
	g.mu.Lock()
	g.restore(ctx)
	if g.base != nil && g.base.Version != version.Version {
		// The panel was updated.
		g.base.Version = version.Version
		g.adopt(nil, "unit", "cron", "sshd", "startup", "panel")
	}
	g.mu.Unlock()
	tick := time.NewTicker(fast)
	defer tick.Stop()
	var lastSlow, lastDeep time.Time
	for {
		g.mu.Lock()
		on := g.active()
		g.expire(ctx)
		if on {
			g.fastRound(ctx)
			g.checked = g.now()
		}
		g.save()
		g.mu.Unlock()
		if on && time.Since(lastSlow) >= slow {
			lastSlow = time.Now()
			deep := time.Since(lastDeep) >= 12*slow
			if deep {
				lastDeep = time.Now()
			}
			go g.slowRound(ctx, deep)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-g.wake:
		}
	}
}

func hostingUsers() map[int]string {
	out := map[int]string{}
	for _, u := range readPasswd("/etc/passwd") {
		if id, err := strconv.Atoi(u.uid); err == nil && u.gecos == accounts.Marker && id >= 1000 {
			out[id] = u.name
		}
	}
	return out
}

func (g *Guard) fail(sensor string, err error) {
	if err != nil {
		g.errs[sensor] = clip(err.Error(), 200)
	} else {
		delete(g.errs, sensor)
	}
}

func (g *Guard) fastRound(ctx context.Context) {
	now := g.now()
	g.checkProcs(ctx, readProcs("/proc", hostingUsers()), now)
	g.checkWeb(ctx, now)
	g.checkSSH(ctx, now)
	for _, c := range []*counter{g.probes, g.rejected, g.fails} {
		c.prune(now)
	}
	for k, t := range g.told {
		if now.Sub(t) > time.Hour {
			delete(g.told, k)
		}
	}
	g.first = false
}

func (g *Guard) checkProcs(ctx context.Context, all map[int]Proc, now time.Time) {
	pids := make([]int, 0, len(all))
	for pid := range all {
		pids = append(pids, pid)
	}
	sort.Ints(pids)
	cpu := map[int]cpuUse{}
	for _, pid := range pids {
		p := all[pid]
		if kind, sev, why := classify(p, all); kind != "" {
			who := p.User
			if who == "" {
				who = "uid " + strconv.Itoa(p.UID)
				if sev == "high" {
					sev = "critical" // not a customer: a service or root itself is taken over
				}
			}
			ev := agentproto.GuardEvent{Kind: kind, Severity: sev, Key: fmt.Sprintf("proc:%s:%s", who, clip(p.Exe, 200)), User: p.User, PID: pid,
				Detail: fmt.Sprintf("%s: %s (tiến trình %d của %s)", why, clip(p.Cmd, 200), pid, who), Evidence: procEvidence(p, all)}
			// A program root runs from /tmp can be the administrator's own test.
			if sev != "medium" && (kind != "temp_exec" || p.UID != 0) {
				g.report(ctx, ev, agentproto.GuardAction{Kind: agentproto.GuardKillProcess, PID: pid, Start: p.Start, User: p.User, Reason: why})
			} else {
				g.emit(ev)
			}
			continue
		}
		// A customer's own program using a whole core for minutes.
		if p.User == "" || strings.HasPrefix(p.Comm, "php-fpm") {
			continue
		}
		u, ok := g.cpu[pid]
		if !ok || u.start != p.Start || float64(p.Ticks-u.ticks) < 80*now.Sub(u.since).Seconds() && now.Sub(u.since) > 30*time.Second {
			u = cpuUse{p.Start, p.Ticks, now} // 100 ticks a second is one core
		} else if now.Sub(u.since) >= cpuFor {
			g.emit(agentproto.GuardEvent{Kind: "high_cpu", Severity: "medium", Key: fmt.Sprintf("cpu:%s:%s", p.User, clip(p.Exe, 200)), User: p.User, PID: pid,
				Detail: fmt.Sprintf("chiếm trọn một nhân CPU hơn %d phút: %s", int(cpuFor.Minutes()), clip(p.Cmd, 200)), Evidence: procEvidence(p, all)})
		}
		cpu[pid] = u
	}
	g.cpu = cpu
}

func procEvidence(p Proc, all map[int]Proc) map[string]string {
	ev := map[string]string{"exe": p.Exe, "cwd": p.Cwd, "cmd": p.Cmd, "start": p.Start}
	var chain []string
	for q, i := p, 0; i < 6; i++ {
		var ok bool
		if q, ok = all[q.PPID]; !ok {
			break
		}
		chain = append(chain, fmt.Sprintf("%d %s", q.PID, clip(q.Cmd, 120)))
	}
	ev["parents"] = strings.Join(chain, " ← ")
	if h := hashFile(fmt.Sprintf("/proc/%d/exe", p.PID)); h != "" {
		ev["sha256"] = h
	}
	return ev
}

func (g *Guard) checkWeb(ctx context.Context, now time.Time) {
	if now.Sub(g.siteFrom) > time.Minute {
		g.siteReq, g.siteErr, g.siteFrom = map[string]map[string]int{}, map[string]int{}, now
	}
	type seen struct {
		n    int
		site string
		urls []string
	}
	probing, limited := map[string]*seen{}, map[string]*seen{}
	var lastErr error
	for _, f := range accessLogs(logDir) {
		site := strings.TrimSuffix(filepath.Base(f), ".access.log")
		err := g.tail.lines(f, g.first, func(line string) {
			h, ok := parseAccess(line)
			if !ok {
				return
			}
			if g.siteReq[site] == nil {
				g.siteReq[site] = map[string]int{}
			}
			g.siteReq[site][h.ip]++
			if h.status == 429 || h.status >= 499 {
				g.siteErr[site]++
			}
			var m map[string]*seen
			var c *counter
			switch {
			case h.status == 429:
				m, c = limited, g.rejected
			case isProbe(h):
				m, c = probing, g.probes
			default:
				return
			}
			s := m[h.ip]
			if s == nil {
				s = &seen{site: site}
				m[h.ip] = s
			}
			s.n = c.add(h.ip, 1, now)
			if len(s.urls) < 10 {
				s.urls = append(s.urls, clip(h.path, 200))
			}
		})
		if err != nil {
			lastErr = err
		}
	}
	g.fail("web", lastErr)
	for ip, s := range probing {
		if s.n < probesToBan {
			continue
		}
		g.report(ctx, agentproto.GuardEvent{Kind: "web_scan", Severity: "low", Key: "ip:" + ip, IP: ip, Domain: s.site,
			Detail: fmt.Sprintf("dò lỗ hổng website %s (%d lần thử)", s.site, s.n), Evidence: map[string]string{"requests": strings.Join(s.urls, "\n")}}, agentproto.GuardAction{Kind: agentproto.GuardBanIP, IP: ip, Seconds: 3600, Reason: "dò lỗ hổng website"})
	}
	for ip, s := range limited {
		if s.n < rejectedToBan {
			continue
		}
		g.report(ctx, agentproto.GuardEvent{Kind: "http_flood", Severity: "medium", Key: "ip:" + ip, IP: ip, Domain: s.site,
			Detail: fmt.Sprintf("gửi dồn dập, %d yêu cầu bị giới hạn trong một phút", s.n)}, agentproto.GuardAction{Kind: agentproto.GuardBanIP, IP: ip, Seconds: 3600, Reason: "gửi dồn dập tới website"})
	}
	for site, ips := range g.siteReq {
		total := 0
		for _, n := range ips {
			total += n
		}
		if !flooded(total, len(ips), g.siteErr[site], load1(), runtime.NumCPU()) {
			continue
		}
		g.report(ctx, agentproto.GuardEvent{Kind: "http_flood", Severity: "high", Key: "site:" + site, Domain: site,
			Detail: fmt.Sprintf("website bị dồn %d yêu cầu từ %d địa chỉ trong một phút", total, len(ips)), Evidence: map[string]string{"top": top(ips, 10)}}, agentproto.GuardAction{Kind: agentproto.GuardLimitSite, Domain: site, Seconds: 3600, Reason: "website bị dồn yêu cầu từ nhiều nơi"})
	}
}

// flooded tells an attack from a popular website: many requests from many
// addresses, and the server suffers from them.
func flooded(requests, sources, errs int, load float64, cpus int) bool {
	return requests >= floodRequests && sources >= floodSources && (errs*10 >= requests || load > 1.5*float64(cpus))
}

func load1() float64 {
	b, _ := os.ReadFile("/proc/loadavg")
	f, _, _ := strings.Cut(string(b), " ")
	v, _ := strconv.ParseFloat(f, 64)
	return v
}

func top(m map[string]int, n int) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return m[keys[i]] > m[keys[j]] || m[keys[i]] == m[keys[j]] && keys[i] < keys[j] })
	var b strings.Builder
	for i, k := range keys {
		if i == n {
			break
		}
		fmt.Fprintf(&b, "%d %s\n", m[k], k)
	}
	return b.String()
}

var acceptedKeyRe = regexp.MustCompile(`SHA256:\S+`)

func (g *Guard) checkSSH(ctx context.Context, now time.Time) {
	args := []string{"-q", "-o", "json", "--output-fields=MESSAGE", "-n", "20000"}
	if g.st.Cursor != "" {
		args = append(args, "--after-cursor="+g.st.Cursor)
	} else {
		args = append(args, "--since", "-1min")
	}
	// Only root's own sshd: a customer can write to the journal too.
	out, err := run.With(ctx, run.Opts{Timeout: 20 * time.Second}, "journalctl", append(args, "_UID=0", "_COMM=sshd", "+", "_UID=0", "_COMM=sshd-session")...)
	g.fail("ssh", err)
	if err != nil {
		g.st.Cursor = "" // the journal was rotated away
		return
	}
	for _, l := range strings.Split(out, "\n") {
		var r struct {
			Cursor  string `json:"__CURSOR"`
			Message any    `json:"MESSAGE"`
		}
		if json.Unmarshal([]byte(l), &r) != nil {
			continue
		}
		g.st.Cursor = r.Cursor
		msg, _ := r.Message.(string)
		if e, ok := parseSSH(msg); ok {
			g.sshLogin(e, msg, now)
		}
	}
}

func (g *Guard) sshLogin(e login, msg string, now time.Time) {
	if !e.ok {
		g.fails.add(e.ip, 1, now)
		return
	}
	if _, err := accounts.Managed(e.user); err == nil {
		return // SFTP customer, confined to the home
	}
	tried := g.fails.add(e.ip, 0, now)
	_, known := g.st.KnownIPs[e.ip]
	g.st.KnownIPs[e.ip] = now.Unix()
	if len(g.st.KnownIPs) > 1000 {
		for ip, t := range g.st.KnownIPs {
			if now.Unix()-t > 90*86400 {
				delete(g.st.KnownIPs, ip)
			}
		}
	}
	if known && tried < failsBefore || coversIP(g.cfg.Trusted, e.ip) || coversIP(g.cfg.AdminIPs, e.ip) {
		return
	}
	ev := agentproto.GuardEvent{Kind: "ssh_login", Severity: "high", Key: "login:" + e.user + ":" + e.ip, IP: e.ip,
		Detail:   fmt.Sprintf("đăng nhập SSH vào %s từ địa chỉ chưa từng thấy %s (%s)", e.user, e.ip, e.method),
		Evidence: map[string]string{"log": msg, "account": e.user}}
	if tried >= failsBefore {
		ev.Kind, ev.Severity = "ssh_break_in", "critical"
		ev.Detail = fmt.Sprintf("đăng nhập SSH vào %s từ %s THÀNH CÔNG sau %d lần sai mật khẩu", e.user, e.ip, tried)
	} else if fp := acceptedKeyRe.FindString(msg); fp != "" && g.base != nil {
		if _, ok := g.base.Items["sshkey:"+e.user+":"+fp]; ok {
			ev.Severity = "low" // the administrator's own key from a new place
		}
	}
	g.emit(ev)
}

// slowRound compares the server with the baseline. deep adds the checks
// that read many files.
func (g *Guard) slowRound(ctx context.Context, deep bool) {
	if !g.slow.TryLock() {
		return
	}
	defer g.slow.Unlock()
	start := g.now()
	now := collectQuick("/")
	if deep {
		for k, v := range collectSuid(ctx, "/") {
			now[k] = v
		}
		for k, v := range verifyPackages(ctx) {
			now[k] = v
		}
	}
	g.mu.Lock()
	if g.base == nil {
		g.mu.Unlock()
		return
	}
	hasDeep := g.base.Items["deep:done"] != ""
	if deep && !hasDeep {
		// First deep check: setuid programs are part of the baseline unless
		// something is already wrong with them. Changed package files are told.
		for k, v := range now {
			if p, ok := strings.CutPrefix(k, "suid:"); ok && !fromTemp(p) && !strings.HasPrefix(p, "/home/") {
				g.base.Items[k] = v
			}
		}
		g.base.Items["deep:done"] = "1"
		g.saveBaseline()
	}
	list := diff(g.base.Items, now)
	reported := map[string]string{}
	for k, v := range g.st.Reported {
		reported[k] = v
	}
	g.mu.Unlock()

	var fresh []change
	var accept []change
	for _, c := range list {
		if v, ok := reported[c.key]; ok && v == c.now {
			continue
		}
		class, path, _ := strings.Cut(c.key, ":")
		switch class {
		case "suid", "unit", "cron", "startup", "sudoers", "sshd":
			if packaged(ctx, path) {
				accept = append(accept, c)
				continue
			}
		}
		fresh = append(fresh, c)
	}
	queue := mailQueue(ctx)

	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.active() {
		return
	}
	for _, c := range accept {
		g.base.Items[c.key] = c.now
	}
	if len(accept) > 0 {
		g.saveBaseline()
	}
	sort.Slice(fresh, func(i, j int) bool { return fresh[i].key < fresh[j].key })
	for _, c := range fresh {
		class, _, _ := strings.Cut(c.key, ":")
		if (g.busy.Load() > 0 || g.adopted.After(start)) && (class == "unit" || class == "cron" || class == "sshd" || class == "startup") {
			continue // looked at again when the panel is done
		}
		if _, path, _ := strings.Cut(c.key, ":"); class == "unit" && ours(path) {
			continue // a customer's job or application, half written before
		}
		// Accepted or taken over by a panel change in the meantime.
		if v, ok := g.base.Items[c.key]; ok && v == c.now {
			continue
		}
		g.st.Reported[c.key] = c.now
		delete(g.told, "change|"+c.key)
		g.emit(changeEvent(c))
	}
	// Changes that were undone by hand are news again if they come back.
	for k := range g.st.Reported {
		class, _, _ := strings.Cut(k, ":")
		if _, ok := now[k]; !ok && (deep || class != "suid" && class != "system") {
			delete(g.st.Reported, k)
		}
	}
	for sender, n := range queue {
		if n < queueSpike {
			continue
		}
		g.report(ctx, agentproto.GuardEvent{Kind: "mail_spike", Severity: "high", Key: "sender:" + sender,
			Detail: fmt.Sprintf("%d thư của %s đang chờ gửi, có thể tài khoản đang bị dùng để gửi spam", n, sender), Evidence: map[string]string{"sender": sender}}, agentproto.GuardAction{Kind: agentproto.GuardHoldMail, Sender: sender, Reason: "hàng đợi thư tăng đột biến"})
	}
	g.save()
}

func changeEvent(c change) agentproto.GuardEvent {
	class, name, _ := strings.Cut(c.key, ":")
	e := agentproto.GuardEvent{Kind: "change", Severity: "critical", Key: c.key, Evidence: map[string]string{"before": c.was, "now": c.now}}
	verb := "mới xuất hiện"
	if c.was != "" {
		verb = "vừa bị sửa"
	}
	switch class {
	case "uid0":
		e.Detail = "tài khoản có quyền root " + verb + ": " + name
	case "user":
		e.Severity, e.Detail = "high", "tài khoản đăng nhập được "+verb+": "+name
	case "sshkey":
		user, fp, _ := strings.Cut(name, ":")
		e.Detail = fmt.Sprintf("SSH key mới của %s: %s %s", user, fp, c.now)
	case "preload":
		e.Detail = "file nạp thư viện vào mọi chương trình " + verb + ": " + name
	case "sudoers":
		e.Detail = "quyền sudo " + verb + ": " + name
	case "unit":
		e.Severity, e.Unit, e.Detail = "high", filepath.Base(name), "dịch vụ hệ thống "+verb+": "+name
		e.Evidence["content"] = head(name)
	case "cron":
		e.Severity, e.Detail = "high", "lịch chạy của hệ thống "+verb+": "+name
		e.Evidence["content"] = head(name)
	case "startup":
		e.Severity, e.Detail = "high", "script khởi động "+verb+": "+name
		e.Evidence["content"] = head(name)
	case "sshd":
		e.Severity, e.Detail = "high", "cấu hình SSH "+verb+": "+name
	case "suid":
		e.Detail = "chương trình setuid " + verb + ": " + name
	case "panel":
		e.Detail = "chương trình của X-Panel " + verb + ": " + name
	case "system":
		e.Detail = "file hệ thống khác với gói cài đặt: " + name
	}
	return e
}

func head(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	b := make([]byte, 3000)
	n, _ := f.Read(b)
	return string(b[:n])
}

// mailQueue counts queued messages per envelope sender.
func mailQueue(ctx context.Context) map[string]int {
	out, err := run.With(ctx, run.Opts{Timeout: 30 * time.Second}, "postqueue", "-j")
	if err != nil {
		return nil
	}
	return countQueue(out)
}

func countQueue(out string) map[string]int {
	n := map[string]int{}
	for _, l := range strings.Split(out, "\n") {
		var m struct {
			Queue  string `json:"queue_name"`
			Sender string `json:"sender"`
		}
		if json.Unmarshal([]byte(l), &m) == nil && m.Queue != "hold" && senderRe.MatchString(m.Sender) {
			n[m.Sender]++
		}
	}
	return n
}
