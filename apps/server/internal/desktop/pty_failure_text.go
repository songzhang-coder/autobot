package desktop

// PTYFailureText 返回终端（PTY）接口失败时的中文原因与下一步指引。
// 过去 httpx.Error / http.Error 直接回英文（如 "runtime pty is required"、"pty not found"），
// 用户看不出是登录失效、终端已关闭还是服务未就绪，也没有可执行的下一步。
func PTYFailureText(kind string) string {
	switch kind {
	case "method":
		return "请求方法不支持：请刷新页面后重试；若仍失败请确认网关与客户端版本一致。"
	case "unauthorized":
		return "登录状态已失效，无法打开终端：请刷新页面重新登录后再重试。"
	case "no_runtime":
		return "终端服务未就绪（runtime PTY 不可用）：请确认网关与 runtime 服务运行正常后重试。"
	case "not_found":
		return "终端会话不存在或已关闭：请回到工作区重新打开终端。"
	case "ws_no_runtime":
		return "终端服务未就绪（runtime PTY 不可用）：请刷新页面，或确认网关与 runtime 服务运行正常后重试。"
	case "ws_unauthorized":
		return "登录状态已失效，无法连接终端：请刷新页面重新登录后再试。"
	case "ws_not_found":
		return "终端会话不存在或已关闭：请回到工作区重新打开终端。"
	}
	return "终端服务暂时不可用：请稍后重试；若持续失败请刷新页面并查看网关日志。"
}
