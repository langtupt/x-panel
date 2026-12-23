package agentproto

import "time"

// System guard (see apps/agent/internal/guard): sensors and reflexes run in
// the agent; the API keeps the incidents and asks the AI.
const (
	ActionGuardConfigure = "guard.configure" // GuardConfig
	ActionGuardStatus    = "guard.status"    // -> GuardStatus
	ActionGuardEvents    = "guard.events"    // GuardEventsParams -> GuardEvents
	ActionGuardAct       = "guard.act"       // GuardAction -> GuardAction
	ActionGuardUndo      = "guard.undo"      // GuardRef -> GuardAction
	ActionGuardEvidence  = "guard.evidence"  // GuardEvidenceParams -> TaskLog (read only)
	ActionGuardAccept    = "guard.accept"    // GuardAcceptParams: this change is legitimate
	ActionGuardSwitch    = "guard.switch"    // GuardSwitchParams: emergency stop
)

const (
	GuardObserve = "observe" // report only
	GuardApprove = "approve" // light actions alone, strong ones after approval
	GuardAuto    = "auto"    // light and strong actions alone
)

type GuardConfig struct {
	Enabled bool   `json:"enabled"`
	Mode    string `json:"mode"`
	// Addresses and networks never banned, besides the firewall's allow list.
	Trusted []string `json:"trusted"`
	// Addresses administrators recently signed in from.
	AdminIPs []string `json:"admin_ips"`
}

type GuardStatus struct {
	Config       GuardConfig   `json:"config"`
	Off          bool          `json:"off"` // emergency stop
	BaselineAt   *time.Time    `json:"baseline_at"`
	LastCheck    *time.Time    `json:"last_check"`
	Paused       bool          `json:"paused"` // too many actions in an hour
	Active       []GuardAction `json:"active"` // actions still in effect
	LastSeq      int64         `json:"last_seq"`
	SensorErrors []string      `json:"sensor_errors"`
}

// GuardEvent is one thing a sensor noticed. Detail and Evidence can hold
// text written by an attacker.
type GuardEvent struct {
	Seq      int64             `json:"seq"`
	Time     time.Time         `json:"time"`
	Kind     string            `json:"kind"`
	Severity string            `json:"severity"` // low | medium | high | critical
	Key      string            `json:"key"`      // what it is about; also the change to accept
	User     string            `json:"user,omitempty"`
	IP       string            `json:"ip,omitempty"`
	Domain   string            `json:"domain,omitempty"`
	PID      int               `json:"pid,omitempty"`
	Unit     string            `json:"unit,omitempty"`
	Detail   string            `json:"detail"`
	Evidence map[string]string `json:"evidence,omitempty"`
	Action   *GuardAction      `json:"action,omitempty"` // reflex taken
}

type GuardEventsParams struct {
	After int64 `json:"after"`
}

type GuardEvents struct {
	Events []GuardEvent `json:"events"`
	Seq    int64        `json:"seq"`
}

// GuardAction kinds. Group A is light and expires by itself, group B is
// strong and reversible. There is no "run a command" on purpose.
const (
	GuardBanIP       = "ban_ip"       // A: IP
	GuardLimitSite   = "limit_site"   // A: Domain
	GuardKillProcess = "kill_process" // A: PID (+Start), of a hosting account or flagged by a sensor
	GuardBlockEgress = "block_egress" // B: User
	GuardStopCron    = "stop_cron"    // B: User
	GuardHoldMail    = "hold_mail"    // B: Sender
	GuardDisableKey  = "disable_key"  // B: Key (an SSH key that is not in the baseline)
	GuardStopUnit    = "stop_unit"    // B: Unit (a unit that is not in the baseline)
	// Carried out by the API, not by the agent.
	GuardLockAccount = "lock_account" // B: User
	GuardScanAccount = "scan_account" // A: User
)

type GuardAction struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`
	IP      string `json:"ip,omitempty"`
	User    string `json:"user,omitempty"`
	Domain  string `json:"domain,omitempty"`
	PID     int    `json:"pid,omitempty"`
	Start   string `json:"start,omitempty"` // process start time, so a reused PID is safe
	Unit    string `json:"unit,omitempty"`
	Sender  string `json:"sender,omitempty"`
	Key     string `json:"key,omitempty"`
	Seconds int    `json:"seconds,omitempty"`
	By      string `json:"by"` // reflex | ai | admin
	Reason  string `json:"reason"`

	At      time.Time  `json:"at"`
	Expires *time.Time `json:"expires,omitempty"`
	Undone  *time.Time `json:"undone,omitempty"`
	Result  string     `json:"result,omitempty"`
}

// GuardStrong reports whether kind belongs to group B.
func GuardStrong(kind string) bool {
	switch kind {
	case GuardBanIP, GuardLimitSite, GuardKillProcess, GuardScanAccount:
		return false
	}
	return true
}

type GuardRef struct {
	ID string `json:"id"`
}

// GuardEvidenceParams: Kind is processes | process | connections | logins |
// weblog | changes | recent_files | mail_queue.
type GuardEvidenceParams struct {
	Kind   string `json:"kind"`
	User   string `json:"user,omitempty"`
	Domain string `json:"domain,omitempty"`
	IP     string `json:"ip,omitempty"`
	PID    int    `json:"pid,omitempty"`
}

type GuardAcceptParams struct {
	Key string `json:"key"`
}

type GuardSwitchParams struct {
	Off bool `json:"off"`
}
