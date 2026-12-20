package runtimepkg

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"autoai/agent/internal/access"
	"autoai/agent/internal/common/httpx"
	"autoai/agent/internal/common/sessionenv"
	"autoai/agent/internal/desktop"
)

// workspaceStreamWriter 大文件流式写入（clientDesktop 提供）；没有则整文件 Write。
type workspaceStreamWriter interface {
	WriteReader(ctx context.Context, path string, r io.Reader) error
}

const (
	cwdSearchLimit    = 200
	cwdPreviewMaxByte = 1 << 20
	// 会话框等工作区文件上传上限 1GB（与预览写文件的 1MB 分开）。
	cwdUploadMaxByte = 1 << 30
)

type cwdEntry struct {
	Type string `json:"type"`
	Name string `json:"name"`
	Path string `json:"path"`
}

// cwdRequest 一次文件面板请求解析出的工作空间与路径：
// desk 为会话所选执行目标（用完 release）；cwd 为会话工作目录（工作区相对路径）；
// rel 为请求路径：相对 cwd 的 slash 路径（空串即 cwd），或设备绝对路径（工作区外文件）。
type cwdRequest struct {
	desk    desktop.Desktop
	release func()
	cwd     string
	rel     string
}

// target 把 rel 交给 Desktop：设备绝对路径原样使用，其余相对 cwd 拼接（工作区相对或 guest 写法）。
func (c cwdRequest) target(rel string) string {
	if rel == "" {
		return c.cwd
	}
	if deviceAbsPath(rel) {
		return rel
	}
	return path.Join(c.cwd, rel)
}

// deviceAbsPath 设备侧绝对路径：POSIX /…，或 Windows 盘符 X:/…（网关在 Linux 上 path.IsAbs 认不出盘符）。
func deviceAbsPath(p string) bool {
	p = strings.TrimSpace(p)
	if p == "" {
		return false
	}
	if path.IsAbs(p) {
		return true
	}
	if len(p) >= 3 && p[1] == ':' {
		drive := p[0]
		if (drive >= 'A' && drive <= 'Z') || (drive >= 'a' && drive <= 'z') {
			return p[2] == '/' || p[2] == '\\'
		}
	}
	return false
}

// handleWorkspaceCwdEntries 列出 CWD 下的目录项（经执行目标读取）。
// GET /api/workspace/cwd/entries?sessionId=...&device=...&path=...&cwd=...
// 有会话走会话归属；无会话走登录用户 + device（插件页签不绑会话）。
func (m *Module) handleWorkspaceCwdEntries(w http.ResponseWriter, r *http.Request) {
	if !httpx.Method(w, r, http.MethodGet) {
		return
	}
	req, ok := m.resolveCwdRequest(w, r)
	if !ok {
		return
	}
	defer req.release()
	target := req.target(req.rel)
	info, err := req.desk.Stat(r.Context(), target)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			httpx.Success(w, map[string]any{"entries": []cwdEntry{}})
			return
		}
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	if !info.IsDir {
		httpx.Error(w, http.StatusBadRequest, errors.New("path is not a directory"))
		return
	}
	items, err := req.desk.ReadDir(r.Context(), target, false)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	entries := make([]cwdEntry, 0, len(items))
	for _, item := range items {
		name := item.Name
		// .git 是 git 仓内部状态，不在文件浏览器展示。
		if name == ".git" {
			continue
		}
		child := name
		if req.rel != "" {
			child = path.Join(req.rel, name)
		}
		kind := "file"
		if item.IsDir {
			kind = "dir"
		}
		entries = append(entries, cwdEntry{Type: kind, Name: name, Path: child})
	}
	sortCwdEntries(entries)
	httpx.Success(w, map[string]any{"entries": entries})
}

// sortCwdEntries 目录在前，同类型按名称大小写不敏感排序。
func sortCwdEntries(entries []cwdEntry) {
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].Type != entries[j].Type {
			return entries[i].Type == "dir"
		}
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})
}

// handleWorkspaceCwdFile 文件读写删。
// GET 下载、POST 写入、DELETE 删除。
func (m *Module) handleWorkspaceCwdFile(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		m.serveWorkspaceCwdFile(w, r)
	case http.MethodPost:
		m.writeWorkspaceCwdFile(w, r)
	case http.MethodDelete:
		m.deleteWorkspaceCwdFile(w, r)
	default:
		httpx.Error(w, http.StatusMethodNotAllowed, errors.New("method not allowed"))
	}
}

// serveWorkspaceCwdFile 经执行目标读取文件并按扩展名推断 Content-Type 返回（支持 Range / 条件请求）。
func (m *Module) serveWorkspaceCwdFile(w http.ResponseWriter, r *http.Request) {
	req, ok := m.resolveCwdRequest(w, r)
	if !ok {
		return
	}
	defer req.release()
	if req.rel == "" {
		httpx.Error(w, http.StatusBadRequest, errors.New("path is required"))
		return
	}
	data, info, err := req.desk.Read(r.Context(), req.target(req.rel))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			httpx.Error(w, http.StatusNotFound, errors.New("file not found"))
			return
		}
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	if info.IsDir {
		httpx.Error(w, http.StatusBadRequest, errors.New("path is a directory"))
		return
	}
	http.ServeContent(w, r, path.Base(req.rel), time.Unix(0, info.ModTime), bytes.NewReader(data))
}

// writeWorkspaceCwdFile 把请求体（≤1MB）经执行目标写入文件，父目录由运行时自动创建。
func (m *Module) writeWorkspaceCwdFile(w http.ResponseWriter, r *http.Request) {
	req, ok := m.resolveCwdRequest(w, r)
	if !ok {
		return
	}
	defer req.release()
	if req.rel == "" {
		httpx.Error(w, http.StatusBadRequest, errors.New("path is required"))
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, cwdPreviewMaxByte+1))
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	if len(body) > cwdPreviewMaxByte {
		httpx.Error(w, http.StatusRequestEntityTooLarge, errors.New("file exceeds 1MB"))
		return
	}
	if err := req.desk.Write(r.Context(), req.target(req.rel), body); err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	httpx.Success(w, map[string]any{"path": req.rel})
}

// deleteWorkspaceCwdFile 删除文件或目录；目录须带 recursive=1 或为空目录。
func (m *Module) deleteWorkspaceCwdFile(w http.ResponseWriter, r *http.Request) {
	req, ok := m.resolveCwdRequest(w, r)
	if !ok {
		return
	}
	defer req.release()
	if req.rel == "" {
		httpx.Error(w, http.StatusBadRequest, errors.New("path is required"))
		return
	}
	target := req.target(req.rel)
	info, err := req.desk.Stat(r.Context(), target)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			httpx.Error(w, http.StatusNotFound, errors.New("not found"))
			return
		}
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	if info.IsDir && strings.TrimSpace(r.URL.Query().Get("recursive")) != "1" {
		items, err := req.desk.ReadDir(r.Context(), target, false)
		if err != nil {
			httpx.Error(w, http.StatusInternalServerError, err)
			return
		}
		if len(items) > 0 {
			httpx.Error(w, http.StatusBadRequest, errors.New("directory not empty"))
			return
		}
	}
	if err := req.desk.Remove(r.Context(), target); err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	httpx.Success(w, map[string]any{"path": req.rel})
}

// handleWorkspaceCwdMkdir 创建目录（含父目录）。
func (m *Module) handleWorkspaceCwdMkdir(w http.ResponseWriter, r *http.Request) {
	if !httpx.Method(w, r, http.MethodPost) {
		return
	}
	req, ok := m.resolveCwdRequest(w, r)
	if !ok {
		return
	}
	defer req.release()
	rel := req.rel
	if rel == "" {
		var body struct {
			Path string `json:"path"`
		}
		if err := httpx.DecodeJSON(r, &body); err == nil {
			var relErr error
			rel, relErr = relFromCWD(req, body.Path)
			if relErr != nil {
				httpx.Error(w, http.StatusBadRequest, relErr)
				return
			}
		}
	}
	if rel == "" {
		httpx.Error(w, http.StatusBadRequest, errors.New("path is required"))
		return
	}
	if err := req.desk.Mkdir(r.Context(), req.target(rel)); err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	httpx.Success(w, map[string]any{"path": rel})
}

// handleWorkspaceCwdUpload 上传文件（≤1GB）到 path 目录下，relativePath 可带子目录。
// 大文件按片经设备控制面 write+append，避免整包 base64 撞上 WS 写截止。
func (m *Module) handleWorkspaceCwdUpload(w http.ResponseWriter, r *http.Request) {
	if !httpx.Method(w, r, http.MethodPost) {
		return
	}
	req, ok := m.resolveCwdRequest(w, r)
	if !ok {
		return
	}
	defer req.release()
	if r.ContentLength > cwdUploadMaxByte+1<<20 {
		httpx.Error(w, http.StatusRequestEntityTooLarge, errors.New("file exceeds 1GB"))
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, cwdUploadMaxByte+1<<20)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			httpx.Error(w, http.StatusRequestEntityTooLarge, errors.New("file exceeds 1GB"))
			return
		}
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	rel := req.rel
	if rel == "" {
		var err error
		rel, err = relFromCWD(req, r.FormValue("path"))
		if err != nil {
			httpx.Error(w, http.StatusBadRequest, err)
			return
		}
	}
	file, hdr, err := r.FormFile("file")
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, errors.New("file is required"))
		return
	}
	defer file.Close()
	if hdr.Size > cwdUploadMaxByte {
		httpx.Error(w, http.StatusRequestEntityTooLarge, errors.New("file exceeds 1GB"))
		return
	}
	name := filepath.Base(strings.TrimSpace(hdr.Filename))
	if relName := strings.TrimSpace(r.FormValue("relativePath")); relName != "" {
		name = filepath.ToSlash(filepath.Clean(relName))
		if strings.HasPrefix(name, "../") || name == ".." {
			httpx.Error(w, http.StatusBadRequest, errors.New("invalid filename"))
			return
		}
		name = strings.TrimPrefix(name, "./")
	}
	if name == "" || name == "." || name == ".." {
		httpx.Error(w, http.StatusBadRequest, errors.New("invalid filename"))
		return
	}
	destRel := name
	if rel != "" {
		destRel = path.Join(rel, name)
	}
	dest := req.target(destRel)
	counted := &countReader{r: io.LimitReader(file, cwdUploadMaxByte+1)}
	started := time.Now()
	if sw, ok := req.desk.(workspaceStreamWriter); ok {
		err = sw.WriteReader(r.Context(), dest, counted)
	} else {
		data, readErr := io.ReadAll(counted)
		if readErr != nil {
			err = readErr
		} else {
			err = req.desk.Write(r.Context(), dest, data)
		}
	}
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			httpx.Error(w, http.StatusRequestEntityTooLarge, errors.New("file exceeds 1GB"))
			return
		}
		_ = req.desk.Remove(r.Context(), dest)
		slog.Warn("workspace cwd upload failed",
			"path", filepath.ToSlash(dest),
			"bytes", counted.n,
			"device", req.desk.DeviceID(),
			"elapsed", time.Since(started).String(),
			"error", err,
		)
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	if counted.n > cwdUploadMaxByte {
		_ = req.desk.Remove(r.Context(), dest)
		httpx.Error(w, http.StatusRequestEntityTooLarge, errors.New("file exceeds 1GB"))
		return
	}
	// 回包用工作区根相对路径（或设备绝对路径），供 @workspace/… 引用；不依赖会话 CWD 是否为「.」。
	outPath := filepath.ToSlash(dest)
	slog.Info("workspace cwd upload ok",
		"path", outPath,
		"bytes", counted.n,
		"device", req.desk.DeviceID(),
		"elapsed", time.Since(started).String(),
	)
	httpx.Success(w, map[string]any{"path": outPath})
}

type countReader struct {
	r io.Reader
	n int64
}

func (c *countReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// handleWorkspaceCwdSearch 在 CWD（或其子目录 path）下按 q 找文件，返回相对 CWD 的路径（最多 200 条）。
// mode=name（默认）：文件名子串，Glob；mode=content：文件内容字面量，Grep（大小写不敏感）。
// resolveCwdRequest 鉴权 + 取得执行目标 + 解析 CWD 与请求路径。
// 有 sessionId：CWD / 设备来自该会话 env（可被 query cwd 覆盖）。
// 无 sessionId：登录用户 + query device，CWD 用 query cwd，空则工作区根（插件页签不绑会话）。
func (m *Module) resolveCwdRequest(w http.ResponseWriter, r *http.Request) (cwdRequest, bool) {
	cwdOverride := strings.TrimSpace(r.URL.Query().Get("cwd"))
	sessionID := access.RequestSessionID(r)
	var req cwdRequest
	var err error
	if sessionID != "" {
		scope, ok := access.RequireSession(m.ctx, w, r, sessionID, access.Web, access.Runner)
		if !ok {
			return cwdRequest{}, false
		}
		req, err = m.sessionWorkspace(r, scope, cwdOverride)
	} else {
		p, ok := access.Require(m.ctx, w, r, access.Web)
		if !ok {
			return cwdRequest{}, false
		}
		req, err = m.openWorkspace(r.Context(), p.UserID, strings.TrimSpace(r.URL.Query().Get("device")), cwdOverride)
	}
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return cwdRequest{}, false
	}
	rel, err := relFromCWD(req, r.URL.Query().Get("path"))
	if err != nil {
		req.release()
		httpx.Error(w, http.StatusBadRequest, err)
		return cwdRequest{}, false
	}
	req.rel = rel
	return req, true
}

// sessionWorkspace 按会话 env 的 WS_WORKSPACE_DEVICE 取得执行目标，并解析会话工作目录（工作区相对路径）。
// cwdOverride 非空时优先使用（插件 iframe 带上注入的 CWD，服务端校验），否则取会话 env 的 CWD，缺省为工作区根。
func (m *Module) sessionWorkspace(r *http.Request, scope access.Scope, cwdOverride string) (cwdRequest, error) {
	if m.desktop == nil {
		return cwdRequest{}, errors.New("runtime manager is required")
	}
	env, err := m.ctx.Store.GetSessionOverrideEnv(r.Context(), scope.UserID, scope.SessionID)
	if err != nil {
		return cwdRequest{}, err
	}
	cwdName := sessionenv.WorkDir(env)
	if cwdOverride != "" {
		cwdName = cwdOverride
	}
	target, err := desktop.ResolveWorkspaceDevice(env)
	if err != nil {
		return cwdRequest{}, err
	}
	return m.openWorkspace(r.Context(), scope.UserID, target.Ref, cwdName)
}

// openWorkspace 按用户 + 设备打开工作区；cwdName 空则工作区根。
func (m *Module) openWorkspace(ctx context.Context, userID, deviceID, cwdName string) (cwdRequest, error) {
	if m.desktop == nil {
		return cwdRequest{}, errors.New("runtime manager is required")
	}
	cwd, err := desktop.NormalizeWorkspaceRel(cwdName)
	if err != nil {
		return cwdRequest{}, fmt.Errorf("invalid session cwd: %s", cwdName)
	}
	target, err := desktop.ParseDeviceID(deviceID)
	if err != nil {
		return cwdRequest{}, err
	}
	desk, err := m.desktop.Ensure(ctx, userID, target.Ref)
	if err != nil {
		return cwdRequest{}, fmt.Errorf("ensure workspace: %w", err)
	}
	ref := desk.Target().Ref
	return cwdRequest{
		desk:    desk,
		release: func() { m.desktop.Release(userID, ref) },
		cwd:     cwd,
	}, nil
}

// relFromCWD 把请求 path 收成会话可读路径：
// 相对路径相对 CWD；/home/autoai/... 与 BindRoot 下的绝对路径收成相对 CWD；
// 其余设备绝对路径原样保留（文件管理器打开工作区外文件，Desktop 按绝对路径读）。
// 相对路径允许 ../ 走出会话 CWD，落点仍须在工作区内。
func relFromCWD(req cwdRequest, raw string) (string, error) {
	raw = strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
	if raw == "" {
		return "", nil
	}
	if strings.Contains(raw, "\x00") {
		return "", errors.New("invalid path")
	}
	bindRoot := ""
	if req.desk != nil {
		bindRoot = req.desk.BindRoot()
	}
	if desktop.IsWorkspaceAbs(bindRoot, raw) {
		wsRel, err := desktop.WorkspaceRel(bindRoot, raw)
		if err != nil {
			return "", err
		}
		rel, err := filepath.Rel(req.cwd, wsRel)
		if err != nil {
			return "", err
		}
		out := filepath.ToSlash(rel)
		if out == "." {
			return "", nil
		}
		return out, nil
	}
	if deviceAbsPath(raw) {
		return path.Clean(raw), nil
	}
	clean := path.Clean(raw)
	if clean == "." {
		return "", nil
	}
	if _, err := desktop.NormalizeWorkspaceRel(path.Join(req.cwd, clean)); err != nil {
		return "", err
	}
	return clean, nil
}
