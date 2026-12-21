package desktop

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
)

// fsWriteChunkBytes 单次控制面 RPC 写入的原始字节上限。
// 经 base64 后约 5.3MB，落在设备 WS 10s 写截止之内；更大文件由网关按片 write+append。
const fsWriteChunkBytes = 4 << 20

// runtimePlane 工作空间数据面：经 /ws/device 调用执行目标内 autoai-runtime 的 fs / exec / pty。
// 各 client runtime 共用同一实现，文件读写与进程都在目标内以同一身份完成，网关不触碰目标文件系统。
type runtimePlane struct {
	reg      *DeviceRegistry
	deviceID string
	// root 目标内工作区根（设备上报的 WorkspaceRoot；Linux 常见为 /home/autoai）。
	root  string
	touch func()
}

// abs 工作区相对路径或工作区绝对路径 → 目标内绝对路径。
// 相对路径与落在本设备 WorkspaceRoot / 云桌 guest 别名下的绝对路径，都落到 p.root；
// 其它绝对路径原样交给运行时（工作区外文件）。
func (p runtimePlane) abs(path string) (string, error) {
	root := strings.TrimSpace(p.root)
	if root == "" {
		return "", fmt.Errorf("设备未上报 workspaceRoot")
	}
	path = strings.TrimSpace(path)
	if filepath.IsAbs(path) && !IsWorkspaceAbs(root, path) {
		return filepath.Clean(path), nil
	}
	rel, err := WorkspaceRel(root, path)
	if err != nil {
		return "", err
	}
	if rel == "." {
		return root, nil
	}
	return filepath.Join(root, filepath.FromSlash(rel)), nil
}

func (p runtimePlane) rpc(ctx context.Context, msg map[string]any, timeout time.Duration) (map[string]any, error) {
	if p.reg == nil {
		return nil, fmt.Errorf("device registry is required")
	}
	if p.touch != nil {
		p.touch()
	}
	return p.reg.BeginRPC(ctx, p.deviceID, msg, timeout)
}

func (p runtimePlane) Read(ctx context.Context, path string) ([]byte, FileInfo, error) {
	abs, err := p.abs(path)
	if err != nil {
		return nil, FileInfo{}, err
	}
	res, err := p.rpc(ctx, map[string]any{"type": "runtime.fs.read", "path": abs}, 60*time.Second)
	if err != nil {
		return nil, FileInfo{}, err
	}
	if err := rpcErr(res); err != nil {
		return nil, FileInfo{}, err
	}
	raw, err := base64.StdEncoding.DecodeString(asMapString(res, "data"))
	if err != nil {
		return nil, FileInfo{}, fmt.Errorf("decode fs.read: %w", err)
	}
	return raw, parseFileInfo(res["info"]), nil
}

func (p runtimePlane) Write(ctx context.Context, path string, data []byte) error {
	return p.WriteReader(ctx, path, bytes.NewReader(data))
}

// WriteReader 把 r 流式写到目标 path：首片 runtime.fs.write，后续 runtime.fs.append。
func (p runtimePlane) WriteReader(ctx context.Context, path string, r io.Reader) error {
	abs, err := p.abs(path)
	if err != nil {
		return err
	}
	buf := make([]byte, fsWriteChunkBytes)
	appendMode := false
	for {
		n, readErr := io.ReadFull(r, buf)
		if n > 0 {
			if err := p.writeAbs(ctx, abs, buf[:n], appendMode); err != nil {
				return err
			}
			appendMode = true
		}
		if readErr == io.EOF || readErr == io.ErrUnexpectedEOF {
			break
		}
		if readErr != nil {
			return readErr
		}
	}
	if !appendMode {
		return p.writeAbs(ctx, abs, nil, false)
	}
	return nil
}

func (p runtimePlane) writeAbs(ctx context.Context, abs string, data []byte, append bool) error {
	typ := "runtime.fs.write"
	if append {
		typ = "runtime.fs.append"
	}
	res, err := p.rpc(ctx, map[string]any{
		"type": typ,
		"path": abs,
		"data": base64.StdEncoding.EncodeToString(data),
	}, fsWriteTimeout(len(data)))
	if err != nil {
		return err
	}
	return rpcErr(res)
}

func (p runtimePlane) Stat(ctx context.Context, path string) (FileInfo, error) {
	abs, err := p.abs(path)
	if err != nil {
		return FileInfo{}, err
	}
	res, err := p.rpc(ctx, map[string]any{"type": "runtime.fs.stat", "path": abs}, 30*time.Second)
	if err != nil {
		return FileInfo{}, err
	}
	if err := rpcErr(res); err != nil {
		return FileInfo{}, err
	}
	return parseFileInfo(res["info"]), nil
}

// Remove 删除目标内文件或目录（不存在视为成功）。
func (p runtimePlane) Remove(ctx context.Context, path string) error {
	return p.fsOp(ctx, "runtime.fs.remove", path)
}

// Mkdir 在目标内递归创建目录。
func (p runtimePlane) Mkdir(ctx context.Context, path string) error {
	return p.fsOp(ctx, "runtime.fs.mkdir", path)
}

// fsOp 只关心成败的文件操作 RPC。
func (p runtimePlane) fsOp(ctx context.Context, typ, path string) error {
	abs, err := p.abs(path)
	if err != nil {
		return err
	}
	res, err := p.rpc(ctx, map[string]any{"type": typ, "path": abs}, 60*time.Second)
	if err != nil {
		return err
	}
	return rpcErr(res)
}

func (p runtimePlane) ReadDir(ctx context.Context, path string, recurse bool) ([]DirEnt, error) {
	abs, err := p.abs(path)
	if err != nil {
		return nil, err
	}
	res, err := p.rpc(ctx, map[string]any{
		"type":    "runtime.fs.readdir",
		"path":    abs,
		"recurse": recurse,
	}, 60*time.Second)
	if err != nil {
		return nil, err
	}
	if err := rpcErr(res); err != nil {
		return nil, err
	}
	return parseDirEnts(res["entries"]), nil
}

// Exec 在目标内跑一条命令；PATH 由运行时按目标环境合成，网关只下发会话变量。
// Exec 在目标内跑完命令：超时由目标按 TimeoutMs 结束进程组并回传部分输出；
// 调用方 ctx 先取消时通知目标结束该命令的进程组。
func (p runtimePlane) Exec(ctx context.Context, req ExecReq) (ExecResult, error) {
	absDir, err := p.abs(req.Dir)
	if err != nil {
		return ExecResult{}, err
	}
	timeout := time.Duration(req.TimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = 120 * time.Second
	}
	requestID := uuid.NewString()
	res, err := p.rpc(ctx, map[string]any{
		"type":      "runtime.exec.run",
		"requestId": requestID,
		"argv":      req.Argv,
		"dir":       absDir,
		"env":       sessionExecEnv(req.Env),
		"timeoutMs": int(timeout / time.Millisecond),
	}, timeout+10*time.Second)
	if err != nil {
		if ctx.Err() != nil {
			if push := p.reg.Push(p.deviceID); push != nil {
				_ = push(map[string]any{"type": "runtime.exec.cancel", "requestId": requestID})
			}
		}
		return ExecResult{}, err
	}
	// 进程跑完（含非零退出、超时）回传输出交给调用方判 ExitCode；进程没能启动（exitCode -1 且非超时）按错误返回。
	timedOut, _ := res["timedOut"].(bool)
	if ok, _ := res["ok"].(bool); !ok && !timedOut && asMapInt(res, "exitCode") == -1 {
		return ExecResult{}, rpcErr(res)
	}
	return ExecResult{
		Stdout:   asMapString(res, "stdout"),
		Stderr:   asMapString(res, "stderr"),
		ExitCode: asMapInt(res, "exitCode"),
		TimedOut: timedOut,
	}, nil
}

// KillTagged 结束目标内附加环境带 key=value 标记的进程（含脱离进程组的后台进程）。
func (p runtimePlane) KillTagged(key, value string) error {
	push := p.reg.Push(p.deviceID)
	if push == nil {
		return fmt.Errorf("%w: %s", ErrDeviceOffline, p.deviceID)
	}
	return push(map[string]any{"type": "runtime.exec.killTagged", "key": key, "value": value})
}

// ComputerAction 经控制面调用执行目标上的 Computer 原语（listApps/getState/act/dispose）。
// act 前通知正在观看的远控页「AI 正在操作」。
func (p runtimePlane) ComputerAction(ctx context.Context, action string, args map[string]any) (map[string]any, error) {
	if args == nil {
		args = map[string]any{}
	}
	name := strings.TrimSpace(action)
	timeout := 60 * time.Second
	switch name {
	case "getState", "act":
		timeout = 90 * time.Second
	}
	if name == "act" && p.reg != nil && p.reg.rc != nil {
		p.reg.rc.Notify(p.deviceID, map[string]any{"type": "control", "owner": "agent"})
	}
	return p.rpc(ctx, map[string]any{
		"type":   "runtime.computer.action",
		"action": name,
		"args":   args,
	}, timeout)
}

// OpenPty 在目标内起交互壳并经控制面中继字节流。
func (p runtimePlane) OpenPty(req PtyReq) (PtyIO, error) {
	if p.reg == nil {
		return nil, fmt.Errorf("device registry is required")
	}
	push := p.reg.Push(p.deviceID)
	if push == nil {
		return nil, fmt.Errorf("设备控制通道不可用: %s", p.deviceID)
	}
	argv := sanitizeArgv(req.Argv)
	if len(argv) == 0 {
		return nil, fmt.Errorf("argv is required")
	}
	cols, rows := req.Cols, req.Rows
	if cols < 1 {
		cols = 80
	}
	if rows < 1 {
		rows = 24
	}
	// 工作区相对 / 工作区绝对路径落到 p.root；工作区外本机绝对路径原样使用。
	cwd := strings.TrimSpace(req.Cwd)
	if cwd == "" || !filepath.IsAbs(cwd) || IsWorkspaceAbs(p.root, cwd) {
		abs, err := p.abs(cwd)
		if err != nil {
			return nil, err
		}
		cwd = abs
	} else {
		cwd = filepath.Clean(cwd)
	}
	env := map[string]string{}
	for k, v := range req.Env {
		switch strings.TrimSpace(k) {
		case "", "PATH", "HOME", "USER", "LOGNAME", "SHELL", "DISPLAY":
			continue
		}
		env[k] = v
	}

	ptyID := uuid.NewString()
	relay := newRelayPty(ptyID, p.deviceID, p.reg, push)
	p.reg.registerPty(relay)
	if err := push(map[string]any{
		"type":  "runtime.pty.open",
		"ptyId": ptyID,
		"argv":  argv,
		"env":   env,
		"cwd":   cwd,
		"cols":  cols,
		"rows":  rows,
	}); err != nil {
		relay.forceClose()
		return nil, fmt.Errorf("通知执行目标打开 PTY: %w", err)
	}
	if err := relay.waitOpened(20 * time.Second); err != nil {
		return nil, err
	}
	if p.touch != nil {
		p.touch()
	}
	return relay, nil
}

// StartProc 在执行目标内起长驻管道进程（如 cursor-agent acp）：进程以目标运行时身份运行，
// PATH 由目标运行时按工具链目录合成（请求里的 PATH 追加在后），身份类变量沿用目标自身环境。
func (p runtimePlane) StartProc(req ProcReq) (Proc, error) {
	if p.reg == nil {
		return nil, fmt.Errorf("device registry is required")
	}
	push := p.reg.Push(p.deviceID)
	if push == nil {
		return nil, fmt.Errorf("%w: %s", ErrDeviceOffline, p.deviceID)
	}
	argv := sanitizeArgv(req.Argv)
	if len(argv) == 0 {
		return nil, fmt.Errorf("argv is required")
	}
	cwd, err := p.abs(req.Cwd)
	if err != nil {
		return nil, err
	}
	env := map[string]string{}
	for k, v := range req.Env {
		switch strings.TrimSpace(k) {
		// HOME 可覆盖：macOS cursor-agent 鉴权落在 $HOME/.cursor/auth.json，prepareAuth 会注入隔离 HOME。
		case "", "USER", "LOGNAME", "SHELL", "DISPLAY":
			continue
		}
		env[k] = v
	}
	procID := uuid.NewString()
	relay := newRelayProc(procID, p.deviceID, strings.Join(argv, " "), cwd, p.reg, push)
	p.reg.registerProc(relay)
	if err := push(map[string]any{
		"type":   "runtime.proc.start",
		"procId": procID,
		"argv":   argv,
		"cwd":    cwd,
		"env":    env,
	}); err != nil {
		relay.markExit(err)
		return nil, fmt.Errorf("通知执行目标启动进程: %w", err)
	}
	if err := relay.waitStarted(20 * time.Second); err != nil {
		return nil, err
	}
	if p.touch != nil {
		p.touch()
	}
	return relay, nil
}

// GlobReq 在工作空间内按 glob 找文件：Root 为工作区相对路径或 guest 路径。
type GlobReq struct {
	Root    string
	Pattern string
}

// GrepReq 在工作空间内正则搜索文件内容：Mode 为 files_with_matches / count / content，Limit > 0 时收集到该行数即停。
type GrepReq struct {
	Root        string
	Pattern     string
	Glob        string
	Mode        string
	Insensitive bool
	Limit       int
}

// Glob 由目标运行时遍历匹配，返回相对 Root 的路径（新到旧，最多 200 条）。
func (p runtimePlane) Glob(ctx context.Context, req GlobReq) ([]string, error) {
	root, err := p.abs(req.Root)
	if err != nil {
		return nil, err
	}
	return p.searchRPC(ctx, map[string]any{
		"type":    "runtime.search.glob",
		"root":    root,
		"pattern": req.Pattern,
	})
}

// Grep 由目标运行时搜索，返回结果行（路径为目标内绝对路径）。
func (p runtimePlane) Grep(ctx context.Context, req GrepReq) ([]string, error) {
	root, err := p.abs(req.Root)
	if err != nil {
		return nil, err
	}
	return p.searchRPC(ctx, map[string]any{
		"type":        "runtime.search.grep",
		"root":        root,
		"pattern":     req.Pattern,
		"glob":        req.Glob,
		"mode":        req.Mode,
		"insensitive": req.Insensitive,
		"limit":       req.Limit,
	})
}

func (p runtimePlane) searchRPC(ctx context.Context, msg map[string]any) ([]string, error) {
	res, err := p.rpc(ctx, msg, 60*time.Second)
	if err != nil {
		return nil, err
	}
	if err := rpcErr(res); err != nil {
		return nil, err
	}
	raw, _ := res["lines"].([]any)
	out := make([]string, 0, len(raw))
	for _, v := range raw {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out, nil
}
