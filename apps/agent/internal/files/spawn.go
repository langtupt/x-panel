package files

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httputil"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"xpanel/apps/agent/internal/accounts"
	"xpanel/pkg/agentproto"
)

const (
	opTimeout = 10 * time.Minute
	// Packing, unpacking and copying a large website takes a while. Stopping
	// it half way is worse than waiting.
	longOpTimeout = time.Hour
	maxLongOps    = 3 // at once, per account
)

var (
	longMu  sync.Mutex
	longOps = map[string]int{}
)

func isLong(op string) bool { return op == "extract" || op == "compress" || op == "copy" }

// startLong reserves one of the owner's slots for a long operation.
func startLong(owner string) (release func(), err error) {
	longMu.Lock()
	defer longMu.Unlock()
	if longOps[owner] >= maxLongOps {
		return nil, errors.New("tài khoản đang có nhiều thao tác nén/giải nén/sao chép chạy cùng lúc, hãy chờ xong rồi thử lại")
	}
	longOps[owner]++
	return func() {
		longMu.Lock()
		defer longMu.Unlock()
		if longOps[owner]--; longOps[owner] <= 0 {
			delete(longOps, owner)
		}
	}, nil
}

// command prepares the confined helper for owner's home.
func command(ctx context.Context, owner string) (*exec.Cmd, error) {
	u, err := accounts.Managed(owner)
	if err != nil {
		return nil, err
	}
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, self, "fshelper", u.HomeDir, u.Uid, u.Gid)
	cmd.Env = []string{"PATH=/nonexistent"}
	// Let the helper remove its temporary files before it goes.
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 20 * time.Second
	return cmd, nil
}

func helperErr(err error, stderr *bytes.Buffer) error {
	if msg := strings.TrimSpace(stderr.String()); msg != "" {
		// Strip the chroot-relative "open /x: " noise down to the reason only when useful.
		return errors.New(msg)
	}
	return err
}

func header(req agentproto.FSRequest) (*bytes.Reader, error) {
	b, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	return bytes.NewReader(append(b, '\n')), nil
}

// Op runs a non-streaming operation.
func Op(ctx context.Context, p agentproto.FSOpParams) (*agentproto.FSResult, error) {
	if p.Request.Op == "upload" || p.Request.Op == "download" {
		return nil, errors.New("use the streaming endpoints for upload/download")
	}
	timeout := opTimeout
	if isLong(p.Request.Op) {
		release, err := startLong(p.Owner)
		if err != nil {
			return nil, err
		}
		defer release()
		timeout = longOpTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd, err := command(ctx, p.Owner)
	if err != nil {
		return nil, err
	}
	h, err := header(p.Request)
	if err != nil {
		return nil, err
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = h, &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, helperErr(err, &stderr)
	}
	res := &agentproto.FSResult{}
	if stdout.Len() > 0 {
		if err := json.Unmarshal(stdout.Bytes(), res); err != nil {
			return nil, err
		}
	}
	return res, nil
}

func writeErr(w http.ResponseWriter, status int, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(agentproto.Response{Error: err.Error()})
}

// sendBody sends the request line, then body in chunked framing. The final
// chunk is only written after the whole body arrived, so the helper can tell
// a finished upload from a connection that dropped.
func sendBody(stdin io.WriteCloser, h, body io.Reader) error {
	defer stdin.Close()
	if _, err := io.Copy(stdin, h); err != nil {
		return err
	}
	cw := httputil.NewChunkedWriter(stdin)
	if _, err := io.Copy(cw, body); err != nil {
		return err
	}
	return cw.Close()
}

// HandleUpload streams the request body into owner:path.
func HandleUpload(w http.ResponseWriter, r *http.Request) {
	cmd, err := command(r.Context(), r.URL.Query().Get("owner"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	h, err := header(agentproto.FSRequest{Op: "upload", Path: r.URL.Query().Get("path")})
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if err := cmd.Start(); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	sendErr := sendBody(stdin, h, r.Body)
	err = cmd.Wait()
	if err == nil {
		err = sendErr
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, helperErr(err, &stderr))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(agentproto.Response{OK: true})
}

// HandleDownload streams owner:path to the response.
func HandleDownload(w http.ResponseWriter, r *http.Request) {
	cmd, err := command(r.Context(), r.URL.Query().Get("owner"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	h, err := header(agentproto.FSRequest{Op: "download", Path: r.URL.Query().Get("path")})
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	var stderr bytes.Buffer
	cmd.Stdin, cmd.Stderr = h, &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if err := cmd.Start(); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	br := bufio.NewReader(stdout)
	line, err := br.ReadString('\n')
	if err != nil || !strings.HasPrefix(line, "OK ") {
		_ = cmd.Wait()
		writeErr(w, http.StatusBadRequest, helperErr(fmt.Errorf("download failed"), &stderr))
		return
	}
	if size, err := strconv.ParseInt(strings.TrimSpace(line[3:]), 10, 64); err == nil {
		w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	_, _ = io.Copy(w, br)
	_ = cmd.Wait()
}
