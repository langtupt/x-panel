package files

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCreateNeverTouchesAnExistingFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a.txt")
	if err := create(p); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("content"), 0o644); err != nil {
		t.Fatal(err)
	}
	if create(p) == nil {
		t.Fatal("existing file accepted")
	}
	if b, _ := os.ReadFile(p); string(b) != "content" {
		t.Fatalf("file emptied: %q", b)
	}
}
