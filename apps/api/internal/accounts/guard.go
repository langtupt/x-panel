package accounts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"xpanel/apps/api/internal/aiguard"
	"xpanel/apps/api/internal/apperr"
	"xpanel/apps/api/internal/settings"
	"xpanel/apps/api/internal/users"
	"xpanel/pkg/agentproto"
)

// System guard: the agent's sensors and reflexes work alone; here their
// events become incidents, the AI investigates the serious ones, and what it
// proposes is checked against the sensors before anything is carried out.

const (
	guardKey     = "guard"
	guardSeqKey  = "guard_seq"
	guardScanKey = "guard_scan"
	// Below this the AI only proposes.
	guardConfidence = 0.7
	guardMaxFile    = 60 << 10
)

// --- settings -----------------------------------------------------------

type guardConfig struct {
	Enabled    bool              `json:"enabled"`
	Mode       string            `json:"mode"`
	Trusted    []string          `json:"trusted"`
	AIEnabled  bool              `json:"ai_enabled"`
	Provider   string            `json:"provider"`
	Model      string            `json:"model"`
	DailyLimit int               `json:"daily_limit"`
	Keys       map[string]string `json:"keys"` // provider -> sealed key
}

type GuardSettings struct {
	Enabled    bool                `json:"enabled"`
	Mode       string              `json:"mode"`
	Trusted    []string            `json:"trusted"`
	AIEnabled  bool                `json:"ai_enabled"`
	Provider   string              `json:"provider"`
	Model      string              `json:"model"`
	DailyLimit int                 `json:"daily_limit"`
	KeysSet    map[string]bool     `json:"keys_set"`
	Models     map[string][]string `json:"models"`
}

type GuardSettingsInput struct {
	Enabled    bool     `json:"enabled"`
	Mode       string   `json:"mode"`
	Trusted    []string `json:"trusted"`
	AIEnabled  bool     `json:"ai_enabled"`
	Provider   string   `json:"provider"`
	Model      string   `json:"model"`
	DailyLimit int      `json:"daily_limit"`
	APIKey     *string  `json:"api_key"` // for Provider; nil = unchanged, "" = remove
}

func (s *Service) guardConfig(ctx context.Context) (guardConfig, error) {
	c := guardConfig{Mode: agentproto.GuardObserve, Trusted: []string{}, Provider: aiguard.Claude, Model: aiguard.Models[aiguard.Claude][0], DailyLimit: 30}
	v, err := settings.NewRepo(s.pool).Get(ctx, guardKey)
	if err == nil && v != "" {
		err = json.Unmarshal([]byte(v), &c)
	}
	if c.Keys == nil {
		c.Keys = map[string]string{}
	}
	return c, err
}

func (c guardConfig) public() GuardSettings {
	set := map[string]bool{}
	for p := range aiguard.Models {
		set[p] = c.Keys[p] != ""
	}
	return GuardSettings{Enabled: c.Enabled, Mode: c.Mode, Trusted: c.Trusted, AIEnabled: c.AIEnabled, Provider: c.Provider, Model: c.Model,
		DailyLimit: c.DailyLimit, KeysSet: set, Models: aiguard.Models}
}

func guardAdmin(actor *users.User) error {
	if actor.Role != users.RoleAdmin {
		return apperr.Forbidden("chỉ admin quản lý bảo vệ hệ thống")
	}
	return nil
}

func cleanTrusted(in []string) ([]string, error) {
	out := []string{}
	for _, v := range in {
		v = strings.TrimSpace(v)
		if v == "" || slices.Contains(out, v) {
			continue
		}
		if p, err := netip.ParsePrefix(v); err == nil {
			if p.Bits() < 8 {
				return nil, apperr.Invalid("dải địa chỉ quá rộng: %s", v)
			}
		} else if _, err := netip.ParseAddr(v); err != nil {
			return nil, apperr.Invalid("địa chỉ không hợp lệ: %s", v)
		}
		out = append(out, v)
	}
	if len(out) > 200 {
		return nil, apperr.Invalid("danh sách quá dài")
	}
	return out, nil
}

func (s *Service) SaveGuard(ctx context.Context, actor *users.User, ip string, in GuardSettingsInput) (*GuardOverview, error) {
	if err := guardAdmin(actor); err != nil {
		return nil, err
	}
	c, err := s.guardConfig(ctx)
	if err != nil {
		return nil, err
	}
	if !slices.Contains([]string{agentproto.GuardObserve, agentproto.GuardApprove, agentproto.GuardAuto}, in.Mode) {
		return nil, apperr.Invalid("chế độ không hợp lệ")
	}
	if !slices.Contains(aiguard.Models[in.Provider], in.Model) {
		return nil, apperr.Invalid("model không được hỗ trợ")
	}
	if in.DailyLimit < 1 || in.DailyLimit > 500 {
		return nil, apperr.Invalid("giới hạn mỗi ngày từ 1 đến 500 lượt")
	}
	if c.Trusted, err = cleanTrusted(in.Trusted); err != nil {
		return nil, err
	}
	if in.APIKey != nil {
		k := strings.TrimSpace(*in.APIKey)
		if k != "" && !aiguard.ValidKey(in.Provider, k) {
			return nil, apperr.Invalid("API key không hợp lệ")
		}
		if c.Keys[in.Provider], err = s.seal(k); err != nil {
			return nil, err
		}
	}
	if in.AIEnabled && c.Keys[in.Provider] == "" {
		return nil, apperr.Invalid("nhập API key trước khi bật AI")
	}
	c.Enabled, c.Mode, c.AIEnabled, c.Provider, c.Model, c.DailyLimit = in.Enabled, in.Mode, in.AIEnabled, in.Provider, in.Model, in.DailyLimit
	// The agent first: settings it refuses are not stored.
	if err := s.pushGuard(ctx, c, ip); err != nil {
		return nil, apperr.Agent(err)
	}
	b, err := json.Marshal(c)
	if err != nil {
		return nil, err
	}
	if err := settings.NewRepo(s.pool).Set(ctx, guardKey, string(b)); err != nil {
		return nil, err
	}
	return s.Guard(ctx, actor)
}

// agentGuard is the configuration the agent should have: administrators'
// recent addresses are never banned.
func (s *Service) agentGuard(ctx context.Context, c guardConfig, also string) (agentproto.GuardConfig, error) {
	rows, err := s.pool.Query(ctx, `SELECT DISTINCT a.ip FROM audit_logs a JOIN users u ON u.id=a.actor_id
		WHERE u.role='admin' AND a.action LIKE 'auth.login%' AND a.created_at > now() - interval '7 days' AND a.ip <> ''`)
	if err != nil {
		return agentproto.GuardConfig{}, err
	}
	ips, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return agentproto.GuardConfig{}, err
	}
	if also != "" {
		ips = append(ips, also)
	}
	out := agentproto.GuardConfig{Enabled: c.Enabled, Mode: c.Mode, Trusted: c.Trusted, AdminIPs: []string{}}
	slices.Sort(ips)
	for _, v := range slices.Compact(ips) {
		if a, err := netip.ParseAddr(v); err == nil && !a.IsLoopback() && len(out.AdminIPs) < 200 {
			out.AdminIPs = append(out.AdminIPs, v)
		}
	}
	return out, nil
}

func (s *Service) pushGuard(ctx context.Context, c guardConfig, also string) error {
	want, err := s.agentGuard(ctx, c, also)
	if err != nil {
		return err
	}
	return s.agent.Call(ctx, agentproto.ActionGuardConfigure, want, nil)
}

// GuardSwitch is the emergency stop: nothing is watched or done until it is
// switched back on. Actions in effect stay until they expire or are undone.
func (s *Service) GuardSwitch(ctx context.Context, actor *users.User, off bool) error {
	if err := guardAdmin(actor); err != nil {
		return err
	}
	if err := s.agent.Call(ctx, agentproto.ActionGuardSwitch, agentproto.GuardSwitchParams{Off: off}, nil); err != nil {
		return apperr.Agent(err)
	}
	return nil
}

// TestGuardAI asks the model about a made-up harmless incident.
func (s *Service) TestGuardAI(ctx context.Context, actor *users.User) (string, error) {
	if err := guardAdmin(actor); err != nil {
		return "", err
	}
	c, err := s.guardConfig(ctx)
	if err != nil {
		return "", err
	}
	key, err := s.guardAIKey(ctx, c)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 100*time.Second)
	defer cancel()
	r, u, err := aiguard.Investigate(ctx, c.Provider, key, c.Model,
		"Connection test from the administrator, no real incident. Event: one visitor requested /robots.txt once and got 200.",
		func(aiguard.Query) string { return "nothing to report" })
	s.guardUsage(ctx, u)
	if err != nil {
		return "", apperr.Invalid("%v", err)
	}
	return r.Summary, nil
}

func (s *Service) guardAIKey(ctx context.Context, c guardConfig) (string, error) {
	if c.Keys[c.Provider] == "" {
		return "", apperr.Invalid("chưa có API key")
	}
	var used int
	err := s.pool.QueryRow(ctx, `SELECT calls FROM guard_ai_usage WHERE day=current_date`).Scan(&used)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}
	if used >= c.DailyLimit {
		return "", apperr.Conflict("đã hết %d lượt gọi AI của hôm nay", c.DailyLimit)
	}
	return s.secrets.Open(c.Keys[c.Provider])
}

func (s *Service) guardUsage(ctx context.Context, u aiguard.Usage) {
	if u.Calls == 0 {
		return
	}
	if _, err := s.pool.Exec(context.WithoutCancel(ctx), `INSERT INTO guard_ai_usage (day, calls, input_tokens, output_tokens) VALUES (current_date,$1,$2,$3)
		ON CONFLICT (day) DO UPDATE SET calls=guard_ai_usage.calls+$1, input_tokens=guard_ai_usage.input_tokens+$2,
		output_tokens=guard_ai_usage.output_tokens+$3`, u.Calls, u.Input, u.Output); err != nil {
		s.log.Warn("guard usage", "err", err)
	}
}

// --- incidents ----------------------------------------------------------

type GuardIncident struct {
	ID       int64           `json:"id"`
	Subject  string          `json:"subject"`
	Kind     string          `json:"kind"`
	Severity string          `json:"severity"`
	Status   string          `json:"status"`
	Title    string          `json:"title"`
	Events   int             `json:"events"`
	Report   *aiguard.Report `json:"report"`
	AIState  string          `json:"ai_state"`
	AIAt     *time.Time      `json:"ai_at"`
	OpenedAt time.Time       `json:"opened_at"`
	Updated  time.Time       `json:"updated_at"`
	ClosedAt *time.Time      `json:"closed_at"`
	Pending  int             `json:"pending"` // proposed actions
}

type GuardActionRow struct {
	ID         int64                  `json:"id"`
	IncidentID *int64                 `json:"incident_id"`
	Kind       string                 `json:"kind"`
	Strong     bool                   `json:"strong"`
	Target     agentproto.GuardAction `json:"target"`
	DecidedBy  string                 `json:"decided_by"`
	Status     string                 `json:"status"`
	Reason     string                 `json:"reason"`
	Result     string                 `json:"result"`
	CreatedAt  time.Time              `json:"created_at"`
	DoneAt     *time.Time             `json:"done_at"`
	ExpiresAt  *time.Time             `json:"expires_at"`
	Undoable   bool                   `json:"undoable"`
	agentID    string
}

type GuardOverview struct {
	Settings   GuardSettings           `json:"settings"`
	Status     *agentproto.GuardStatus `json:"status"` // null: the agent does not answer
	Incidents  []GuardIncident         `json:"incidents"`
	Active     []GuardActionRow        `json:"active"`
	Proposed   []GuardActionRow        `json:"proposed"`
	CallsToday int                     `json:"calls_today"`
}

type GuardIncidentDetail struct {
	GuardIncident
	EventList []agentproto.GuardEvent `json:"event_list"`
	Actions   []GuardActionRow        `json:"actions"`
}

const incidentCols = `SELECT i.id, i.subject, i.kind, i.severity, i.status, i.title, i.events, i.report, i.ai_state, i.ai_at, i.opened_at,
	i.updated_at, i.closed_at, (SELECT count(*) FROM guard_actions a WHERE a.incident_id=i.id AND a.status='proposed') FROM guard_incidents i`

func scanIncidents(rows pgx.Rows, err error) ([]GuardIncident, error) {
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (i GuardIncident, err error) {
		err = r.Scan(&i.ID, &i.Subject, &i.Kind, &i.Severity, &i.Status, &i.Title, &i.Events, &i.Report, &i.AIState, &i.AIAt, &i.OpenedAt,
			&i.Updated, &i.ClosedAt, &i.Pending)
		return
	})
	if out == nil {
		out = []GuardIncident{}
	}
	return out, err
}

const guardActionCols = `SELECT id, incident_id, agent_id, kind, target, decided_by, status, reason, result, created_at, done_at, expires_at
	FROM guard_actions`

func scanGuardActions(rows pgx.Rows, err error) ([]GuardActionRow, error) {
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (a GuardActionRow, err error) {
		err = r.Scan(&a.ID, &a.IncidentID, &a.agentID, &a.Kind, &a.Target, &a.DecidedBy, &a.Status, &a.Reason, &a.Result, &a.CreatedAt, &a.DoneAt, &a.ExpiresAt)
		a.Strong = agentproto.GuardStrong(a.Kind)
		a.Undoable = a.Status == "done" && a.Kind != agentproto.GuardKillProcess && a.Kind != agentproto.GuardScanAccount
		return
	})
	if out == nil {
		out = []GuardActionRow{}
	}
	return out, err
}

func (s *Service) Guard(ctx context.Context, actor *users.User) (*GuardOverview, error) {
	if err := guardAdmin(actor); err != nil {
		return nil, err
	}
	c, err := s.guardConfig(ctx)
	if err != nil {
		return nil, err
	}
	out := &GuardOverview{Settings: c.public()}
	var st agentproto.GuardStatus
	if err := s.agent.Call(ctx, agentproto.ActionGuardStatus, nil, &st); err == nil {
		out.Status = &st
	}
	if out.Incidents, err = scanIncidents(s.pool.Query(ctx, incidentCols+` ORDER BY (i.status='open') DESC, i.updated_at DESC LIMIT 100`)); err != nil {
		return nil, err
	}
	if out.Active, err = scanGuardActions(s.pool.Query(ctx, guardActionCols+` WHERE status='done' AND kind NOT IN ('kill_process','scan_account')
		ORDER BY id DESC LIMIT 200`)); err != nil {
		return nil, err
	}
	if out.Proposed, err = scanGuardActions(s.pool.Query(ctx, guardActionCols+` WHERE status='proposed' ORDER BY id DESC LIMIT 100`)); err != nil {
		return nil, err
	}
	err = s.pool.QueryRow(ctx, `SELECT coalesce(sum(calls),0) FROM guard_ai_usage WHERE day=current_date`).Scan(&out.CallsToday)
	return out, err
}

func (s *Service) incident(ctx context.Context, id int64) (*GuardIncident, error) {
	l, err := scanIncidents(s.pool.Query(ctx, incidentCols+` WHERE i.id=$1`, id))
	if err != nil {
		return nil, err
	}
	if len(l) == 0 {
		return nil, apperr.NotFound("không tìm thấy sự cố")
	}
	return &l[0], nil
}

func (s *Service) incidentEvents(ctx context.Context, id int64) ([]agentproto.GuardEvent, error) {
	rows, err := s.pool.Query(ctx, `SELECT event FROM (SELECT id, event FROM guard_events WHERE incident_id=$1 ORDER BY id DESC LIMIT 200) e ORDER BY id`, id)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[agentproto.GuardEvent])
	if out == nil {
		out = []agentproto.GuardEvent{}
	}
	return out, err
}

func (s *Service) GuardIncident(ctx context.Context, actor *users.User, id int64) (*GuardIncidentDetail, error) {
	if err := guardAdmin(actor); err != nil {
		return nil, err
	}
	i, err := s.incident(ctx, id)
	if err != nil {
		return nil, err
	}
	d := &GuardIncidentDetail{GuardIncident: *i}
	if d.EventList, err = s.incidentEvents(ctx, id); err != nil {
		return nil, err
	}
	d.Actions, err = scanGuardActions(s.pool.Query(ctx, guardActionCols+` WHERE incident_id=$1 ORDER BY id`, id))
	return d, err
}

// GuardIncidentAction: investigate | close | false_positive | accept.
func (s *Service) GuardIncidentAction(ctx context.Context, actor *users.User, id int64, action string) (*GuardIncidentDetail, error) {
	if err := guardAdmin(actor); err != nil {
		return nil, err
	}
	i, err := s.incident(ctx, id)
	if err != nil {
		return nil, err
	}
	switch action {
	case "investigate":
		c, err := s.guardConfig(ctx)
		if err != nil {
			return nil, err
		}
		if _, err := s.guardAIKey(ctx, c); err != nil {
			return nil, err
		}
		if !s.claimInvestigation(ctx, id) {
			return nil, apperr.Conflict("AI đang điều tra sự cố này")
		}
		go s.investigate(context.WithoutCancel(ctx), c, id)
	case "close":
		err = s.closeIncident(ctx, id, "closed")
	case "false_positive", "accept":
		var acts []GuardActionRow
		if acts, err = scanGuardActions(s.pool.Query(ctx, guardActionCols+` WHERE incident_id=$1 AND status='done'`, id)); err != nil {
			return nil, err
		}
		for _, a := range acts {
			if a.Undoable {
				if err := s.undoGuard(ctx, a, actor.Username); err != nil {
					return nil, err
				}
			}
		}
		if action == "accept" {
			events, err := s.incidentEvents(ctx, id)
			if err != nil {
				return nil, err
			}
			for _, e := range events {
				if e.Kind != "change" {
					continue
				}
				// Accepted before, or no longer there: nothing left to do.
				if err := s.agent.Call(ctx, agentproto.ActionGuardAccept, agentproto.GuardAcceptParams{Key: e.Key}, nil); err != nil {
					s.log.Info("guard accept", "key", e.Key, "err", err)
				}
			}
		}
		err = s.closeIncident(ctx, id, "false_positive")
	default:
		return nil, apperr.Invalid("hành động không hợp lệ")
	}
	if err != nil {
		return nil, err
	}
	return s.GuardIncident(ctx, actor, i.ID)
}

func (s *Service) closeIncident(ctx context.Context, id int64, status string) error {
	if _, err := s.pool.Exec(ctx, `UPDATE guard_incidents SET status=$2, closed_at=now() WHERE id=$1`, id, status); err != nil {
		return err
	}
	_, err := s.pool.Exec(ctx, `UPDATE guard_actions SET status='rejected' WHERE incident_id=$1 AND status='proposed'`, id)
	return err
}

// GuardAction: approve | reject | undo.
func (s *Service) GuardAction(ctx context.Context, actor *users.User, id int64, action string) (*GuardActionRow, error) {
	if err := guardAdmin(actor); err != nil {
		return nil, err
	}
	one := func() (*GuardActionRow, error) {
		l, err := scanGuardActions(s.pool.Query(ctx, guardActionCols+` WHERE id=$1`, id))
		if err != nil {
			return nil, err
		}
		if len(l) == 0 {
			return nil, apperr.NotFound("không tìm thấy hành động")
		}
		return &l[0], nil
	}
	a, err := one()
	if err != nil {
		return nil, err
	}
	switch action {
	case "approve", "reject":
		to := "rejected"
		if action == "approve" {
			to = "failed" // until it is done; also keeps two clicks from doing it twice
		}
		tag, err := s.pool.Exec(ctx, `UPDATE guard_actions SET status=$2 WHERE id=$1 AND status='proposed'`, id, to)
		if err != nil {
			return nil, err
		}
		if tag.RowsAffected() == 0 {
			return nil, apperr.Conflict("đề xuất này đã được xử lý")
		}
		if action == "approve" {
			if err := s.carryOut(ctx, id, a.Target, "admin", actor.Username); err != nil {
				return nil, err
			}
		}
	case "undo":
		if !a.Undoable {
			return nil, apperr.Conflict("hành động không còn hiệu lực hoặc không hoàn tác được")
		}
		if err := s.undoGuard(ctx, *a, actor.Username); err != nil {
			return nil, err
		}
	default:
		return nil, apperr.Invalid("hành động không hợp lệ")
	}
	return one()
}

// carryOut performs a stored action and records how it went.
func (s *Service) carryOut(ctx context.Context, id int64, a agentproto.GuardAction, by, who string) error {
	a.By = by
	var done agentproto.GuardAction
	var err error
	switch a.Kind {
	case agentproto.GuardLockAccount:
		done, err = s.guardLock(ctx, a)
	case agentproto.GuardScanAccount:
		done = a
		var u *users.User
		if u, err = s.hostingAccount(ctx, a.User); err == nil {
			if _, err = s.enqueueMalwareScan(ctx, nil, u, malwareJob{UserID: u.ID, Kind: "manual"}); err == nil {
				done.Result = "đã xếp hàng quét mã độc"
			}
		}
	default:
		err = s.agent.Call(ctx, agentproto.ActionGuardAct, a, &done)
	}
	// The outcome must be stored even if the request was cancelled meanwhile.
	db := context.WithoutCancel(ctx)
	if err != nil {
		if _, e := s.pool.Exec(db, `UPDATE guard_actions SET status='failed', result=$2, decided_by=$3, done_at=now() WHERE id=$1`, id, err.Error(), who); e != nil {
			return e
		}
		return apperr.Agent(err)
	}
	_, err = s.pool.Exec(db, `UPDATE guard_actions SET status='done', agent_id=$2, target=$3, result=$4, decided_by=$5, done_at=now(), expires_at=$6
		WHERE id=$1`, id, done.ID, done, done.Result, who, done.Expires)
	return err
}

func (s *Service) hostingAccount(ctx context.Context, name string) (*users.User, error) {
	var id int64
	err := s.pool.QueryRow(ctx, `SELECT id FROM users WHERE username=$1 AND role='user' AND linux_uid IS NOT NULL`, name).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("không có tài khoản hosting %q", name)
	}
	if err != nil {
		return nil, err
	}
	return s.users.ByID(ctx, id)
}

// guardLock suspends an account for a while.
func (s *Service) guardLock(ctx context.Context, a agentproto.GuardAction) (agentproto.GuardAction, error) {
	u, err := s.hostingAccount(ctx, a.User)
	if err != nil {
		return a, err
	}
	if u.Status != users.StatusActive {
		return a, errors.New("tài khoản đang không hoạt động")
	}
	if _, err := s.setSuspension(ctx, u.ID, users.StatusSuspended, users.SuspendGuard); err != nil {
		return a, err
	}
	sec := a.Seconds
	if sec <= 0 || sec > 7*24*3600 {
		sec = 6 * 3600
	}
	now := time.Now()
	t := now.Add(time.Duration(sec) * time.Second)
	a.At, a.Expires, a.Result = now, &t, "đã tạm khóa tài khoản"
	return a, nil
}

// guardLockLifted records that a person re-activated an account the guard had
// locked. The action counts as undone, so the AI does not lock the account
// again for the same incident.
func (s *Service) guardLockLifted(ctx context.Context, username, who string) error {
	_, err := s.pool.Exec(ctx, `UPDATE guard_actions SET status='undone', result=concat_ws('; ', nullif(result,''), 'hoàn tác bởi ' || $2::text)
		WHERE kind='lock_account' AND status='done' AND target->>'user'=$1`, username, who)
	return err
}

func (s *Service) undoGuard(ctx context.Context, a GuardActionRow, who string) error {
	if a.Kind == agentproto.GuardLockAccount {
		// Gone, or taken over by a person's own decision: leave it alone.
		if u, err := s.hostingAccount(ctx, a.Target.User); err == nil && u.Status == users.StatusSuspended && u.SuspendReason == users.SuspendGuard {
			if _, err := s.setSuspension(ctx, u.ID, users.StatusActive, ""); err != nil {
				return err
			}
		}
	} else if err := s.agent.Call(ctx, agentproto.ActionGuardUndo, agentproto.GuardRef{ID: a.agentID}, nil); err != nil {
		return apperr.Agent(err)
	}
	status := "undone"
	if who == "" {
		status = "expired"
	} else {
		a.Result = strings.TrimPrefix(a.Result+"; hoàn tác bởi "+who, "; ")
	}
	_, err := s.pool.Exec(ctx, `UPDATE guard_actions SET status=$2, result=$3 WHERE id=$1`, a.ID, status, a.Result)
	return err
}

// --- the loop -----------------------------------------------------------

// RunGuard collects the agent's events, keeps incidents up to date and has
// the AI look at the serious ones.
func (s *Service) RunGuard(ctx context.Context) {
	interval := 15 * time.Second
	if d, err := time.ParseDuration(os.Getenv("XPANEL_GUARD_INTERVAL")); err == nil && d >= time.Second {
		interval = d // end-to-end tests
	}
	// An investigation cut off by a restart is started again.
	if _, err := s.pool.Exec(ctx, `UPDATE guard_incidents SET ai_state='' WHERE ai_state='running'`); err != nil {
		s.log.Warn("guard", "err", err)
	}
	go s.runGuardScans(ctx, interval)
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		if err := s.guardRound(ctx, interval); err != nil && ctx.Err() == nil {
			s.log.Warn("guard", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (s *Service) guardRound(ctx context.Context, interval time.Duration) error {
	c, err := s.guardConfig(ctx)
	if err != nil {
		return err
	}
	// Locks end even when the guard was switched off meanwhile.
	locks, err := scanGuardActions(s.pool.Query(ctx, guardActionCols+` WHERE kind='lock_account' AND status='done' AND expires_at < now()`))
	if err != nil {
		return err
	}
	for _, a := range locks {
		if err := s.undoGuard(ctx, a, ""); err != nil {
			s.log.Error("guard: end of lock", "user", a.Target.User, "err", err)
		}
	}
	var active int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM guard_actions WHERE status='done' AND agent_id<>''`).Scan(&active); err != nil {
		return err
	}
	if !c.Enabled && active == 0 {
		return nil
	}
	asked := time.Now()
	var st agentproto.GuardStatus
	if err := s.agent.Call(ctx, agentproto.ActionGuardStatus, nil, &st); err != nil {
		return err
	}
	if want, err := s.agentGuard(ctx, c, ""); err != nil {
		return err
	} else if !sameGuard(want, st.Config) {
		if err := s.agent.Call(ctx, agentproto.ActionGuardConfigure, want, nil); err != nil {
			return err
		}
	}
	if err := s.collectGuardEvents(ctx, st.LastSeq); err != nil {
		return err
	}
	if err := s.syncGuardActions(ctx, st, asked); err != nil {
		return err
	}
	if _, err := s.pool.Exec(ctx, `UPDATE guard_incidents SET status='closed', closed_at=now()
		WHERE status='open' AND severity='low' AND updated_at < now() - interval '1 day'`); err != nil {
		return err
	}
	if _, err := s.pool.Exec(ctx, `DELETE FROM guard_incidents WHERE status<>'open' AND updated_at < now() - interval '180 days'`); err != nil {
		return err
	}
	if c.Enabled && c.AIEnabled && !st.Off {
		return s.autoInvestigate(ctx, c, interval)
	}
	return nil
}

func sameGuard(a, b agentproto.GuardConfig) bool {
	return a.Enabled == b.Enabled && a.Mode == b.Mode && slices.Equal(a.Trusted, b.Trusted) && slices.Equal(a.AdminIPs, b.AdminIPs)
}

func (s *Service) collectGuardEvents(ctx context.Context, last int64) error {
	repo := settings.NewRepo(s.pool)
	v, err := repo.Get(ctx, guardSeqKey)
	if err != nil {
		return err
	}
	after, _ := strconv.ParseInt(v, 10, 64)
	if after > last {
		after = 0 // the agent's state was reset
	}
	for {
		var res agentproto.GuardEvents
		if err := s.agent.Call(ctx, agentproto.ActionGuardEvents, agentproto.GuardEventsParams{After: after}, &res); err != nil {
			return err
		}
		if len(res.Events) == 0 {
			return nil
		}
		for _, e := range res.Events {
			after = e.Seq
			if err := s.guardEvent(ctx, e, &after); err != nil {
				return err
			}
		}
	}
}

var guardRank = map[string]int{"low": 0, "medium": 1, "high": 2, "critical": 3}

// guardSubject ties events together: one attack on one account, from one
// address, or on the server itself.
func guardSubject(e agentproto.GuardEvent) string {
	switch {
	case e.User != "":
		return "user:" + e.User
	case e.Kind == "web_scan" || e.Kind == "http_flood" && e.IP != "":
		return "ip:" + e.IP
	case e.Domain != "":
		return "site:" + e.Domain
	case e.Evidence["sender"] != "":
		return "mail:" + e.Evidence["sender"]
	}
	return "server"
}

// guardEvent stores one event in its incident. seq, if given, is remembered
// in the same transaction, so no event is lost or counted twice.
func (s *Service) guardEvent(ctx context.Context, e agentproto.GuardEvent, seq *int64) error {
	if _, ok := guardRank[e.Severity]; !ok {
		e.Severity = "medium"
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	subject := guardSubject(e)
	var id int64
	var severity string
	var told *time.Time
	err = tx.QueryRow(ctx, `SELECT id, severity, told_at FROM guard_incidents WHERE subject=$1 AND status='open' AND updated_at > now() - interval '1 day'
		ORDER BY id DESC LIMIT 1 FOR UPDATE`, subject).Scan(&id, &severity, &told)
	tell := guardRank[e.Severity] >= guardRank["high"]
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		err = tx.QueryRow(ctx, `INSERT INTO guard_incidents (subject, kind, severity, title, events) VALUES ($1,$2,$3,$4,1) RETURNING id`,
			subject, e.Kind, e.Severity, e.Detail).Scan(&id)
	case err == nil:
		if guardRank[e.Severity] > guardRank[severity] {
			// The worst event names the incident.
			_, err = tx.Exec(ctx, `UPDATE guard_incidents SET severity=$2, kind=$3, title=$4, events=events+1, updated_at=now() WHERE id=$1`,
				id, e.Severity, e.Kind, e.Detail)
		} else {
			_, err = tx.Exec(ctx, `UPDATE guard_incidents SET events=events+1, updated_at=now() WHERE id=$1`, id)
		}
	}
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO guard_events (incident_id, event, created_at) VALUES ($1,$2,$3)`, id, e, e.Time); err != nil {
		return err
	}
	body := e.Detail
	if a := e.Action; a != nil {
		status := "done"
		if a.ID == "" {
			status = "failed"
		}
		if _, err := tx.Exec(ctx, `INSERT INTO guard_actions (incident_id, agent_id, kind, target, decided_by, status, reason, result, created_at, done_at, expires_at)
			VALUES ($1,$2,$3,$4,'reflex',$5,$6,$7,$8,$8,$9)`, id, a.ID, a.Kind, a, status, a.Reason, a.Result, e.Time, a.Expires); err != nil {
			return err
		}
		if status == "done" {
			body += "\nĐã tự xử lý: " + guardActionText(*a)
			tell = tell || agentproto.GuardStrong(a.Kind)
		}
	}
	// Not a message for every event of the same attack.
	if told != nil && time.Since(*told) < 10*time.Minute && guardRank[e.Severity] <= guardRank[severity] {
		tell = false
	}
	if tell {
		if _, err := tx.Exec(ctx, `UPDATE guard_incidents SET told_at=now() WHERE id=$1`, id); err != nil {
			return err
		}
	}
	if seq != nil {
		if err := settings.NewRepo(tx).Set(ctx, guardSeqKey, strconv.FormatInt(*seq, 10)); err != nil {
			return err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	if tell {
		s.tellAdmins(ctx, guardTitle(e.Severity), body)
	}
	return nil
}

func guardTitle(severity string) string {
	if severity == "critical" {
		return "Báo động đỏ: máy chủ có thể đang bị xâm nhập"
	}
	return "Bảo vệ hệ thống phát hiện sự cố"
}

// guardActionText names an action for people.
func guardActionText(a agentproto.GuardAction) string {
	switch a.Kind {
	case agentproto.GuardBanIP:
		return "chặn IP " + a.IP
	case agentproto.GuardLimitSite:
		return "siết giới hạn truy cập website " + a.Domain
	case agentproto.GuardKillProcess:
		return fmt.Sprintf("dừng tiến trình %d", a.PID)
	case agentproto.GuardScanAccount:
		return "quét mã độc tài khoản " + a.User
	case agentproto.GuardBlockEgress:
		return "chặn kết nối ra ngoài của tài khoản " + a.User
	case agentproto.GuardStopCron:
		return "tạm tắt cron của tài khoản " + a.User
	case agentproto.GuardHoldMail:
		return "giữ thư đang chờ gửi của " + a.Sender
	case agentproto.GuardDisableKey:
		return "vô hiệu SSH key lạ " + strings.TrimPrefix(a.Key, "sshkey:")
	case agentproto.GuardStopUnit:
		return "dừng dịch vụ lạ " + a.Unit
	case agentproto.GuardLockAccount:
		return "tạm khóa tài khoản " + a.User
	}
	return a.Kind
}

// tellAdmins notifies every administrator in the panel, on Telegram and
// Zalo, and by e-mail.
func (s *Service) tellAdmins(ctx context.Context, title, body string) {
	ids, err := s.admins(ctx)
	if err != nil {
		s.log.Error("guard notification", "err", err)
		return
	}
	for _, id := range ids {
		s.record(ctx, id, "security", title, body, "/guard/", false)
		if u, err := s.users.ByID(ctx, id); err == nil && u.Email != "" {
			if err := s.sendEmail(ctx, u.Email, "[X-Panel] "+title, body); err != nil {
				s.log.Warn("guard e-mail", "user", u.Username, "err", err)
			}
		}
	}
}

// syncGuardActions notes which actions ended on the agent: expired, or
// undone over SSH.
func (s *Service) syncGuardActions(ctx context.Context, st agentproto.GuardStatus, asked time.Time) error {
	ids := []string{}
	for _, a := range st.Active {
		ids = append(ids, a.ID)
	}
	_, err := s.pool.Exec(ctx, `UPDATE guard_actions SET status=CASE WHEN expires_at <= now() THEN 'expired' ELSE 'undone' END
		WHERE status='done' AND agent_id<>'' AND kind<>'kill_process' AND done_at < $2 AND NOT (agent_id = ANY($1))`, ids, asked)
	return err
}

// --- quick malware check ------------------------------------------------

// runGuardScans checks files changed in every hosting account about every
// ten minutes with the built-in rules, so a web shell does not wait for the
// account's own scan schedule.
func (s *Service) runGuardScans(ctx context.Context, unit time.Duration) {
	every := 40 * unit
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(unit):
		}
		c, err := s.guardConfig(ctx)
		if err != nil || !c.Enabled {
			continue
		}
		repo := settings.NewRepo(s.pool)
		v, _ := repo.Get(ctx, guardScanKey)
		last, _ := strconv.ParseInt(v, 10, 64)
		now := time.Now()
		if now.Unix()-last < int64(every.Seconds()) {
			continue
		}
		var st agentproto.GuardStatus
		if err := s.agent.Call(ctx, agentproto.ActionGuardStatus, nil, &st); err != nil || st.Off {
			continue
		}
		since := max(last-60, now.Add(-24*time.Hour).Unix())
		rows, err := s.pool.Query(ctx, `SELECT id FROM users WHERE role='user' AND status='active' AND linux_uid IS NOT NULL ORDER BY id`)
		if err != nil {
			continue
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			continue
		}
		for _, id := range ids {
			if err := s.guardScan(ctx, c, id, since); err != nil && ctx.Err() == nil {
				s.log.Warn("guard scan", "user", id, "err", err)
			}
		}
		if err := repo.Set(ctx, guardScanKey, strconv.FormatInt(now.Unix(), 10)); err != nil {
			s.log.Warn("guard scan", "err", err)
		}
	}
}

func (s *Service) guardScan(ctx context.Context, c guardConfig, userID, since int64) error {
	u, err := s.users.ByID(ctx, userID)
	if err != nil {
		return err
	}
	callCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	var res agentproto.MalwareScanResult
	if err := s.agent.Call(callCtx, agentproto.ActionMalwareScan, agentproto.MalwareScanParams{Username: u.Username, Since: since, RulesOnly: true}, &res); err != nil {
		return err
	}
	var files []string
	ev := map[string]string{}
	held := 0
	for _, f := range res.Findings {
		if f.Severity != "high" {
			continue // left to the account's own scans
		}
		tx, err := s.pool.Begin(ctx)
		if err != nil {
			return err
		}
		id, isNew, stale, err := upsertFinding(ctx, tx, u.ID, f)
		if err == nil {
			err = tx.Commit(ctx)
		}
		_ = tx.Rollback(ctx)
		if err != nil {
			return err
		}
		if stale != "" {
			_ = s.agent.Call(ctx, agentproto.ActionMalwareDrop, agentproto.MalwareQuarantineParams{Username: u.Username, ID: stale}, nil)
		}
		if !isNew {
			continue
		}
		files = append(files, f.Path)
		if len(files) <= 10 {
			ev[fmt.Sprintf("file %d", len(files))] = fmt.Sprintf("%s\nrule %s, changed %s, sha256 %s\n%s", f.Path, f.Rule, f.ModTime.Format(time.RFC3339), f.SHA256,
				clipText(f.Snippet, 800))
		}
		if c.Mode == agentproto.GuardObserve {
			continue
		}
		list, err := scanFindings(s.pool.Query(ctx, findingCols+` WHERE id=$1`, id))
		if err != nil || len(list) != 1 || !shouldAutoQuarantine(&list[0]) {
			continue
		}
		if err := s.quarantineFinding(ctx, u, &list[0]); err != nil {
			s.log.Warn("guard quarantine", "user", u.Username, "err", err)
		} else {
			held++
		}
	}
	if len(files) == 0 {
		return nil
	}
	detail := fmt.Sprintf("%d file mã độc mới trong tài khoản %s: %s", len(files), u.Username, strings.Join(files[:min(len(files), 5)], ", "))
	if held > 0 {
		detail += fmt.Sprintf(" (đã cách ly %d)", held)
	}
	s.notify(ctx, u, "malware", "Phát hiện mã độc", detail, "/malware/")
	return s.guardEvent(ctx, agentproto.GuardEvent{Time: time.Now(), Kind: "webshell", Severity: "high", Key: "files:" + u.Username,
		User: u.Username, Detail: detail, Evidence: ev}, nil)
}

// --- the AI -------------------------------------------------------------

func (s *Service) claimInvestigation(ctx context.Context, id int64) bool {
	tag, err := s.pool.Exec(ctx, `UPDATE guard_incidents SET ai_state='running', ai_at=now() WHERE id=$1 AND ai_state<>'running'`, id)
	return err == nil && tag.RowsAffected() == 1
}

// autoInvestigate takes one serious incident the AI has not seen yet, once
// its first events are in, and again (at most hourly) when more happened.
func (s *Service) autoInvestigate(ctx context.Context, c guardConfig, interval time.Duration) error {
	var id int64
	err := s.pool.QueryRow(ctx, `SELECT id FROM guard_incidents WHERE status='open' AND severity IN ('high','critical') AND ai_state<>'running'
		AND opened_at < now() - $1::float8 * interval '1 second'
		AND (ai_at IS NULL OR ai_at < now() - interval '1 hour' AND (updated_at > ai_at OR ai_state<>'done'))
		AND NOT EXISTS (SELECT 1 FROM guard_incidents WHERE ai_state='running')
		ORDER BY severity='critical' DESC, id LIMIT 1`, (2 * interval).Seconds()).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := s.guardAIKey(ctx, c); err != nil {
		_, e := s.pool.Exec(ctx, `UPDATE guard_incidents SET ai_state=$2, ai_at=now() WHERE id=$1`, id, err.Error())
		return e
	}
	if s.claimInvestigation(ctx, id) {
		go s.investigate(ctx, c, id) // takes minutes; events keep coming in
	}
	return nil
}

func (s *Service) investigate(ctx context.Context, c guardConfig, id int64) {
	r, err := s.askGuardAI(ctx, c, id)
	state := "done"
	if err != nil {
		state = clipText(err.Error(), 300)
		s.log.Warn("guard AI", "incident", id, "err", err)
	}
	db := context.WithoutCancel(ctx)
	if _, err := s.pool.Exec(db, `UPDATE guard_incidents SET ai_state=$2, ai_at=now(), report=coalesce($3, report) WHERE id=$1`, id, state, r); err != nil {
		s.log.Error("guard AI", "incident", id, "err", err)
		return
	}
	if r == nil {
		return
	}
	done, proposed := s.applyReport(ctx, id, r)
	body := r.Summary
	if len(done) > 0 {
		body += "\nAI đã xử lý: " + strings.Join(done, "; ")
	}
	if len(proposed) > 0 {
		body += "\nCần bạn duyệt: " + strings.Join(proposed, "; ")
	}
	if len(r.Recommendations) > 0 {
		body += "\nNên làm: " + strings.Join(r.Recommendations, "; ")
	}
	s.tellAdmins(db, "Báo cáo AI: "+clipText(r.Type, 100), clipText(body, 3000))
}

func clipText(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

func (s *Service) askGuardAI(ctx context.Context, c guardConfig, id int64) (*aiguard.Report, error) {
	key, err := s.guardAIKey(ctx, c)
	if err != nil {
		return nil, err
	}
	i, err := s.incident(ctx, id)
	if err != nil {
		return nil, err
	}
	events, err := s.incidentEvents(ctx, id)
	if err != nil {
		return nil, err
	}
	acts, err := scanGuardActions(s.pool.Query(ctx, guardActionCols+` WHERE incident_id=$1 ORDER BY id`, id))
	if err != nil {
		return nil, err
	}
	r, u, err := aiguard.Investigate(ctx, c.Provider, key, c.Model, s.guardFile(ctx, i, events, acts), func(q aiguard.Query) string {
		return s.guardQuery(ctx, q)
	})
	s.guardUsage(ctx, u)
	return r, err
}

// guardFile is what the AI reads first.
func (s *Service) guardFile(ctx context.Context, i *GuardIncident, events []agentproto.GuardEvent, acts []GuardActionRow) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Incident %d, subject %s, severity %s, opened %s, now %s\n\n## Sensor events\n", i.ID, i.Subject, i.Severity,
		i.OpenedAt.Format(time.RFC3339), time.Now().Format(time.RFC3339))
	if len(events) > 40 {
		events = events[len(events)-40:]
	}
	var qs []aiguard.Query
	ask := func(kind, target string) {
		if q := (aiguard.Query{Kind: kind, Target: target}); !slices.Contains(qs, q) && len(qs) < 6 {
			qs = append(qs, q)
		}
	}
	for _, e := range events {
		e.Action = nil
		line, _ := json.Marshal(e)
		b.WriteString(clipText(string(line), 4000) + "\n")
		switch {
		case e.User != "":
			ask("processes", e.User)
			ask("connections", e.User)
			ask("recent_files", e.User)
		case e.Domain != "":
			ask("weblog", e.Domain)
		case e.Evidence["sender"] != "":
			ask("mail_queue", "")
		default:
			ask("logins", "")
			ask("changes", "")
			ask("processes", "")
			ask("connections", "")
		}
	}
	b.WriteString("\n## Actions so far\n")
	for _, a := range acts {
		fmt.Fprintf(&b, "%s by %s: %s %s\n", guardActionText(a.Target), a.DecidedBy, a.Status, clipText(a.Result, 200))
	}
	for _, q := range qs {
		if b.Len() > guardMaxFile-12000 {
			break
		}
		fmt.Fprintf(&b, "\n## %s %s\n%s\n", q.Kind, q.Target, s.guardQuery(ctx, q))
	}
	return b.String()
}

// guardQuery answers a read-only question; the agent checks every value.
func (s *Service) guardQuery(ctx context.Context, q aiguard.Query) string {
	p := agentproto.GuardEvidenceParams{Kind: q.Kind}
	t := strings.TrimSpace(q.Target)
	pid, pidErr := strconv.Atoi(t)
	_, ipErr := netip.ParseAddr(t)
	switch {
	case t == "", q.Kind == "changes", q.Kind == "mail_queue":
	case q.Kind == "weblog":
		p.Domain = t
	case ipErr == nil:
		p.IP = t
	case pidErr == nil:
		p.PID = pid
	default:
		p.User = t
	}
	var out agentproto.TaskLog
	callCtx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if err := s.agent.Call(callCtx, agentproto.ActionGuardEvidence, p, &out); err != nil {
		return "not available: " + err.Error()
	}
	return out.Log
}

// guardTarget turns what the AI asked for into an action, only if a sensor
// event of this incident names the target. strong tells whether such an event
// was serious enough by itself for a strong action.
func guardTarget(a aiguard.Action, events []agentproto.GuardEvent) (out agentproto.GuardAction, strong, ok bool) {
	for _, e := range events {
		t, name := agentproto.GuardAction{Kind: a.Kind, Reason: a.Reason}, ""
		switch a.Kind {
		case agentproto.GuardBanIP:
			t.IP, name = e.IP, e.IP
		case agentproto.GuardLimitSite:
			t.Domain, name = e.Domain, e.Domain
		case agentproto.GuardKillProcess:
			if e.PID > 0 && e.Evidence["start"] != "" {
				t.PID, t.Start, t.User, name = e.PID, e.Evidence["start"], e.User, strconv.Itoa(e.PID)
			}
		case agentproto.GuardScanAccount, agentproto.GuardBlockEgress, agentproto.GuardStopCron, agentproto.GuardLockAccount:
			t.User, name = e.User, e.User
		case agentproto.GuardHoldMail:
			t.Sender, name = e.Evidence["sender"], e.Evidence["sender"]
		case agentproto.GuardDisableKey:
			if strings.HasPrefix(e.Key, "sshkey:") {
				t.Key, name = e.Key, e.Key
			}
		case agentproto.GuardStopUnit:
			t.Unit, name = e.Unit, e.Unit
		}
		if name == "" || name != a.Target {
			continue
		}
		out, ok = t, true
		strong = strong || guardRank[e.Severity] >= guardRank["high"]
	}
	return out, strong, ok
}

// guardAllowed reports whether the AI's choice is carried out without a person.
func guardAllowed(mode string, r *aiguard.Report, kind string, strongEvent bool) bool {
	if mode == agentproto.GuardObserve || r.Confidence < guardConfidence || r.Verdict != "attack" && r.Verdict != "compromise" {
		return false
	}
	return !agentproto.GuardStrong(kind) || mode == agentproto.GuardAuto && strongEvent
}

// guardEnough reports whether the events are enough for an action nobody
// confirmed. A file the rules matched is already quarantined and can be a
// false alarm, so alone it does not take a whole account offline; a login
// with the right password from a new address is usually the administrator.
func guardEnough(a agentproto.GuardAction, events []agentproto.GuardEvent) bool {
	for _, e := range events {
		switch a.Kind {
		case agentproto.GuardLockAccount:
			if e.User == a.User && e.Kind != "webshell" && guardRank[e.Severity] >= guardRank["high"] {
				return true
			}
		case agentproto.GuardBanIP:
			if e.IP == a.IP && e.Kind != "ssh_login" {
				return true
			}
		default:
			return true
		}
	}
	return false
}

// applyReport carries out or proposes what the AI chose. Everything it read
// before may have changed meanwhile: settings and events are read again.
func (s *Service) applyReport(ctx context.Context, id int64, r *aiguard.Report) (done, proposed []string) {
	c, err := s.guardConfig(ctx)
	if err != nil {
		s.log.Error("guard AI", "err", err)
		return
	}
	i, err := s.incident(ctx, id)
	if err != nil || i.Status != "open" || r.Verdict == "benign" {
		return
	}
	events, err := s.incidentEvents(ctx, id)
	if err != nil {
		return
	}
	var st agentproto.GuardStatus
	if err := s.agent.Call(ctx, agentproto.ActionGuardStatus, nil, &st); err != nil {
		return
	}
	mode := c.Mode
	if !c.Enabled || st.Off || st.Paused {
		mode = agentproto.GuardObserve
	}
	for _, a := range r.Actions {
		t, strong, ok := guardTarget(a, events)
		if !ok {
			s.log.Warn("guard AI: action on something no sensor reported", "kind", a.Kind, "target", clipText(a.Target, 100))
			continue
		}
		var dup bool
		if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM guard_actions WHERE incident_id=$1 AND kind=$2
			AND status IN ('proposed','done','rejected','undone') AND target->>'ip' IS NOT DISTINCT FROM $3 AND target->>'user' IS NOT DISTINCT FROM $4
			AND target->>'domain' IS NOT DISTINCT FROM $5 AND target->>'unit' IS NOT DISTINCT FROM $6 AND target->>'key' IS NOT DISTINCT FROM $7
			AND target->>'sender' IS NOT DISTINCT FROM $8 AND coalesce((target->>'pid')::int,0)=$9)`,
			id, t.Kind, null(t.IP), null(t.User), null(t.Domain), null(t.Unit), null(t.Key), null(t.Sender), t.PID).Scan(&dup); err != nil {
			s.log.Error("guard AI", "err", err)
			continue
		}
		if dup {
			continue // done, or a person already said no
		}
		var row int64
		if err := s.pool.QueryRow(ctx, `INSERT INTO guard_actions (incident_id, kind, target, decided_by, status, reason) VALUES ($1,$2,$3,'ai','proposed',$4) RETURNING id`,
			id, t.Kind, t, a.Reason).Scan(&row); err != nil {
			s.log.Error("guard AI", "err", err)
			continue
		}
		if !guardAllowed(mode, r, t.Kind, strong) || !guardEnough(t, events) {
			proposed = append(proposed, guardActionText(t))
			continue
		}
		if err := s.carryOut(ctx, row, t, "ai", "ai"); err != nil {
			s.log.Warn("guard AI action", "kind", t.Kind, "err", err)
			continue
		}
		done = append(done, guardActionText(t))
	}
	return
}

func null(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
