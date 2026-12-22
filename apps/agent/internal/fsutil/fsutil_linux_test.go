package fsutil

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestSymlinksAreRefused(t *testing.T) {
	uid, gid := os.Getuid(), os.Getgid()
	outside, home := t.TempDir(), t.TempDir()
	if p, err := SafeMkdirAll(home, "www/a.com/public", uid, gid, 0o750); err != nil || p != filepath.Join(home, "www/a.com/public") {
		t.Fatal(p, err)
	}
	if err := CreateIfEmpty(home, "www/a.com/public", "index.html", []byte("x"), uid, gid); err != nil {
		t.Fatal(err)
	}
	for link, to := range map[string]string{"abs": outside, "inside": "a.com", "up": "../.."} {
		if err := os.Symlink(to, filepath.Join(home, "www", link)); err != nil {
			t.Fatal(err)
		}
		if _, err := SafeMkdirAll(home, "www/"+link+"/new", uid, gid, 0o750); err == nil {
			t.Errorf("%s: symlink followed", link)
		}
		if err := CreateIfEmpty(home, "www/"+link, "index.html", nil, uid, gid); err == nil {
			t.Errorf("%s: wrote through a symlink", link)
		}
	}
	if _, err := SafeMkdirAll(home, "www/../..", uid, gid, 0o750); err == nil {
		t.Error("'..' accepted")
	}
}

// The attack: swap a directory for a symlink while root works below it. The
// previous version of this package, which checked paths and then used them,
// created directories in "outside" within seconds here.
func TestSwappedDirectoryNeverEscapes(t *testing.T) {
	uid, gid := os.Getuid(), os.Getgid()
	outside, home := t.TempDir(), t.TempDir()
	site, hidden := filepath.Join(home, "site"), filepath.Join(home, "hidden")
	if err := os.Mkdir(site, 0o755); err != nil {
		t.Fatal(err)
	}
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
			}
			_ = os.Rename(site, hidden)
			_ = os.Symlink(outside, site)
			runtime.Gosched()
			_ = os.Remove(site)
			_ = os.Rename(hidden, site)
			runtime.Gosched()
		}
	}()
	created := 0
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); {
		if _, err := SafeMkdirAll(home, "site/pub", uid, gid, 0o755); err == nil {
			created++
		}
		_ = CreateIfEmpty(home, "site", "index.html", nil, uid, gid)
		// Wherever the directory is right now, make the next round create again.
		for _, d := range []string{site, hidden} {
			_ = os.Remove(filepath.Join(d, "index.html"))
			if d == site {
				if st, err := os.Lstat(d); err != nil || !st.IsDir() {
					continue
				}
			}
			_ = os.Remove(filepath.Join(d, "pub"))
		}
		if e, _ := os.ReadDir(outside); len(e) > 0 {
			t.Fatalf("created %s outside the home", e[0].Name())
		}
	}
	close(stop)
	<-done
	if created == 0 {
		t.Fatal("never created anything: the test proves nothing")
	}
}
