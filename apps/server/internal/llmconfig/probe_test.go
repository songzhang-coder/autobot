package llmconfig

import (
	"strings"
	"testing"
	"unicode/utf8"

	"autoai/agent/internal/common/store"
)

func TestModelsURL(t *testing.T) {
	cases := []struct {
		base      string
		anthropic bool
		want      string
	}{
		{"", false, ""},
		{"  https://api.example.com/  ", false, "https://api.example.com/v1/models"},
		{"https://api.example.com/v1", false, "https://api.example.com/v1/models"},
		{"https://api.example.com/v1/models", false, "https://api.example.com/v1/models"},
		{"https://anthropic.example.com/v1", true, "https://anthropic.example.com/v1/models"},
	}
	for _, tc := range cases {
		if got := modelsURL(tc.base, tc.anthropic); got != tc.want {
			t.Errorf("modelsURL(%q, %v) = %q, want %q", tc.base, tc.anthropic, got, tc.want)
		}
	}
}

func TestSanitizeProbeMessage(t *testing.T) {
	got := sanitizeProbeMessage("  bad key sk-secret and token tok-secret  ", "sk-secret", "tok-secret")
	if strings.Contains(got, "sk-secret") || strings.Contains(got, "tok-secret") {
		t.Fatalf("secrets were not redacted: %q", got)
	}
	if !strings.Contains(got, "[redacted]") {
		t.Fatalf("missing redaction marker: %q", got)
	}
	long := sanitizeProbeMessage(strings.Repeat("界", 320), "", "")
	if utf8.RuneCountInString(long) != 301 || !strings.HasSuffix(long, "…") {
		t.Fatalf("long message rune length = %d, want 301 with ellipsis", utf8.RuneCountInString(long))
	}
}

func TestNormalizeAndValidateProvider(t *testing.T) {
	if got := normalizeProtocol("  OpenAI "); got != "openai" {
		t.Fatalf("normalizeProtocol = %q", got)
	}
	good := store.LLMProvider{Name: "n", Protocol: "openai", BaseURL: "https://api.example.com", Model: "m", APIKey: "k"}
	if err := validateProvider(good, true); err != nil {
		t.Fatalf("good provider rejected: %v", err)
	}
	badCases := []struct {
		name string
		p    store.LLMProvider
		req  bool
	}{
		{"missing name", store.LLMProvider{Protocol: "openai", BaseURL: "https://x", Model: "m"}, false},
		{"unsupported protocol", store.LLMProvider{Name: "n", Protocol: "other", BaseURL: "https://x", Model: "m"}, false},
		{"missing model", store.LLMProvider{Name: "n", Protocol: "openai", BaseURL: "https://x"}, false},
		{"missing base url", store.LLMProvider{Name: "n", Protocol: "openai", Model: "m"}, false},
		{"missing credentials", store.LLMProvider{Name: "n", Protocol: "openai", BaseURL: "https://x", Model: "m"}, true},
	}
	for _, tc := range badCases {
		if err := validateProvider(tc.p, tc.req); err == nil {
			t.Errorf("%s: validateProvider succeeded, want error", tc.name)
		}
	}
	cursor := store.LLMProvider{Name: "n", Protocol: "cursor", Model: "m"}
	if err := validateProvider(cursor, true); err != nil {
		t.Fatalf("cursor provider should not require baseUrl/credentials: %v", err)
	}
}
