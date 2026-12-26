package backup

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPrepareTop(t *testing.T) {
	home, uid, gid := t.TempDir(), os.Getuid(), os.Getgid()
	if err := prepareTop(home, "www", true, false, uid, gid); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(filepath.Join(home, "www")); err != nil || !fi.IsDir() {
		t.Fatal("directory not created", err)
	}
	if err := prepareTop(home, ".profile", false, false, uid, gid); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(home, ".profile"), []byte("x"), 0o600)
	if err := prepareTop(home, ".profile", false, false, uid, gid); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(home, ".profile")); string(b) != "x" {
		t.Fatal("existing file changed")
	}
	if prepareTop(home, "etc", false, true, uid, gid) == nil {
		t.Fatal("top-level symlink accepted")
	}
}
