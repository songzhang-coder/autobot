/**
 * 插件写入会话环境但当前不在聊天会话时的中文指引（P82-A2）。
 *
 * 过去 `HostPluginPane` 只弹「当前不在聊天会话，无法写入会话环境」：用户不知道
 * 该去哪里切会话，也不知道切完要不要重来。这里写明原因与下一步。
 */
export function pluginSessionEnvUnavailableText(): string {
  return '当前不在聊天会话，无法写入会话环境；请先在左侧选择一个聊天会话，再回到插件页重试。'
}
