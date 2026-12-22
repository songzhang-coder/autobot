package gateway

import (
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// openStaticDir 打开外置前端目录；目录与 index.html 必须存在。
func openStaticDir(dir string) (fs.FS, error) {
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" {
		return nil, fmt.Errorf("WS_STATIC_DIR 未配置：前端静态目录必须外置")
	}
	info, err := os.Stat(trimmed)
	if err != nil {
		return nil, fmt.Errorf("WS_STATIC_DIR=%s：%w", trimmed, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("WS_STATIC_DIR=%s 不是目录", trimmed)
	}
	if _, err := os.Stat(filepath.Join(trimmed, "index.html")); err != nil {
		return nil, fmt.Errorf("WS_STATIC_DIR=%s 缺少 index.html：%w", trimmed, err)
	}
	return os.DirFS(trimmed), nil
}

// handleRoot 优先返回 SPA index.html；缺失时输出诊断说明。
func (s *Server) handleRoot(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	if s.serveSpaIndex(w, r) {
		return
	}
	w.Header().Set("content-type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte("WebSocket: /ws  ·  Device: /ws/device  ·  Runtime PTY: /ws/runtime/pty  ·  API: /api/*\n"))
}

// skipStaticForPath 让 WebSocket 与 API 走 mux，避免 dist 里同名文件抢走握手。
func skipStaticForPath(pathname string) bool {
	return pathname == "/ws" || strings.HasPrefix(pathname, "/ws/") || pathname == "/api" || strings.HasPrefix(pathname, "/api/") || pathname == "/metrics"
}

// tryStatic 按优先级返回前端静态资源；SPA 路由在无实体文件时回退 index.html。
func (s *Server) tryStatic(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	if skipStaticForPath(r.URL.Path) {
		return false
	}
	// 桌面安装包从 WS_DOWNLOAD_DIR 下发。
	if strings.HasPrefix(r.URL.Path, "/downloads/") && s.serveDownload(w, r) {
		return true
	}
	if r.URL.Path == "/" {
		return s.trySpaFallback(w, r)
	}
	name, ok := staticRelPath(r.URL.Path)
	if !ok {
		return false
	}
	return s.serveStaticFile(w, r, name) || s.trySpaFallback(w, r)
}

// trySpaFallback 对 SPA 路由返回 index.html，支持 History API。
// 显式前端路由（如 /settings/models）始终回退；其余仅接受无扩展名且 Accept 含 text/html 的路径，
// 避免把缺失的静态资源 / API 路径误判成 200。
func (s *Server) trySpaFallback(w http.ResponseWriter, r *http.Request) bool {
	if !isSPACandidate(r) {
		return false
	}
	return s.serveSpaIndex(w, r)
}

func isSPACandidate(r *http.Request) bool {
	if r == nil {
		return false
	}
	pathname := r.URL.Path
	if pathname == "" || !strings.HasPrefix(pathname, "/") || strings.Contains(pathname, "..") || strings.Contains(pathname, "\\") {
		return false
	}
	if isSpaRoute(pathname) {
		return true
	}
	if pathname == "/downloads" || strings.HasPrefix(pathname, "/downloads/") ||
		strings.HasPrefix(pathname, "/assets/") || path.Ext(pathname) != "" {
		return false
	}
	accept := strings.ToLower(r.Header.Get("Accept"))
	return strings.Contains(accept, "text/html")
}

// serveDownload 从 WS_DOWNLOAD_DIR 下发桌面安装包（autoai.dmg / autoai-setup.exe）。
// 没配目录或文件不存在时返回 false，继续走前端静态目录与 SPA。
func (s *Server) serveDownload(w http.ResponseWriter, r *http.Request) bool {
	dir := strings.TrimSpace(s.ctx.Config.DownloadDir)
	if dir == "" {
		return false
	}
	name := path.Base(r.URL.Path)
	if name == "" || name == "." || name == "/" || strings.Contains(name, "..") {
		return false
	}
	full := filepath.Join(dir, name)
	info, err := os.Stat(full)
	if err != nil || info.IsDir() {
		return false
	}
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	http.ServeFile(w, r, full)
	return true
}

// serveSpaIndex 下发 SPA 入口。index.html 禁止缓存，避免部署后仍加载旧 hash JS。
func (s *Server) serveSpaIndex(w http.ResponseWriter, r *http.Request) bool {
	w.Header().Set("Cache-Control", "no-store")
	return s.serveStaticFile(w, r, "index.html")
}

// serveStaticFile 从静态源读取并下发单个文件；不存在时返回 false。
func (s *Server) serveStaticFile(w http.ResponseWriter, r *http.Request, name string) bool {
	if s.static == nil {
		return false
	}
	file, err := s.static.Open(name)
	if err != nil {
		return false
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil || info.IsDir() {
		return false
	}
	seeker, ok := file.(io.ReadSeeker)
	if !ok {
		return false
	}
	if strings.HasPrefix(r.URL.Path, "/downloads/") {
		w.Header().Set("Content-Disposition", `attachment; filename="`+path.Base(name)+`"`)
	}
	http.ServeContent(w, r, path.Base(name), info.ModTime(), seeker)
	return true
}

func isSpaRoute(pathname string) bool {
	if pathname == "/" || pathname == "/login" || pathname == "/work" || pathname == "/plugin" || pathname == "/admin" || pathname == "/settings/models" {
		return true
	}
	if strings.HasPrefix(pathname, "/work/") || strings.HasPrefix(pathname, "/plugin/") || strings.HasPrefix(pathname, "/admin/") {
		return true
	}
	return false
}

// staticRelPath 把 URL 路径转成静态源内的相对路径（fs.FS 语义：无前导斜杠、无 ..）。
func staticRelPath(pathname string) (string, bool) {
	rel := strings.TrimPrefix(pathname, "/")
	if rel == "" || strings.Contains(rel, "\x00") {
		return "", false
	}
	clean := path.Clean(rel)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || !fs.ValidPath(clean) {
		return "", false
	}
	return clean, true
}
