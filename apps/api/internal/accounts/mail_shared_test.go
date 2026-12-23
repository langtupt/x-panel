package accounts

import (
	"testing"

	"xpanel/apps/api/internal/mailrepo"
	"xpanel/apps/api/internal/users"
)

func TestMailSharedInput(t *testing.T) {
	admin, user := &users.User{Role: users.RoleAdmin}, &users.User{Role: users.RoleUser}
	for _, c := range []struct {
		who  *users.User
		in   MailSharedInput
		host string
		ok   bool
	}{
		{user, MailSharedInput{Shared: "m365", Host: " A-com.mail.protection.outlook.com. "}, "a-com.mail.protection.outlook.com", true},
		{user, MailSharedInput{Shared: "m365", Host: "a-com.k-v1.mx.microsoft"}, "a-com.k-v1.mx.microsoft", true},
		{user, MailSharedInput{Shared: "m365", Host: "evil.com"}, "", false},
		{user, MailSharedInput{Shared: "m365", Host: "x]:25,evil.mail.protection.outlook.com"}, "", false},
		{user, MailSharedInput{Shared: "google", Host: "evil.com"}, "smtp.google.com", true},
		{user, MailSharedInput{Shared: "other", Host: "mail.b.com"}, "", false},
		{admin, MailSharedInput{Shared: "other", Host: "mail.b.com"}, "mail.b.com", true},
		{admin, MailSharedInput{Shared: "other", Host: "mail.own.com"}, "", false},
		{admin, MailSharedInput{Shared: "other", Host: "10.0.0.1"}, "", false},
		{user, MailSharedInput{Host: "evil.com"}, "", true},
		{admin, MailSharedInput{Shared: "yahoo"}, "", false},
	} {
		in := c.in
		if err := in.check(c.who, "mail.own.com"); (err == nil) != c.ok || c.ok && in.Host != c.host {
			t.Errorf("%+v: %v, host %q", c.in, err, in.Host)
		}
	}
}

func TestMailPolicyDNS(t *testing.T) {
	for _, c := range []struct {
		d       mailrepo.Domain
		mx, spf string
		prio    int
	}{
		{mailrepo.Domain{MXHere: true}, "h.net", "v=spf1 mx a:h.net -all", 10},
		{mailrepo.Domain{Shared: "m365", SharedHost: "o.mx.microsoft", MXHere: true}, "h.net", "v=spf1 mx a:h.net include:spf.protection.outlook.com -all", 10},
		{mailrepo.Domain{Shared: "m365", SharedHost: "o.mx.microsoft"}, "o.mx.microsoft", "v=spf1 a:h.net include:spf.protection.outlook.com -all", 10},
		{mailrepo.Domain{Shared: "google", SharedHost: googleMX}, googleMX, "v=spf1 a:h.net include:_spf.google.com -all", 1},
		{mailrepo.Domain{Shared: "other", SharedHost: "m.b.com"}, "m.b.com", "v=spf1 a:h.net a:m.b.com -all", 10},
	} {
		r := mailPolicyDNS(&c.d, "h.net")
		if r[0].Value != c.mx || r[0].Priority != c.prio || r[1].Value != c.spf {
			t.Errorf("%+v: %+v", c.d, r)
		}
	}
}
