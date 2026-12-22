package accounts

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"xpanel/pkg/agentproto"
)

func TestDiskState(t *testing.T) {
	for _, c := range []struct {
		used, total uint64
		want        string
	}{{0, 0, "ok"}, {90, 100, "full"}, {89, 100, ""}, {85, 100, ""}, {84, 100, "ok"}} {
		if got := diskState(c.used, c.total); got != c.want {
			t.Errorf("%d/%d: %q", c.used, c.total, got)
		}
	}
}

func TestCertStage(t *testing.T) {
	now := time.Now()
	for h, want := range map[int]string{-1: "0", 24: "3", 24 * 10: "14", 24 * 20: ""} {
		if got := certStage(now.Add(time.Duration(h)*time.Hour), now); got != want {
			t.Errorf("%dh: %q", h, got)
		}
	}
}

func TestPanelCertName(t *testing.T) {
	if got := panelCertName(&agentproto.PanelSSLInfo{Names: []string{"panel.x.com"}}); got != "Trang quản trị panel.x.com" {
		t.Error(got)
	}
	if got := panelCertName(&agentproto.PanelSSLInfo{}); got != "Trang quản trị" {
		t.Error(got)
	}
}

func TestInboxGroupsPerReader(t *testing.T) {
	boss := int64(1)
	b := inbox{}
	b.add("a", 2, &boss)
	b.add("b", 3, &boss)
	b.add("c", 1, nil)
	if len(b[1]) != 3 || len(b[2]) != 1 || len(b[3]) != 1 {
		t.Errorf("%v", b)
	}
	if l := listLines(make([]string, 20)); !strings.Contains(l, "5 mục khác") {
		t.Error(l)
	}
}

func TestProbe(t *testing.T) {
	code := 200
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Host, "shop.invalid") {
			t.Errorf("host %s", r.Host)
		}
		w.Header().Set("Location", "http://169.254.169.254/")
		w.WriteHeader(code)
	}))
	defer srv.Close()
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	// The name does not resolve: only this server is ever contacted.
	for c, down := range map[int]bool{200: false, 302: false, 404: false, 429: false, 500: true, 502: true} {
		code = c
		if got := probe(context.Background(), "shop.invalid:"+port, false); (got != "") != down {
			t.Errorf("%d: %q", c, got)
		}
	}
	srv.Close()
	if probe(context.Background(), "shop.invalid:"+port, false) == "" {
		t.Error("closed server reported as up")
	}
}
