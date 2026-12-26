// Package files implements the web file manager. Operations run in a helper
// process ("xpanel-agent fshelper") that chroots into the customer's home and
// drops to their uid/gid before reading the request, so every path is
// confined to the home and checked with the customer's own permissions.
package files

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http/httputil"
	"os"
	"path"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"xpanel/pkg/agentproto"
)

const (
	MaxEditSize    = 2 << 20 // text editor limit
	maxListEntries = 5000
)

// clean turns a request path into an absolute path inside the chroot.
func clean(p string) string { return path.Clean("/" + p) }

func dispatch(req agentproto.FSRequest, in io.Reader, out io.Writer) (*agentproto.FSResult, error) {
	switch req.Op {
	case "list":
		return list(clean(req.Path))
	case "read":
		return read(clean(req.Path))
	case "write":
		return nil, write(clean(req.Path), req.Content)
	case "create":
		return nil, create(clean(req.Path))
	case "mkdir":
		return nil, os.Mkdir(clean(req.Path), 0o755)
	case "rename":
		return nil, rename(clean(req.Path), clean(req.To))
	case "move":
		return nil, move(req.Paths, clean(req.To))
	case "copy":
		return nil, copyAll(req.Paths, clean(req.To))
	case "delete":
		return nil, remove(req.Paths)
	case "chmod":
		return nil, chmod(clean(req.Path), req.Mode)
	case "compress":
		skipped, err := compress(req.Paths, clean(req.To))
		return &agentproto.FSResult{Skipped: skipped}, err
	case "extract":
		skipped, err := extract(clean(req.Path), clean(req.To))
		return &agentproto.FSResult{Skipped: skipped}, err
	case "upload":
		// Chunked framing: the stream only ends cleanly when the agent
		// received the whole body (see HandleUpload).
		return nil, upload(clean(req.Path), httputil.NewChunkedReader(in))
	case "download":
		return nil, download(clean(req.Path), out)
	}
	return nil, fmt.Errorf("unknown op %q", req.Op)
}

func list(dir string) (*agentproto.FSResult, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	if len(entries) > maxListEntries {
		entries = entries[:maxListEntries]
	}
	res := &agentproto.FSResult{Entries: []agentproto.FSEntry{}}
	for _, e := range entries {
		info, err := e.Info() // lstat
		if err != nil {
			continue
		}
		fe := agentproto.FSEntry{Name: e.Name(), Size: info.Size(), ModTime: info.ModTime(),
			Mode: fmt.Sprintf("%03o", info.Mode().Perm()), Type: "file"}
		switch {
		case info.Mode()&fs.ModeSymlink != 0:
			fe.Type = "link"
			fe.Target, _ = os.Readlink(path.Join(dir, e.Name()))
		case info.IsDir():
			fe.Type = "dir"
		}
		res.Entries = append(res.Entries, fe)
	}
	sort.SliceStable(res.Entries, func(i, j int) bool {
		a, b := res.Entries[i], res.Entries[j]
		if (a.Type == "dir") != (b.Type == "dir") {
			return a.Type == "dir"
		}
		return strings.ToLower(a.Name) < strings.ToLower(b.Name)
	})
	return res, nil
}

func regular(p string) (fs.FileInfo, error) {
	info, err := os.Stat(p)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("không phải file thường")
	}
	return info, nil
}

func read(p string) (*agentproto.FSResult, error) {
	info, err := regular(p)
	if err != nil {
		return nil, err
	}
	if info.Size() > MaxEditSize {
		return nil, errors.New("file quá lớn để mở trong trình soạn thảo (tối đa 2 MB)")
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	if !utf8.Valid(b) {
		return nil, errors.New("file nhị phân, không mở được bằng trình soạn thảo")
	}
	return &agentproto.FSResult{Content: string(b)}, nil
}

// create makes an empty file and never touches an existing one.
func create(p string) error {
	f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if errors.Is(err, fs.ErrExist) {
		return errors.New("đã tồn tại file hoặc thư mục cùng tên")
	}
	if err != nil {
		return err
	}
	return f.Close()
}

// write replaces the file atomically, keeping its permissions.
func write(p, content string) error {
	if len(content) > MaxEditSize {
		return errors.New("nội dung quá lớn (tối đa 2 MB)")
	}
	mode := fs.FileMode(0o644)
	if info, err := os.Stat(p); err == nil {
		if !info.Mode().IsRegular() {
			return errors.New("không phải file thường")
		}
		mode = info.Mode().Perm()
	}
	return replaceFile(p, mode, strings.NewReader(content))
}

func rename(from, to string) error {
	if from == "/" {
		return errors.New("không thể đổi tên thư mục gốc")
	}
	if _, err := os.Lstat(to); err == nil {
		return fmt.Errorf("%s đã tồn tại", to)
	}
	return os.Rename(from, to)
}

func remove(paths []string) error {
	for _, raw := range paths {
		p := clean(raw)
		if p == "/" {
			return errors.New("không thể xóa thư mục gốc")
		}
		if err := os.RemoveAll(p); err != nil {
			return err
		}
	}
	return nil
}

func chmod(p, mode string) error {
	m, err := strconv.ParseUint(mode, 8, 32)
	if err != nil || m > 0o777 {
		return errors.New("quyền không hợp lệ (ví dụ 644, 755)")
	}
	return os.Chmod(p, fs.FileMode(m))
}

// download writes "OK <size>\n" followed by the file, so the agent can
// report errors before it starts streaming.
func download(p string, out io.Writer) error {
	info, err := regular(p)
	if err != nil {
		return err
	}
	f, err := os.Open(p)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := fmt.Fprintf(out, "OK %d\n", info.Size()); err != nil {
		return err
	}
	_, err = io.Copy(out, f)
	return err
}
