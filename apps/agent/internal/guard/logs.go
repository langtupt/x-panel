package guard

import (
	"bufio"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// --- website access logs ---------------------------------------------------

// combined log format, as nginx writes it (quotes in fields are escaped).
var accessRe = regexp.MustCompile(`^(\S+) \S+ \S+ \[[^\]]*\] "([^"]*)" (\d{3}) `)

type hit struct {
	ip, path string
	status   int
}

func parseAccess(line string) (hit, bool) {
	m := accessRe.FindStringSubmatch(line)
	if m == nil {
		return hit{}, false
	}
	h := hit{ip: m[1]}
	h.status, _ = strconv.Atoi(m[3])
	if f := strings.Fields(m[2]); len(f) >= 2 {
		h.path = f[1]
	}
	return h, true
}

// probeRe matches requests no visitor makes: secrets, backups of
// configuration, traversal, injections, well-known exploit paths.
var probeRe = regexp.MustCompile(`(?i)(/\.env|/\.git/|/\.aws/|/\.ssh/|/\.svn/|wp-config\.php[.~]|/phpunit/.*eval-stdin|/vendor/phpunit|` +
	`(\.\./|%2e%2e%2f|\.\.%2f){2}|/etc/passwd|union(\+|%20|\s)+(all(\+|%20|\s)+)?select|` +
	`<script|%3cscript|\$\{jndi:|/cgi-bin/.*(;|%3b|\|)|/boaform/|/actuator/(env|heapdump)|/solr/admin|` +
	`allow_url_include|auto_prepend_file|/(shell|c99|r57|wso|alfa)\.php)`)

func isProbe(h hit) bool {
	// Whatever the answer: many websites (WordPress) send every unknown
	// address to index.php and answer 200.
	return probeRe.MatchString(h.path)
}

type tailer struct {
	pos map[string]int64
}

const maxTail = 8 << 20 // read per file and round; the rest of a flood adds nothing

// lines calls fn for each complete new line of path. A file seen for the
// first time starts at its end when fresh is false.
func (t *tailer) lines(path string, first bool, fn func(string)) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	pos, known := t.pos[path]
	switch {
	case !known && first:
		t.pos[path] = st.Size()
		return nil
	case st.Size() < pos: // rotated or truncated
		pos = 0
	}
	if st.Size()-pos > maxTail {
		pos = st.Size() - maxTail
	}
	if _, err := f.Seek(pos, io.SeekStart); err != nil {
		return err
	}
	r := bufio.NewReaderSize(f, 64<<10)
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			break // an unfinished line is read next time
		}
		pos += int64(len(line))
		if len(line) < 8<<10 {
			fn(strings.TrimRight(line, "\n"))
		}
	}
	t.pos[path] = pos
	return nil
}

// counter counts per key within a sliding window made of short buckets.
type counter struct {
	window time.Duration
	b      map[string][]stamp
}

type stamp struct {
	at time.Time
	n  int
}

func newCounter(w time.Duration) *counter { return &counter{window: w, b: map[string][]stamp{}} }

func (c *counter) add(key string, n int, now time.Time) int {
	l := c.b[key]
	if k := len(l); k > 0 && now.Sub(l[k-1].at) < c.window/30 {
		l[k-1].n += n
	} else {
		l = append(l, stamp{now, n})
	}
	total, keep := 0, l[:0]
	for _, s := range l {
		if now.Sub(s.at) <= c.window {
			keep, total = append(keep, s), total+s.n
		}
	}
	c.b[key] = keep
	return total
}

func (c *counter) prune(now time.Time) {
	for k, l := range c.b {
		if len(l) == 0 || now.Sub(l[len(l)-1].at) > c.window {
			delete(c.b, k)
		}
	}
}

func accessLogs(dir string) []string {
	l, _ := filepath.Glob(filepath.Join(dir, "*.access.log"))
	sort.Strings(l)
	return l
}

// --- SSH ---------------------------------------------------------------------

// Anchored at both ends: the user name is the attacker's text, so only the
// last "from <address> port <n>" is sshd's own.
var (
	acceptRe = regexp.MustCompile(`^Accepted (\S+) for (\S+) from (\S+) port \d+ ssh2(: .*)?$`)
	failRe   = regexp.MustCompile(`^Failed (?:password|publickey) for (?:invalid user )?(.*) from (\S+) port \d+ ssh2(: .*)?$`)
)

type login struct {
	ok     bool
	method string
	user   string
	ip     string
}

func parseSSH(msg string) (login, bool) {
	if m := acceptRe.FindStringSubmatch(msg); m != nil {
		return login{ok: true, method: m[1], user: m[2], ip: m[3]}, true
	}
	if m := failRe.FindStringSubmatch(msg); m != nil {
		return login{user: clip(m[1], 64), ip: m[2]}, true
	}
	return login{}, false
}
