package runtimepkg

import (
	"context"
	"net/http"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"autoai/agent/internal/common/httpx"
	"autoai/agent/internal/desktop"
)

func (m *Module) handleWorkspaceCwdSearch(w http.ResponseWriter, r *http.Request) {
	if !httpx.Method(w, r, http.MethodGet) {
		return
	}
	req, ok := m.resolveCwdRequest(w, r)
	if !ok {
		return
	}
	defer req.release()
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		httpx.Success(w, map[string]any{"matches": []any{}})
		return
	}
	mode := strings.TrimSpace(r.URL.Query().Get("mode"))
	if mode == "" || mode == "filename" {
		mode = "name"
	}
	var matches []map[string]any
	var err error
	if mode == "content" {
		matches, err = cwdContentMatches(r.Context(), req, q)
	} else {
		matches, err = cwdNameMatches(r.Context(), req, q)
	}
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	httpx.Success(w, map[string]any{"matches": matches})
}

func cwdNameMatches(ctx context.Context, req cwdRequest, q string) ([]map[string]any, error) {
	paths, err := req.desk.Glob(ctx, desktop.GlobReq{
		Root:    req.target(req.rel),
		Pattern: filenameGlobPattern(q),
	})
	if err != nil {
		return nil, err
	}
	if len(paths) > cwdSearchLimit {
		paths = paths[:cwdSearchLimit]
	}
	matches := make([]map[string]any, 0, len(paths))
	for _, p := range paths {
		relPath := filepath.ToSlash(p)
		if req.rel != "" {
			relPath = path.Join(req.rel, relPath)
		}
		matches = append(matches, map[string]any{
			"path": relPath,
			"line": 0,
			"text": path.Base(relPath),
		})
	}
	return matches, nil
}

func cwdContentMatches(ctx context.Context, req cwdRequest, q string) ([]map[string]any, error) {
	lines, err := req.desk.Grep(ctx, desktop.GrepReq{
		Root:        req.target(req.rel),
		Pattern:     regexp.QuoteMeta(q),
		Mode:        "files_with_matches",
		Insensitive: true,
		Limit:       cwdSearchLimit,
	})
	if err != nil {
		return nil, err
	}
	matches := make([]map[string]any, 0, len(lines))
	seen := make(map[string]struct{}, len(lines))
	for _, line := range lines {
		relPath, relErr := relFromCWD(req, strings.TrimSpace(line))
		if relErr != nil || relPath == "" {
			continue
		}
		if _, ok := seen[relPath]; ok {
			continue
		}
		seen[relPath] = struct{}{}
		matches = append(matches, map[string]any{
			"path": relPath,
			"line": 0,
			"text": path.Base(relPath),
		})
		if len(matches) >= cwdSearchLimit {
			break
		}
	}
	return matches, nil
}

// filenameGlobPattern 把 q 当文件名子串：转义 glob 元字符，ASCII 字母展成 [aA] 以兼容旧 runtime。
func filenameGlobPattern(q string) string {
	var b strings.Builder
	b.Grow(len(q)*4 + 2)
	b.WriteByte('*')
	for _, r := range q {
		switch {
		case r >= 'a' && r <= 'z':
			b.WriteByte('[')
			b.WriteRune(r)
			b.WriteRune(r - 'a' + 'A')
			b.WriteByte(']')
		case r >= 'A' && r <= 'Z':
			b.WriteByte('[')
			b.WriteRune(r - 'A' + 'a')
			b.WriteRune(r)
			b.WriteByte(']')
		case r == '\\' || r == '*' || r == '?' || r == '[' || r == ']':
			b.WriteByte('\\')
			b.WriteRune(r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('*')
	return b.String()
}
