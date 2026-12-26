package firewall

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"xpanel/apps/agent/internal/run"
)

const (
	floodJail = "nginx-limit-req"
	siteLogs  = "/var/log/nginx/xpanel/*.error.log"
)

var watched = struct {
	sync.Mutex
	files map[string]bool
}{files: map[string]bool{}}

// WatchSites has fail2ban read the logs of websites created since it started:
// it looks for files matching the jail's pattern only then, and a flood of a
// new website would not be banned until its next restart.
func WatchSites(ctx context.Context) error {
	if b, err := os.ReadFile(jailFile); err != nil || !strings.Contains(string(b), "["+floodJail+"]") {
		return nil // not in use
	}
	files, err := filepath.Glob(siteLogs)
	if err != nil {
		return err
	}
	watched.Lock()
	defer watched.Unlock()
	known := true
	for _, f := range files {
		known = known && watched.files[f]
	}
	if known {
		return nil
	}
	o := run.Opts{Timeout: 15 * time.Second}
	out, err := run.With(ctx, o, "fail2ban-client", "get", floodJail, "logpath")
	if err != nil {
		return err
	}
	for _, f := range unwatched(out, files) {
		if _, err := run.With(ctx, o, "fail2ban-client", "set", floodJail, "addlogpath", f); err != nil {
			return err
		}
	}
	for _, f := range files {
		watched.files[f] = true
	}
	return nil
}

// unwatched returns the files missing from fail2ban's list ("|- /path").
func unwatched(list string, files []string) []string {
	has := map[string]bool{}
	for _, l := range strings.Split(list, "\n") {
		if i := strings.IndexByte(l, '/'); i >= 0 {
			has[strings.TrimSpace(l[i:])] = true
		}
	}
	var out []string
	for _, f := range files {
		if !has[f] {
			out = append(out, f)
		}
	}
	return out
}
