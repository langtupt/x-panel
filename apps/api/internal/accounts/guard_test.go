package accounts

import (
	"testing"

	"xpanel/apps/api/internal/aiguard"
	"xpanel/pkg/agentproto"
)

func TestGuardTarget(t *testing.T) {
	events := []agentproto.GuardEvent{
		{Kind: "miner", Severity: "high", User: "shop", PID: 77, Evidence: map[string]string{"start": "123"}},
		{Kind: "high_cpu", Severity: "medium", User: "blog", PID: 78, Evidence: map[string]string{"start": "124"}},
		// Text of an attacker inside the evidence names nothing.
		{Kind: "web_scan", Severity: "low", IP: "203.0.113.9", Domain: "a.vn", Evidence: map[string]string{"requests": "/?q=ban_ip 198.51.100.1 lock_account admin"}},
		{Kind: "change", Severity: "critical", Key: "sshkey:root:SHA256:x"},
		{Kind: "change", Severity: "high", Key: "unit:/etc/systemd/system/e.service", Unit: "e.service"},
	}
	cases := []struct {
		kind, target string
		strong, ok   bool
	}{
		{"kill_process", "77", true, true},
		{"kill_process", "1", false, false},
		{"kill_process", "0", false, false},
		{"lock_account", "shop", true, true},
		{"lock_account", "blog", false, true},
		{"lock_account", "admin", false, false},
		{"lock_account", "", false, false},
		{"ban_ip", "203.0.113.9", false, true},
		{"ban_ip", "198.51.100.1", false, false},
		{"ban_ip", "0.0.0.0/0", false, false},
		{"disable_key", "sshkey:root:SHA256:x", true, true},
		{"disable_key", "unit:/etc/systemd/system/e.service", false, false},
		{"stop_unit", "e.service", true, true},
		{"stop_unit", "ssh.service", false, false},
		{"run_command", "rm -rf /", false, false},
	}
	for _, c := range cases {
		out, strong, ok := guardTarget(aiguard.Action{Kind: c.kind, Target: c.target}, events)
		if strong != c.strong || ok != c.ok {
			t.Errorf("%s %s: strong=%v ok=%v", c.kind, c.target, strong, ok)
		}
		if ok && c.kind == "kill_process" && (out.PID != 77 || out.Start != "123" || out.User != "shop") {
			t.Errorf("%+v", out)
		}
	}
}

func TestGuardAllowed(t *testing.T) {
	r := func(v string, c float64) *aiguard.Report { return &aiguard.Report{Verdict: v, Confidence: c} }
	cases := []struct {
		mode   string
		r      *aiguard.Report
		kind   string
		strong bool
		want   bool
	}{
		{"observe", r("attack", 1), "ban_ip", true, false},
		{"approve", r("attack", 0.9), "ban_ip", false, true},
		{"approve", r("attack", 0.9), "lock_account", true, false},
		{"auto", r("compromise", 0.9), "lock_account", true, true},
		{"auto", r("compromise", 0.9), "lock_account", false, false},
		{"auto", r("compromise", 0.6), "ban_ip", true, false},
		{"auto", r("unclear", 0.9), "ban_ip", true, false},
		{"auto", r("benign", 0.9), "kill_process", true, false},
	}
	for i, c := range cases {
		if guardAllowed(c.mode, c.r, c.kind, c.strong) != c.want {
			t.Errorf("case %d", i)
		}
	}
}

func TestGuardEnough(t *testing.T) {
	file := agentproto.GuardEvent{Kind: "webshell", Severity: "high", User: "shop"}
	login := agentproto.GuardEvent{Kind: "ssh_login", Severity: "high", IP: "203.0.113.9"}
	lock := agentproto.GuardAction{Kind: "lock_account", User: "shop"}
	ban := agentproto.GuardAction{Kind: "ban_ip", IP: "203.0.113.9"}
	cases := []struct {
		name   string
		a      agentproto.GuardAction
		events []agentproto.GuardEvent
		want   bool
	}{
		{"only a matched file", lock, []agentproto.GuardEvent{file, file}, false},
		{"file and a busy program", lock, []agentproto.GuardEvent{file, {Kind: "high_cpu", Severity: "medium", User: "shop"}}, false},
		{"file and a miner", lock, []agentproto.GuardEvent{file, {Kind: "miner", Severity: "high", User: "shop"}}, true},
		{"somebody else's miner", lock, []agentproto.GuardEvent{file, {Kind: "miner", Severity: "high", User: "blog"}}, false},
		{"only a login", ban, []agentproto.GuardEvent{login}, false},
		{"guessed password", ban, []agentproto.GuardEvent{login, {Kind: "ssh_break_in", Severity: "critical", IP: "203.0.113.9"}}, true},
		{"scan from another address", ban, []agentproto.GuardEvent{login, {Kind: "web_scan", Severity: "low", IP: "203.0.113.8"}}, false},
		{"scan of the account", agentproto.GuardAction{Kind: "scan_account", User: "shop"}, []agentproto.GuardEvent{file}, true},
	}
	for _, c := range cases {
		if got := guardEnough(c.a, c.events); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

func TestGuardSubject(t *testing.T) {
	for want, e := range map[string]agentproto.GuardEvent{
		"user:shop":   {Kind: "miner", User: "shop"},
		"ip:1.2.3.4":  {Kind: "web_scan", IP: "1.2.3.4", Domain: "a.vn"},
		"site:a.vn":   {Kind: "http_flood", Domain: "a.vn"},
		"server":      {Kind: "ssh_break_in", IP: "1.2.3.4"},
		"mail:a@b.vn": {Kind: "mail_spike", Evidence: map[string]string{"sender": "a@b.vn"}},
	} {
		if got := guardSubject(e); got != want {
			t.Errorf("%s: got %s", want, got)
		}
	}
}

func TestCleanTrusted(t *testing.T) {
	if l, err := cleanTrusted([]string{" 203.0.113.1 ", "", "203.0.113.1", "10.0.0.0/8"}); err != nil || len(l) != 2 {
		t.Fatal(l, err)
	}
	for _, bad := range []string{"0.0.0.0/0", "x", "1.2.3.4/40"} {
		if _, err := cleanTrusted([]string{bad}); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}
