package desktop

// runtime 控制面 RPC 的响应解析与参数归一（P74-B 从 runtime_plane.go 抽出）。
//
// 设备侧协议字段是 map[string]any：数值经 JSON 解码后是 float64，modTime 是 Unix 毫秒，
// 而网关内部统一用 int / time.Duration / 纳秒。把这些收敛集中在一处，
// 避免 fs / exec / pty / computer 每个调用点各写一遍类型断言。

import (
	"fmt"
	"io/fs"
	"strings"
	"time"
)

// fsWriteTimeout 按写入字节数给 RPC 时间：基准 60s，超出 32MB 后按约 8MB/s 追加，上限 30 分钟。
func fsWriteTimeout(n int) time.Duration {
	const base = 60 * time.Second
	const bytesPerSec = 8 << 20
	if n <= 32<<20 {
		return base
	}
	d := base + time.Duration(n/bytesPerSec)*time.Second
	if d > 30*time.Minute {
		return 30 * time.Minute
	}
	return d
}

// sessionExecEnv 只保留会话变量：身份与 shell 类变量（PATH/HOME/USER…）属于执行目标自身，由目标决定。
func sessionExecEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		name, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		switch strings.TrimSpace(name) {
		case "PATH", "HOME", "USER", "LOGNAME", "SHELL", "TMPDIR", "TMP", "TEMP", "DISPLAY":
			continue
		}
		out = append(out, kv)
	}
	return out
}

// rpcErr 把控制面响应转成 error：ok=false 时取 message / error，
// code=notFound 时额外包 fs.ErrNotExist，便于上层用 errors.Is 判断。
func rpcErr(res map[string]any) error {
	if res == nil {
		return fmt.Errorf("empty rpc result")
	}
	if ok, _ := res["ok"].(bool); ok {
		return nil
	}
	msg := asMapString(res, "message")
	if msg == "" {
		msg = asMapString(res, "error")
	}
	if msg == "" {
		msg = "device rpc failed"
	}
	if asMapString(res, "code") == "notFound" {
		return fmt.Errorf("%s: %w", msg, fs.ErrNotExist)
	}
	return fmt.Errorf("%s", msg)
}

// asMapString 取字符串字段；缺失或类型不符返回空串。
func asMapString(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	s, _ := m[key].(string)
	return s
}

// asMapInt 取整数字段；JSON 数字是 float64，也兼容 int / int64，其余返回 0。
func asMapInt(m map[string]any, key string) int {
	if m == nil {
		return 0
	}
	switch v := m[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	case int64:
		return int(v)
	default:
		return 0
	}
}

// msToUnixNano 协议里的 modTime 是 Unix 毫秒，网关内部统一用纳秒。
func msToUnixNano(ms int) int64 {
	return int64(ms) * int64(time.Millisecond)
}

func parseFileInfo(v any) FileInfo {
	m, _ := v.(map[string]any)
	if m == nil {
		return FileInfo{}
	}
	return FileInfo{
		Name:    asMapString(m, "name"),
		Size:    int64(asMapInt(m, "size")),
		Mode:    uint32(asMapInt(m, "mode")),
		ModTime: msToUnixNano(asMapInt(m, "modTime")),
		IsDir:   m["isDir"] == true,
	}
}

// dirEntFromMap 单条目录项：nil / 非 map 时 ok=false（由调用方决定跳过还是报错）。
func dirEntFromMap(m map[string]any) (DirEnt, bool) {
	if m == nil {
		return DirEnt{}, false
	}
	return DirEnt{
		Name:    asMapString(m, "name"),
		IsDir:   m["isDir"] == true,
		Size:    int64(asMapInt(m, "size")),
		ModTime: msToUnixNano(asMapInt(m, "modTime")),
	}, true
}

func parseDirEnts(v any) []DirEnt {
	arr, _ := v.([]any)
	out := make([]DirEnt, 0, len(arr))
	for _, item := range arr {
		m, _ := item.(map[string]any)
		ent, ok := dirEntFromMap(m)
		if !ok {
			continue
		}
		out = append(out, ent)
	}
	return out
}
