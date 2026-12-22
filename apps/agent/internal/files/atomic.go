package files

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"sync/atomic"
	"syscall"
)

// Every file the panel produces is first written under a temporary name and
// only renamed into place when complete: a dropped connection, a full disk or
// a damaged archive never leaves an empty or truncated file behind.

const (
	tmpPrefix     = ".xpanel-tmp-"
	stagingPrefix = ".xpanel-extract-"
)

// stopped is set when the agent asks the helper to end (timeout, cancelled
// upload); long copies then fail, so their temporary files are cleaned up.
var stopped atomic.Bool

var errStopped = errors.New("thao tác bị dừng giữa chừng (quá thời gian hoặc mất kết nối), chưa thay đổi gì")

// stoppable is a reader that fails once stopped is set.
type stoppable struct{ r io.Reader }

func (s stoppable) Read(b []byte) (int, error) {
	if stopped.Load() {
		return 0, errStopped
	}
	return s.r.Read(b)
}

// friendly explains the errors customers can do something about.
func friendly(err error) error {
	if errors.Is(err, syscall.EDQUOT) || errors.Is(err, syscall.ENOSPC) {
		return errors.New("hết dung lượng hoặc số lượng file cho phép của tài khoản, chưa thay đổi gì")
	}
	return err
}

// writeTemp copies r into a new temporary file in dir and returns its name.
func writeTemp(dir string, mode fs.FileMode, r io.Reader) (string, error) {
	tmp, err := os.CreateTemp(dir, tmpPrefix+"*")
	if err != nil {
		return "", err
	}
	_, err = io.Copy(tmp, stoppable{r})
	if err == nil {
		err = tmp.Chmod(mode)
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr // a full quota may only show up here
	}
	if err != nil {
		os.Remove(tmp.Name())
		return "", err
	}
	return tmp.Name(), nil
}

// replaceFile atomically gives p the content of r.
func replaceFile(p string, mode fs.FileMode, r io.Reader) error {
	tmp, err := writeTemp(path.Dir(p), mode, r)
	if err != nil {
		return err
	}
	if err := os.Rename(tmp, p); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

func upload(p string, in io.Reader) error {
	mode := fs.FileMode(0o644)
	if info, err := os.Stat(p); err == nil {
		if !info.Mode().IsRegular() {
			return errors.New("đã có thư mục cùng tên, không ghi đè được")
		}
		mode = info.Mode().Perm()
	}
	err := replaceFile(p, mode, in)
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return errors.New("tải lên bị ngắt giữa chừng, hãy tải lại file")
	}
	return err
}
