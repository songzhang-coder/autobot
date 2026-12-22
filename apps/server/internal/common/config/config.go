package config

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Config 描述 Go 服务启动时需要的全部基础配置。
type Config struct {
	Port        int
	ListenHost  string
	AgentsRoot  string
	StaticDir   string
	DownloadDir string
	DatabaseURL string
	LogLevel    string
	TLS         TLS
	// LoopbackPort 对外 TLS 时，本机明文回环监听端口（本机 agentloop host MCP 用）。
	LoopbackPort int
	// HTTPOrigin 终端回调网关的明文 HTTP origin（AUTOAI_HTTP_ORIGIN）；安装写入，会话直读。
	// 与 AUTH_PUBLIC_URL（浏览器 HTTPS）分开。空则回退 LoopbackHTTPOrigin。
	HTTPOrigin string
	// PluginOrigin 插件页面独立源（WS_PLUGIN_ORIGIN），与主站不同源；生产由反向代理的独立 server_name 指向本服务。
	PluginOrigin string
	// PluginPort 网关直接对外时为插件源额外监听的端口（WS_PLUGIN_PORT），协议与主端口一致。
	PluginPort int
	// GitLabURL / GitLabAdminToken 插件 GitLab：管理员令牌只用来给平台用户开账号。
	GitLabURL        string
	GitLabAdminToken string
	// GitLabPluginGroup 插件群组（GITLAB_PLUGIN_GROUP），每个插件是群组下的一个仓库。
	GitLabPluginGroup string
	// PluginMaintainers 开账号时以 Maintainer 身份加入插件群组的账号（PLUGIN_MAINTAINERS）。
	PluginMaintainers []string
	// DefaultModel 平台默认模型（LLM_PROVIDER / LLM_BASE_URL / LLM_MODEL / LLM_API_KEY / LLM_AUTH_TOKEN）：会话未选模型服务商时使用。
	DefaultModel Model
	// DesktopIdleStopHours 云桌面空闲多久后自动停止（AUTOAI_DESKTOP_IDLE_STOP_HOURS，默认 12，0 关闭）。
	DesktopIdleStopHours int
	// V2Node 是否启用 v2-node 控制面（WS_V2_NODE=1；默认关闭，不注册 /ws/v2/node）。
	V2Node bool
	// V2Webhook 是否启用签名 webhook 入口（WS_V2_WEBHOOK=1；默认关闭，不注册 /api/v2/webhooks）。
	V2Webhook bool
	// V2WebhookWindowSec 时间戳允许偏差秒（WS_V2_WEBHOOK_WINDOW_SEC，默认 300）。
	V2WebhookWindowSec int
	// V2WebhookRatePerMin 每 bot 每分钟请求上限（WS_V2_WEBHOOK_RATE_PER_MIN，默认 30）。
	V2WebhookRatePerMin int
	// V2NodeHeartbeatSec v2-node 心跳间隔秒（WS_NODE_HEARTBEAT_SEC，默认 20）。
	V2NodeHeartbeatSec int
	// V2NodeLeaseSec bot 分配租约时长秒（WS_NODE_LEASE_SEC，默认 90；仅测试/隔离环境缩短用）。
	V2NodeLeaseSec int
	// V2NodeRateLimitPerSec 每连接逐帧限流速率（WS_NODE_RATE_LIMIT_PER_SEC，默认 50）。
	V2NodeRateLimitPerSec int
	// V2NodeMaxConnsPerNode 每节点连接上限（WS_V2_NODE_MAX_CONNS_PER_NODE，默认 4；<=0/非法用默认）。
	V2NodeMaxConnsPerNode int
	// V2NodeMaxConnsTotal 实例总连接上限（WS_V2_NODE_MAX_CONNS_TOTAL，默认 1000；<=0/非法用默认）。
	V2NodeMaxConnsTotal int
	// V2NodeOutboxPruneInterval node_outbox 清理间隔（WS_NODE_OUTBOX_PRUNE_INTERVAL，默认 6h）。
	V2NodeOutboxPruneInterval time.Duration
	// V2NodeOutboxRetentionDays 终态 outbox 行保留天数（WS_NODE_OUTBOX_RETENTION_DAYS，默认 7）。
	V2NodeOutboxRetentionDays int
	// V2NodePermissionSweepSec 权限请求过期扫描间隔秒（WS_NODE_PERMISSION_SWEEP_SEC，默认 5）。
	V2NodePermissionSweepSec int
	// V2NodeTokenSweepSec 过期 token 吊销扫描间隔秒（WS_NODE_TOKEN_SWEEP_SEC，默认 300）。
	V2NodeTokenSweepSec int
	// V2NodeKeySweepSec 模型凭据到期告警扫描间隔秒（WS_NODE_KEY_SWEEP_SEC，默认 3600）。
	V2NodeKeySweepSec int
	// V2NodeTLSMode 节点 mTLS 模式（WS_V2_NODE_TLS_MODE=off|optional|required，默认 off；非法值回退 off）。
	V2NodeTLSMode string
	// V2NodeTLSCertFile 节点 mTLS 服务端证书（WS_V2_NODE_TLS_CERT_FILE）。
	V2NodeTLSCertFile string
	// V2NodeTLSKeyFile 节点 mTLS 服务端私钥（WS_V2_NODE_TLS_KEY_FILE）。
	V2NodeTLSKeyFile string
	// V2NodeTLSClientCAFile 校验客户端证书的 CA（WS_V2_NODE_TLS_CLIENT_CA_FILE；自签或运维自备）。
	V2NodeTLSClientCAFile string
	// V2NodeTLSListen 节点 mTLS 独立监听地址（WS_V2_NODE_TLS_LISTEN，默认 127.0.0.1:18443）。
	V2NodeTLSListen string
	// V2ChannelTimeoutSec 渠道 relay 入站待终态超时秒（WS_V2_CHANNEL_TIMEOUT_SEC，默认 600）。
	V2ChannelTimeoutSec int
	// MetricsToken 非空时在主网关注册 /metrics 并要求 Authorization: Bearer <token>（WS_METRICS_TOKEN；默认空=不注册）。
	MetricsToken string
	// MetricsAddr 非空时在独立 listener 暴露 /metrics（WS_METRICS_ADDR，建议 127.0.0.1:port；非回环地址必须同时设 WS_METRICS_TOKEN）。
	MetricsAddr string
}

// Model 一个模型端点：协议（openai / anthropic / cursor）、地址、模型与凭据。
type Model struct {
	Protocol  string
	BaseURL   string
	Model     string
	APIKey    string
	AuthToken string
}

// Load 从环境变量读取服务配置，并为本地开发提供确定性的默认值。
// normalizeNodeTLSMode 归一化节点 mTLS 模式（与 nodes.NormalizeTLSMode 口径一致；非法值回退 off）。
func normalizeNodeTLSMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "optional":
		return "optional"
	case "required":
		return "required"
	default:
		return "off"
	}
}

func Load() Config {
	root := absPath(firstNonEmpty(os.Getenv("WS_AGENTS_ROOT"), ".ws-agents"))
	// 前端静态目录外置：必须配置 WS_STATIC_DIR（本机开发常指向仓库 dist/web）。
	staticDir := absPath(strings.TrimSpace(os.Getenv("WS_STATIC_DIR")))
	downloadDir := absPath(strings.TrimSpace(os.Getenv("WS_DOWNLOAD_DIR")))
	databaseURL := buildDatabaseURL()
	port := parsePort(os.Getenv("WS_PORT"), 8765)
	return Config{
		Port:                      port,
		ListenHost:                strings.TrimSpace(os.Getenv("WS_LISTEN")),
		AgentsRoot:                root,
		StaticDir:                 staticDir,
		DownloadDir:               downloadDir,
		DatabaseURL:               databaseURL,
		LogLevel:                  firstNonEmpty(os.Getenv("LOG_LEVEL"), "info"),
		TLS:                       loadTLS(),
		LoopbackPort:              parsePort(os.Getenv("WS_LOOPBACK_PORT"), 8765),
		HTTPOrigin:                strings.TrimRight(strings.TrimSpace(os.Getenv("AUTOAI_HTTP_ORIGIN")), "/"),
		PluginOrigin:              strings.TrimRight(strings.TrimSpace(os.Getenv("WS_PLUGIN_ORIGIN")), "/"),
		PluginPort:                parsePort(os.Getenv("WS_PLUGIN_PORT"), 0),
		DesktopIdleStopHours:      parseNonNegativeInt(os.Getenv("AUTOAI_DESKTOP_IDLE_STOP_HOURS"), 12),
		V2Node:                    isTruthy(os.Getenv("WS_V2_NODE")),
		V2Webhook:                 isTruthy(os.Getenv("WS_V2_WEBHOOK")),
		V2WebhookWindowSec:        parseNonNegativeInt(os.Getenv("WS_V2_WEBHOOK_WINDOW_SEC"), 300),
		V2WebhookRatePerMin:       parseNonNegativeInt(os.Getenv("WS_V2_WEBHOOK_RATE_PER_MIN"), 30),
		V2NodeHeartbeatSec:        parseNonNegativeInt(os.Getenv("WS_NODE_HEARTBEAT_SEC"), 20),
		V2NodeLeaseSec:            parseNonNegativeInt(os.Getenv("WS_NODE_LEASE_SEC"), 90),
		V2NodeRateLimitPerSec:     parseNonNegativeInt(os.Getenv("WS_NODE_RATE_LIMIT_PER_SEC"), 50),
		V2NodeMaxConnsPerNode:     parseNonNegativeInt(os.Getenv("WS_V2_NODE_MAX_CONNS_PER_NODE"), 4),
		V2NodeMaxConnsTotal:       parseNonNegativeInt(os.Getenv("WS_V2_NODE_MAX_CONNS_TOTAL"), 1000),
		V2NodeOutboxPruneInterval: parseDurationEnv(os.Getenv("WS_NODE_OUTBOX_PRUNE_INTERVAL"), 6*time.Hour),
		V2NodeOutboxRetentionDays: parseNonNegativeInt(os.Getenv("WS_NODE_OUTBOX_RETENTION_DAYS"), 7),
		V2NodePermissionSweepSec:  parseNonNegativeInt(os.Getenv("WS_NODE_PERMISSION_SWEEP_SEC"), 5),
		V2NodeTokenSweepSec:       parseNonNegativeInt(os.Getenv("WS_NODE_TOKEN_SWEEP_SEC"), 300),
		V2NodeKeySweepSec:         parseNonNegativeInt(os.Getenv("WS_NODE_KEY_SWEEP_SEC"), 3600),
		V2NodeTLSMode:             normalizeNodeTLSMode(os.Getenv("WS_V2_NODE_TLS_MODE")),
		V2NodeTLSCertFile:         strings.TrimSpace(os.Getenv("WS_V2_NODE_TLS_CERT_FILE")),
		V2NodeTLSKeyFile:          strings.TrimSpace(os.Getenv("WS_V2_NODE_TLS_KEY_FILE")),
		V2NodeTLSClientCAFile:     strings.TrimSpace(os.Getenv("WS_V2_NODE_TLS_CLIENT_CA_FILE")),
		V2NodeTLSListen:           strings.TrimSpace(os.Getenv("WS_V2_NODE_TLS_LISTEN")),
		V2ChannelTimeoutSec:       parseNonNegativeInt(os.Getenv("WS_V2_CHANNEL_TIMEOUT_SEC"), 600),
		MetricsToken:              strings.TrimSpace(os.Getenv("WS_METRICS_TOKEN")),
		MetricsAddr:               strings.TrimSpace(os.Getenv("WS_METRICS_ADDR")),
		GitLabURL:                 strings.TrimRight(strings.TrimSpace(os.Getenv("GITLAB_URL")), "/"),
		GitLabAdminToken:          strings.TrimSpace(os.Getenv("GITLAB_ADMIN_TOKEN")),
		GitLabPluginGroup:         strings.Trim(firstNonEmpty(os.Getenv("GITLAB_PLUGIN_GROUP"), "autoai-plugins"), "/ "),
		PluginMaintainers:         splitCSV(os.Getenv("PLUGIN_MAINTAINERS")),
		DefaultModel: Model{
			Protocol:  strings.ToLower(strings.TrimSpace(os.Getenv("LLM_PROVIDER"))),
			BaseURL:   strings.TrimSpace(os.Getenv("LLM_BASE_URL")),
			Model:     strings.TrimSpace(os.Getenv("LLM_MODEL")),
			APIKey:    strings.TrimSpace(os.Getenv("LLM_API_KEY")),
			AuthToken: strings.TrimSpace(os.Getenv("LLM_AUTH_TOKEN")),
		},
	}
}

func inList(list []string, userID string) bool {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return false
	}
	for _, item := range list {
		if strings.EqualFold(item, userID) {
			return true
		}
	}
	return false
}

// splitCSV 按逗号拆分环境变量列表，去掉空白项。
func splitCSV(raw string) []string {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		out = append(out, part)
	}
	return out
}

// Addr 返回 HTTP 监听地址。WS_LISTEN 为空时绑定全部网卡。
func (c Config) Addr() string {
	port := strconv.Itoa(c.Port)
	host := strings.TrimSpace(c.ListenHost)
	if host == "" {
		return ":" + port
	}
	return net.JoinHostPort(host, port)
}

// LoopbackHTTPOrigin 本机进程访问网关的 origin。
// 对外开 TLS 时不能把 http:// 指到 TLS 端口（本机 host MCP 会连不上），改走 127.0.0.1 明文回环。
func (c Config) LoopbackHTTPOrigin() string {
	if c.TLS.Enabled {
		p := c.LoopbackPort
		if p <= 0 {
			p = 8765
		}
		return fmt.Sprintf("http://127.0.0.1:%d", p)
	}
	p := c.Port
	if p <= 0 {
		p = 8765
	}
	return fmt.Sprintf("http://127.0.0.1:%d", p)
}

// GuestHTTPOrigin 终端（cursor-agent / 插件脚本）回调网关的 origin：读 AUTOAI_HTTP_ORIGIN，空则回退回环。
func (c Config) GuestHTTPOrigin() string {
	if o := strings.TrimRight(strings.TrimSpace(c.HTTPOrigin), "/"); o != "" {
		return o
	}
	return c.LoopbackHTTPOrigin()
}

// GuestHTTPOriginHost 返回 GuestHTTPOrigin 的主机名（无端口）；解析失败返回空。
func (c Config) GuestHTTPOriginHost() string {
	raw := strings.TrimSpace(c.GuestHTTPOrigin())
	if raw == "" {
		return ""
	}
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

// absPath 将运行时路径固定为绝对路径，避免服务重启目录变化后读写到另一套会话数据。
func absPath(path string) string {
	path = strings.TrimSpace(path)
	if path == "" || filepath.IsAbs(path) {
		return path
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return path
	}
	return abs
}

// firstNonEmpty 返回第一个非空字符串，用于集中处理配置默认值。
func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

// isTruthy 解析 1/true/yes/on 之类的开关值。
func isTruthy(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// buildDatabaseURL 从 DATABASE_URL 或 PG_* 环境变量组装 PostgreSQL 连接串。
func buildDatabaseURL() string {
	if url := strings.TrimSpace(os.Getenv("DATABASE_URL")); url != "" {
		return url
	}
	host := firstNonEmpty(os.Getenv("PG_HOST"), "127.0.0.1")
	port := firstNonEmpty(os.Getenv("PG_PORT"), "5432")
	user := firstNonEmpty(os.Getenv("PG_USER"), "autoai")
	password := os.Getenv("PG_PASSWORD")
	database := firstNonEmpty(os.Getenv("PG_DATABASE"), "autoai")
	sslmode := firstNonEmpty(os.Getenv("PG_SSLMODE"), "disable")
	if password != "" {
		return fmt.Sprintf("postgres://%s:%s@%s:%s/%s?sslmode=%s", user, password, host, port, database, sslmode)
	}
	return fmt.Sprintf("postgres://%s@%s:%s/%s?sslmode=%s", user, host, port, database, sslmode)
}

// parsePort 将端口环境变量转换为监听端口，空值使用默认端口。
func parseNonNegativeInt(raw string, fallback int) int {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return fallback
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		return fallback
	}
	return n
}

// parseDurationEnv 解析 Go duration 环境变量，空值/非法值使用兜底。
func parseDurationEnv(raw string, fallback time.Duration) time.Duration {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return fallback
	}
	parsed, err := time.ParseDuration(raw)
	if err != nil || parsed <= 0 {
		return fallback
	}
	return parsed
}

func parsePort(raw string, fallback int) int {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return fallback
	}
	port, err := strconv.Atoi(raw)
	if err != nil || port <= 0 {
		return fallback
	}
	return port
}
