package web

import (
	"bytes"
	"strings"
	"testing"
)

func render(t *testing.T, v vhostData) string {
	t.Helper()
	var b bytes.Buffer
	if err := vhostTmpl.Execute(&b, v); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// Servers without the Cloudflare Tunnel must see nothing of it.
func TestVhostTunnel(t *testing.T) {
	for _, ssl := range []bool{false, true} {
		v := vhostData{Domain: "a.test", Names: "a.test", Root: "/r", PHPSocket: "/p.sock", SSL: ssl, ACMERoot: "/acme"}
		off := render(t, v)
		for _, s := range []string{"unix:/run/xpanel-tunnel", "$xpanel_scheme", "$xpanel_https", "real_ip", "tunnel"} {
			if strings.Contains(off, s) {
				t.Errorf("ssl=%v: %q in a vhost without tunnel", ssl, s)
			}
		}
		v.Tunnel = TunnelSocket
		on := render(t, v)
		if strings.Count(on, "listen unix:"+TunnelSocket+";") != 1 {
			t.Errorf("ssl=%v: the socket must be served by exactly one server block\n%s", ssl, on)
		}
		// It is the block with the website, not the redirect to HTTPS.
		if i := strings.Index(on, "listen unix:"); !strings.Contains(on[i:], "root /r;") || strings.Contains(on[i:], "server_name") {
			t.Errorf("ssl=%v: socket in the wrong block\n%s", ssl, on)
		}
	}
}
