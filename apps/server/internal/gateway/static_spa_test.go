package gateway

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func newStaticTestServer() *Server {
	static := fstest.MapFS{
		"index.html":    &fstest.MapFile{Data: []byte("<!doctype html><html><body><div id=\"root\"></div></body></html>")},
		"assets/app.js": &fstest.MapFile{Data: []byte("console.log('ok')")},
	}
	return &Server{static: static, mux: http.NewServeMux()}
}

func staticGet(s *Server, path, accept string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	return rec
}

func TestSPAFallbackForLoginDeepLink(t *testing.T) {
	s := newStaticTestServer()
	for _, accept := range []string{"", "text/html,application/xhtml+xml"} {
		rec := staticGet(s, "/login", accept)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /login accept=%q status=%d body=%s", accept, rec.Code, rec.Body.String())
		}
		if rec.Body.String() != "<!doctype html><html><body><div id=\"root\"></div></body></html>" {
			t.Fatalf("deep link should return index.html, got %q", rec.Body.String())
		}
		if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/html") {
			t.Fatalf("content-type=%q", ct)
		}
	}
}

func TestSPAFallbackHTMLNavigationButNotMissingAssetsOrAPI(t *testing.T) {
	s := newStaticTestServer()

	// Missing asset with an extension must remain 404 (not SPA index 200).
	if rec := staticGet(s, "/assets/missing.js", "text/html"); rec.Code != http.StatusNotFound {
		t.Fatalf("missing asset status=%d body=%q", rec.Code, rec.Body.String())
	}
	// API paths must stay 404 from mux (never rewritten to index 200).
	for _, accept := range []string{"", "text/html"} {
		if rec := staticGet(s, "/api/nope", accept); rec.Code != http.StatusNotFound {
			t.Fatalf("api nope accept=%q status=%d body=%q", accept, rec.Code, rec.Body.String())
		}
	}
	// Root and existing asset keep working.
	if rec := staticGet(s, "/", "text/html"); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "id=\"root\"") {
		t.Fatalf("root status=%d body=%q", rec.Code, rec.Body.String())
	}
	if rec := staticGet(s, "/assets/app.js", "text/html"); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "ok") {
		t.Fatalf("asset status=%d body=%q", rec.Code, rec.Body.String())
	}
	// Extensionless HTML navigation gets index; without HTML Accept it stays 404.
	if rec := staticGet(s, "/some/frontend/route", "text/html"); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "id=\"root\"") {
		t.Fatalf("html navigation status=%d body=%q", rec.Code, rec.Body.String())
	}
	if rec := staticGet(s, "/some/frontend/route", "application/json"); rec.Code != http.StatusNotFound {
		t.Fatalf("non-html navigation status=%d body=%q", rec.Code, rec.Body.String())
	}
	// Traversal-looking paths must never be rewritten to index.
	if rec := staticGet(s, "/../etc/passwd", "text/html"); rec.Code == http.StatusOK {
		body, _ := io.ReadAll(rec.Body)
		t.Fatalf("traversal path returned 200: %s", string(body))
	}
}

func TestStaticRouteHelpers(t *testing.T) {
	for _, p := range []string{"/", "/login", "/work", "/plugin", "/admin", "/work/abc", "/plugin/x", "/admin/y"} {
		if !isSpaRoute(p) {
			t.Fatalf("isSpaRoute(%q) = false, want true", p)
		}
	}
	for _, p := range []string{"", "/api", "/assets/app.js", "/settings", "/workbench"} {
		if isSpaRoute(p) {
			t.Fatalf("isSpaRoute(%q) = true, want false", p)
		}
	}
	for _, p := range []string{"/ws", "/ws/device", "/api", "/api/sessions"} {
		if !skipStaticForPath(p) {
			t.Fatalf("skipStaticForPath(%q) = false, want true", p)
		}
	}
	for _, p := range []string{"/", "/login", "/assets/app.js", "/wsx"} {
		if skipStaticForPath(p) {
			t.Fatalf("skipStaticForPath(%q) = true, want false", p)
		}
	}
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"/index.html", "index.html", true},
		{"/assets/app.js", "assets/app.js", true},
		{"/", "", false},
		{"/../etc/passwd", "", false},
		{"/a/../b", "b", true},
		{"/bad\x00name", "", false},
	}
	for _, c := range cases {
		got, ok := staticRelPath(c.in)
		if got != c.want || ok != c.ok {
			t.Fatalf("staticRelPath(%q) = (%q,%v), want (%q,%v)", c.in, got, ok, c.want, c.ok)
		}
	}
	req := httptest.NewRequest(http.MethodGet, "/login", nil)
	if !isSPACandidate(req) {
		t.Fatal("explicit SPA route should be candidate")
	}
	req = httptest.NewRequest(http.MethodGet, "/assets/missing.js", nil)
	req.Header.Set("Accept", "text/html")
	if isSPACandidate(req) {
		t.Fatal("asset path must not be SPA candidate")
	}
	if isSPACandidate(nil) {
		t.Fatal("nil request must not be SPA candidate")
	}
}
