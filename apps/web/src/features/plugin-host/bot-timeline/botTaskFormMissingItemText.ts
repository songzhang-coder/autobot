/**
 * 待决策表单缺少事项 id 时的中文指引（P82-A1）。
 *
 * 过去 `HostBotImForm.finish` 只写「缺少待决策事项 id，无法提交」：用户不知道
 * 是自己没答、卡片数据坏了，还是该重新打开。这里补上原因与可执行的下一步。
 */
export function botTaskFormMissingItemText(): string {
  return '待决策事项缺少 id，无法提交；请先关闭这个表单，从消息里的「待决策」卡片重新打开后再提交。若反复出现，刷新页面后重试。'
}
