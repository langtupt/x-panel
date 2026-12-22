// Package fsutil has filesystem helpers that never follow customer-controlled symlinks.
package fsutil

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// The customer can rename and replace everything below base while root works
// there, so checking a path and then using the same path proves nothing: a
// directory swapped for a symlink in between would send root's chown or write
// anywhere on the server. Every step below therefore works on an open
// directory handle (openat), and ownership is changed through the handle.

// SafeMkdirAll creates base/rel one segment at a time without following
// symlinks and gives the new directories to uid:gid. base must be a trusted
// directory. An existing symlink or non-directory is refused.
func SafeMkdirAll(base, rel string, uid, gid int, mode os.FileMode) (string, error) {
	dir, err := openAll(base, rel, uid, gid, mode)
	if err != nil {
		return "", err
	}
	dir.Close()
	return filepath.Join(base, filepath.FromSlash(rel)), nil
}

// CreateIfEmpty writes a placeholder file into the existing directory
// base/rel when that has no entries.
func CreateIfEmpty(base, rel, name string, content []byte, uid, gid int) error {
	dir, err := openAll(base, rel, -1, -1, 0)
	if err != nil {
		return err
	}
	defer dir.Close()
	entries, err := fs.ReadDir(dir.FS(), ".")
	if err != nil || len(entries) > 0 {
		return err
	}
	// O_EXCL refuses a symlink planted meanwhile.
	f, err := dir.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := f.Chown(uid, gid); err != nil {
		return err
	}
	_, err = f.Write(content)
	return err
}

// openAll walks base/rel by handle; with uid >= 0 it creates what is missing.
func openAll(base, rel string, uid, gid int, mode os.FileMode) (*os.Root, error) {
	cur, err := os.OpenRoot(base)
	if err != nil || rel == "" {
		return cur, err
	}
	done := base
	for _, seg := range strings.Split(rel, "/") {
		done = filepath.Join(done, seg)
		next, err := step(cur, seg, uid, gid, mode)
		cur.Close()
		if err != nil {
			return nil, fmt.Errorf("unsafe path %s: %w", done, err)
		}
		cur = next
	}
	return cur, nil
}

var errNotDir = errors.New("not a real directory")

func step(parent *os.Root, seg string, uid, gid int, mode os.FileMode) (*os.Root, error) {
	if seg == "" || seg == "." || seg == ".." || strings.ContainsAny(seg, `/\`) {
		return nil, errors.New("bad path segment")
	}
	created := false
	if uid >= 0 {
		switch err := parent.Mkdir(seg, mode); {
		case err == nil:
			created = true
		case !errors.Is(err, fs.ErrExist):
			return nil, err
		}
	}
	seen, err := parent.Lstat(seg)
	if err != nil {
		return nil, err
	}
	if !seen.IsDir() {
		return nil, errNotDir
	}
	dir, err := parent.OpenRoot(seg)
	if err != nil {
		return nil, err
	}
	// OpenRoot follows a symlink swapped in after the Lstat (never out of
	// parent): only the very directory that was checked is accepted.
	opened, err := dir.Stat(".")
	if err == nil && !os.SameFile(seen, opened) {
		err = errNotDir
	}
	if err == nil && created {
		err = chownDir(dir, uid, gid)
	}
	if err != nil {
		dir.Close()
		return nil, err
	}
	return dir, nil
}

func chownDir(dir *os.Root, uid, gid int) error {
	f, err := dir.Open(".")
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Chown(uid, gid)
}
