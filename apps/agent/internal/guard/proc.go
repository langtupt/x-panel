package guard

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Proc is one running process as /proc shows it.
type Proc struct {
	PID, PPID int
	UID       int
	User      string // hosting account, "" for others
	Start     string // clock ticks since boot
	Comm      string
	Cmd       string
	Exe       string
	Cwd       string
	Ticks     uint64 // CPU used
	Socket    bool   // a shell whose stdin or stdout is a network connection
}

func readProc(root string, pid int) (Proc, bool) {
	dir := filepath.Join(root, strconv.Itoa(pid))
	p := Proc{PID: pid, UID: -1}
	st, err := os.ReadFile(filepath.Join(dir, "stat"))
	if err != nil {
		return p, false
	}
	// "pid (comm) S ppid …": comm may itself contain spaces and parentheses.
	open, end := bytes.IndexByte(st, '('), bytes.LastIndexByte(st, ')')
	if open < 0 || end < open {
		return p, false
	}
	p.Comm = string(st[open+1 : end])
	f := strings.Fields(string(st[end+1:]))
	if len(f) < 20 {
		return p, false
	}
	p.PPID, _ = strconv.Atoi(f[1])
	ut, _ := strconv.ParseUint(f[11], 10, 64)
	kt, _ := strconv.ParseUint(f[12], 10, 64)
	p.Ticks, p.Start = ut+kt, f[19]
	status, err := os.ReadFile(filepath.Join(dir, "status"))
	if err != nil {
		return p, false
	}
	for _, l := range strings.Split(string(status), "\n") {
		if v, ok := strings.CutPrefix(l, "Uid:"); ok {
			if u := strings.Fields(v); len(u) > 1 {
				p.UID, _ = strconv.Atoi(u[1]) // effective
			}
		}
	}
	cmd, _ := os.ReadFile(filepath.Join(dir, "cmdline"))
	p.Cmd = clip(strings.TrimSpace(strings.ReplaceAll(string(cmd), "\x00", " ")), 1000)
	p.Exe, _ = os.Readlink(filepath.Join(dir, "exe"))
	p.Cwd, _ = os.Readlink(filepath.Join(dir, "cwd"))
	for _, fd := range []string{"0", "1"} {
		l, _ := os.Readlink(filepath.Join(dir, "fd", fd))
		inode, ok := strings.CutPrefix(l, "socket:[")
		if ok && !p.Socket && (shellComm.MatchString(p.Comm) || shellComm.MatchString(filepath.Base(p.Exe))) {
			p.Socket = netSocket(dir, strings.TrimSuffix(inode, "]"))
		}
	}
	return p, true
}

// netSocket tells a network connection from a local (unix) socket, which every
// systemd service has as its output: that is how it reaches the journal.
func netSocket(dir, inode string) bool {
	for _, n := range []string{"tcp", "tcp6", "udp", "udp6"} {
		b, _ := os.ReadFile(filepath.Join(dir, "net", n))
		for _, l := range strings.Split(string(b), "\n") {
			if f := strings.Fields(l); len(f) > 9 && f[9] == inode {
				return true
			}
		}
	}
	return false
}

func readProcs(root string, users map[int]string) map[int]Proc {
	entries, _ := os.ReadDir(root)
	out := map[int]Proc{}
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		if p, ok := readProc(root, pid); ok {
			p.User = users[p.UID]
			out[pid] = p
		}
	}
	return out
}

var (
	minerName = regexp.MustCompile(`(?i)^(xmrig|xmr-stak|minerd|cpuminer|kinsing|kdevtmpfsi|kthreaddi|cryptonight|nbminer|t-rex|lolminer|srbminer)`)
	minerArgs = regexp.MustCompile(`(?i)(stratum\+(tcp|ssl|tls)://|--donate-level|--coin[= ]|--algo[= ](rx|cn|kawpow|ethash)|\b(pool\.)?(minexmr|supportxmr|moneroocean|nanopool|hashvault)\.)`)
	// "echo > /dev/tcp/host/80" only asks whether a port is open; a reverse
	// shell needs both directions.
	revShell  = regexp.MustCompile(`((>&|<>)\s*/dev/(tcp|udp)/|\bsh\s+-i\b.*/dev/(tcp|udp)/|\b(nc|ncat|netcat)\b.*\s-(e|c)\s|\bsocat\b.*\b(exec|EXEC|system|SYSTEM):|pty\.spawn|fsockopen\(.*(/bin/)?(ba|da)?sh)`)
	shellComm = regexp.MustCompile(`^(sh|bash|dash|zsh|ksh)$`)
	fetchPipe = regexp.MustCompile(`\b(curl|wget)\b.*\|\s*(sudo\s+)?(ba|da)?sh\b`)
)

func fromTemp(exe string) bool {
	for _, d := range []string{"/tmp/", "/var/tmp/", "/dev/shm/", "/run/user/"} {
		if strings.HasPrefix(exe, d) {
			return true
		}
	}
	return false
}

func systemExe(exe string) bool {
	exe = strings.TrimSuffix(exe, " (deleted)")
	for _, d := range []string{"/usr/", "/bin/", "/sbin/", "/lib/", "/lib64/", "/opt/xpanel/"} {
		if strings.HasPrefix(exe, d) {
			return true
		}
	}
	return false
}

// classify tells what is wrong with a process: a kind ("" = nothing), how
// sure, and why. It judges what runs, not only names, so a customer cannot
// be harmed by a file name in an argument: arguments count only for programs
// that would act on them.
func classify(p Proc, all map[int]Proc) (kind, severity, why string) {
	base := filepath.Base(strings.TrimSuffix(p.Exe, " (deleted)"))
	interactive := false
	// Someone at a terminal or an editor may have such text on the command line.
	switch base {
	case "grep", "vim", "vim.basic", "nano", "less", "journalctl", "sudo", "ps", "tail", "cat", "xpanel-agent":
		interactive = true
	}
	switch {
	case p.Exe == "" || interactive:
		return "", "", ""
	case minerName.MatchString(base) || minerName.MatchString(p.Comm) && !systemExe(p.Exe):
		return "miner", "high", "tên chương trình đào coin (" + base + ")"
	case minerArgs.MatchString(p.Cmd) && !systemExe(p.Exe):
		return "miner", "high", "tham số của chương trình đào coin"
	case shellComm.MatchString(base) && p.Socket:
		// A shell talking directly to the network is a reverse or bind shell.
		return "reverse_shell", "high", "shell nối thẳng ra mạng"
	case revShell.MatchString(p.Cmd) && (shellComm.MatchString(base) || p.User != ""):
		return "reverse_shell", "high", "lệnh mở shell ngược"
	case fromTemp(p.Exe) && p.UID == 0:
		return "temp_exec", "high", "chương trình chạy từ thư mục tạm bằng quyền root"
	case fromTemp(p.Exe) && p.User == "":
		return "temp_exec", "high", "dịch vụ hệ thống chạy chương trình từ thư mục tạm"
	case fromTemp(p.Exe):
		return "temp_exec", "medium", "chương trình chạy từ thư mục tạm"
	case shellComm.MatchString(base) && fetchPipe.MatchString(p.Cmd) && phpParent(p, all):
		return "web_shell", "high", "website tải mã từ mạng về và chạy ngay"
	}
	return "", "", ""
}

// phpParent: some ancestor is PHP-FPM, so the process comes from a web request.
func phpParent(p Proc, all map[int]Proc) bool {
	for i := 0; i < 6; i++ {
		q, ok := all[p.PPID]
		if !ok || q.PID <= 1 {
			return false
		}
		if strings.HasPrefix(q.Comm, "php-fpm") {
			return true
		}
		p = q
	}
	return false
}

// tree lists pid and everything below it, children first.
func tree(pid int, all map[int]Proc) []int {
	kids := map[int][]int{}
	for _, p := range all {
		kids[p.PPID] = append(kids[p.PPID], p.PID)
	}
	var out []int
	seen := map[int]bool{}
	var walk func(int)
	walk = func(id int) {
		if seen[id] {
			return
		}
		seen[id] = true
		sort.Ints(kids[id])
		for _, k := range kids[id] {
			walk(k)
		}
		out = append(out, id)
	}
	walk(pid)
	return out
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + "…"
}
