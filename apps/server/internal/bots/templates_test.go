package bots

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"autoai/agent/internal/common/app"
	"autoai/agent/internal/common/store"
)

var templateIDPattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

func mustTemplateByID(t *testing.T, items []BotTemplate, id string) BotTemplate {
	t.Helper()
	for _, item := range items {
		if item.ID == id {
			return item
		}
	}
	t.Fatalf("template %q not found in %v", id, templateIDs(items))
	return BotTemplate{}
}

func templateIDs(items []BotTemplate) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, item.ID)
	}
	return out
}

func joinedFields(parts ...[]string) string {
	var out []string
	for _, p := range parts {
		out = append(out, p...)
	}
	return strings.Join(out, "\n")
}

func TestBuiltinBotTemplatesContract(t *testing.T) {
	items := builtinBotTemplates()
	wantOrder := []string{"daily-briefing", "price-watch", "github-watch"}
	if got := templateIDs(items); strings.Join(got, ",") != strings.Join(wantOrder, ",") {
		t.Fatalf("ids order=%v want=%v", got, wantOrder)
	}
	allowedCategories := map[string]bool{"daily": true, "monitor": true, "dev": true}
	allowedTools := map[string]bool{
		"read_file": true, "write_file": true, "list_dir": true, "stat": true, "exec": true,
	}
	seenID := map[string]bool{}
	for _, item := range items {
		if !templateIDPattern.MatchString(item.ID) {
			t.Errorf("id %q must be a lowercase slug", item.ID)
		}
		if seenID[item.ID] {
			t.Errorf("duplicate template id %q", item.ID)
		}
		seenID[item.ID] = true
		if strings.TrimSpace(item.Name) == "" || strings.TrimSpace(item.Desc) == "" {
			t.Errorf("%s: name/desc required", item.ID)
		}
		if !allowedCategories[item.Category] {
			t.Errorf("%s: unexpected category %q", item.ID, item.Category)
		}
		if len(item.PromptSkills) == 0 {
			t.Errorf("%s: promptSkills required", item.ID)
		}
		for _, skill := range item.PromptSkills {
			if strings.TrimSpace(skill) == "" {
				t.Errorf("%s: empty promptSkill", item.ID)
			}
		}
		if len(item.WakeCron) == 0 {
			t.Errorf("%s: wakeCron required", item.ID)
		}
		for _, entry := range item.WakeCron {
			if strings.TrimSpace(entry.ID) == "" {
				t.Errorf("%s: wakeCron entry id required", item.ID)
			}
			if err := store.ValidateWakeCronEntry(entry); err != nil {
				t.Errorf("%s: invalid wakeCron %+v: %v", item.ID, entry, err)
			}
		}
		if len(item.Tools) == 0 {
			t.Errorf("%s: tools required", item.ID)
		}
		for _, tool := range item.Tools {
			if !allowedTools[tool.Name] {
				t.Errorf("%s: unknown tool %q", item.ID, tool.Name)
			}
			if strings.TrimSpace(tool.Note) == "" {
				t.Errorf("%s: tool %s missing note", item.ID, tool.Name)
			}
		}
		if len(item.MemoryHints) == 0 {
			t.Errorf("%s: memoryHints required", item.ID)
		}
		if strings.TrimSpace(item.PreviewSample) == "" {
			t.Errorf("%s: previewSample required", item.ID)
		}
		if len(item.Boundaries) == 0 {
			t.Errorf("%s: boundaries required", item.ID)
		}
		if len(item.CreateHints) == 0 {
			t.Errorf("%s: createHints required", item.ID)
		}
		for _, hint := range item.CreateHints {
			if strings.TrimSpace(hint) == "" {
				t.Errorf("%s: empty createHint", item.ID)
			}
		}
	}
}

func TestBuiltinBotTemplatesHonestCapabilities(t *testing.T) {
	items := builtinBotTemplates()

	// 每个模板都写明 v2 runtime 默认 permissionPolicy=deny 与新建表单不支持 wakeCron。
	for _, item := range items {
		boundaries := strings.Join(item.Boundaries, "\n")
		if !strings.Contains(boundaries, "permissionPolicy") || !strings.Contains(boundaries, "deny") {
			t.Errorf("%s: boundaries must mention default permissionPolicy=deny", item.ID)
		}
		createHints := strings.Join(item.CreateHints, "\n")
		if !strings.Contains(createHints, "wakeCron") || !strings.Contains(createHints, "PATCH /api/bots/{id}") {
			t.Errorf("%s: createHints must explain wakeCron is not in the create form", item.ID)
		}
		positive := joinedFields(item.PromptSkills, item.MemoryHints, []string{item.Desc, item.PreviewSample})
		lower := strings.ToLower(positive)
		for _, forbidden := range []string{"telegram", "webhook", "自动写入记忆", "自动推送"} {
			if strings.Contains(lower, forbidden) {
				t.Errorf("%s: positive copy must not promise unimplemented capability %q", item.ID, forbidden)
			}
		}
	}

	// 价格监测与 GitHub 值守必须显式声明 exec 需要开启且默认关闭。
	for _, id := range []string{"price-watch", "github-watch"} {
		item := mustTemplateByID(t, items, id)
		var execTool *BotTemplateTool
		for i := range item.Tools {
			if item.Tools[i].Name == "exec" {
				execTool = &item.Tools[i]
			}
		}
		if execTool == nil {
			t.Fatalf("%s: missing exec tool declaration", id)
		}
		if !execTool.Required || execTool.DefaultEnabled {
			t.Fatalf("%s: exec must be required=true defaultEnabled=false, got %+v", id, *execTool)
		}
		if !strings.Contains(execTool.Note, "默认关闭") {
			t.Errorf("%s: exec note must say 默认关闭: %q", id, execTool.Note)
		}
		if !strings.Contains(execTool.ConfigHint, "tools.exec.enabled") || !strings.Contains(execTool.ConfigHint, "curl") {
			t.Errorf("%s: exec configHint must show tools.exec.enabled + curl: %q", id, execTool.ConfigHint)
		}
		boundaries := strings.Join(item.Boundaries, "\n")
		if !strings.Contains(boundaries, "tools.exec.enabled") {
			t.Errorf("%s: boundaries must mention tools.exec.enabled", id)
		}
	}

	// 价格监测必须声明不发送通知 / 未实现 IM 与 Webhook 推送。
	price := mustTemplateByID(t, items, "price-watch")
	priceBoundaries := strings.Join(price.Boundaries, "\n")
	if !strings.Contains(priceBoundaries, "未实现") || !strings.Contains(priceBoundaries, "Webhook") || !strings.Contains(priceBoundaries, "Telegram") {
		t.Errorf("price-watch boundaries must state unimplemented IM/Webhook push: %q", priceBoundaries)
	}
	if !strings.Contains(priceBoundaries, "不编造") && !strings.Contains(priceBoundaries, "不猜") {
		t.Errorf("price-watch boundaries must forbid fabricating prices: %q", priceBoundaries)
	}

	// 每日简报不需要 exec。
	daily := mustTemplateByID(t, items, "daily-briefing")
	for _, tool := range daily.Tools {
		if tool.Name == "exec" && tool.Required {
			t.Fatalf("daily-briefing must not require exec: %+v", tool)
		}
	}

	// GitHub 值守写明没有 Webhook 触发与匿名限流。
	gh := mustTemplateByID(t, items, "github-watch")
	ghBoundaries := strings.Join(gh.Boundaries, "\n")
	if !strings.Contains(ghBoundaries, "未实现 Webhook") && !strings.Contains(ghBoundaries, "Webhook") {
		t.Errorf("github-watch boundaries must state no Webhook trigger: %q", ghBoundaries)
	}
	if !strings.Contains(ghBoundaries, "60") || !strings.Contains(ghBoundaries, "Token") {
		t.Errorf("github-watch boundaries must mention anonymous rate limit and token handling: %q", ghBoundaries)
	}
}

func TestBuiltinBotTemplatesReturnsCopies(t *testing.T) {
	first := builtinBotTemplates()
	wantName := first[0].Name
	first[0].Name = "mutated"
	first[0].PromptSkills[0] = "mutated"
	first[0].Tools[0].Name = "mutated"
	first[0].Boundaries[0] = "mutated"
	second := builtinBotTemplates()
	if second[0].Name != wantName {
		t.Fatalf("template slice was shared: %q", second[0].Name)
	}
	if second[0].PromptSkills[0] == "mutated" || second[0].Tools[0].Name == "mutated" || second[0].Boundaries[0] == "mutated" {
		t.Fatalf("nested slices were shared: %+v", second[0])
	}
}

func TestHandleBotTemplates(t *testing.T) {
	m := &Module{}

	rec := httptest.NewRecorder()
	m.handleBotTemplates(rec, httptest.NewRequest(http.MethodGet, "/api/bot-templates", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET code=%d body=%s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("content-type"); !strings.Contains(ct, "application/json") {
		t.Fatalf("content-type=%q", ct)
	}
	var envelope struct {
		OK    bool            `json:"ok"`
		Total int             `json:"total"`
		Data  json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode envelope: %v body=%s", err, rec.Body.String())
	}
	if !envelope.OK || envelope.Total != 3 {
		t.Fatalf("envelope ok=%v total=%d", envelope.OK, envelope.Total)
	}
	var rows []BotTemplate
	if err := json.Unmarshal(envelope.Data, &rows); err != nil {
		t.Fatalf("decode data: %v", err)
	}
	if got := strings.Join(templateIDs(rows), ","); got != "daily-briefing,price-watch,github-watch" {
		t.Fatalf("handler order=%s", got)
	}
	var rawRows []map[string]json.RawMessage
	if err := json.Unmarshal(envelope.Data, &rawRows); err != nil {
		t.Fatalf("decode raw rows: %v", err)
	}
	requiredKeys := []string{
		"id", "name", "desc", "category", "promptSkills", "wakeCron",
		"tools", "memoryHints", "previewSample", "boundaries", "createHints",
	}
	for _, key := range requiredKeys {
		if _, ok := rawRows[0][key]; !ok {
			t.Errorf("template JSON missing key %q", key)
		}
	}

	rec = httptest.NewRecorder()
	m.handleBotTemplates(rec, httptest.NewRequest(http.MethodPost, "/api/bot-templates", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST code=%d", rec.Code)
	}
	var errBody map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &errBody); err != nil {
		t.Fatalf("decode POST body: %v", err)
	}
	if errBody["error"] != true || !strings.Contains(rec.Body.String(), "method not allowed") {
		t.Fatalf("POST error body=%s", rec.Body.String())
	}
}

func TestBotTemplatesRouteRequiresWebLogin(t *testing.T) {
	m := NewModule()
	m.ctx = &app.AppContext{}
	mux := http.NewServeMux()
	if err := m.RegisterRoutes(mux); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/bot-templates", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated code=%d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"error":true`) || !strings.Contains(rec.Body.String(), "unauthenticated") {
		t.Fatalf("unauthenticated body=%s", rec.Body.String())
	}
}
