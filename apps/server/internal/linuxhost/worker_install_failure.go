package linuxhost

// WorkerInstallFailureText 返回「一键加入机群」安装脚本端点失败时的中文原因与下一步。
// kind 取值：token_missing / token_expired / token_invalid / unavailable；其它值走兜底。
func WorkerInstallFailureText(kind string) string {
	switch kind {
	case "token_missing":
		return "缺少加入令牌：请回到「工作环境」页点「添加本机」，重新复制完整安装命令（含 token 参数）后再执行。"
	case "token_expired":
		return "加入令牌已过期：请在「工作环境」页点「添加本机」重新生成安装命令后再执行。"
	case "token_invalid":
		return "加入令牌无效：请确认复制的是最新一条完整安装命令，或在「工作环境」页重新生成后再执行。"
	case "unavailable":
		return "机群服务尚未就绪：请确认网关已启动且节点表可用（必要时重启网关），然后重新生成安装命令。"
	default:
		return "生成安装脚本失败：请稍后重试；若持续失败请查看网关日志（logs/gateway.log）中安装脚本相关报错。"
	}
}
