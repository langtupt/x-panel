package apps

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"xpanel/apps/agent/internal/run"
)

// Moving the customer cluster to a newer major version. Debian's
// pg_upgradecluster does the work: it stops the old cluster, copies (never
// links) its files into a new one with pg_upgrade and swaps the ports, so
// websites keep 127.0.0.1:5433, their users and passwords. The old cluster is
// left stopped and untouched: it is the way back when anything fails, and the
// administrator deletes it later.

var ErrPGUpgrading = errors.New("PostgreSQL đang được nâng cấp phiên bản; hãy thử lại sau ít phút")

// pgLock is held for reading by whatever works on the customer cluster and
// for writing while the cluster is being replaced. The upgrade only ever uses
// TryLock, so readers may nest.
var pgLock sync.RWMutex

// pgChange admits one upgrade or removal of a cluster at a time.
var pgChange sync.Mutex

// PGUse keeps the customer cluster in place until release is called; it fails
// at once while an upgrade has it.
func PGUse() (release func(), err error) {
	if !pgLock.TryRLock() {
		return nil, ErrPGUpgrading
	}
	return pgLock.RUnlock, nil
}

// PGWait is PGUse for work that can wait, such as backups.
func PGWait() (release func()) {
	pgLock.RLock()
	return pgLock.RUnlock
}

// PGChanging reports whether a cluster is being upgraded or removed: the agent
// and the server must not be restarted then.
func PGChanging() bool {
	if !pgChange.TryLock() {
		return true
	}
	pgChange.Unlock()
	return false
}

type pgCluster struct {
	Major  string
	Port   int
	Online bool
	Data   string
}

// parseClusters reads the customer clusters out of pg_lsclusters.
func parseClusters(out string) []pgCluster {
	var list []pgCluster
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 6 || f[1] != PGCluster {
			continue
		}
		port, _ := strconv.Atoi(f[2])
		list = append(list, pgCluster{Major: f[0], Port: port, Online: strings.HasPrefix(f[3], "online"), Data: f[5]})
	}
	return list
}

func customerClusters() []pgCluster {
	out, err := run.Output(context.Background(), "pg_lsclusters", "--no-header")
	if err != nil {
		return nil
	}
	return parseClusters(out)
}

// currentCluster is the one websites use: after an upgrade the old cluster
// still exists, on another port.
func currentCluster(list []pgCluster) (pgCluster, bool) {
	for _, c := range list {
		if c.Port == PGPort {
			return c, true
		}
	}
	if len(list) > 0 {
		return list[0], true
	}
	return pgCluster{}, false
}

// keptClusters are the ones left behind by upgrades.
func keptClusters(list []pgCluster) []pgCluster {
	if !slices.ContainsFunc(list, func(c pgCluster) bool { return c.Port == PGPort }) {
		return nil
	}
	return slices.DeleteFunc(slices.Clone(list), func(c pgCluster) bool { return c.Port == PGPort || c.Online })
}

func pgKeptSizes(ctx context.Context) map[string]int64 {
	m := map[string]int64{}
	if PGChanging() {
		return m
	}
	for _, c := range keptClusters(customerClusters()) {
		m[c.Major], _ = dirBytes(ctx, c.Data)
	}
	return m
}

func dirBytes(ctx context.Context, dir string) (int64, error) {
	out, err := run.Output(ctx, "du", "-s", "--block-size=1", "--", dir)
	if err != nil {
		return 0, err
	}
	n, _, _ := strings.Cut(out, "\t")
	return strconv.ParseInt(n, 10, 64)
}

func freeBytes(ctx context.Context, dir string) (int64, error) {
	out, err := run.Output(ctx, "df", "--output=avail", "--block-size=1", "--", dir)
	if err != nil {
		return 0, err
	}
	f := strings.Fields(out)
	return strconv.ParseInt(f[len(f)-1], 10, 64)
}

// pgSpaceNeeded is the free space an upgrade asks for: a full copy, the new
// version's packages and room for the databases to keep growing.
func pgSpaceNeeded(size int64) int64 { return size + size/5 + 1<<30 }

func gb(n int64) string { return fmt.Sprintf("%.1f GB", float64(n)/(1<<30)) }

// pgPackages maps the installed packages of one major version to those of
// another, so extensions (postgresql-18-pgvector…) come along.
func pgPackages(installed string, from, to string) []string {
	re := regexp.MustCompile(`^(postgresql(?:-.+)?-)` + from + `(-.+)?$`)
	out := []string{"postgresql-" + to}
	for _, line := range strings.Split(installed, "\n") {
		f := strings.Fields(line)
		if len(f) != 2 || f[1] != "installed" || strings.Contains(f[0], "-dbgsym") ||
			strings.Contains(f[0], "-doc") || strings.HasPrefix(f[0], "postgresql-contrib-") {
			continue
		}
		if m := re.FindStringSubmatch(f[0]); m != nil {
			if p := m[1] + to + m[2]; !slices.Contains(out, p) {
				out = append(out, p)
			}
		}
	}
	return out
}

// pgNewer keeps the versions that the installed one can be moved to, and
// itself. The slice is not changed: it belongs to the version cache.
func pgNewer(versions []string, cur string) []string {
	out := []string{}
	for _, v := range versions {
		if compareVersions(v, cur) >= 0 {
			out = append(out, v)
		}
	}
	return out
}

func pgSQL(ctx context.Context, db, sql string) (string, error) {
	return run.With(ctx, run.Opts{Timeout: 30 * time.Second, Stdin: sql},
		"runuser", "-u", "postgres", "--", "psql", "-p", strconv.Itoa(PGPort), "-X", "-q", "-At", "-v", "ON_ERROR_STOP=1", "-d", db)
}

func pgDatabases(ctx context.Context) ([]string, error) {
	out, err := pgSQL(ctx, "postgres", "SELECT datname FROM pg_database ORDER BY 1;")
	return strings.Fields(out), err
}

// pgExtension is an extension that a customer created. pg_upgrade gives all of
// them to postgres, and then the customer can neither drop them nor restore a
// dump made before the upgrade.
type pgExtension struct {
	DB    string `json:"db"`
	Name  string `json:"name"`
	Owner string `json:"owner"`
}

var pgNameRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_-]*$`)

func parseExtensions(db, out string) []pgExtension {
	var list []pgExtension
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if name, owner, ok := strings.Cut(line, "|"); ok && pgNameRe.MatchString(name) && pgNameRe.MatchString(owner) {
			list = append(list, pgExtension{DB: db, Name: name, Owner: owner})
		}
	}
	return list
}

func pgExtensions(ctx context.Context, dbs []string) ([]pgExtension, error) {
	var list []pgExtension
	for _, db := range dbs {
		if !pgNameRe.MatchString(db) || strings.HasPrefix(db, "template") {
			continue
		}
		out, err := pgSQL(ctx, db, "SELECT e.extname || '|' || r.rolname FROM pg_extension e JOIN pg_roles r ON r.oid = e.extowner WHERE e.extowner <> 10;")
		if err != nil {
			return nil, err
		}
		list = append(list, parseExtensions(db, out)...)
	}
	return list, nil
}

// extOwnerSQL does what REASSIGN OWNED does for an extension; there is no
// ALTER EXTENSION … OWNER TO, and objects of postgres cannot be reassigned.
func extOwnerSQL(e pgExtension) string {
	return `BEGIN; SET LOCAL allow_system_table_mods = on;
WITH u AS (UPDATE pg_extension e SET extowner = r.oid FROM pg_roles r
  WHERE e.extname = '` + e.Name + `' AND r.rolname = '` + e.Owner + `' AND e.extowner = 10 RETURNING e.oid AS ext, r.oid AS role)
INSERT INTO pg_shdepend (dbid, classid, objid, objsubid, refclassid, refobjid, deptype)
  SELECT d.oid, 'pg_extension'::regclass, u.ext, 0, 'pg_authid'::regclass, u.role, 'o' FROM u, pg_database d WHERE d.datname = current_database();
COMMIT;`
}

// pgUpgradeMark says that an upgrade started and how to judge its result. It
// outlives the agent, so a reboot in the middle is put right at the next start.
type pgUpgradeMark struct {
	From      string   `json:"from"`
	To        string   `json:"to"`
	Databases []string `json:"databases"`

	Extensions []pgExtension `json:"extensions,omitempty"`
}

const (
	pgMarkFile = "/etc/xpanel/pg-upgrade.json" // only root writes there, unlike /var/lib/xpanel
	pgHookFile = "/etc/postgresql-common/pg_upgradecluster.d/xpanel"
)

// pgHook runs before the new cluster first starts: pg_upgradecluster copies
// postgresql.conf but not conf.d, where the panel's settings are.
const pgHook = `#!/bin/sh
# Managed by X-Panel; removed when the upgrade ends.
set -e
[ "$2" = ` + PGCluster + ` ] && [ "$4" = init ] || exit 0
for f in /etc/postgresql/"$1"/"$2"/conf.d/*.conf; do
  [ ! -f "$f" ] || cp "$f" /etc/postgresql/"$3"/"$2"/conf.d/
done
`

var pgMajorRe = regexp.MustCompile(`^[1-9][0-9]$`)

// UpgradePostgres moves the customers' databases to PostgreSQL major version to.
func (c *Catalog) UpgradePostgres(ctx context.Context, to string) (string, error) {
	i := slices.IndexFunc(c.apps, func(a app) bool { return a.info.ID == "postgresql" })
	versions, errMsg := c.availableCached(ctx, c.apps[i])
	if errMsg != "" {
		return "", errors.New(errMsg)
	}
	if !slices.Contains(versions, to) || !pgMajorRe.MatchString(to) {
		return "", fmt.Errorf("phiên bản PostgreSQL %q không có trong danh sách", to)
	}
	var log strings.Builder
	logf := func(f string, args ...any) {
		if s := strings.TrimSpace(fmt.Sprintf(f, args...)); s != "" {
			log.WriteString(s + "\n")
		}
	}
	// Once started it runs to its end, whatever becomes of the caller.
	err := upgradePostgres(context.WithoutCancel(ctx), to, logf)
	return log.String(), err
}

func upgradePostgres(ctx context.Context, to string, logf func(string, ...any)) error {
	if !pgChange.TryLock() {
		return ErrPGUpgrading
	}
	defer pgChange.Unlock()
	if _, err := os.Stat(pgMarkFile); err == nil {
		return errors.New("lần nâng cấp trước chưa được khôi phục xong; hãy kiểm tra dịch vụ PostgreSQL rồi khởi động lại xpanel-agent")
	}
	list := customerClusters()
	cur, ok := currentCluster(list)
	if !ok || cur.Port != PGPort {
		return errors.New("chưa cài PostgreSQL cho khách hàng")
	}
	if compareVersions(to, cur.Major) <= 0 {
		return fmt.Errorf("đang dùng PostgreSQL %s; chỉ có thể chuyển lên phiên bản mới hơn", cur.Major)
	}
	if slices.ContainsFunc(list, func(c pgCluster) bool { return c.Major == to }) {
		return fmt.Errorf("đã có sẵn cluster PostgreSQL %s/%s trên máy chủ", to, PGCluster)
	}
	dbs, err := pgDatabases(ctx)
	if err != nil {
		return fmt.Errorf("PostgreSQL %s phải đang chạy bình thường trước khi nâng cấp: %w", cur.Major, err)
	}
	size, err := dirBytes(ctx, cur.Data)
	if err != nil {
		return err
	}
	free, err := freeBytes(ctx, "/var/lib/postgresql")
	if err != nil {
		return err
	}
	logf("Dữ liệu PostgreSQL %s: %s; ổ đĩa còn trống %s", cur.Major, gb(size), gb(free))
	if need := pgSpaceNeeded(size); free < need {
		return fmt.Errorf("không đủ dung lượng: cần trống ít nhất %s để giữ nguyên bản cũ trong lúc chuyển, hiện còn %s", gb(need), gb(free))
	}

	// Everything slow that does not need the databases stopped comes first.
	if err := installPGUpgradePackages(ctx, cur.Major, to, logf); err != nil {
		return err
	}
	if err := waitPGLock(2 * time.Minute); err != nil {
		return err
	}
	defer pgLock.Unlock()

	if err := os.WriteFile(pgHookFile, []byte(pgHook), 0o755); err != nil {
		return err
	}
	defer os.Remove(pgHookFile)
	// Again: databases may have come and gone while the packages were installed.
	if dbs, err = pgDatabases(ctx); err != nil {
		return err
	}
	exts, err := pgExtensions(ctx, dbs)
	if err != nil {
		return err
	}
	mark := pgUpgradeMark{From: cur.Major, To: to, Databases: dbs, Extensions: exts}
	b, _ := json.Marshal(mark)
	if err := os.WriteFile(pgMarkFile, b, 0o600); err != nil {
		return err
	}
	logf("Ngưng PostgreSQL %s và chuyển %d database sang PostgreSQL %s…", cur.Major, len(dbs), to)
	start := time.Now()
	out, upErr := run.With(ctx, run.Opts{Timeout: 24 * time.Hour, Env: []string{"LC_ALL=C.UTF-8"}}, "pg_upgradecluster",
		"--method=upgrade", "--jobs="+strconv.Itoa(min(runtime.NumCPU(), 4)), "--version="+to, cur.Major, PGCluster)
	logf("%s", lastLines(out, 40))
	done, err := settlePGUpgrade(ctx, mark, logf)
	switch {
	case err != nil:
		return errors.Join(upErr, err)
	case !done:
		if upErr == nil {
			upErr = errors.New("cluster mới không đủ database")
		}
		return fmt.Errorf("không nâng cấp được; đã quay về PostgreSQL %s, dữ liệu giữ nguyên: %w", cur.Major, upErr)
	case upErr != nil: // e.g. collecting statistics failed after the move
		logf("Cảnh báo sau khi chuyển: %v", upErr)
	}
	logf("Các database chạy trên PostgreSQL %s, cổng %d và mật khẩu giữ nguyên (%s).", to, PGPort, time.Since(start).Round(time.Second))
	logf("Dữ liệu PostgreSQL %s được giữ lại (%s, đã tắt). Khi website chạy ổn định, xóa nó ở trang Ứng dụng.", cur.Major, gb(size))
	return nil
}

func waitPGLock(limit time.Duration) error {
	for end := time.Now().Add(limit); ; time.Sleep(time.Second) {
		if pgLock.TryLock() {
			return nil
		}
		if time.Now().After(end) {
			return errors.New("đang có database PostgreSQL được sao lưu hoặc khôi phục; hãy nâng cấp sau khi việc đó xong")
		}
	}
}

func installPGUpgradePackages(ctx context.Context, from, to string, logf func(string, ...any)) error {
	if err := preparePGDG(ctx, logf); err != nil {
		return err
	}
	if err := refreshAptIndex(ctx); err != nil {
		return fmt.Errorf("không cập nhật được chỉ mục APT: %w", err)
	}
	installed, err := run.Output(ctx, "dpkg-query", "-W", "-f=${Package} ${db:Status-Status}\n", "postgresql*")
	if err != nil {
		return err
	}
	pkgs := pgPackages(installed, from, to)
	var missing []string
	for _, p := range pkgs {
		if _, err := aptPolicy(ctx, p); err != nil {
			missing = append(missing, p)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("kho gói chưa có %s; chưa thể chuyển sang PostgreSQL %s", strings.Join(missing, ", "), to)
	}
	return pgStep(ctx, logf, "apt-get", append([]string{"install", "-y", "-q"}, pkgs...)...)
}

// settlePGUpgrade leaves exactly one customer cluster in service: the new one
// if it took over the port with every database, else the old one as it was.
func settlePGUpgrade(ctx context.Context, m pgUpgradeMark, logf func(string, ...any)) (upgraded bool, err error) {
	if !pgMajorRe.MatchString(m.From) || !pgMajorRe.MatchString(m.To) || m.From == m.To {
		return false, fmt.Errorf("%s không hợp lệ", pgMarkFile)
	}
	list := customerClusters()
	i := slices.IndexFunc(list, func(c pgCluster) bool { return c.Major == m.To })
	unit := func(major string) string { return "postgresql@" + major + "-" + PGCluster }
	if i >= 0 && list[i].Port == PGPort {
		if hasDatabases(ctx, m.To, m.Databases) {
			// The old one is enabled by name: a reboot in the middle has started
			// it again beside the new one.
			_ = run.Cmd(ctx, "systemctl", "disable", "--now", unit(m.From))
			if err := run.Cmd(ctx, "systemctl", "enable", unit(m.To)); err != nil {
				return true, err
			}
			if err := SecureCustomerCluster(ctx); err != nil {
				return true, err
			}
			for _, e := range m.Extensions {
				if !pgNameRe.MatchString(e.DB) || !pgNameRe.MatchString(e.Name) || !pgNameRe.MatchString(e.Owner) {
					continue
				}
				if _, err := pgSQL(ctx, e.DB, extOwnerSQL(e)); err != nil {
					logf("Cảnh báo: không trả được extension %s của %s cho %s: %v", e.Name, e.DB, e.Owner, err)
				}
			}
			return true, os.Remove(pgMarkFile)
		}
	}

	old := slices.IndexFunc(list, func(c pgCluster) bool { return c.Major == m.From })
	if old < 0 {
		return false, fmt.Errorf("không tìm thấy cluster PostgreSQL %s", m.From)
	}
	logf("Quay về PostgreSQL %s…", m.From)
	if i >= 0 {
		if err := run.Cmd(ctx, "pg_dropcluster", "--stop", m.To, PGCluster); err != nil {
			logf("%v", err) // bringing the old one back matters more
		}
	}
	// An interrupted pg_createcluster leaves files that no cluster lists.
	for _, root := range []string{"/etc/postgresql", "/var/lib/postgresql"} {
		if err := os.RemoveAll(filepath.Join(root, m.To, PGCluster)); err != nil {
			return false, err
		}
	}
	if list[old].Port != PGPort {
		if err := run.Cmd(ctx, "pg_conftool", m.From, PGCluster, "set", "port", strconv.Itoa(PGPort)); err != nil {
			return false, err
		}
	}
	startConf := filepath.Join("/etc/postgresql", m.From, PGCluster, "start.conf")
	if err := os.WriteFile(startConf, []byte("auto\n"), 0o644); err != nil {
		return false, err
	}
	_ = run.Cmd(ctx, "systemctl", "daemon-reload")
	_ = run.Cmd(ctx, "systemctl", "enable", unit(m.From))
	if !hasDatabases(ctx, m.From, m.Databases) {
		return false, fmt.Errorf("PostgreSQL %s không khởi động lại được; dữ liệu vẫn còn nguyên, xem /var/log/postgresql", m.From)
	}
	return false, os.Remove(pgMarkFile)
}

// hasDatabases starts the cluster if needed and waits for it to answer on the
// customers' port with every database in want.
func hasDatabases(ctx context.Context, major string, want []string) bool {
	for end := time.Now().Add(2 * time.Minute); time.Now().Before(end); time.Sleep(2 * time.Second) {
		have, err := pgDatabases(ctx)
		if err != nil {
			_ = run.Cmd(ctx, "pg_ctlcluster", major, PGCluster, "start")
			continue
		}
		return !slices.ContainsFunc(want, func(d string) bool { return !slices.Contains(have, d) })
	}
	return false
}

// RecoverPGUpgrade finishes or undoes an upgrade that the previous agent
// process did not end (reboot, crash). It returns whether there was one.
func RecoverPGUpgrade(ctx context.Context, logf func(string, ...any)) (bool, error) {
	b, err := os.ReadFile(pgMarkFile)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return true, err
	}
	var m pgUpgradeMark
	if err := json.Unmarshal(b, &m); err != nil {
		return true, err
	}
	pgChange.Lock()
	defer pgChange.Unlock()
	pgLock.Lock()
	defer pgLock.Unlock()
	defer os.Remove(pgHookFile)
	done, err := settlePGUpgrade(ctx, m, logf)
	if err == nil {
		logf("interrupted PostgreSQL upgrade %s to %s: finished=%v", m.From, m.To, done)
	}
	return true, err
}

// removeKeptCluster deletes the data an upgrade left behind.
func removeKeptCluster(ctx context.Context, major string) (string, error) {
	if !pgChange.TryLock() {
		return "", ErrPGUpgrading
	}
	defer pgChange.Unlock()
	if !slices.ContainsFunc(keptClusters(customerClusters()), func(c pgCluster) bool { return c.Major == major }) {
		return "", fmt.Errorf("PostgreSQL được bảo vệ: chỉ xóa được dữ liệu của phiên bản cũ đã nâng cấp và đang tắt")
	}
	_ = run.Cmd(ctx, "systemctl", "disable", "postgresql@"+major+"-"+PGCluster)
	out, err := run.With(ctx, aptOpts, "pg_dropcluster", major, PGCluster)
	if err != nil {
		return out, err
	}
	// It keeps configuration it does not know, such as conf.d.
	if err := os.RemoveAll(filepath.Join("/etc/postgresql", major, PGCluster)); err != nil {
		return "", err
	}
	return "Đã xóa dữ liệu PostgreSQL " + major + " cũ", nil
}
