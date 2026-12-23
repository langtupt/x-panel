package guard

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// collectSuid finds setuid and setgid programs on the root filesystem.
func collectSuid(ctx context.Context, root string) map[string]string {
	items := map[string]string{}
	dev := func(fi fs.FileInfo) uint64 {
		if st, ok := fi.Sys().(*syscall.Stat_t); ok {
			return uint64(st.Dev)
		}
		return 0
	}
	top, err := os.Lstat(root)
	if err != nil {
		return items
	}
	n := 0
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return nil
		}
		if n++; n%500 == 0 {
			time.Sleep(2 * time.Millisecond) // background work, never in a hurry
		}
		if d.IsDir() {
			switch p {
			case "/proc", "/sys", "/run", "/dev", "/var/lib/docker", "/var/lib/containerd":
				return filepath.SkipDir
			}
			if fi, err := d.Info(); err == nil && dev(fi) != dev(top) {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		fi, err := d.Info()
		if err == nil && fi.Mode()&(fs.ModeSetuid|fs.ModeSetgid) != 0 && fi.Mode()&0o111 != 0 {
			// Only root's matter: a customer's setuid file grants the customer's rights.
			if st, ok := fi.Sys().(*syscall.Stat_t); ok && (st.Uid == 0 && fi.Mode()&fs.ModeSetuid != 0 || st.Gid == 0 && fi.Mode()&fs.ModeSetgid != 0) {
				items["suid:"+p] = hashFile(p)
			}
		}
		return nil
	})
	return items
}

func killPID(pid int, sig syscall.Signal) error { return syscall.Kill(pid, sig) }
