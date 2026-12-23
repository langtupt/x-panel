package guard

import (
	"encoding/binary"
	"encoding/hex"
	"net"
	"net/netip"
	"os"
	"strings"

	"xpanel/apps/agent/internal/firewall"
)

// Cloudflare's published ranges (cloudflare.com/ips). Behind it every
// visitor has one of these addresses: banning one takes the website down.
var cloudflare = mustPrefixes("173.245.48.0/20", "103.21.244.0/22", "103.22.200.0/22", "103.31.4.0/22", "141.101.64.0/18",
	"108.162.192.0/18", "190.93.240.0/20", "188.114.96.0/20", "197.234.240.0/22", "198.41.128.0/17", "162.158.0.0/15",
	"104.16.0.0/13", "104.24.0.0/14", "172.64.0.0/13", "131.0.72.0/22", "2400:cb00::/32", "2606:4700::/32", "2803:f800::/32",
	"2405:b500::/32", "2405:8100::/32", "2a06:98c0::/29", "2c0f:f248::/32")

func mustPrefixes(l ...string) []netip.Prefix {
	out := make([]netip.Prefix, len(l))
	for i, s := range l {
		out[i] = netip.MustParsePrefix(s)
	}
	return out
}

func covers(list []string, a netip.Addr) bool {
	for _, s := range list {
		if p, err := netip.ParsePrefix(s); err == nil && p.Contains(a) {
			return true
		}
		if b, err := netip.ParseAddr(s); err == nil && b.Unmap() == a {
			return true
		}
	}
	return false
}

func coversIP(list []string, ip string) bool {
	a, err := netip.ParseAddr(ip)
	return err == nil && covers(list, a.Unmap())
}

func validAddr(s string) bool {
	if _, err := netip.ParsePrefix(s); err == nil {
		return true
	}
	_, err := netip.ParseAddr(s)
	return err == nil
}

// protected explains why ip must never be banned ("" = it may be).
func (g *Guard) protected(ip string) string {
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return "địa chỉ không hợp lệ"
	}
	a = a.Unmap()
	switch {
	case a.IsLoopback(), a.IsUnspecified(), a.IsMulticast(), a.IsLinkLocalUnicast():
		return "địa chỉ nội bộ của máy"
	case covers(g.cfg.Trusted, a):
		return "nằm trong danh sách tin cậy"
	case covers(g.cfg.AdminIPs, a):
		return "IP quản trị viên đang dùng"
	case firewall.Allowed(a):
		return "nằm trong danh sách luôn cho phép của tường lửa"
	}
	for _, p := range cloudflare {
		if p.Contains(a) {
			return "địa chỉ của Cloudflare (chặn sẽ làm sập website dùng Cloudflare)"
		}
	}
	for _, b := range serverAddrs() {
		if a == b {
			return "địa chỉ của máy chủ, gateway hoặc DNS"
		}
	}
	return ""
}

// serverAddrs are the server's own addresses, its gateway and DNS servers.
func serverAddrs() []netip.Addr {
	var out []netip.Addr
	add := func(s string) {
		if a, err := netip.ParseAddr(s); err == nil {
			out = append(out, a.Unmap().WithZone(""))
		}
	}
	if l, err := net.InterfaceAddrs(); err == nil {
		for _, a := range l {
			if n, ok := a.(*net.IPNet); ok {
				add(n.IP.String())
			}
		}
	}
	if b, err := os.ReadFile("/etc/resolv.conf"); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			if f := strings.Fields(l); len(f) >= 2 && f[0] == "nameserver" {
				add(f[1])
			}
		}
	}
	if b, err := os.ReadFile("/proc/net/route"); err == nil {
		out = append(out, gateways(string(b))...)
	}
	return out
}

// gateways reads /proc/net/route: addresses are little-endian hex.
func gateways(route string) []netip.Addr {
	var out []netip.Addr
	for _, l := range strings.Split(route, "\n") {
		f := strings.Fields(l)
		if len(f) < 3 || f[1] != "00000000" {
			continue
		}
		if b, err := hex.DecodeString(f[2]); err == nil && len(b) == 4 {
			var v [4]byte
			binary.BigEndian.PutUint32(v[:], binary.LittleEndian.Uint32(b))
			out = append(out, netip.AddrFrom4(v))
		}
	}
	return out
}
