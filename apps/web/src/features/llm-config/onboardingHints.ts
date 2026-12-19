/**
 * 「添加本机」引导里的下一步提示文案。
 *
 * 安装命令执行后探测设备上线，用户最常见的失败是：命令没跑完、机器到网关网络不通、
 * 或者拿旧命令重复执行（一次性令牌已换）。只写「请确认安装命令已执行成功」信息量不够，
 * 这里把排查顺序、重新检测动作和停止检测后的出路都写清楚。
 */
export const PROBE_REPROBE_LABEL = '重新检测'

export function probeTimeoutHint(): string {
  return [
    '已等待 5 分钟仍未检测到设备上线。请按顺序确认：',
    '1) 安装命令已执行完，最后一行没有报错；',
    '2) 该机器能访问命令里的网关地址与端口（防火墙/代理放行）；',
    '3) 同一台机器重复生成会更换一次性令牌，请用最后一条命令；',
    '仍不行时查看安装输出里的 runtime 日志，再点「重新检测」。',
  ].join('')
}

export function probeStoppedHint(): string {
  return '已停止检测。执行完安装命令后点「重新检测」确认设备上线；也可以直接点「我已执行，去新建助手」。'
}

/** 复制安装命令后的反馈：失败时明确给出手动兜底与安全上下文原因，避免点击后毫无反应。 */
export function copyCommandHint(label: string, ok: boolean): string {
  if (ok) return `已复制 ${label} 安装命令`
    return `复制失败：${label} 安装命令未能写入剪贴板，请手动选中命令文本复制（浏览器仅在 HTTPS 或 localhost 下允许自动复制）。`
}

export type ModelStatusStep = { text: string; canRetry: boolean }

/**
 * 首次上手引导第 1 步「配置模型」的状态文案。
 * /api/llm/status 读取失败时不能一直停在「正在读取模型状态…」：网关没起、断网或会话过期
 * 都会落到这里，需要明确说是读取失败并可重试；已经读到过状态时保留已有结论，避免刷新抖动。
 */
export function modelStatusStepText(
  status: { configured: boolean; source: 'db' | 'env' | 'none' } | null,
  readFailed: boolean,
): ModelStatusStep {
  if (status) {
    if (status.configured) {
      return {
        text: `已配置（${status.source === 'db' ? '设置页' : '环境变量'}），可跳过`,
        canRetry: false,
      }
    }
    return { text: '尚未配置默认模型', canRetry: false }
  }
  if (readFailed) {
    return { text: '无法读取模型状态：请确认网关进程在运行、网络可达，再点「重试」', canRetry: true }
  }
  return { text: '正在读取模型状态…', canRetry: false }
}
