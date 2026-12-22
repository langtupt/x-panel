package guard

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"xpanel/apps/agent/internal/accounts"
	"xpanel/apps/agent/internal/run"
	"xpanel/pkg/version"
)

// Baseline is what the server looked like when the guard was switched on.
// Keys are "<class>:<name>", values identify the content.
type Baseline struct {
	At      time.Time         `json:"at"`
	Version string            `json:"version"`
	Items   map[string]string `json:"items"`
}

func hashFile(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}

type passwdEntry struct {
	name, gecos, home, shell string
	uid                      string
}

func readPasswd(path string) []passwdEntry {
	b, _ := os.ReadFile(path)
	var out []passwdEntry
	for _, l := range strings.Split(string(b), "\n") {
		if f := strings.Split(l, ":"); len(f) >= 7 {
			out = append(out, passwdEntry{name: f[0], uid: f[2], gecos: f[4], home: f[5], shell: f[6]})
		}
	}
	return out
}

func canLogin(shell string) bool {
	return shell != "" && !strings.HasSuffix(shell, "/nologin") && !strings.HasSuffix(shell, "/false") && !strings.HasSuffix(shell, "/sync")
}

type sshKey struct{ fp, comment string }

// parseKeys lists the keys of an authorized_keys file by fingerprint.
func parseKeys(r io.Reader) []sshKey {
	var out []sshKey
	sc := bufio.NewScanner(r)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		if k, ok := parseKey(sc.Text()); ok {
			out = append(out, k)
		}
	}
	return out
}

func parseKey(line string) (sshKey, bool) {
	line = strings.TrimSpace(line)
	if line == "" || line[0] == '#' {
		return sshKey{}, false
	}
	f := strings.Fields(line)
	for i := 0; i+1 < len(f); i++ {
		if !strings.HasPrefix(f[i], "ssh-") && !strings.HasPrefix(f[i], "ecdsa-") && !strings.HasPrefix(f[i], "sk-") {
			continue
		}
		b, err := base64.StdEncoding.DecodeString(f[i+1])
		if err != nil {
			continue
		}
		s := sha256.Sum256(b)
		return sshKey{fp: "SHA256:" + base64.RawStdEncoding.EncodeToString(s[:]), comment: clip(strings.Join(f[i+2:], " "), 80)}, true
	}
	return sshKey{}, false
}

func keyFiles(home string) []string {
	return []string{filepath.Join(home, ".ssh/authorized_keys"), filepath.Join(home, ".ssh/authorized_keys2")}
}

var (
	panelTimer = regexp.MustCompile(`^xpanel-cron-[A-Za-z0-9_-]+\.timer$`)
	panelJob   = regexp.MustCompile(`^xpanel-(cron|app)-[A-Za-z0-9_-]+\.service$`)
	panelPHP   = regexp.MustCompile(`^xpanel-php[0-9.]+@\.service$`)
	unitUser   = regexp.MustCompile(`(?m)^\s*User\s*=\s*(.*?)\s*$`)
	unitExec   = regexp.MustCompile(`(?m)^\s*Exec\w*\s*=\s*(.*?)\s*$`)
	phpExec    = regexp.MustCompile(`^(/usr/sbin/php-fpm[0-9.]+ --nodaemonize --fpm-config /etc/xpanel/php/[0-9.]+/%i\.conf|/bin/kill -USR2 \$MAINPID)$`)
)

// ours reports whether path is a unit the panel makes for customers all the
// time. The name proves nothing (an intruder would use it too): what the unit
// runs must be a customer's program, or the panel's own PHP.
func ours(path string) bool {
	name := filepath.Base(path)
	if panelTimer.MatchString(name) {
		return true // starts only the service of the same name
	}
	job, php := panelJob.MatchString(name), panelPHP.MatchString(name)
	if !job && !php {
		return false
	}
	if st, err := os.Lstat(path); err != nil || !st.Mode().IsRegular() {
		return false
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	runs := unitExec.FindAllStringSubmatch(string(b), -1)
	if php {
		for _, m := range runs {
			if !phpExec.MatchString(m[1]) {
				return false
			}
		}
		return true
	}
	for _, m := range runs {
		if strings.HasPrefix(m[1], "+") || strings.HasPrefix(m[1], "!") {
			return false // with root's rights in spite of User=
		}
	}
	u := unitUser.FindAllStringSubmatch(string(b), -1)
	return len(u) == 1 && u[0][1] != "" && u[0][1] != "root" && u[0][1] != "0"
}

// collectQuick lists accounts, keys, scheduled jobs and configuration.
func collectQuick(root string) map[string]string {
	items := map[string]string{}
	at := func(p string) string { return filepath.Join(root, p) }
	for _, u := range readPasswd(at("/etc/passwd")) {
		if u.gecos == accounts.Marker && u.uid != "0" {
			continue
		}
		if u.uid == "0" {
			items["uid0:"+u.name] = u.shell
		} else if canLogin(u.shell) {
			items["user:"+u.name] = u.shell
		}
		if u.uid == "0" || canLogin(u.shell) {
			for _, f := range keyFiles(u.home) {
				if r, err := os.Open(at(f)); err == nil {
					for _, k := range parseKeys(io.LimitReader(r, 4<<20)) {
						items["sshkey:"+u.name+":"+k.fp] = k.comment
					}
					r.Close()
				}
			}
		}
	}
	files := func(class string, globs ...string) {
		for _, g := range globs {
			l, _ := filepath.Glob(at(g))
			for _, f := range l {
				st, err := os.Lstat(f)
				if err != nil || st.IsDir() || class == "unit" && ours(f) {
					continue
				}
				// A link into /lib only enables a packaged unit.
				if t, err := os.Readlink(f); err == nil && (strings.HasPrefix(t, "/lib/") || strings.HasPrefix(t, "/usr/lib/") || t == "/dev/null") {
					continue
				}
				if v := hashFile(f); v != "" {
					items[class+":"+strings.TrimPrefix(filepath.ToSlash(f), strings.TrimSuffix(filepath.ToSlash(root), "/"))] = v
				}
			}
		}
	}
	files("preload", "/etc/ld.so.preload")
	files("sudoers", "/etc/sudoers", "/etc/sudoers.d/*")
	files("sshd", "/etc/ssh/sshd_config", "/etc/ssh/sshd_config.d/*.conf")
	files("unit", "/etc/systemd/system/*.service", "/etc/systemd/system/*.timer", "/etc/systemd/system/*.socket", "/etc/systemd/system/*.d/*.conf")
	files("cron", "/etc/crontab", "/etc/cron.d/*", "/etc/cron.hourly/*", "/etc/cron.daily/*", "/var/spool/cron/crontabs/*")
	files("startup", "/etc/rc.local", "/etc/profile.d/*.sh", "/root/.bashrc", "/root/.profile", "/root/.bash_profile")
	files("panel", "/opt/xpanel/bin/*")
	return items
}

// packaged reports whether a Debian package installed path unchanged, so an
// upgrade is not mistaken for an intruder.
func packaged(ctx context.Context, path string) bool {
	out, err := run.With(ctx, run.Opts{Timeout: 30 * time.Second}, "dpkg", "-S", path)
	if err != nil {
		// merged /usr: packages may record the path without /usr.
		if out, err = run.With(ctx, run.Opts{Timeout: 30 * time.Second}, "dpkg", "-S", strings.TrimPrefix(path, "/usr")); err != nil {
			return false
		}
	}
	pkg, _, ok := strings.Cut(strings.TrimSpace(out), ": ")
	if !ok || strings.ContainsAny(pkg, " ,\n") {
		return false
	}
	bad, err := run.With(ctx, run.Opts{Timeout: time.Minute}, "dpkg", "--verify", pkg)
	return (err == nil || bad != "") && !strings.Contains(bad, path) && !strings.Contains(bad, strings.TrimPrefix(path, "/usr")+"\n")
}

// watched are packages whose changed files mean a trojaned system.
var watched = []string{"openssh-server", "openssh-client", "coreutils", "login", "passwd", "util-linux", "procps", "bash",
	"libc6", "libpam-modules", "libpam-runtime", "systemd", "sudo", "nginx", "cron"}

var verifyRe = regexp.MustCompile(`(?m)^(\S{9}|missing  )\s+(c )?\s*(/\S+)`)

// verifyPackages returns changed program files (not configuration).
func verifyPackages(ctx context.Context) map[string]string {
	items := map[string]string{}
	for _, p := range watched {
		out, _ := run.With(ctx, run.Opts{Timeout: 2 * time.Minute}, "dpkg", "--verify", p)
		for _, f := range parseVerify(out) {
			items["system:"+f] = hashFile(f)
		}
	}
	return items
}

func parseVerify(out string) []string {
	var l []string
	for _, m := range verifyRe.FindAllStringSubmatch(out, -1) {
		// Documentation is often left out of small images.
		if m[2] == "" && !strings.HasPrefix(m[3], "/usr/share/") && !strings.HasPrefix(m[3], "/etc/") {
			l = append(l, m[3])
		}
	}
	return l
}

type change struct {
	key, was, now string
}

// diff lists what appeared or changed. Things that went away are not a threat.
func diff(base, now map[string]string) []change {
	var out []change
	for k, v := range now {
		if old, ok := base[k]; !ok || old != v && !strings.HasPrefix(k, "sshkey:") {
			out = append(out, change{k, old, v})
		}
	}
	return out
}

func newBaseline(items map[string]string) *Baseline {
	return &Baseline{At: time.Now(), Version: version.Version, Items: items}
}
