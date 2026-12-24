/**
 * 助手设置里「主 bot 模型」「长任务模型」列表为空时显示的说明。
 *
 * 模型服务商列表来自 llm 插件（LLM Switch）。没有插件商店、未安装 llm 插件时，
 * 服务端返回「插件未安装: llm」；这时不选模型，会话仍使用网关环境变量 LLM_* 配置的默认模型，
 * 所以不把原始错误直接显示给用户。
 * 还没有任何助手、也没有当前会话时，新建助手弹窗里的这次调用没有会话也没有终端，
 * 服务端返回「无会话的动作调用须指定终端」；同样改为说明默认模型。
 * 其它加载失败仍原样显示。
 */
export function modelOptionsEmptyText(error: string): string {
  const message = String(error || '').trim()
  if (!message) return '还没有配置模型服务商；不选择时使用网关默认模型（部署配置的环境变量 LLM_*）'
  if (/^插件未安装:\s*llm$/.test(message)) {
    return '未安装 llm 插件（LLM Switch）；不选择时使用网关默认模型（部署配置的环境变量 LLM_*）'
  }
  if (message === '无会话的动作调用须指定终端') {
    return '暂时无法列出模型服务商；不选择时使用网关默认模型（部署配置的环境变量 LLM_*）'
  }
  return message
}
