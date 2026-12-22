// Package v2proto 定义网关 ↔ runtime 的 v2-node 协议信封（M3.1）。
//
// 信封与 docs/ws-v2-node-protocol.md、docs/v2-node-fixtures/*.json 对齐；
// Rust 对偶实现见 apps/runtime/src/v2bot/protocol.rs。两侧共享同一组 fixtures
// 与同一组错误码，任何字段/校验改动都必须同步两端与 fixtures。
package v2proto

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ProtocolVersion 是 v2-node 协议主版本。浏览器 v4 协议（wsx.ProtocolVersion=4）不变。
const ProtocolVersion = 2

// MaxFrameBytes 是单帧上限（1 MiB，含编码后的 JSON 字节）。
const MaxFrameBytes = 1 << 20

const (
	maxFieldLen = 128
)

// MessageType 是 v2-node 消息类型常量（对齐 docs/ws-v2-node-protocol.md 消息表）。
type MessageType string

const (
	MsgNodeHello           MessageType = "node.hello"
	MsgNodeHeartbeat       MessageType = "node.heartbeat"
	MsgNodeWelcome         MessageType = "node.welcome"
	MsgNodeReject          MessageType = "node.reject"
	MsgBotAssign           MessageType = "bot.assign"
	MsgBotRevoke           MessageType = "bot.revoke"
	MsgBotConfig           MessageType = "bot.config"
	MsgProviderConfig      MessageType = "provider.config"
	MsgProviderRevoke      MessageType = "provider.revoke"
	MsgTurnPrompt          MessageType = "turn.prompt"
	MsgTurnCancel          MessageType = "turn.cancel"
	MsgWakeControl         MessageType = "wake.control"
	MsgPermissionResponse  MessageType = "permission.response"
	MsgTurnEvent           MessageType = "turn.event"
	MsgPermissionRequest   MessageType = "permission.request"
	MsgBotState            MessageType = "bot.state"
	MsgScheduleReport      MessageType = "schedule.report"
	MsgSyncPush            MessageType = "sync.push"
	MsgSyncPull            MessageType = "sync.pull"
	MsgSyncPullResult      MessageType = "sync.pull.result"
	MsgSyncAck             MessageType = "sync.ack"
	MsgPing                MessageType = "ping"
	MsgPong                MessageType = "pong"
	MsgMemoryRequest       MessageType = "memory.request"
	MsgMemoryResponse      MessageType = "memory.response"
	MsgWakeHistoryRequest  MessageType = "wake.history.request"
	MsgWakeHistoryResponse MessageType = "wake.history.response"
)

var knownTypes = map[MessageType]bool{
	MsgNodeHello:           true,
	MsgNodeHeartbeat:       true,
	MsgNodeWelcome:         true,
	MsgNodeReject:          true,
	MsgBotAssign:           true,
	MsgBotRevoke:           true,
	MsgBotConfig:           true,
	MsgProviderConfig:      true,
	MsgProviderRevoke:      true,
	MsgTurnPrompt:          true,
	MsgTurnCancel:          true,
	MsgWakeControl:         true,
	MsgPermissionResponse:  true,
	MsgTurnEvent:           true,
	MsgPermissionRequest:   true,
	MsgBotState:            true,
	MsgScheduleReport:      true,
	MsgSyncPush:            true,
	MsgSyncPull:            true,
	MsgSyncPullResult:      true,
	MsgSyncAck:             true,
	MsgPing:                true,
	MsgPong:                true,
	MsgMemoryRequest:       true,
	MsgMemoryResponse:      true,
	MsgWakeHistoryRequest:  true,
	MsgWakeHistoryResponse: true,
}

// IsKnownType 判断消息类型是否在协议白名单内。
func IsKnownType(t MessageType) bool { return knownTypes[t] }

// Capabilities 是协议能力位（规范顺序，协商结果按此顺序输出）。
var Capabilities = []string{"bot.host", "bot.offline", "provider.push", "channel.relay", "session.sync"}

// RequiredCapability 是双方都必须支持的能力位。
const RequiredCapability = "bot.host"

// Envelope 是 v2-node 统一 JSON 信封。
type Envelope struct {
	V              int            `json:"v"`
	Type           MessageType    `json:"type"`
	ID             string         `json:"id"`
	TS             string         `json:"ts"`
	NodeID         string         `json:"nodeId"`
	BotID          string         `json:"botId,omitempty"`
	SessionID      string         `json:"sessionId,omitempty"`
	Seq            *int           `json:"seq,omitempty"`
	Ack            bool           `json:"ack,omitempty"`
	IdempotencyKey string         `json:"idempotencyKey,omitempty"`
	Data           map[string]any `json:"data"`
}

// ValidationError 是协议校验错误，Code 为稳定错误码（与 Rust 侧 protocol.rs 一致）。
type ValidationError struct {
	Code    string
	Message string
}

func (e *ValidationError) Error() string { return e.Code + ": " + e.Message }

func verr(code, format string, args ...any) *ValidationError {
	return &ValidationError{Code: code, Message: fmt.Sprintf(format, args...)}
}

// ErrorCode 取验证错误码；非 ValidationError 返回空串。
func ErrorCode(err error) string {
	if err == nil {
		return ""
	}
	var ve *ValidationError
	if errors.As(err, &ve) {
		return ve.Code
	}
	return ""
}

func validateTokenField(field, value, missingCode string) *ValidationError {
	if strings.TrimSpace(value) == "" {
		return verr(missingCode, "%s is required", field)
	}
	if len(value) > maxFieldLen || strings.ContainsAny(value, " \t\r\n") {
		return verr("invalid_field", "%s must be 1..=%d chars without whitespace", field, maxFieldLen)
	}
	return nil
}

// Decode 解析并严格校验一帧 v2-node 信封。
func Decode(raw []byte) (*Envelope, error) {
	if len(raw) > MaxFrameBytes {
		return nil, verr("frame_too_large", "frame %d bytes exceeds %d", len(raw), MaxFrameBytes)
	}
	var probe struct {
		V              *int            `json:"v"`
		Type           string          `json:"type"`
		ID             string          `json:"id"`
		TS             string          `json:"ts"`
		NodeID         string          `json:"nodeId"`
		BotID          string          `json:"botId"`
		SessionID      string          `json:"sessionId"`
		Seq            *int            `json:"seq"`
		Ack            bool            `json:"ack"`
		IdempotencyKey string          `json:"idempotencyKey"`
		Data           json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil {
		return nil, verr("invalid_json", "invalid json: %v", err)
	}
	if probe.V == nil || *probe.V != ProtocolVersion {
		got := 0
		if probe.V != nil {
			got = *probe.V
		}
		return nil, verr("unsupported_version", "unsupported version %d (want %d)", got, ProtocolVersion)
	}
	if !IsKnownType(MessageType(probe.Type)) {
		return nil, verr("unknown_type", "unknown message type %q", probe.Type)
	}
	if e := validateTokenField("id", probe.ID, "missing_id"); e != nil {
		return nil, e
	}
	if e := validateTokenField("nodeId", probe.NodeID, "missing_node_id"); e != nil {
		return nil, e
	}
	if _, err := time.Parse(time.RFC3339, probe.TS); err != nil {
		return nil, verr("invalid_ts", "ts must be RFC3339: %q", probe.TS)
	}
	trimmed := bytes.TrimSpace(probe.Data)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, verr("invalid_data", "data must be a JSON object")
	}
	var data map[string]any
	if err := json.Unmarshal(probe.Data, &data); err != nil || data == nil {
		return nil, verr("invalid_data", "data must be a JSON object")
	}
	if probe.Seq != nil && *probe.Seq < 0 {
		return nil, verr("invalid_seq", "seq must be >= 0, got %d", *probe.Seq)
	}
	return &Envelope{
		V:              *probe.V,
		Type:           MessageType(probe.Type),
		ID:             probe.ID,
		TS:             probe.TS,
		NodeID:         probe.NodeID,
		BotID:          probe.BotID,
		SessionID:      probe.SessionID,
		Seq:            probe.Seq,
		Ack:            probe.Ack,
		IdempotencyKey: probe.IdempotencyKey,
		Data:           data,
	}, nil
}

// Encode 编码信封（可选字段缺省不输出，键序由 encoding/json 稳定排序）。
func Encode(e *Envelope) ([]byte, error) {
	if e == nil {
		return nil, verr("invalid_json", "nil envelope")
	}
	if e.Data == nil {
		return nil, verr("invalid_data", "data must be a JSON object")
	}
	out, err := json.Marshal(e)
	if err != nil {
		return nil, verr("invalid_json", "encode: %v", err)
	}
	return out, nil
}

// NegotiateCapabilities 返回协商后的能力位（规范顺序）：双方都支持且在 Capabilities 白名单内；
// 必须包含 bot.host，否则返回 missing_capability。
func NegotiateCapabilities(server, client []string) ([]string, error) {
	has := func(list []string, want string) bool {
		for _, s := range list {
			if s == want {
				return true
			}
		}
		return false
	}
	out := make([]string, 0, len(Capabilities))
	for _, cap := range Capabilities {
		if has(server, cap) && has(client, cap) {
			out = append(out, cap)
		}
	}
	if !has(out, RequiredCapability) {
		return nil, verr("missing_capability", "required capability %q not negotiated", RequiredCapability)
	}
	return out, nil
}

func normalizeKey(k string) string {
	k = strings.ToLower(k)
	k = strings.ReplaceAll(k, "_", "")
	k = strings.ReplaceAll(k, "-", "")
	return k
}

func isSensitiveKey(k string) bool {
	switch normalizeKey(k) {
	case "apikey", "authtoken", "token", "key", "secret", "password", "authorization":
		return true
	default:
		return false
	}
}

// RedactValue 递归脱敏疑似明文凭据：敏感键下的值若不是 nv1: 密文则替换为 "***"；
// 非敏感字段原样保留。不修改入参。
func RedactValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			if isSensitiveKey(k) {
				if s, ok := val.(string); ok && strings.HasPrefix(s, "nv1:") {
					out[k] = s
				} else {
					out[k] = "***"
				}
				continue
			}
			out[k] = RedactValue(val)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, item := range t {
			out[i] = RedactValue(item)
		}
		return out
	default:
		return v
	}
}

// RedactEnvelope 返回脱敏后的信封副本（Data 经 RedactValue）。
func RedactEnvelope(e *Envelope) *Envelope {
	if e == nil {
		return nil
	}
	cp := *e
	if e.Data != nil {
		if red, ok := RedactValue(e.Data).(map[string]any); ok {
			cp.Data = red
		}
	}
	return &cp
}
