package nodes

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
)

const (
	// SealedPrefix 是网关下发给节点的凭据密文前缀（M3-D3）。
	SealedPrefix = "nv1:"
	// nodeSessionInfo 是传输加密会话密钥的 HKDF info（与 runtime crypto.rs 对偶）。
	nodeSessionInfo = "autobot-v2-node-session-v1"
	// nonceSize 是 AES-GCM 的 nonce 字节数。
	nonceSize = 12
	// base64NonceLen 是 12 字节 nonce 的标准 base64 长度（16）。
	base64NonceLen = 16
)

// ProviderAAD 绑定节点、服务商与字段名，防止跨节点/跨服务商/跨字段重放（M3-D3）。
func ProviderAAD(nodeID, providerID, field string) string {
	return fmt.Sprintf("node:%s:provider:%s:%s", nodeID, providerID, field)
}

// randomNonce 返回 12 字节随机的 AES-GCM nonce。
func randomNonce() []byte {
	nonce := make([]byte, nonceSize)
	if _, err := rand.Read(nonce); err != nil {
		panic("crypto/rand failed: " + err.Error())
	}
	return nonce
}

// deriveNodeSessionKey 派生 AES-256-GCM 会话密钥：
// HKDF-SHA256(ikm=rawNodeToken, salt=nodeId, info="autobot-v2-node-session-v1") → 32B。
// 密钥只存在内存；错误信息不包含 token。
func deriveNodeSessionKey(token, nodeID string) ([]byte, error) {
	if strings.TrimSpace(token) == "" {
		return nil, errors.New("node token is empty")
	}
	if strings.TrimSpace(nodeID) == "" {
		return nil, errors.New("nodeId is empty")
	}
	key, err := hkdf.Key(sha256.New, []byte(token), []byte(nodeID), nodeSessionInfo, 32)
	if err != nil {
		return nil, errors.New("derive node session key failed")
	}
	return key, nil
}

func newGCM(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, errors.New("init cipher failed")
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, errors.New("init gcm failed")
	}
	return gcm, nil
}

// sealWithKeyNonce 用已派生的会话密钥加密；plaintext 为空返回空串（不生成密文）。
func sealWithKeyNonce(key []byte, aad, plaintext string, nonce []byte) (string, error) {
	if plaintext == "" {
		return "", nil
	}
	if len(key) != 32 {
		return "", errors.New("invalid session key length")
	}
	if len(nonce) != nonceSize {
		return "", errors.New("invalid nonce length")
	}
	gcm, err := newGCM(key)
	if err != nil {
		return "", err
	}
	ct := gcm.Seal(nil, nonce, []byte(plaintext), []byte(aad))
	return SealedPrefix + base64.StdEncoding.EncodeToString(nonce) + ":" + base64.StdEncoding.EncodeToString(ct), nil
}

// openWithKey 解密 nv1: 密文；错误信息不包含密文、密钥或明文。
func openWithKey(key []byte, aad, sealed string) (string, error) {
	if len(key) != 32 {
		return "", errors.New("invalid session key length")
	}
	if !strings.HasPrefix(sealed, SealedPrefix) {
		return "", errors.New("unsupported sealed format")
	}
	parts := strings.Split(strings.TrimPrefix(sealed, SealedPrefix), ":")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", errors.New("malformed sealed payload")
	}
	nonce, err := base64.StdEncoding.DecodeString(parts[0])
	if err != nil || len(nonce) != nonceSize {
		return "", errors.New("malformed sealed nonce")
	}
	ct, err := base64.StdEncoding.DecodeString(parts[1])
	if err != nil || len(ct) == 0 {
		return "", errors.New("malformed sealed ciphertext")
	}
	gcm, err := newGCM(key)
	if err != nil {
		return "", err
	}
	plain, err := gcm.Open(nil, nonce, ct, []byte(aad))
	if err != nil {
		return "", errors.New("sealed payload authentication failed")
	}
	return string(plain), nil
}

// SealForNode 用随机 nonce 加密 provider 凭据字段。
func SealForNode(token, nodeID, providerID, field, plaintext string) (string, error) {
	if plaintext == "" {
		return "", nil
	}
	nonce := make([]byte, nonceSize)
	if _, err := rand.Read(nonce); err != nil {
		return "", errors.New("generate nonce failed")
	}
	return SealForNodeWithNonce(token, nodeID, providerID, field, plaintext, nonce)
}

// SealForNodeWithNonce 用指定 nonce 加密（跨语言 fixture/测试向量用；运行时随机）。。
func SealForNodeWithNonce(token, nodeID, providerID, field, plaintext string, nonce []byte) (string, error) {
	if plaintext == "" {
		return "", nil
	}
	key, err := deriveNodeSessionKey(token, nodeID)
	if err != nil {
		return "", err
	}
	return sealWithKeyNonce(key, ProviderAAD(nodeID, providerID, field), plaintext, nonce)
}

// OpenForNode 用节点 token 派生密钥并解开 provider 字段密文。
func OpenForNode(token, nodeID, providerID, field, sealed string) (string, error) {
	key, err := deriveNodeSessionKey(token, nodeID)
	if err != nil {
		return "", err
	}
	return openWithKey(key, ProviderAAD(nodeID, providerID, field), sealed)
}
