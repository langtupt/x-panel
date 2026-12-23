package mail

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"xpanel/pkg/agentproto"
)

var sharedParams = agentproto.MailSyncParams{
	Domains: []agentproto.MailDomain{
		{Domain: "a.com", SharedHost: "a-com.mail.protection.outlook.com", MXHere: true},
		{Domain: "b.com", SharedHost: "smtp.google.com"},
		{Domain: "sub.b.com"},
	},
	Mailboxes: []agentproto.MailBox{{Address: "info@a.com"}, {Address: "info@b.com"}, {Address: "x@sub.b.com"}},
	Aliases:   []agentproto.MailForward{{Source: "sales@a.com", Destinations: []string{"info@a.com"}}},
}

func TestSharedMaps(t *testing.T) {
	relay, transport, rcpt := sharedMaps(sharedParams)
	if relay != "a.com OK\nb.com OK\n" {
		t.Errorf("relay: %q", relay)
	}
	for _, l := range []string{"a.com smtp:[a-com.mail.protection.outlook.com]\n", "info@a.com lmtp:unix:private/dovecot-lmtp\n"} {
		if !strings.Contains(transport, l) {
			t.Errorf("transport lacks %q", l)
		}
	}
	if strings.Contains(transport, "sub.b.com") {
		t.Error("normal domain has a transport")
	}
	for _, l := range []string{"a.com reject_unverified_recipient\n", "b.com 550 ", "sub.b.com DUNNO\n", "info@a.com DUNNO\n", "sales@a.com DUNNO\n"} {
		if !strings.Contains(rcpt, l) {
			t.Errorf("rcpt lacks %q", l)
		}
	}
	if r, tr, rc := sharedMaps(agentproto.MailSyncParams{Domains: []agentproto.MailDomain{{Domain: "c.com"}}}); r+tr+rc != "" {
		t.Error("maps without a shared domain")
	}
}

func TestLoopCheck(t *testing.T) {
	old := sharedFile
	sharedFile = filepath.Join(t.TempDir(), "shared_rcpt")
	defer func() { sharedFile = old }()
	_, _, rcpt := sharedMaps(sharedParams)
	if err := os.WriteFile(sharedFile, []byte(rcpt), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ rcpt, mark, want string }{
		{"Bob@A.com", "", "hX-XPanel-Shared\x00a.com\x00"}, // first time: marked
		{"bob@a.com", "a.com", "y550 5.4.6"},               // came back
		{"info@a.com", "a.com", "a"},                       // forwarded back to a mailbox here
		{"sales@a.com", "a.com", "a"},
		{"bob@b.com", "b.com", "a"}, // refused by Postfix itself
		{"bob@a.com", "other.com", "hX-XPanel-Shared\x00a.com\x00"},
	} {
		var in, out bytes.Buffer
		in.Write(packet('O', "\x00\x00\x00\x06\x00\x00\x01\xff\x00\x1f\xff\xff"))
		in.Write(packet('M', "<x@y.z>\x00"))
		in.Write(packet('R', "<"+c.rcpt+">\x00"))
		if c.mark != "" {
			in.Write(packet('L', "X-XPanel-Shared\x00"+c.mark+"\x00"))
		}
		in.Write(packet('E'))
		in.Write(packet('Q'))
		if err := serveMilter(&in, &out, &loopCheck{}); err != nil {
			t.Fatal(err)
		}
		n := 3
		if c.mark != "" {
			n++
		}
		if got := replies(t, out.Bytes()); !strings.HasPrefix(got[n], c.want) {
			t.Errorf("%s marked %q: %q", c.rcpt, c.mark, got)
		}
	}
}
