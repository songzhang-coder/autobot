package nodes

// M5.3 / S1-D2：网关内置自签 CA（`agent-go ca …`），同时允许运维自备 CA。
//
// 产物（目录内，私钥 0600、证书 0600）：
//   - ca.pem / ca-key.pem        自签 CA（10 年）
//   - server.pem / server-key.pem 网关 TLS 服务端证书（SAN 含 127.0.0.1 / localhost 等）
//   - client.pem / client-key.pem 默认节点客户端证书（CN=nodeId，SAN URI spiffe://autobot/node/<nodeId>）
//
// 默认有效期 90 天（DefaultCertValidity），到期前 14 天由 `--v2-doctor` / `ca show` 告警（S1-D3）。

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	// DefaultCertValidity 是节点/服务端证书默认有效期（90 天，S1-D3）。
	DefaultCertValidity = 90 * 24 * time.Hour
	// DefaultCAValidity 是自签 CA 有效期（10 年，避免频繁重签整链）。
	DefaultCAValidity = 10 * 365 * 24 * time.Hour
	// CertExpiryWarnDays 是到期告警阈值（14 天，S1-D3）。
	CertExpiryWarnDays = 14
	// DefaultCAKeyBits 仅为兼容旧参数保留（当前统一 ECDSA P-256）。
	DefaultCAKeyBits = 256
	// DefaultCAFileMode / DefaultCAKeyFileMode 是落盘权限。
	DefaultCertFileMode = 0o600
	DefaultKeyFileMode  = 0o600
)

// ErrCAUsage 表示 `agent-go ca` 子命令用法错误（调用方以退出码 2 处理）。
var ErrCAUsage = errors.New("ca 用法错误")

// CAOptions 是自签 CA 生成参数。
type CAOptions struct {
	Dir         string
	Validity    time.Duration
	ServerNames []string
	NodeID      string
}

// ClientCert 描述一张节点客户端证书。
type ClientCert struct {
	CertFile string
	KeyFile  string
	NodeID   string
	NotAfter time.Time
}

// CAMaterial 描述一次 `ca init` 的产物路径。
type CAMaterial struct {
	Dir            string
	CAFile         string
	CAKeyFile      string
	ServerCertFile string
	ServerKeyFile  string
	ClientCertFile string
	ClientKeyFile  string
	NodeID         string
	CAExpiresAt    time.Time
	ServerExpires  time.Time
	ClientExpires  time.Time
}

type caAuthority struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	der  []byte
}

// CertSummary 是证书摘要（`ca show` / doctor 用，不含私钥）。
type CertSummary struct {
	Subject   string
	NodeID    string
	NotBefore time.Time
	NotAfter  time.Time
	DaysLeft  int
	Expired   bool
	Warning   bool
}

// GenerateNodeCA 生成 CA + 服务端证书 + 默认节点客户端证书。
func GenerateNodeCA(opts CAOptions) (*CAMaterial, error) {
	dir := strings.TrimSpace(opts.Dir)
	if dir == "" {
		return nil, errors.New("ca: --dir 不能为空")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("ca: 创建目录失败: %w", err)
	}
	validity := opts.Validity
	if validity <= 0 {
		validity = DefaultCertValidity
	}
	names := opts.ServerNames
	if len(names) == 0 {
		names = []string{"127.0.0.1", "localhost"}
	}
	nodeID := strings.TrimSpace(opts.NodeID)
	if nodeID == "" {
		nodeID = "rt-localdev0000000"
	}

	ca, caFile, caKeyFile, caExpires, err := createCA(dir)
	if err != nil {
		return nil, err
	}
	serverCert, serverKey, serverExpires, err := issueServerCert(ca, dir, names, validity)
	if err != nil {
		return nil, err
	}
	clientCert, clientKey, clientExpires, err := issueClientCert(ca, dir, nodeID, validity, "client")
	if err != nil {
		return nil, err
	}
	return &CAMaterial{
		Dir:            dir,
		CAFile:         caFile,
		CAKeyFile:      caKeyFile,
		ServerCertFile: serverCert,
		ServerKeyFile:  serverKey,
		ClientCertFile: clientCert,
		ClientKeyFile:  clientKey,
		NodeID:         nodeID,
		CAExpiresAt:    caExpires,
		ServerExpires:  serverExpires,
		ClientExpires:  clientExpires,
	}, nil
}

func createCA(dir string) (*caAuthority, string, string, time.Time, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, "", "", time.Time{}, fmt.Errorf("ca: 生成 CA 私钥失败: %w", err)
	}
	notBefore := time.Now().Add(-5 * time.Minute)
	notAfter := time.Now().Add(DefaultCAValidity)
	serial, err := randomSerial()
	if err != nil {
		return nil, "", "", time.Time{}, err
	}
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "autobot-node-ca", Organization: []string{"autobot"}},
		NotBefore:             notBefore,
		NotAfter:              notAfter,
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign | x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, "", "", time.Time{}, fmt.Errorf("ca: 签发 CA 失败: %w", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, "", "", time.Time{}, fmt.Errorf("ca: 解析 CA 失败: %w", err)
	}
	caFile := filepath.Join(dir, "ca.pem")
	caKeyFile := filepath.Join(dir, "ca-key.pem")
	if err := writePEM(caFile, "CERTIFICATE", der); err != nil {
		return nil, "", "", time.Time{}, err
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, "", "", time.Time{}, fmt.Errorf("ca: 编码 CA 私钥失败: %w", err)
	}
	if err := writePEM(caKeyFile, "EC PRIVATE KEY", keyDER); err != nil {
		return nil, "", "", time.Time{}, err
	}
	return &caAuthority{cert: cert, key: key, der: der}, caFile, caKeyFile, notAfter, nil
}

func issueServerCert(ca *caAuthority, dir string, names []string, validity time.Duration) (string, string, time.Time, error) {
	return issueLeaf(ca, dir, "server", "autobot-node-gateway", validity, func(tmpl *x509.Certificate) error {
		tmpl.KeyUsage = x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment
		tmpl.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
		for _, name := range names {
			name = strings.TrimSpace(name)
			if name == "" {
				continue
			}
			if ip := net.ParseIP(name); ip != nil {
				tmpl.IPAddresses = append(tmpl.IPAddresses, ip)
				continue
			}
			tmpl.DNSNames = append(tmpl.DNSNames, name)
		}
		if len(tmpl.IPAddresses) == 0 && len(tmpl.DNSNames) == 0 {
			tmpl.IPAddresses = append(tmpl.IPAddresses, net.ParseIP("127.0.0.1"))
			tmpl.DNSNames = append(tmpl.DNSNames, "localhost")
		}
		return nil
	})
}

// IssueClientCert 签发节点客户端证书（默认 90 天），文件名 node-<nodeId>.pem。
func (m *CAMaterial) IssueClientCert(nodeID string, validity time.Duration) (*ClientCert, error) {
	return m.IssueClientCertWithValidity(nodeID, validity)
}

// IssueClientCertWithValidity 允许传入负有效期（仅测试用，生成已过期证书）。
func (m *CAMaterial) IssueClientCertWithValidity(nodeID string, validity time.Duration) (*ClientCert, error) {
	if m == nil {
		return nil, errors.New("ca: 未初始化")
	}
	ca, err := loadCA(m.CAFile, m.CAKeyFile)
	if err != nil {
		return nil, err
	}
	if validity == 0 {
		validity = DefaultCertValidity
	}
	target := strings.TrimSpace(nodeID)
	certFile, keyFile, notAfter, err := issueClientCert(ca, m.Dir, target, validity, "node-"+safeFileToken(target))
	if err != nil {
		return nil, err
	}
	return &ClientCert{CertFile: certFile, KeyFile: keyFile, NodeID: strings.TrimSpace(nodeID), NotAfter: notAfter}, nil
}

// IssueServerCert 追加签发服务端证书（运维换域名/换 IP 时用）。
func (m *CAMaterial) IssueServerCert(names []string, validity time.Duration) (string, string, time.Time, error) {
	if m == nil {
		return "", "", time.Time{}, errors.New("ca: 未初始化")
	}
	ca, err := loadCA(m.CAFile, m.CAKeyFile)
	if err != nil {
		return "", "", time.Time{}, err
	}
	if validity == 0 {
		validity = DefaultCertValidity
	}
	return issueServerCert(ca, m.Dir, names, validity)
}

func issueClientCert(ca *caAuthority, dir, nodeID string, validity time.Duration, prefix string) (string, string, time.Time, error) {
	if nodeID == "" {
		nodeID = "rt-localdev0000000"
	}
	certFile, keyFile, notAfter, err := issueLeaf(ca, dir, prefix, nodeID, validity, func(tmpl *x509.Certificate) error {
		tmpl.KeyUsage = x509.KeyUsageDigitalSignature
		tmpl.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
		if uri, perr := parseNodeURI(nodeID); perr == nil {
			tmpl.URIs = append(tmpl.URIs, uri)
		}
		tmpl.DNSNames = append(tmpl.DNSNames, nodeID)
		return nil
	})
	if err != nil {
		return "", "", time.Time{}, err
	}
	return certFile, keyFile, notAfter, nil
}

func parseNodeURI(nodeID string) (*url.URL, error) { return url.Parse(nodeIDURIPrefix + nodeID) }

// safeFileToken 把 nodeId 收敛成安全文件名片段（只留字母数字、`-`、`_`，其余替换为 `_`）。
func safeFileToken(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "unnamed"
	}
	var b strings.Builder
	for _, r := range trimmed {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
	}
	return b.String()
}

func issueLeaf(ca *caAuthority, dir, prefix, commonName string, validity time.Duration, fill func(*x509.Certificate) error) (string, string, time.Time, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", "", time.Time{}, fmt.Errorf("ca: 生成私钥失败: %w", err)
	}
	notBefore := time.Now().Add(-5 * time.Minute)
	notAfter := time.Now().Add(validity)
	if validity < 0 {
		// 过期证书夹具：NotBefore 也放到过去，避免 NotBefore 晚于 NotAfter。
		notBefore = notAfter.Add(-time.Hour)
	}
	serial, err := randomSerial()
	if err != nil {
		return "", "", time.Time{}, err
	}
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: commonName},
		NotBefore:             notBefore,
		NotAfter:              notAfter,
		BasicConstraintsValid: true,
	}
	if fill != nil {
		if err := fill(tmpl); err != nil {
			return "", "", time.Time{}, err
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		return "", "", time.Time{}, fmt.Errorf("ca: 签发证书失败: %w", err)
	}
	certFile := filepath.Join(dir, prefix+".pem")
	keyFile := filepath.Join(dir, prefix+"-key.pem")
	if err := writePEM(certFile, "CERTIFICATE", der); err != nil {
		return "", "", time.Time{}, err
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return "", "", time.Time{}, fmt.Errorf("ca: 编码私钥失败: %w", err)
	}
	if err := writePEM(keyFile, "EC PRIVATE KEY", keyDER); err != nil {
		return "", "", time.Time{}, err
	}
	return certFile, keyFile, notAfter, nil
}

func loadCA(certFile, keyFile string) (*caAuthority, error) {
	certRaw, err := os.ReadFile(certFile)
	if err != nil {
		return nil, fmt.Errorf("ca: 读取 CA 证书失败: %w", err)
	}
	block, _ := pem.Decode(certRaw)
	if block == nil {
		return nil, errors.New("ca: CA 证书不是合法 PEM")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("ca: 解析 CA 证书失败: %w", err)
	}
	keyRaw, err := os.ReadFile(keyFile)
	if err != nil {
		return nil, fmt.Errorf("ca: 读取 CA 私钥失败: %w", err)
	}
	keyBlock, _ := pem.Decode(keyRaw)
	if keyBlock == nil {
		return nil, errors.New("ca: CA 私钥不是合法 PEM")
	}
	key, err := x509.ParseECPrivateKey(keyBlock.Bytes)
	if err != nil {
		return nil, fmt.Errorf("ca: 解析 CA 私钥失败: %w", err)
	}
	return &caAuthority{cert: cert, key: key, der: block.Bytes}, nil
}

// CertSummaryOf 读取证书文件并给出去期摘要（`ca show` / doctor 共用）。
func CertSummaryOf(path string) (*CertSummary, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取证书失败: %w", err)
	}
	rest := raw
	var cert *x509.Certificate
	for {
		block, remainder := pem.Decode(rest)
		if block == nil {
			break
		}
		rest = remainder
		if block.Type != "CERTIFICATE" {
			continue
		}
		parsed, perr := x509.ParseCertificate(block.Bytes)
		if perr != nil {
			return nil, fmt.Errorf("解析证书失败: %w", perr)
		}
		cert = parsed
		break
	}
	if cert == nil {
		return nil, errors.New("文件中没有 CERTIFICATE 块")
	}
	now := time.Now()
	days := int(cert.NotAfter.Sub(now).Hours() / 24)
	expired := !cert.NotAfter.After(now)
	return &CertSummary{
		Subject:   strings.TrimSpace(cert.Subject.CommonName),
		NodeID:    certNodeID(cert),
		NotBefore: cert.NotBefore,
		NotAfter:  cert.NotAfter,
		DaysLeft:  days,
		Expired:   expired,
		Warning:   expired || days < CertExpiryWarnDays,
	}, nil
}

func writePEM(path, blockType string, der []byte) error {
	buf := pem.EncodeToMemory(&pem.Block{Type: blockType, Bytes: der})
	if buf == nil {
		return fmt.Errorf("ca: 编码 PEM 失败: %s", path)
	}
	if err := os.WriteFile(path, buf, DefaultCertFileMode); err != nil {
		return fmt.Errorf("ca: 写入 %s 失败: %w", path, err)
	}
	return os.Chmod(path, DefaultCertFileMode)
}

func randomSerial() (*big.Int, error) {
	limit := new(big.Int).Lsh(big.NewInt(1), 128)
	serial, err := rand.Int(rand.Reader, limit)
	if err != nil {
		return nil, fmt.Errorf("ca: 生成序列号失败: %w", err)
	}
	return serial, nil
}

// RunCACommand 执行 `agent-go ca <init|show|issue>`；输出只含路径/主体/到期信息，绝不打印私钥。
func RunCACommand(args []string, out io.Writer) error {
	if len(args) == 0 {
		return ErrCAUsage
	}
	switch args[0] {
	case "init":
		fs := flag.NewFlagSet("ca init", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		dir := fs.String("dir", "./node-tls", "证书输出目录")
		serverNames := fs.String("server-names", "127.0.0.1,localhost", "服务端证书 SAN（逗号分隔）")
		nodeID := fs.String("node-id", "", "默认客户端证书绑定的 nodeId")
		days := fs.Int("days", int(DefaultCertValidity/(24*time.Hour)), "证书有效期（天）")
		if err := fs.Parse(args[1:]); err != nil {
			return ErrCAUsage
		}
		names := []string{}
		for _, part := range strings.Split(*serverNames, ",") {
			if trimmed := strings.TrimSpace(part); trimmed != "" {
				names = append(names, trimmed)
			}
		}
		m, err := GenerateNodeCA(CAOptions{
			Dir:         *dir,
			Validity:    time.Duration(*days) * 24 * time.Hour,
			ServerNames: names,
			NodeID:      *nodeID,
		})
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "CA: %s（到期 %s）\n", m.CAFile, m.CAExpiresAt.UTC().Format(time.RFC3339))
		fmt.Fprintf(out, "服务端证书: %s / %s（到期 %s）\n", m.ServerCertFile, m.ServerKeyFile, m.ServerExpires.UTC().Format(time.RFC3339))
		fmt.Fprintf(out, "客户端证书: %s / %s（nodeId=%s，到期 %s）\n", m.ClientCertFile, m.ClientKeyFile, m.NodeID, m.ClientExpires.UTC().Format(time.RFC3339))
		fmt.Fprintf(out, "网关环境变量：\n  WS_V2_NODE_TLS_MODE=optional\n  WS_V2_NODE_TLS_CERT_FILE=%s\n  WS_V2_NODE_TLS_KEY_FILE=%s\n  WS_V2_NODE_TLS_CLIENT_CA_FILE=%s\n",
			m.ServerCertFile, m.ServerKeyFile, m.CAFile)
		return nil
	case "show":
		fs := flag.NewFlagSet("ca show", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		certPath := fs.String("cert", "", "证书路径")
		if err := fs.Parse(args[1:]); err != nil || strings.TrimSpace(*certPath) == "" {
			return ErrCAUsage
		}
		sum, err := CertSummaryOf(*certPath)
		if err != nil {
			return err
		}
		status := "OK"
		if sum.Expired {
			status = "EXPIRED"
		} else if sum.Warning {
			status = "WARN"
		}
		fmt.Fprintf(out, "subject=%s nodeId=%s notAfter=%s daysLeft=%d status=%s\n",
			sum.Subject, sum.NodeID, sum.NotAfter.UTC().Format(time.RFC3339), sum.DaysLeft, status)
		return nil
	case "issue":
		fs := flag.NewFlagSet("ca issue", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		dir := fs.String("dir", "./node-tls", "CA 所在目录")
		nodeID := fs.String("node-id", "", "节点 ID（必填）")
		days := fs.Int("days", int(DefaultCertValidity/(24*time.Hour)), "有效期（天）")
		if err := fs.Parse(args[1:]); err != nil {
			return ErrCAUsage
		}
		target := strings.TrimSpace(*nodeID)
		if target == "" {
			return ErrCAUsage
		}
		m := &CAMaterial{
			Dir:       *dir,
			CAFile:    filepath.Join(*dir, "ca.pem"),
			CAKeyFile: filepath.Join(*dir, "ca-key.pem"),
		}
		cert, err := m.IssueClientCert(target, time.Duration(*days)*24*time.Hour)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "客户端证书: %s / %s（nodeId=%s，到期 %s）\n",
			cert.CertFile, cert.KeyFile, cert.NodeID, cert.NotAfter.UTC().Format(time.RFC3339))
		return nil
	default:
		return ErrCAUsage
	}
}
