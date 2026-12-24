package install

import (
	_ "embed"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

//go:embed env.example
var envTemplate string

// SystemUnitPath 是系统级 systemd 单元落盘位置。
const SystemUnitPath = "/usr/lib/systemd/system/autoai.service"

// UnitPath 返回当前作用域的 systemd 单元落盘位置。
func (o Options) UnitPath() string {
	if o.Scope == ScopeUser {
		return filepath.Join(xdgDir("XDG_CONFIG_HOME", ".config"), "systemd", "user", "autoai.service")
	}
	return SystemUnitPath
}

// Port 返回配置模板里使用的默认端口：系统服务绑 443，普通用户用 8443（低端口需要额外授权）。
func (o Options) Port() int {
	if o.Scope == ScopeUser {
		return 8443
	}
	return 443
}

// EnvFile 返回按当前布局渲染好的配置文件内容。
func (o Options) EnvFile() string {
	o = normalize(o)
	text := strings.ReplaceAll(envTemplate, "@CONF_DIR@", o.ConfDir)
	text = strings.ReplaceAll(text, "@STATE_DIR@", o.StateDir)
	text = strings.ReplaceAll(text, "@PREFIX@", o.Prefix)
	text = strings.ReplaceAll(text, "@WS_PORT@", strconv.Itoa(o.Port()))
	return strings.ReplaceAll(text, "@AUTOAI_HTTP_ORIGIN@", defaultHTTPOrigin())
}

// defaultHTTPOrigin 安装时写入的终端回调地址：优先 AUTH_PUBLIC_URL 的主机 + 明文口，否则探测本机可达 IP。
// 模板默认 WS_TLS=1，明文 MCP 口为 WS_LOOPBACK_PORT（默认 8765）。
func defaultHTTPOrigin() string {
	port := 8765
	if p := strings.TrimSpace(os.Getenv("WS_LOOPBACK_PORT")); p != "" {
		if n, err := strconv.Atoi(p); err == nil && n > 0 {
			port = n
		}
	}
	host := detectGatewayHost()
	return fmt.Sprintf("http://%s", net.JoinHostPort(host, strconv.Itoa(port)))
}

func detectGatewayHost() string {
	if raw := strings.TrimSpace(os.Getenv("AUTH_PUBLIC_URL")); raw != "" {
		if u, err := url.Parse(raw); err == nil {
			if h := strings.TrimSpace(u.Hostname()); h != "" && h != "localhost" {
				return h
			}
		}
	}
	if ip := outboundIP(); ip != "" {
		return ip
	}
	return "127.0.0.1"
}

// outboundIP 通过 UDP dial 取本机对外网卡地址（不真正发包）。
func outboundIP() string {
	conn, err := net.DialTimeout("udp", "8.8.8.8:80", time.Second)
	if err != nil {
		return ""
	}
	defer conn.Close()
	addr, ok := conn.LocalAddr().(*net.UDPAddr)
	if !ok || addr == nil || addr.IP == nil {
		return ""
	}
	ip := addr.IP.To4()
	if ip == nil {
		ip = addr.IP
	}
	if ip == nil || ip.IsLoopback() || !ip.IsGlobalUnicast() {
		return ""
	}
	return ip.String()
}

// UnitFile 返回按当前布局渲染好的 systemd 单元内容。
func (o Options) UnitFile() string {
	o = normalize(o)
	if o.Scope == ScopeUser {
		// 用户单元以当前用户身份运行，不能声明 User=/AmbientCapabilities。
		return fmt.Sprintf(`[Unit]
Description=autoai agent gateway (user)
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
WorkingDirectory=%[2]s
EnvironmentFile=%[1]s/agent.env
ExecStart=%[3]s/bin/agent-go
Restart=on-failure
RestartSec=5
KillSignal=SIGTERM
TimeoutStopSec=30

[Install]
WantedBy=default.target
`, o.ConfDir, o.StateDir, o.Prefix)
	}
	return fmt.Sprintf(`[Unit]
Description=autoai agent gateway
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
WorkingDirectory=%[2]s
EnvironmentFile=%[1]s/agent.env
ExecStart=%[3]s/bin/agent-go
Restart=on-failure
RestartSec=5
KillSignal=SIGTERM
TimeoutStopSec=30

[Install]
WantedBy=multi-user.target
`, o.ConfDir, o.StateDir, o.Prefix)
}

// lowPortHint 说明低端口是怎么拿到的（安装后打印给运维）。
func (o Options) lowPortHint() string {
	return "    服务以 root 运行，443 由进程直接绑定；不需要 setcap / 文件能力 / 反向代理。\n"
}
