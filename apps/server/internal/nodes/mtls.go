package nodes

// M5.3 / S1：节点 mTLS（客户端证书）加载与身份识别。
//
// 设计口径（M5-D / S1-D1）：
//   - 三个模式：`off`（默认，既有部署零影响）/ `optional`（有证书则校验，无证书放行）/ `required`（必须带证书）；
//   - 证书身份：CN 或 SAN URI（`spiffe://autobot/node/<nodeId>`）或 SAN DNS（`rt-…`）里取 nodeId，
//     与 token 绑定的 node 做二次比对，防 token 泄露后任意机器冒充；
//   - 指纹（sha256）写入 node_audit，供审计追查（不含任何私钥/令牌材料）。

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
)

const (
	// TLSModeOff 关闭节点 mTLS（默认）：不启动 TLS 监听器，行为与 M4 完全一致。
	TLSModeOff = "off"
	// TLSModeOptional 可选客户端证书：带证书则校验，无证书仍放行（alpha 阶段默认推荐）。
	TLSModeOptional = "optional"
	// TLSModeRequired 强制客户端证书：无证书连接在握手层被拒。
	TLSModeRequired = "required"

	// DefaultNodeTLSListen 是节点 mTLS 监听器默认地址（仅回环）。
	DefaultNodeTLSListen = "127.0.0.1:18443"

	nodeIDURIPrefix = "spiffe://autobot/node/"
	nodeIDURNArm    = "urn:autobot:node:"
	nodeIDPrefix    = "rt-"
)

// ErrClientCertificateRequired 表示 required 模式下请求没有客户端证书（例如 TLS 由代理终止但未转发证书）。
var ErrClientCertificateRequired = errors.New("client certificate required")

// NodeTLSConfig 是节点 mTLS 的原始配置（来自 WS_V2_NODE_TLS_* 环境变量）。
type NodeTLSConfig struct {
	Mode         string
	CertFile     string
	KeyFile      string
	ClientCAFile string
	Listen       string
}

// NodeTLSConfigOf 从模块选项取原始配置。
func NodeTLSConfigOf(opts Options) NodeTLSConfig {
	return NodeTLSConfig{
		Mode:         opts.TLSMode,
		CertFile:     opts.TLSCertFile,
		KeyFile:      opts.TLSKeyFile,
		ClientCAFile: opts.TLSClientCAFile,
		Listen:       opts.TLSListen,
	}
}

// NormalizeTLSMode 归一化模式：非法值/空值一律回退 off（fail-closed 到「与旧行为一致」，不误开强制）。
func NormalizeTLSMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case TLSModeOptional:
		return TLSModeOptional
	case TLSModeRequired:
		return TLSModeRequired
	default:
		return TLSModeOff
	}
}

// PeerIdentity 是连接对端的证书身份（只在 TLS 监听器上有值）。
type PeerIdentity struct {
	NodeID      string
	Fingerprint string
	Subject     string
}

// LoadNodeTLS 构造节点 TLS 监听器配置；mode=off 返回 (nil, nil)。
func LoadNodeTLS(cfg NodeTLSConfig) (*tls.Config, error) {
	mode := NormalizeTLSMode(cfg.Mode)
	if mode == TLSModeOff {
		return nil, nil
	}
	certFile := strings.TrimSpace(cfg.CertFile)
	keyFile := strings.TrimSpace(cfg.KeyFile)
	if certFile == "" || keyFile == "" {
		return nil, errors.New("node tls: certFile 与 keyFile 必须同时配置")
	}
	pair, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, fmt.Errorf("node tls: 加载服务端证书失败: %w", err)
	}
	pool, err := loadCertPool(strings.TrimSpace(cfg.ClientCAFile))
	if err != nil {
		return nil, err
	}
	clientAuth := tls.RequireAndVerifyClientCert
	if mode == TLSModeOptional {
		clientAuth = tls.VerifyClientCertIfGiven
	}
	return &tls.Config{
		Certificates: []tls.Certificate{pair},
		ClientAuth:   clientAuth,
		ClientCAs:    pool,
		// TLS1.2 起：rustls（runtime 侧）与 openssl s_client 都能直连；TLS1.3 用户可自行在证书/前置代理上收紧。
		MinVersion: tls.VersionTLS12,
	}, nil
}

// loadCertPool 读取运维自备 CA；required/optional 模式都必须提供，避免「配了 TLS 却信任所有人」。
func loadCertPool(path string) (*x509.CertPool, error) {
	if path == "" {
		return nil, errors.New("node tls: clientCAFile 必须配置（自签可用 agent-go ca init 生成，或填运维自有 CA）")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("node tls: 读取 clientCAFile 失败: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(raw) {
		return nil, errors.New("node tls: clientCAFile 不含合法 PEM 证书")
	}
	return pool, nil
}

// peerIdentity 从已建立的 TLS 连接取客户端证书身份。
// required 模式无证书返回 ErrClientCertificateRequired；optional/off 无证书返回 (nil, nil)。
func peerIdentity(r *http.Request, mode string) (*PeerIdentity, error) {
	if r == nil || r.TLS == nil || len(r.TLS.PeerCertificates) == 0 {
		if NormalizeTLSMode(mode) == TLSModeRequired {
			return nil, ErrClientCertificateRequired
		}
		return nil, nil
	}
	cert := r.TLS.PeerCertificates[0]
	return &PeerIdentity{
		NodeID:      certNodeID(cert),
		Fingerprint: certFingerprint(cert),
		Subject:     strings.TrimSpace(cert.Subject.CommonName),
	}, nil
}

// certNodeID 按 SAN URI → SAN DNS → CN 顺序取 nodeId；都不匹配返回空串。
func certNodeID(cert *x509.Certificate) string {
	if cert == nil {
		return ""
	}
	for _, uri := range cert.URIs {
		if id := nodeIDFromURI(uri); id != "" {
			return id
		}
	}
	for _, name := range cert.DNSNames {
		if id := strings.TrimSpace(name); strings.HasPrefix(id, nodeIDPrefix) {
			return id
		}
	}
	if cn := strings.TrimSpace(cert.Subject.CommonName); strings.HasPrefix(cn, nodeIDPrefix) {
		return cn
	}
	return ""
}

// nodeIDFromURI 识别 `spiffe://autobot/node/<nodeId>` 与 `urn:autobot:node:<nodeId>`。
func nodeIDFromURI(uri *url.URL) string {
	if uri == nil {
		return ""
	}
	raw := uri.String()
	if strings.HasPrefix(raw, nodeIDURIPrefix) {
		return strings.TrimSpace(strings.TrimPrefix(raw, nodeIDURIPrefix))
	}
	if strings.HasPrefix(raw, nodeIDURNArm) {
		return strings.TrimSpace(strings.TrimPrefix(raw, nodeIDURNArm))
	}
	return ""
}

// certFingerprint 返回 `sha256:<hex>`（DER 字节的 SHA-256），用于审计与去重。
func certFingerprint(cert *x509.Certificate) string {
	if cert == nil {
		return ""
	}
	sum := sha256.Sum256(cert.Raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}
