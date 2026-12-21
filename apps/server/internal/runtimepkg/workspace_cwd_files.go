package runtimepkg

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"path"
	"path/filepath"
	"strings"
	"time"

	"autoai/agent/internal/common/httpx"
)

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
