package apps

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"xpanel/apps/agent/internal/distro"
	"xpanel/apps/agent/internal/fetch"
	"xpanel/apps/agent/internal/php"
	"xpanel/apps/agent/internal/run"
)

// Customer databases live in their own cluster, never in the panel's.
const (
	PGCluster = "customers"
	PGPort    = 5433
)

var aptOpts = run.Opts{Env: []string{"DEBIAN_FRONTEND=noninteractive"}, Timeout: 20 * time.Minute}

// postgresInstalled returns the major version of the customer cluster, if any.
func postgresInstalled() string {
	c, _ := currentCluster(customerClusters())
	return c.Major
}

// PGVersion is the customer cluster's major version ("" if not installed).
func PGVersion() string { return postgresInstalled() }

// customerHBA makes every customer role log in with its password. Peer
// authentication (Linux user = role name) must not apply to them: an
// account could be named after another customer's role (alice_shop) and
// open that database over the Unix socket without a password.
const customerHBA = `# Managed by X-Panel: customer roles always authenticate with a password.
local   all   postgres                 peer
local   all   all                      scram-sha-256
host    all   all      127.0.0.1/32    scram-sha-256
host    all   all      ::1/128         scram-sha-256
`

// SecureCustomerCluster installs customerHBA (also on clusters created by
// older releases, which used peer for every local login) and reloads.
func SecureCustomerCluster(ctx context.Context) error {
	major := postgresInstalled()
	if major == "" {
		return nil
	}
	path := filepath.Join("/etc/postgresql", major, PGCluster, "pg_hba.conf")
	old, err := os.ReadFile(path)
	if err != nil || string(old) == customerHBA {
		return err
	}
	// Truncating keeps the file's owner (postgres) and mode.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_TRUNC, 0)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(customerHBA); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return run.Cmd(ctx, "pg_ctlcluster", major, PGCluster, "reload")
}

type pgVersion struct {
	Major     string `json:"major"`
	Supported bool   `json:"supported"`
}

// pgAvailable lists supported PostgreSQL majors, newest first.
func pgAvailable(ctx context.Context) ([]string, error) {
	var all []pgVersion
	if err := fetch.JSON(ctx, "https://www.postgresql.org/versions.json", &all); err != nil {
		return nil, err
	}
	var out []string
	for _, v := range all {
		if n, err := strconv.Atoi(v.Major); err == nil && v.Supported && n >= 14 {
			out = append(out, v.Major)
		}
	}
	sortVersionsDesc(out)
	return out, nil
}

func installPostgres(ctx context.Context, d distro.Distro, major string, logf func(string, ...any)) error {
	if _, err := strconv.Atoi(major); err != nil {
		return fmt.Errorf("invalid PostgreSQL version %q", major)
	}
	if cur := postgresInstalled(); cur != "" {
		return fmt.Errorf("đang dùng PostgreSQL %s cho khách hàng (cổng %d); hãy dùng nút Nâng cấp để chuyển sang phiên bản mới hơn", cur, PGPort)
	}
	step := func(name string, args ...string) error { return pgStep(ctx, logf, name, args...) }

	if err := preparePGDG(ctx, logf); err != nil {
		return err
	}
	if err := step("apt-get", "install", "-y", "-q", "postgresql-"+major); err != nil {
		return err
	}
	if err := step("pg_createcluster", major, PGCluster, "--port", strconv.Itoa(PGPort), "--start",
		"--", "--auth-local=peer", "--auth-host=scram-sha-256"); err != nil {
		return err
	}
	if err := step("systemctl", "enable", fmt.Sprintf("postgresql@%s-%s", major, PGCluster)); err != nil {
		return err
	}
	if err := SecureCustomerCluster(ctx); err != nil {
		return err
	}
	if _, err := os.Stat("/var/lib/xpanel/performance-profile.txt"); err == nil {
		if err := step("bash", "/opt/xpanel/bin/tuning.sh", "--postgres"); err != nil {
			return err
		}
	}
	// PHP sites need the pgsql extension to talk to it.
	if err := installPHPPgsql(ctx, d, php.Installed(d), logf); err != nil {
		return err
	}
	logf("PostgreSQL %s sẵn sàng: 127.0.0.1:%d (chỉ nghe localhost)", major, PGPort)
	return nil
}

func pgStep(ctx context.Context, logf func(string, ...any), name string, args ...string) error {
	if name == "apt-get" {
		args = append([]string{"-o", "DPkg::Lock::Timeout=600"}, args...)
	}
	logf("$ %s %s", name, strings.Join(args, " "))
	out, err := run.With(ctx, aptOpts, name, args...)
	logf("%s", lastLines(out, 8))
	return err
}

// preparePGDG adds the official repository and keeps the server packages from
// creating a "main" cluster of their own.
func preparePGDG(ctx context.Context, logf func(string, ...any)) error {
	// Official PGDG repository (script shipped by postgresql-common).
	if repo, _ := filepath.Glob("/etc/apt/sources.list.d/pgdg.*"); len(repo) == 0 {
		if err := pgStep(ctx, logf, "/usr/share/postgresql-common/pgdg/apt.postgresql.org.sh", "-y"); err != nil {
			return err
		}
	}
	const conf = "/etc/postgresql-common/createcluster.conf"
	if b, err := os.ReadFile(conf); err == nil && !strings.Contains(string(b), "\ncreate_main_cluster = false") {
		return os.WriteFile(conf, append(b, []byte("\n# X-Panel\ncreate_main_cluster = false\n")...), 0o644)
	}
	return nil
}

func installPHPPgsql(ctx context.Context, d distro.Distro, versions []string, logf func(string, ...any)) error {
	if len(versions) == 0 {
		return nil
	}
	pkgs := []string{"-o", "DPkg::Lock::Timeout=600", "install", "-y", "-q"}
	for _, v := range versions {
		pkgs = append(pkgs, "php"+v+"-pgsql")
	}
	logf("$ apt-get %s", strings.Join(pkgs, " "))
	out, err := run.With(ctx, aptOpts, "apt-get", pkgs...)
	logf("%s", lastLines(out, 4))
	if err != nil {
		return err
	}
	for _, v := range versions {
		_ = run.Cmd(ctx, "systemctl", "reload-or-restart", d.PHPFPMService(v))
	}
	return nil
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}
