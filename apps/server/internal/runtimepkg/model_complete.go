package runtimepkg

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"autoai/agent/internal/access"
	"autoai/agent/internal/agentloop/llm"
	"autoai/agent/internal/agentloop/stream"
	"autoai/agent/internal/common/httpx"
	"autoai/agent/internal/kernel"
)

// ModelCompletePath 插件脚本用会话所属助手的主模型做一次调用的入口。
const ModelCompletePath = "/api/model/complete"

// memoryQueryToolName 单次调用里唯一可挂的工具：在助手记忆中按关键词查归档章节。
const memoryQueryToolName = "RecallMemory"

// memoryQueryMaxCalls 一次调用里查记忆的次数上限；到限后不再挂工具，模型必须输出正文。
const memoryQueryMaxCalls = 3

// modelCompleteRequest 一次调用：system 是要求，text 是本次正文。
// withMemory 时把助手记忆的注入正文带进 system；memoryQuery 时额外挂只读查记忆工具。
type modelCompleteRequest struct {
	System      string `json:"system"`
	Text        string `json:"text"`
	WithMemory  bool   `json:"withMemory"`
	MemoryQuery bool   `json:"memoryQuery"`
}

// handleModelComplete 插件脚本（Runner 凭据，限声明的会话）用该会话的主模型做一次调用：
// 不建会话、不带历史；要不要带记忆、要不要挂查记忆工具由请求声明，
// 未声明记忆时只发 system 与 text。模型凭据只在平台内使用，不交给插件。
func (m *Module) handleModelComplete(w http.ResponseWriter, r *http.Request) {
	if !httpx.Method(w, r, http.MethodPost) {
		return
	}
	p, ok := access.PrincipalFrom(r.Context())
	if !ok || strings.TrimSpace(p.SessionID) == "" {
		httpx.Error(w, http.StatusForbidden, errors.New("需要会话凭据"))
		return
	}
	var req modelCompleteRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	if strings.TrimSpace(req.Text) == "" {
		httpx.Error(w, http.StatusBadRequest, errors.New("text is required"))
		return
	}
	text, err := m.completeOnce(r.Context(), p.UserID, p.SessionID, req)
	if err != nil {
		httpx.Error(w, http.StatusBadGateway, err)
		return
	}
	httpx.Success(w, map[string]any{"text": text})
}

// completeOnce 取会话主模型做一次调用并返回完整文字，模型返回空文字视为失败。
// 声明带记忆时先读助手记忆文件并渲染注入正文；声明查记忆时挂只读工具，
// 最多响应 memoryQueryMaxCalls 次工具调用，之后不再挂工具强制模型输出正文。
func (m *Module) completeOnce(ctx context.Context, user, sessionID string, req modelCompleteRequest) (string, error) {
	stored, err := m.ctx.Store.GetSessionOverrideEnv(ctx, user, sessionID)
	if err != nil {
		return "", fmt.Errorf("读取会话环境: %w", err)
	}
	model, err := m.kernel.SessionModel(stored)
	if err != nil {
		return "", err
	}
	streamer, err := llm.NewStreamer(llm.Config{
		Protocol:  model.Protocol,
		BaseURL:   model.BaseURL,
		APIKey:    model.APIKey,
		AuthToken: model.AuthToken,
		Model:     model.Name,
	})
	if err != nil {
		return "", err
	}
	system := req.System
	var memoryBody string
	var memoryDocs []kernel.MemorySectionDoc
	if req.WithMemory || req.MemoryQuery {
		memoryBody, memoryPath, err := m.sessionMemory(ctx, user, sessionID, stored)
		if err != nil {
			return "", err
		}
		memoryDocs = kernel.SplitMemory(memoryBody)
		if req.WithMemory {
			if section := kernel.MemorySection(memoryPath, mustRenderMemory(memoryDocs)); section != "" {
				system = strings.TrimSpace(system) + "\n\n" + section
			}
		}
	}
	messages := []llm.Message{{Role: "user", Content: []llm.Block{{Type: "text", Text: req.Text}}}}
	queries := 0
	for {
		var tools []llm.ToolSpec
		if req.MemoryQuery && queries < memoryQueryMaxCalls {
			tools = []llm.ToolSpec{memoryQueryToolSpec()}
		}
		events, err := streamer.Stream(ctx, llm.StreamRequest{
			Model:     model.Name,
			System:    system,
			Messages:  messages,
			Tools:     tools,
			MaxTokens: llm.DefaultMaxTokens,
		})
		if err != nil {
			return "", err
		}
		res, err := stream.Run(ctx, events, stream.Hooks{})
		if err != nil {
			return "", err
		}
		if len(res.Tools) == 0 {
			text := strings.TrimSpace(res.Text)
			if text == "" {
				return "", errors.New("模型没有返回文字")
			}
			return text, nil
		}
		if tools == nil {
			return "", errors.New("模型没有按要求输出正文")
		}
		// 这一批工具调用算一轮查询：下一轮仍可查，满三轮后下一轮不再挂工具，模型必须输出正文。
		queries++
		assistant := llm.Message{Role: "assistant"}
		for _, tc := range res.Tools {
			assistant.Content = append(assistant.Content, llm.Block{
				Type:  "tool_use",
				ID:    tc.ID,
				Name:  tc.Name,
				Input: tc.Input,
			})
		}
		results := llm.Message{Role: "user"}
		for _, tc := range res.Tools {
			results.Content = append(results.Content, llm.Block{
				Type:      "tool_result",
				ToolUseID: tc.ID,
				Content:   recallMemoryAnswer(memoryBody, tc),
			})
		}
		messages = append(messages, assistant, results)
	}
}

// sessionMemory 读会话所属助手的记忆文件原文，并给出给模型看的绝对路径。
// 会话没有绑定助手（查不到 bot）或文件读不到时报错，本次调用失败。
func (m *Module) sessionMemory(ctx context.Context, user, sessionID string, stored map[string]string) (string, string, error) {
	botID, err := m.ctx.Store.SessionBotID(ctx, user, sessionID)
	if err != nil {
		return "", "", fmt.Errorf("读取会话所属助手: %w", err)
	}
	rel := kernel.MemoryRel(botID)
	if rel == "" {
		return "", "", errors.New("该会话没有绑定助手，读不到记忆")
	}
	desk, err := m.desktop.Ensure(ctx, user, kernel.SessionTerminal(stored))
	if err != nil {
		return "", "", fmt.Errorf("打开工作区读记忆: %w", err)
	}
	defer m.desktop.Release(user, desk.Target().Ref)
	data, _, err := desk.Read(ctx, rel)
	if err != nil {
		return "", "", fmt.Errorf("读取助手记忆失败: %w", err)
	}
	path := strings.TrimSpace(stored[kernel.KeyMemory])
	if path == "" {
		path = rel
	}
	return string(data), path, nil
}

// mustRenderMemory 渲染记忆注入正文（与本尊逐轮注入同一份两基座共用的渲染）。
func mustRenderMemory(docs []kernel.MemorySectionDoc) string {
	body, _ := kernel.RenderMemory(docs, nil)
	return body
}

// memoryQueryToolSpec 查记忆工具的声明：只读，按关键词返回归档章节原文。
func memoryQueryToolSpec() llm.ToolSpec {
	return llm.ToolSpec{
		Name:        memoryQueryToolName,
		Description: "在本助手记忆文件里按关键词查找相关章节原文。归档章节平时只给了标题，需要具体内容时用这个工具取回。一次最多查一个关键词。",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"query": map[string]any{"type": "string", "description": "要查的关键词"},
			},
			"required": []any{"query"},
		},
	}
}

// recallMemoryAnswer 执行一次查记忆：按 query 命中的章节原文返回；工具名不对或无命中时明确说明。
func recallMemoryAnswer(memoryBody string, tc stream.ToolCall) string {
	if tc.Name != memoryQueryToolName {
		return "只能查询助手记忆，请改用关键词查询。"
	}
	query := ""
	if tc.Input != nil {
		if v, ok := tc.Input["query"].(string); ok {
			query = strings.TrimSpace(v)
		}
	}
	if query == "" {
		return "缺少 query，请给出要查的关键词。"
	}
	found := kernel.SearchMemoryDocs(memoryBody, query, 3)
	if found == "" {
		return "记忆里没有找到与「" + query + "」相关的章节。"
	}
	return found
}
