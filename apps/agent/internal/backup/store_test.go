package backup

import (
	"context"
	"net/netip"
	"testing"
)

func TestPinFTPHost(t *testing.T) {
	names := map[string][]string{
		"ftp.example.com": {"203.0.113.5", "2001:db8::5"}, "nas.lan": {"192.168.1.9"},
		"evil.example.com": {"127.0.0.1"}, "mixed.example.com": {"203.0.113.5", "::1"},
		"meta.example.com": {"169.254.169.254"}, "mapped.example.com": {"::ffff:127.0.0.1"},
		// Numeric forms that are not addresses to Go but are to the C library.
		"2130706433": {"127.0.0.1"}, "127.1": {"127.0.0.1"},
	}
	lookup := func(_ context.Context, _, host string) (out []netip.Addr, _ error) {
		for _, s := range names[host] {
			out = append(out, netip.MustParseAddr(s))
		}
		return out, nil
	}
	for host, want := range map[string]string{
		"ftp.example.com": "ftp.example.com:21:203.0.113.5,[2001:db8::5]", "nas.lan": "nas.lan:21:192.168.1.9",
		"203.0.113.5": "", "[2001:db8::5]": "",
	} {
		if got, err := pinFTPHost(context.Background(), host, 21, lookup); err != nil || got != want {
			t.Errorf("%s: %q, %v", host, got, err)
		}
	}
	for _, host := range []string{"evil.example.com", "mixed.example.com", "meta.example.com", "mapped.example.com", "2130706433",
		"127.1", "127.0.0.1", "[::1]", "0.0.0.0", "0.1.2.3", "[::]", "169.254.169.254", "[fe80::1]", "[::ffff:127.0.0.1]", "missing.example.com"} {
		if pin, err := pinFTPHost(context.Background(), host, 21, lookup); err == nil {
			t.Errorf("%s accepted (%q)", host, pin)
		}
	}
}
