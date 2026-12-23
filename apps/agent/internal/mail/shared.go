package mail

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"xpanel/apps/agent/internal/run"
	"xpanel/pkg/agentproto"
)

// A shared domain has some addresses here and the others at another provider
// (Microsoft 365, Google Workspace, another mail server). Postfix treats it as
// a relay domain: addresses that exist here go to Dovecot, all others to the
// provider.
//
// Which outside mail may take that way depends on where the MX points:
//   - to the provider: it sends us only what it does not have itself, so an
//     address unknown here exists nowhere and is refused. Sending it back
//     would make a loop.
//   - to this server: the provider is asked whether the address exists before
//     the message is accepted (if it does not answer, the sender is told to
//     try again later), and a header marks what was passed on, so a
//     message that comes back is refused instead of circling.
//
// Logged-in senders may always write to every address of the domain.
const (
	loopAddr    = "127.0.0.1:8894"
	loopHeader  = "X-XPanel-Shared"
	verifyAtMX  = "reject_unverified_recipient"
	unknownHere = "550 5.1.1 No such mailbox on this server; programs on it must log in (port 587) to write to the rest of this domain"
)

// sharedFile lists recipients of shared domains for port 25 (a variable for tests).
var sharedFile = filepath.Join(mapDir, "shared_rcpt")

// sharedMaps builds the maps for shared domains: relayed domains, transports
// and the port 25 recipient rules.
func sharedMaps(p agentproto.MailSyncParams) (relay, transport, rcpt string) {
	var rl, tr, rc strings.Builder
	shared := map[string]bool{}
	for _, d := range p.Domains {
		if d.SharedHost == "" {
			continue
		}
		shared[d.Domain] = true
		fmt.Fprintf(&rl, "%s OK\n", d.Domain)
		fmt.Fprintf(&tr, "%s smtp:[%s]\n", d.Domain, d.SharedHost)
		rule := unknownHere
		if d.MXHere {
			rule = verifyAtMX
		}
		fmt.Fprintf(&rc, "%s %s\n", d.Domain, rule)
	}
	if len(shared) == 0 {
		return "", "", ""
	}
	for _, d := range p.Domains {
		if !shared[d.Domain] {
			// Access maps also match parent domains: a normal subdomain of a
			// shared domain must not get its rule.
			fmt.Fprintf(&rc, "%s DUNNO\n", d.Domain)
		}
	}
	domainOf := func(addr string) string { _, d, _ := strings.Cut(addr, "@"); return d }
	for _, b := range p.Mailboxes {
		if shared[domainOf(b.Address)] {
			fmt.Fprintf(&tr, "%s lmtp:unix:private/dovecot-lmtp\n", b.Address)
			fmt.Fprintf(&rc, "%s DUNNO\n", b.Address)
		}
	}
	for _, a := range p.Aliases {
		if shared[domainOf(a.Source)] {
			fmt.Fprintf(&rc, "%s DUNNO\n", a.Source)
		}
	}
	return rl.String(), tr.String(), rc.String()
}

// configureShared points Postfix to the maps; servers without a shared domain
// keep their configuration. It reports whether anything changed.
func configureShared(ctx context.Context) (bool, error) {
	changed := false
	for _, kv := range [][2]string{
		{"relay_domains", "hash:" + mapDir + "/relay_domains"},
		{"transport_maps", "hash:" + mapDir + "/transport"},
		// Without this, relay_domains would open every subdomain as well.
		{"parent_domain_matches_subdomains", "smtpd_access_maps"},
		{"smtpd_recipient_restrictions", "permit_sasl_authenticated, reject_unauth_destination, check_recipient_access hash:" + sharedFile},
		{"unverified_recipient_reject_code", "550"},
		{"unverified_recipient_reject_reason", "Address not found"},
		// Ask again soon: the address may be new, or the provider was down.
		{"address_verify_negative_refresh_time", "2m"},
		{"smtpd_milters", portMilter + ", inet:" + loopAddr},
	} {
		if out, err := run.Output(ctx, "postconf", "-h", kv[0]); err == nil && strings.TrimSpace(out) == kv[1] {
			continue
		}
		if err := postconf(ctx, "-e", kv[0]+" = "+kv[1]); err != nil {
			return changed, err
		}
		changed = true
	}
	return changed, nil
}

var sharedRules struct {
	sync.Mutex
	mod   time.Time
	rules map[string]string
}

// passedOn returns the shared domain when mail for addr goes on to the provider.
func passedOn(addr string) string {
	sharedRules.Lock()
	defer sharedRules.Unlock()
	if fi, err := os.Stat(sharedFile); err != nil {
		return ""
	} else if !fi.ModTime().Equal(sharedRules.mod) {
		b, err := os.ReadFile(sharedFile)
		if err != nil {
			return ""
		}
		m := map[string]string{}
		for _, line := range strings.Split(string(b), "\n") {
			if k, v, ok := strings.Cut(line, " "); ok {
				m[k] = v
			}
		}
		sharedRules.rules, sharedRules.mod = m, fi.ModTime()
	}
	addr = strings.ToLower(strings.Trim(addr, "<>"))
	at := strings.LastIndexByte(addr, '@')
	if at < 0 {
		return ""
	}
	if _, here := sharedRules.rules[addr]; here || sharedRules.rules[addr[at+1:]] != verifyAtMX {
		return ""
	}
	return addr[at+1:]
}

// loopCheck refuses mail for a shared domain that was passed on once already.
type loopCheck struct {
	domains map[string]bool // passed on now
	marks   map[string]bool // passed on before
}

func (l *loopCheck) macro(byte, map[string]string) {}

func (l *loopCheck) rcpt(addr string) {
	if d := passedOn(addr); d != "" {
		l.domains[d] = true
	}
}

func (l *loopCheck) header(name, value string) {
	if strings.EqualFold(name, loopHeader) {
		l.marks[strings.ToLower(strings.TrimSpace(value))] = true
	}
}

func (l *loopCheck) end() (string, [][2]string) {
	var add [][2]string
	for d := range l.domains {
		if l.marks[d] {
			return "550 5.4.6 Address unknown on both mail systems of " + d, nil
		}
		add = append(add, [2]string{loopHeader, d})
	}
	return "", add
}

func (l *loopCheck) reset() { l.domains, l.marks = map[string]bool{}, map[string]bool{} }

// ServeLoopCheck runs the loop milter for port 25 until ctx ends.
func ServeLoopCheck(ctx context.Context, log *slog.Logger) {
	listenMilter(ctx, log, "shared-domain milter", loopAddr, func() milterCheck { return &loopCheck{} })
}
