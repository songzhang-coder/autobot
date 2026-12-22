package nodes

// M5.3 / S1：节点 mTLS 客户端证书的单元与握手测试（离线自签夹具，无外部依赖）。
//
// 覆盖规划 §4 S1 的 M1–M6 以及 S1-D2（内置 CA）与 S1-D3（90 天有效期 / 到期前 14 天告警）。

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"autoai/agent/internal/common/app"
	"autoai/agent/internal/common/config"
	"autoai/agent/internal/common/store"
	"autoai/agent/internal/common/v2proto"
	"autoai/agent/internal/testdb"

	"github.com/gorilla/websocket"
)

const mtlsTestNodeID = "rt-0123456789abcdef"

type mtlsTestEnv struct {
	m       *Module
	ca      *CAMaterial
	nodeID  string
	token   string
	nodeKey string
}

// newMTLSTestEnv 起一个真实 TLS 监听器（127.0.0.1:0）的 nodes 模块，并注册一个节点+token。
func newMTLSTestEnv(t *testing.T, mode string) *mtlsTestEnv {
	t.Helper()
	db := testdb.OpenDB(t)
	if _, err := db.Exec(`DELETE FROM runtime_node_tokens; DELETE FROM runtime_nodes; DELETE FROM node_audit`); err != nil {
		t.Fatalf("reset nodes tables: %v", err)
	}
	dir := t.TempDir()
	ca, err := GenerateNodeCA(CAOptions{
		Dir:         dir,
		Validity:    DefaultCertValidity,
		ServerNames: []string{"127.0.0.1", "localhost"},
		NodeID:      mtlsTestNodeID,
	})
	if err != nil {
		t.Fatalf("generate node ca: %v", err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	m := NewModule(Options{
		Enabled:         true,
		HeartbeatSec:    20,
		TLSMode:         mode,
		TLSCertFile:     ca.ServerCertFile,
		TLSKeyFile:      ca.ServerKeyFile,
		TLSClientCAFile: ca.CAFile,
		TLSListen:       "127.0.0.1:0",
	})
	st := store.NewFromDB(db)
	if err := m.Init(&app.AppContext{Store: st, Logger: logger, Config: config.Config{}}); err != nil {
		t.Fatalf("init module: %v", err)
	}
	mux := http.NewServeMux()
	if err := m.RegisterRoutes(mux); err != nil {
		t.Fatalf("register routes: %v", err)
	}
	if err := m.Start(context.Background()); err != nil {
		t.Fatalf("start module: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = m.Stop(ctx)
	})
	node, err := m.Store().CreateNode(context.Background(), "tls-alice", mtlsTestNodeID, "tls-node")
	if err != nil {
		t.Fatalf("create node: %v", err)
	}
	issued, err := m.Store().IssueToken(context.Background(), "tls-alice", node.ID, IssueTokenOptions{})
	if err != nil {
		t.Fatalf("issue token: %v", err)
	}
	nodeKey, err := tls.LoadX509KeyPair(ca.ClientCertFile, ca.ClientKeyFile)
	if err != nil {
		t.Fatalf("load client keypair: %v", err)
	}
	_ = nodeKey
	return &mtlsTestEnv{m: m, ca: ca, nodeID: node.NodeID, token: issued.Secret, nodeKey: ca.ClientCertFile}
}

func (e *mtlsTestEnv) wssURL(t *testing.T) string {
	t.Helper()
	addr := e.m.TLSAddr()
	if addr == "" {
		t.Fatal("tls listener not started")
	}
	return "wss://" + addr + "/ws/v2/node"
}

func (e *mtlsTestEnv) rootPool(t *testing.T) *x509.CertPool {
	t.Helper()
	raw, err := os.ReadFile(e.ca.CAFile)
	if err != nil {
		t.Fatalf("read ca: %v", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(raw) {
		t.Fatal("append ca failed")
	}
	return pool
}

func (e *mtlsTestEnv) dialTLS(t *testing.T, certFile, keyFile, token string) (*websocket.Conn, *http.Response, error) {
	t.Helper()
	cfg := &tls.Config{RootCAs: e.rootPool(t), ServerName: "127.0.0.1", MinVersion: tls.VersionTLS12}
	if certFile != "" {
		cert, err := tls.LoadX509KeyPair(certFile, keyFile)
		if err != nil {
			t.Fatalf("load client cert: %v", err)
		}
		cfg.Certificates = []tls.Certificate{cert}
	}
	header := http.Header{}
	if token != "" {
		header.Set("Authorization", "Bearer "+token)
	}
	dialer := websocket.Dialer{TLSClientConfig: cfg, HandshakeTimeout: 5 * time.Second}
	return dialer.Dial(e.wssURL(t), header)
}

func TestNodeTLSModeNormalize(t *testing.T) {
	cases := map[string]string{
		"":           TLSModeOff,
		"  ":         TLSModeOff,
		"off":        TLSModeOff,
		"OFF":        TLSModeOff,
		"bogus":      TLSModeOff,
		" optional ": TLSModeOptional,
		"Required":   TLSModeRequired,
	}
	for in, want := range cases {
		if got := NormalizeTLSMode(in); got != want {
			t.Fatalf("NormalizeTLSMode(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLoadNodeTLSConfig(t *testing.T) {
	dir := t.TempDir()
	ca, err := GenerateNodeCA(CAOptions{Dir: dir, ServerNames: []string{"127.0.0.1"}, NodeID: mtlsTestNodeID})
	if err != nil {
		t.Fatalf("generate ca: %v", err)
	}
	if cfg, err := LoadNodeTLS(NodeTLSConfig{Mode: TLSModeOff}); err != nil || cfg != nil {
		t.Fatalf("off mode = (%v, %v), want (nil, nil)", cfg, err)
	}
	if _, err := LoadNodeTLS(NodeTLSConfig{Mode: TLSModeRequired}); err == nil {
		t.Fatal("required mode without cert files should fail")
	}
	required, err := LoadNodeTLS(NodeTLSConfig{
		Mode:         TLSModeRequired,
		CertFile:     ca.ServerCertFile,
		KeyFile:      ca.ServerKeyFile,
		ClientCAFile: ca.CAFile,
	})
	if err != nil {
		t.Fatalf("load required: %v", err)
	}
	if required.ClientAuth != tls.RequireAndVerifyClientCert {
		t.Fatalf("required ClientAuth = %v", required.ClientAuth)
	}
	if required.MinVersion < tls.VersionTLS12 {
		t.Fatalf("MinVersion = %x, want >= TLS1.2", required.MinVersion)
	}
	optional, err := LoadNodeTLS(NodeTLSConfig{
		Mode:         TLSModeOptional,
		CertFile:     ca.ServerCertFile,
		KeyFile:      ca.ServerKeyFile,
		ClientCAFile: ca.CAFile,
	})
	if err != nil {
		t.Fatalf("load optional: %v", err)
	}
	if optional.ClientAuth != tls.VerifyClientCertIfGiven {
		t.Fatalf("optional ClientAuth = %v", optional.ClientAuth)
	}
}

func TestGenerateNodeCAAndCertSummary(t *testing.T) {
	dir := t.TempDir()
	ca, err := GenerateNodeCA(CAOptions{Dir: dir, ServerNames: []string{"127.0.0.1", "localhost"}, NodeID: mtlsTestNodeID})
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	for _, path := range []string{ca.CAFile, ca.CAKeyFile, ca.ServerCertFile, ca.ServerKeyFile, ca.ClientCertFile, ca.ClientKeyFile} {
		info, statErr := os.Stat(path)
		if statErr != nil {
			t.Fatalf("stat %s: %v", path, statErr)
		}
		if info.Mode().Perm()&0o077 != 0 {
			t.Fatalf("%s perm = %v, want 0600/0644-without-group", path, info.Mode().Perm())
		}
	}
	sum, err := CertSummaryOf(ca.ClientCertFile)
	if err != nil {
		t.Fatalf("summary: %v", err)
	}
	if sum.NodeID != mtlsTestNodeID {
		t.Fatalf("summary nodeID = %q, want %q", sum.NodeID, mtlsTestNodeID)
	}
	if sum.Expired || sum.Warning {
		t.Fatalf("fresh 90d cert should not warn: %+v", sum)
	}
	if sum.DaysLeft < 89 || sum.DaysLeft > 90 {
		t.Fatalf("daysLeft = %d, want 89..90", sum.DaysLeft)
	}
	// S1-D3：到期前 14 天告警。
	short, err := ca.IssueClientCert("rt-shortlived", 7*24*time.Hour)
	if err != nil {
		t.Fatalf("issue short cert: %v", err)
	}
	shortSum, err := CertSummaryOf(short.CertFile)
	if err != nil {
		t.Fatalf("short summary: %v", err)
	}
	if !shortSum.Warning || shortSum.Expired {
		t.Fatalf("7d cert should warn but not expire: %+v", shortSum)
	}
}

func TestCertNodeIDExtraction(t *testing.T) {
	dir := t.TempDir()
	ca, err := GenerateNodeCA(CAOptions{Dir: dir, ServerNames: []string{"127.0.0.1"}, NodeID: mtlsTestNodeID})
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	raw, err := os.ReadFile(ca.ClientCertFile)
	if err != nil {
		t.Fatalf("read cert: %v", err)
	}
	block, _ := pem.Decode(raw)
	if block == nil {
		t.Fatal("decode pem")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatalf("parse cert: %v", err)
	}
	if got := certNodeID(cert); got != mtlsTestNodeID {
		t.Fatalf("certNodeID = %q, want %q", got, mtlsTestNodeID)
	}
	fp := certFingerprint(cert)
	if !strings.HasPrefix(fp, "sha256:") || len(fp) != len("sha256:")+64 {
		t.Fatalf("fingerprint format = %q", fp)
	}
	if _, err := hex.DecodeString(strings.TrimPrefix(fp, "sha256:")); err != nil {
		t.Fatalf("fingerprint hex: %v", err)
	}
}

// M1：required 模式无客户端证书 → 握手失败（TLS 层拒绝）。
func TestMTLSRequiredRejectsMissingClientCert(t *testing.T) {
	e := newMTLSTestEnv(t, TLSModeRequired)
	conn, _, err := e.dialTLS(t, "", "", e.token)
	if err == nil {
		_ = conn.Close()
		t.Fatal("required mode without client cert should fail")
	}
	msg := strings.ToLower(err.Error())
	if !strings.Contains(msg, "certificate") && !strings.Contains(msg, "bad certificate") {
		t.Fatalf("unexpected error: %v", err)
	}
}

// M2：证书 nodeId 与 token 一致 → 正常握手并收到 welcome。
func TestMTLSRequiredAcceptsMatchingClientCert(t *testing.T) {
	e := newMTLSTestEnv(t, TLSModeRequired)
	conn, resp, err := e.dialTLS(t, e.ca.ClientCertFile, e.ca.ClientKeyFile, e.token)
	if err != nil {
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		t.Fatalf("dial with cert: %v (status=%d)", err, status)
	}
	defer conn.Close()
	writeFrame(t, conn, helloEnvelope(e.nodeID, defaultHelloData()))
	welcome := readFrame(t, conn, 3*time.Second)
	if welcome.Type != v2proto.MsgNodeWelcome {
		t.Fatalf("type = %s, want node.welcome", welcome.Type)
	}
	if welcome.NodeID != e.nodeID {
		t.Fatalf("welcome nodeId = %q", welcome.NodeID)
	}
}

// M3：证书 nodeId 与 hello.nodeId 不一致 → node.reject{code:node_mismatch} + 1008 关闭。
func TestMTLSCertNodeMismatchRejected(t *testing.T) {
	e := newMTLSTestEnv(t, TLSModeRequired)
	other, err := e.ca.IssueClientCert("rt-ffffffffffffffff", DefaultCertValidity)
	if err != nil {
		t.Fatalf("issue other cert: %v", err)
	}
	conn, _, err := e.dialTLS(t, other.CertFile, other.KeyFile, e.token)
	if err != nil {
		t.Fatalf("dial with other cert should reach app layer: %v", err)
	}
	defer conn.Close()
	writeFrame(t, conn, helloEnvelope(e.nodeID, defaultHelloData()))
	reject := readFrame(t, conn, 3*time.Second)
	if reject.Type != v2proto.MsgNodeReject {
		t.Fatalf("type = %s, want node.reject", reject.Type)
	}
	if code, _ := reject.Data["code"].(string); code != "node_mismatch" {
		t.Fatalf("reject code = %v, want node_mismatch", reject.Data["code"])
	}
	closeErr := readClose(t, conn, 3*time.Second)
	if closeErr.Code != 1008 || closeErr.Text != "node_mismatch" {
		t.Fatalf("close = %d/%q, want 1008/node_mismatch", closeErr.Code, closeErr.Text)
	}
}

// M4：optional 模式无证书仍可连接（兼容 WS_V2_NODE=1 既有无 TLS 客户端）。
func TestMTLSOptionalAllowsNoClientCert(t *testing.T) {
	e := newMTLSTestEnv(t, TLSModeOptional)
	conn, _, err := e.dialTLS(t, "", "", e.token)
	if err != nil {
		t.Fatalf("optional dial without cert: %v", err)
	}
	defer conn.Close()
	writeFrame(t, conn, helloEnvelope(e.nodeID, defaultHelloData()))
	welcome := readFrame(t, conn, 3*time.Second)
	if welcome.Type != v2proto.MsgNodeWelcome {
		t.Fatalf("type = %s, want node.welcome", welcome.Type)
	}
}

// M5：过期客户端证书被拒（TLS 层）。
func TestMTLSExpiredClientCertRejected(t *testing.T) {
	e := newMTLSTestEnv(t, TLSModeRequired)
	expired, err := e.ca.IssueClientCertWithValidity(mtlsTestNodeID, -24*time.Hour)
	if err != nil {
		t.Fatalf("issue expired cert: %v", err)
	}
	conn, _, err := e.dialTLS(t, expired.CertFile, expired.KeyFile, e.token)
	if err == nil {
		_ = conn.Close()
		t.Fatal("expired client cert should be rejected")
	}
}

// M6：证书指纹写入 node_audit。
func TestMTLSAuditRecordsFingerprint(t *testing.T) {
	e := newMTLSTestEnv(t, TLSModeRequired)
	conn, _, err := e.dialTLS(t, e.ca.ClientCertFile, e.ca.ClientKeyFile, e.token)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	writeFrame(t, conn, helloEnvelope(e.nodeID, defaultHelloData()))
	_ = readFrame(t, conn, 3*time.Second)

	raw, err := os.ReadFile(e.ca.ClientCertFile)
	if err != nil {
		t.Fatalf("read cert: %v", err)
	}
	block, _ := pem.Decode(raw)
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatalf("parse cert: %v", err)
	}
	want := certFingerprint(cert)

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		var detail string
		err = e.m.store.db.QueryRow(`SELECT detail::text FROM node_audit
			WHERE node_id = $1 AND event_type = 'node.tls_identity' ORDER BY id DESC LIMIT 1`, e.nodeID).Scan(&detail)
		if err == nil && strings.Contains(detail, want) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("node_audit missing tls fingerprint %s (last err=%v)", want, err)
}

// M7：mode=off 不启动 TLS 监听器（既有部署零影响）。
func TestMTLSOffHasNoListener(t *testing.T) {
	e := newMTLSTestEnv(t, TLSModeOff)
	if addr := e.m.TLSAddr(); addr != "" {
		t.Fatalf("TLSAddr = %q, want empty when mode=off", addr)
	}
}

// 环境变量解析：WS_V2_NODE_TLS_*（非法 mode 回退 off）。
func TestNodeTLSConfigFromEnv(t *testing.T) {
	t.Setenv("WS_V2_NODE_TLS_MODE", "REQUIRED")
	t.Setenv("WS_V2_NODE_TLS_CERT_FILE", "/tmp/server.pem")
	t.Setenv("WS_V2_NODE_TLS_KEY_FILE", "/tmp/server-key.pem")
	t.Setenv("WS_V2_NODE_TLS_CLIENT_CA_FILE", "/tmp/ca.pem")
	t.Setenv("WS_V2_NODE_TLS_LISTEN", "127.0.0.1:18443")
	cfg := config.Load()
	if cfg.V2NodeTLSMode != TLSModeRequired {
		t.Fatalf("mode = %q", cfg.V2NodeTLSMode)
	}
	if cfg.V2NodeTLSCertFile != "/tmp/server.pem" || cfg.V2NodeTLSKeyFile != "/tmp/server-key.pem" {
		t.Fatalf("cert/key env not parsed: %+v", cfg)
	}
	if cfg.V2NodeTLSClientCAFile != "/tmp/ca.pem" || cfg.V2NodeTLSListen != "127.0.0.1:18443" {
		t.Fatalf("ca/listen env not parsed: %+v", cfg)
	}
	t.Setenv("WS_V2_NODE_TLS_MODE", "nonsense")
	if got := config.Load().V2NodeTLSMode; got != TLSModeOff {
		t.Fatalf("invalid mode = %q, want off", got)
	}
}

// 明文 listener 在 required 模式下也必须拒绝（覆盖代理终止 TLS 但转发时丢了证书的情况）。
func TestMTLSRequiredRejectsPlainHTTP(t *testing.T) {
	e := newMTLSTestEnv(t, TLSModeRequired)
	srv := httptest.NewServer(http.HandlerFunc(e.m.handleNodeWS))
	defer srv.Close()
	url := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws/v2/node"
	hdr := http.Header{}
	hdr.Set("Authorization", "Bearer "+e.token)
	conn, resp, err := websocket.DefaultDialer.Dial(url, hdr)
	if err == nil {
		_ = conn.Close()
		t.Fatal("plain ws should be rejected in required mode")
	}
	if resp == nil || resp.StatusCode != http.StatusForbidden {
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		t.Fatalf("status = %d, want 403", status)
	}
}

// CA 命令：init 生成 6 个文件，show 输出到期信息，issue 追加节点证书。
func TestCACommandInitShowIssue(t *testing.T) {
	dir := t.TempDir()
	var out strings.Builder
	if err := RunCACommand([]string{"init", "--dir", dir, "--server-names", "127.0.0.1,localhost", "--node-id", mtlsTestNodeID}, &out); err != nil {
		t.Fatalf("ca init: %v", err)
	}
	for _, name := range []string{"ca.pem", "ca-key.pem", "server.pem", "server-key.pem", "client.pem", "client-key.pem"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("missing %s: %v", name, err)
		}
	}
	out.Reset()
	if err := RunCACommand([]string{"show", "--cert", filepath.Join(dir, "client.pem")}, &out); err != nil {
		t.Fatalf("ca show: %v", err)
	}
	if !strings.Contains(out.String(), mtlsTestNodeID) {
		t.Fatalf("show output = %q, want node id", out.String())
	}
	out.Reset()
	if err := RunCACommand([]string{"issue", "--dir", dir, "--node-id", "rt-secondnode01"}, &out); err != nil {
		t.Fatalf("ca issue: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "node-rt-secondnode01.pem")); err != nil {
		t.Fatalf("issued cert missing: %v", err)
	}
	// 未知子命令 → 中文错误，退出码 2。
	if err := RunCACommand([]string{"bogus"}, &out); !errors.Is(err, ErrCAUsage) {
		t.Fatalf("bogus subcommand err = %v, want ErrCAUsage", err)
	}
}

var _ = fmt.Sprintf
