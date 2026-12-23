package guard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"xpanel/apps/agent/internal/accounts"
	"xpanel/apps/agent/internal/run"
	"xpanel/pkg/agentproto"
)

func unmarshal(s string, v any) bool { return json.Unmarshal([]byte(s), v) == nil }

const maxEvidence = 12000

// Evidence answers one read-only question of an investigation.
func (g *Guard) Evidence(ctx context.Context, p agentproto.GuardEvidenceParams) (agentproto.TaskLog, error) {
	out, err := g.evidence(ctx, p)
	return agentproto.TaskLog{Log: clip(clean(out), maxEvidence)}, err
}

func (g *Guard) evidence(ctx context.Context, p agentproto.GuardEvidenceParams) (string, error) {
	if p.User != "" {
		if _, err := accounts.Managed(p.User); err != nil {
			return "", err
		}
	}
	if p.IP != "" && !validAddr(p.IP) || p.Domain != "" && !domainRe.MatchString(p.Domain) {
		return "", errors.New("tham số không hợp lệ")
	}
	switch p.Kind {
	case "processes", "process":
		all := readProcs("/proc", hostingUsers())
		var list []Proc
		for _, q := range all {
			if q.Cmd == "" || p.User != "" && q.User != p.User {
				continue
			}
			if p.Kind == "process" {
				if q.PID != p.PID && q.PPID != p.PID && all[p.PID].PPID != q.PID {
					continue
				}
			}
			list = append(list, q)
		}
		sort.Slice(list, func(i, j int) bool { return list[i].Ticks > list[j].Ticks })
		var b strings.Builder
		b.WriteString("pid ppid owner cpu_seconds exe | command\n")
		for i, q := range list {
			if i == 80 {
				break
			}
			who := q.User
			if who == "" {
				who = "uid" + strconv.Itoa(q.UID)
			}
			fmt.Fprintf(&b, "%d %d %s %d %s | %s\n", q.PID, q.PPID, who, q.Ticks/100, q.Exe, clip(q.Cmd, 200))
		}
		return b.String(), nil
	case "connections":
		out, err := run.With(ctx, run.Opts{Timeout: 15 * time.Second}, "ss", "-Htunp", "state", "established")
		if err != nil {
			return "", err
		}
		if p.User == "" && p.PID == 0 && p.IP == "" {
			return out, nil
		}
		all := readProcs("/proc", hostingUsers())
		var keep []string
		for _, l := range strings.Split(out, "\n") {
			ok := p.IP != "" && strings.Contains(l, p.IP)
			for pid, q := range all {
				if (p.User != "" && q.User == p.User || p.PID == pid) && strings.Contains(l, "pid="+strconv.Itoa(pid)+",") {
					ok = true
				}
			}
			if ok {
				keep = append(keep, l)
			}
		}
		return strings.Join(keep, "\n"), nil
	case "logins":
		out, err := run.With(ctx, run.Opts{Timeout: 30 * time.Second}, "journalctl", "-q", "-o", "short-iso", "--since", "-3d", "-n", "50000",
			"_UID=0", "_COMM=sshd", "+", "_UID=0", "_COMM=sshd-session")
		if err != nil {
			return "", err
		}
		fails, accepted := map[string]int{}, []string{}
		for _, l := range strings.Split(out, "\n") {
			when, rest, _ := strings.Cut(l, " ")
			_, msg, _ := strings.Cut(rest, "]: ")
			if e, ok := parseSSH(msg); ok && (p.IP == "" || p.IP == e.ip) {
				if e.ok {
					accepted = append(accepted, fmt.Sprintf("%s %s from %s (%s)", when, e.user, e.ip, e.method))
				} else {
					fails[e.ip]++
				}
			}
		}
		if len(accepted) > 60 {
			accepted = accepted[len(accepted)-60:]
		}
		return "accepted:\n" + strings.Join(accepted, "\n") + "\nfailed attempts by address:\n" + top(fails, 30), nil
	case "weblog":
		if p.Domain == "" {
			return "", errors.New("thiếu tên miền")
		}
		return lastLines(filepath.Join(logDir, p.Domain+".access.log"), p.IP, 80)
	case "changes":
		g.mu.Lock()
		defer g.mu.Unlock()
		var l []string
		for k := range g.st.Reported {
			l = append(l, k)
		}
		sort.Strings(l)
		return "not in the baseline and not accepted:\n" + strings.Join(l, "\n"), nil
	case "recent_files":
		if p.User == "" {
			return "", errors.New("thiếu tài khoản")
		}
		// As the account itself, so links lead nowhere the account cannot go.
		return run.With(ctx, run.Opts{Timeout: 20 * time.Second}, "runuser", "-u", p.User, "--", "find", "/home/"+p.User+"/www", "-xdev", "-type", "f",
			"-mtime", "-2", "(", "-name", "*.php*", "-o", "-name", "*.phtml", "-o", "-name", "*.sh", "-o", "-name", ".htaccess", "-o", "-perm", "/111", ")",
			"-printf", "%TY-%Tm-%Td %TH:%TM %s %p\n")
	case "mail_queue":
		return "queued messages by sender:\n" + top(mailQueue(ctx), 30), nil
	}
	return "", errors.New("loại bằng chứng không hợp lệ")
}

// lastLines returns the last n lines (only those of ip, if given).
func lastLines(path, ip string, n int) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", err
	}
	size := min(st.Size(), 1<<20)
	b := make([]byte, size)
	if _, err := f.ReadAt(b, st.Size()-size); err != nil {
		return "", err
	}
	var out []string
	for _, l := range strings.Split(string(b), "\n") {
		if l != "" && (ip == "" || strings.HasPrefix(l, ip+" ")) {
			out = append(out, clip(l, 300))
		}
	}
	if len(out) > n {
		out = out[len(out)-n:]
	}
	return strings.Join(out, "\n"), nil
}
