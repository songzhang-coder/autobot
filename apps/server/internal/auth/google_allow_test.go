package auth

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// P78-K2：正式环境只允许指定 Google 账号登录。
// GOOGLE_ALLOWED_DOMAINS / GOOGLE_ALLOWED_EMAILS 为空时不限制（兼容现状）。
func TestGoogleEmailAllowedRules(t *testing.T) {
	for _, tc := range []struct {
		name    string
		domains string
		emails  string
		email   string
		want    bool
	}{
		{"both empty allows anyone", "", "", "anyone@anywhere.com", true},
		{"domain match", "example.com", "", "alice@example.com", true},
		{"domain mismatch denied", "example.com", "", "alice@evil.com", false},
		{"domain match ignores case", "Example.COM", "", "Alice@EXAMPLE.com", true},
		{"multiple domains with spaces", "example.com, partner.org", "", "bob@partner.org", true},
		{"leading at in domain", "@example.com", "", "carol@example.com", true},
		{"email whitelist match ignores case", "", "ceo@outside.com", "CEO@outside.com", true},
		{"email whitelist mismatch denied", "", "ceo@outside.com", "other@outside.com", false},
		{"email whitelist union with domain", "example.com", "ceo@outside.com", "ceo@outside.com", true},
		{"empty email denied when restricted", "example.com", "", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("GOOGLE_ALLOWED_DOMAINS", tc.domains)
			t.Setenv("GOOGLE_ALLOWED_EMAILS", tc.emails)
			if got := googleEmailAllowed(tc.email); got != tc.want {
				t.Fatalf("googleEmailAllowed(%q) = %v, want %v", tc.email, got, tc.want)
			}
		})
	}
}

func TestWriteGoogleAccessDeniedPage(t *testing.T) {
	rr := httptest.NewRecorder()
	writeGoogleAccessDenied(rr, "alice@evil.com")
	if rr.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", rr.Code)
	}
	if ct := rr.Header().Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Fatalf("content-type = %q, want text/html", ct)
	}
	body := rr.Body.String()
	for _, want := range []string{"无权访问", "alice@evil.com", "管理员"} {
		if !strings.Contains(body, want) {
			t.Fatalf("body missing %q: %s", want, body)
		}
	}
}
