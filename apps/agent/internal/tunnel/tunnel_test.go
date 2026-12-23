package tunnel

import (
	"strings"
	"testing"

	"xpanel/apps/agent/internal/web"
	"xpanel/pkg/agentproto"
)

func TestRenderNginx(t *testing.T) {
	b, err := renderNginx("")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "api.sock") {
		t.Error("the panel must not be reachable unless asked for")
	}
	b, _ = renderNginx("panel.example.com")
	if s := string(b); !strings.Contains(s, "server_name panel.example.com;") || !strings.Contains(s, "api.sock") {
		t.Error("panel missing", s)
	}
	if agentproto.TunnelService != "unix:"+web.TunnelSocket {
		t.Error("cloudflared and nginx use different sockets")
	}
}

func TestToken(t *testing.T) {
	if !tokenRe.MatchString(strings.Repeat("eyJh", 46)) || tokenRe.MatchString(strings.Repeat("a", 50)+"\nX=1") {
		t.Error("connector token check")
	}
}
