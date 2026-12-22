package accounts

import (
	"slices"
	"testing"

	"xpanel/apps/api/internal/cloudflare"
)

func TestPlanRecord(t *testing.T) {
	yes, no := true, false
	a := MailDNSRecord{Type: "A", Name: "x.com", Value: "192.0.2.1"}
	mailA := a
	mailA.dnsOnly = true
	mx := MailDNSRecord{Type: "MX", Name: "x.com", Value: "mail.x.com", Priority: 10}
	spf := MailDNSRecord{Type: "TXT", Name: "x.com", Value: "v=spf1 mx -all"}
	rec := func(id, typ, content string, proxied *bool) cloudflare.Record {
		return cloudflare.Record{ID: id, Type: typ, Name: "x.com", Content: content, Proxied: proxied}
	}
	for name, c := range map[string]struct {
		want MailDNSRecord
		cur  []cloudflare.Record
		act  string
		del  []string
		add  bool
	}{
		"nothing there":         {a, nil, DNSCreate, nil, true},
		"already right":         {a, []cloudflare.Record{rec("1", "A", "192.0.2.1", &yes)}, DNSOK, nil, true},
		"mail behind the proxy": {mailA, []cloudflare.Record{rec("1", "A", "192.0.2.1", &yes)}, DNSConflict, []string{"1"}, true},
		"other address":         {a, []cloudflare.Record{rec("1", "A", "198.51.100.9", &no)}, DNSConflict, []string{"1"}, true},
		"right and a stale one": {a, []cloudflare.Record{rec("1", "A", "192.0.2.1", &no), rec("2", "A", "198.51.100.9", &no)}, DNSConflict, []string{"2"}, false},
		"own IPv6 stays":        {a, []cloudflare.Record{rec("1", "A", "192.0.2.1", &no), rec("2", "AAAA", "2001:db8::1", &no)}, DNSOK, nil, true},
		"alias in the way":      {a, []cloudflare.Record{rec("1", "CNAME", "host.example", &no), rec("2", "TXT", "hello", nil)}, DNSConflict, []string{"1"}, true},
		"other mail server":     {mx, []cloudflare.Record{rec("1", "MX", "aspmx.l.google.com", nil)}, DNSConflict, []string{"1"}, true},
		"same mail server":      {mx, []cloudflare.Record{rec("1", "MX", "mail.x.com.", nil), rec("2", "CNAME", "host.example", nil)}, DNSOK, nil, true},
		"other TXT stay":        {spf, []cloudflare.Record{rec("1", "TXT", `"google-site-verification=1"`, nil)}, DNSCreate, nil, true},
		"second SPF":            {spf, []cloudflare.Record{rec("1", "TXT", `"v=spf1 include:_spf.google.com ~all"`, nil), rec("2", "TXT", "keep", nil)}, DNSConflict, []string{"1"}, true},
		"quoted SPF":            {spf, []cloudflare.Record{rec("1", "TXT", `"v=spf1 mx -all"`, nil)}, DNSOK, nil, true},
	} {
		got := planRecord(c.want, c.cur, []string{"192.0.2.1", "2001:db8::1"})
		if got.Action != c.act || !slices.Equal(got.del, c.del) || (got.record.Type != "") != c.add {
			t.Errorf("%s: %s del=%v record=%+v", name, got.Action, got.del, got.record)
		}
	}
	got := planRecord(a, []cloudflare.Record{rec("1", "A", "198.51.100.9", &yes)}, nil)
	if !*got.record.Proxied {
		t.Error("a proxied website must stay proxied")
	}
}

func TestWildcardNames(t *testing.T) {
	got := wildcardNames("x.com", []string{"www.x.com", "a.b.x.com", "other.net"})
	if !slices.Equal(got, []string{"x.com", "*.x.com", "a.b.x.com", "other.net"}) {
		t.Errorf("got %v", got)
	}
}

func TestPickIPv4(t *testing.T) {
	if got := pickIPv4([]string{"127.0.0.1", "10.0.0.5", "2001:db8::1", "203.0.113.7"}); got != "203.0.113.7" {
		t.Error(got)
	}
	if got := pickIPv4([]string{"::1", "10.0.0.5"}); got != "10.0.0.5" {
		t.Error(got)
	}
}
