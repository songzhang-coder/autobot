package voice

func turnDetection(cfg Config) map[string]any {
	td := map[string]any{"type": "server_vad"}
	if cfg.HoldResponse {
		td["create_response"] = false
	}
	return td
}

func sessionTools(cfg Config) []map[string]any {
	return realtimeToolsPayload(cfg)
}

// realtimeToolsPayload 选择上游 tools：显式配置优先，否则回落到 ask_bot 工具。
func realtimeToolsPayload(cfg Config) []map[string]any {
	if len(cfg.Tools) > 0 {
		return cfg.Tools
	}
	return []map[string]any{askBotToolSchema()}
}

func askBotToolSchema() map[string]any {
	return map[string]any{
		"type":        "function",
		"name":        AskBotToolName,
		"description": "需要查文件、跑命令、改系统或超出快聊记忆时，把诉求交给 Host Bot。返回文字结论后继续口语回答。",
		"parameters": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"request": map[string]any{
					"type":        "string",
					"description": "交给 Bot 的具体请求（一句完整口语诉求）",
				},
			},
			"required": []string{"request"},
		},
	}
}
