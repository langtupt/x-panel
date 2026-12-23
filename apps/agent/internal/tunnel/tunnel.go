// Package tunnel connects this server to Cloudflare with cloudflared, so
// websites can be reached without a public address or open ports. Nothing of
// it exists on a server where the administrator has not turned it on.
//
// cloudflared hands visitors to nginx over a unix socket in a directory only
// its own user can enter: customers cannot open it, so the visitor address
// taken from CF-Connecting-IP there cannot be forged from this machine.
package tunnel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"text/template"
	"time"

	"xpanel/apps/agent/internal/distro"
	"xpanel/apps/agent/internal/netguard"
	"xpanel/apps/agent/internal/run"
	"xpanel/apps/agent/internal/siteapp"
	"xpanel/apps/agent/internal/web"
	"xpanel/pkg/agentproto"
	"xpanel/pkg/validate"
)

const (
	unit       = "xpanel-tunnel.service"
	unitFile   = "/etc/systemd/system/" + unit
	envFile    = "/etc/xpanel/tunnel.env" // read by systemd as root
	nginxConf  = "/etc/nginx/conf.d/xpanel-tunnel.conf"
	nginxDrop  = "/etc/systemd/system/nginx.service.d/xpanel-tunnel.conf"
	tmpfiles   = "/etc/tmpfiles.d/xpanel-tunnel.conf"
	aptList    = "/etc/apt/sources.list.d/xpanel-cloudflared.list"
	aptKey     = "/usr/share/keyrings/xpanel-cloudflared.gpg"
	binary     = "/usr/bin/cloudflared"
	runTimeout = 10 * time.Minute
)

var (
	mu      sync.Mutex
	tokenRe = regexp.MustCompile(`^[A-Za-z0-9+/=_-]{40,1000}$`)
	version = regexp.MustCompile(`\b\d+\.\d+\.\d+\b`)
)

type state struct {
	PanelHost string `json:"panel_host"`
}

var nginxTmpl = template.Must(template.New("nginx").Parse(`# Managed by X-Panel (Cloudflare Tunnel): changes will be overwritten.
# Cloudflare ends HTTPS, so behind the tunnel a plain connection is HTTPS.
map $realip_remote_addr $xpanel_scheme {
    default $scheme;
    "unix:" https;
}
map $realip_remote_addr $xpanel_https {
    default $https;
    "unix:" on;
}
map $realip_remote_addr $xpanel_port {
    default $server_port;
    "unix:" 443;
}
map $realip_remote_addr $xpanel_addr {
    default $server_addr;
    "unix:" 127.0.0.1;
}
map "$realip_remote_addr $http_x_forwarded_proto" $xpanel_tunnel_http {
    default "";
    "unix: http" 1;
}
server {
    listen unix:{{.Socket}} default_server;
    server_name _;
    return 404;
}
{{- if .PanelHost}}
server {
    listen unix:{{.Socket}};
    server_name {{.PanelHost}};
    set_real_ip_from unix:;
    real_ip_header CF-Connecting-IP;
    if ($xpanel_tunnel_http) { return 301 https://$host$request_uri; }
    client_max_body_size 1024m;
    add_header Strict-Transport-Security "max-age=31536000" always;

    location ^~ /.well-known/acme-challenge/ {
        root {{.ACMERoot}};
        default_type text/plain;
    }
    location / {
        proxy_pass http://unix:/run/xpanel-api/api.sock:;
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-Proto https;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection $xpanel_conn_upgrade;
        proxy_read_timeout 3600s;
        proxy_send_timeout 3600s;
        proxy_request_buffering off;
    }
}
{{- end}}
`))

func renderNginx(panelHost string) ([]byte, error) {
	var b bytes.Buffer
	err := nginxTmpl.Execute(&b, struct{ Socket, PanelHost, ACMERoot string }{web.TunnelSocket, panelHost, web.ACMERoot})
	return b.Bytes(), err
}

var unitText = fmt.Sprintf(`# Managed by X-Panel: changes will be overwritten.
[Unit]
Description=Cloudflare Tunnel (X-Panel)
After=network-online.target nginx.service
Wants=network-online.target

[Service]
Type=simple
User=%[1]s
Group=%[1]s
EnvironmentFile=%[2]s
ExecStart=%[3]s tunnel --no-autoupdate --metrics 127.0.0.1:%[4]d run
Restart=always
RestartSec=5
TimeoutStopSec=15
NoNewPrivileges=true
CapabilityBoundingSet=
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
PrivateDevices=true
ProtectKernelTunables=true
ProtectKernelModules=true
ProtectControlGroups=true
RestrictSUIDSGID=true
LockPersonality=true

[Install]
WantedBy=multi-user.target
`, netguard.TunnelUser, envFile, binary, netguard.TunnelMetricsPort)

// Up installs what is missing, then writes the configuration and starts
// cloudflared. Repeating it repairs and updates.
func Up(ctx context.Context, d distro.Distro, p agentproto.TunnelParams) (string, error) {
	mu.Lock()
	defer mu.Unlock()
	if p.Token != "" && !tokenRe.MatchString(p.Token) {
		return "", errors.New("mã kết nối tunnel không hợp lệ")
	}
	if p.Token == "" && !exists(envFile) {
		return "", errors.New("chưa có mã kết nối tunnel")
	}
	if p.PanelHost != "" {
		if err := validate.Domain(p.PanelHost); err != nil {
			return "", err
		}
	}
	var log strings.Builder
	if p.Install || !exists(binary) {
		if err := install(ctx, &log); err != nil {
			return log.String(), err
		}
	}
	if _, err := user.Lookup(netguard.TunnelUser); err != nil {
		if err := run.Cmd(ctx, "useradd", "--system", "--user-group", "--no-create-home", "--home-dir", "/nonexistent",
			"--shell", "/usr/sbin/nologin", netguard.TunnelUser); err != nil {
			return log.String(), err
		}
	}
	if err := netguard.Rebuild(ctx, siteapp.ConfigRoot, d.NginxUser()); err != nil {
		return log.String(), err
	}
	dir := filepath.Dir(web.TunnelSocket)
	if err := write(tmpfiles, fmt.Sprintf("d %s 0750 root %s -\n", dir, netguard.TunnelUser), 0o644); err != nil {
		return log.String(), err
	}
	if err := run.Cmd(ctx, "systemd-tmpfiles", "--create", tmpfiles); err != nil {
		return log.String(), err
	}
	// nginx killed without a chance to clean up leaves its socket behind and
	// would then refuse to start, taking every website down.
	if err := write(nginxDrop, "[Service]\nExecStartPre=-/bin/rm -f "+web.TunnelSocket+"\n", 0o644); err != nil {
		return log.String(), err
	}
	if err := write(unitFile, unitText, 0o644); err != nil {
		return log.String(), err
	}
	if err := run.Cmd(ctx, "systemctl", "daemon-reload"); err != nil {
		return log.String(), err
	}

	conf, err := renderNginx(p.PanelHost)
	if err != nil {
		return log.String(), err
	}
	old, oldErr := os.ReadFile(nginxConf)
	if !bytes.Equal(old, conf) {
		if err := os.WriteFile(nginxConf, conf, 0o644); err != nil {
			return log.String(), err
		}
		if out, err := run.Output(ctx, "nginx", "-t"); err != nil {
			if oldErr == nil {
				_ = os.WriteFile(nginxConf, old, 0o644)
			} else {
				_ = os.Remove(nginxConf)
			}
			return log.String(), fmt.Errorf("nginx config test failed: %s", out)
		}
		if err := web.ReloadNginx(ctx); err != nil {
			return log.String(), err
		}
	}
	b, _ := json.Marshal(state{PanelHost: p.PanelHost})
	if err := write(web.TunnelState, string(b)+"\n", 0o600); err != nil {
		return log.String(), err
	}
	restart := p.Install
	if p.Token != "" {
		env := "TUNNEL_TOKEN=" + p.Token + "\n"
		if cur, _ := os.ReadFile(envFile); string(cur) != env {
			restart = true
			if err := write(envFile, env, 0o600); err != nil {
				return log.String(), err
			}
		}
	}
	if err := run.Cmd(ctx, "systemctl", "enable", unit); err != nil {
		return log.String(), err
	}
	action := "start"
	if restart {
		action = "restart"
	}
	return log.String(), run.Cmd(ctx, "systemctl", action, unit)
}

func install(ctx context.Context, log *strings.Builder) error {
	apt := run.Opts{Timeout: runTimeout, Env: []string{"DEBIAN_FRONTEND=noninteractive"}}
	if !repoConfigured() {
		if err := run.Cmd(ctx, "curl", "-fsSL", "--proto", "=https", "-o", aptKey, "https://pkg.cloudflare.com/cloudflare-main.gpg"); err != nil {
			return err
		}
		if err := os.Chmod(aptKey, 0o644); err != nil {
			return err
		}
		line := "deb [signed-by=" + aptKey + "] https://pkg.cloudflare.com/cloudflared any main\n"
		if err := write(aptList, line, 0o644); err != nil {
			return err
		}
	}
	// Another repository being broken must not get in the way.
	if out, err := run.With(ctx, apt, "apt-get", "-o", "DPkg::Lock::Timeout=120", "update", "-q"); err != nil {
		fmt.Fprintf(log, "%s\n", strings.TrimSpace(out))
	}
	_, err := run.With(ctx, apt, "apt-get", "-o", "DPkg::Lock::Timeout=300", "install", "-y", "-qq", "cloudflared")
	if err != nil {
		return err
	}
	fmt.Fprintf(log, "cloudflared %s\n", installedVersion(ctx))
	return nil
}

// repoConfigured: APT refuses the same repository listed with two keys, so
// one the administrator added is used as it is.
func repoConfigured() bool {
	files, _ := filepath.Glob("/etc/apt/sources.list.d/*")
	for _, f := range append(files, "/etc/apt/sources.list") {
		if b, err := os.ReadFile(f); err == nil && strings.Contains(string(b), "pkg.cloudflare.com/cloudflared") {
			return f != aptList || exists(aptKey)
		}
	}
	return false
}

// Down stops cloudflared for good. The nginx side stays until Purge, because
// websites still refer to it until each has been synchronised again.
func Down(ctx context.Context) error {
	mu.Lock()
	defer mu.Unlock()
	if exists(unitFile) {
		if err := run.Cmd(ctx, "systemctl", "disable", "--now", unit); err != nil {
			return err
		}
	}
	for _, f := range []string{envFile, web.TunnelState} {
		if err := os.Remove(f); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// Purge removes what is left after Down. If a website still needs the nginx
// part, that part is kept and an error returned.
func Purge(ctx context.Context, d distro.Distro) (string, error) {
	mu.Lock()
	defer mu.Unlock()
	if exists(web.TunnelState) {
		return "", errors.New("tunnel đang bật")
	}
	if old, err := os.ReadFile(nginxConf); err == nil {
		if err := os.Remove(nginxConf); err != nil {
			return "", err
		}
		if out, err := run.Output(ctx, "nginx", "-t"); err != nil {
			_ = os.WriteFile(nginxConf, old, 0o644)
			return "", fmt.Errorf("còn website dùng cấu hình tunnel: %s", out)
		}
		if err := web.ReloadNginx(ctx); err != nil {
			return "", err
		}
	}
	for _, f := range []string{unitFile, nginxDrop, tmpfiles} {
		if err := os.Remove(f); err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
	}
	_ = os.RemoveAll(filepath.Dir(web.TunnelSocket))
	if err := run.Cmd(ctx, "systemctl", "daemon-reload"); err != nil {
		return "", err
	}
	if _, err := user.Lookup(netguard.TunnelUser); err == nil {
		if err := run.Cmd(ctx, "userdel", netguard.TunnelUser); err != nil {
			return "", err
		}
	}
	if err := netguard.Rebuild(ctx, siteapp.ConfigRoot, d.NginxUser()); err != nil {
		return "", err
	}
	// The package goes only if the panel brought it and nothing else runs it.
	if !exists(aptList) {
		return "", nil
	}
	out := ""
	if _, err := run.Output(ctx, "systemctl", "cat", "cloudflared.service"); err != nil {
		if out, err = run.With(ctx, run.Opts{Timeout: runTimeout, Env: []string{"DEBIAN_FRONTEND=noninteractive"}},
			"apt-get", "-o", "DPkg::Lock::Timeout=300", "purge", "-y", "-q", "cloudflared"); err != nil {
			return out, err
		}
		_ = os.Remove(aptList)
		_ = os.Remove(aptKey)
	}
	return out, nil
}

func installedVersion(ctx context.Context) string {
	out, err := run.Output(ctx, binary, "--version")
	if err != nil {
		return ""
	}
	return version.FindString(out)
}

func Status(ctx context.Context) agentproto.TunnelStatus {
	var st agentproto.TunnelStatus
	st.On = exists(web.TunnelState)
	if !st.On {
		return st
	}
	st.Version = installedVersion(ctx)
	st.Active = run.Cmd(ctx, "systemctl", "is-active", "--quiet", unit) == nil
	if st.Active {
		st.Connections = connections(ctx)
	}
	if st.Connections == 0 {
		out, _ := run.Output(ctx, "journalctl", "-u", unit, "-n", "12", "--no-pager", "-o", "cat")
		st.Log = strings.TrimSpace(out)
	}
	return st
}

func connections(ctx context.Context) int {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/ready", netguard.TunnelMetricsPort), nil)
	if err != nil {
		return 0
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0
	}
	defer res.Body.Close()
	var r struct {
		Ready int `json:"readyConnections"`
	}
	_ = json.NewDecoder(res.Body).Decode(&r)
	return r.Ready
}

// write replaces a file, never leaving it readable by more than mode allows.
func write(path, content string, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".new"
	_ = os.Remove(tmp)
	if err := os.WriteFile(tmp, []byte(content), mode); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}
