import { runnerFailureText } from './runnerFailureText'

/** 将 runner 内部错误首行转换为用户可理解的业务文案。 */
function humanizeSessionErrorHeadline(line: string): string {
  const raw = line.trim()
  if (!raw) return 'unknown'
  if (raw === 'EOF') return '会话连接已断开（EOF）'
  if (raw === 'runner exited') return '会话 runner 已退出'
  if (/^max_turns$/i.test(raw)) return '已达最大工具轮次，未给出最终结论'
  // 服务端 turn.terminal 的原因码：resultText 缺失时也要给可读文案，不能把原因码直接抛给用户。
  if (/^model_error$/i.test(raw)) return '模型调用失败，请检查模型服务商配置与网络连通性后重试'
  if (/^empty_output$/i.test(raw)) return '模型没有返回内容，请重试或换一个模型'
  if (/^prompt_too_long$/i.test(raw)) return '上下文过长，请压缩会话或缩短输入后再试'
  if (/^rate_limited$/i.test(raw)) return '模型请求过于频繁，请稍后再试'
  if (/model hit max_tokens/i.test(raw) || /^max_tokens$/i.test(raw)) {
    return '模型输出达到长度上限'
  }
  if (/prompt 超时|prompt 已取消/i.test(raw)) return raw
  if (/signal:\s*killed/i.test(raw)) return raw.startsWith('session runner') ? raw : '会话 runner 被强制终止（signal: killed）'
  if (/main repo not ready/i.test(raw)) {
    return '仓库尚未就绪；请在工作区用 git clone 检出后重试'
  }
  // 中断原因码由上层拼「任务已中断：」前缀，保持原样，不再包一层失败文案。
  if (/^(interrupted|aborted_streaming|aborted_tools)$/i.test(raw)) return raw
  if (raw.startsWith('session runner 已异常退出') || raw.startsWith('会话 runner 异常退出') || raw.startsWith('session runner 连接意外断开')) return raw
  if (/file already closed/i.test(raw)) return `会话 runner 异常退出（连接已关闭: ${raw}）`
  if (/^exit status \d+$/i.test(raw)) return `会话 runner 异常退出（${raw}）`
  if (/等待设备响应超时/i.test(raw) || /确保 Cursor CLI 失败/i.test(raw) || /准备 Cursor CLI/i.test(raw)) {
    if (/过旧|不支持自动/i.test(raw)) {
      return '当前工作环境客户端过旧或不支持自动准备 Cursor CLI。请更新客户端后重试'
    }
    if (/时限内|网络不通|安装卡住/i.test(raw)) {
      return '工作环境未完成 Cursor CLI 准备。请检查该环境网络，并更新客户端'
    }
    return '准备 Cursor CLI 失败。请更新工作环境客户端后重试'
  }
  // 未识别的英文运行期错误（超时/连接/限流/5xx…）交给 runnerFailureText 给中文原因 + 下一步。
  return runnerFailureText(raw)
}

/** 转换完整错误消息；firstLineOnly 时只保留首行（状态行用）。 */
export function humanizeSessionError(message: string, firstLineOnly = false): string {
  const raw = message.trim()
  if (!raw) return ''
  const lines = raw.split('\n')
  lines[0] = humanizeSessionErrorHeadline(lines[0])
  return firstLineOnly ? lines[0] : lines.join('\n')
}
