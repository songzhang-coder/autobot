import { describe, expect, test } from 'bun:test'
import { taskApiFailureText } from './taskFailureText'

describe('task failure text', () => {
  test('maps auth and permission failures to actionable Chinese', () => {
    expect(taskApiFailureText('load', 401)).toContain('登录已失效')
    expect(taskApiFailureText('load', 403)).toContain('无权限')
    expect(taskApiFailureText('pause', 404)).toContain('找不到该助手')
    expect(taskApiFailureText('rerun', 409)).toContain('未分配给该节点')
  })

  test('maps offline, timeout and gateway errors', () => {
    expect(taskApiFailureText('load', 503)).toContain('节点当前离线')
    expect(taskApiFailureText('refresh', 504)).toContain('响应超时')
    expect(taskApiFailureText('resume', 500)).toContain('网关服务异常')
  })

  test('falls back to server detail and then action-specific default', () => {
    expect(taskApiFailureText('create', 400, 'limit 必须是 1–200 的整数')).toContain(
      'limit 必须是 1–200 的整数',
    )
    expect(taskApiFailureText('load', 0)).toContain('加载任务历史失败')
    expect(taskApiFailureText('pause', 0)).toContain('暂停唤醒失败')
    expect(taskApiFailureText('resume', 0)).toContain('恢复唤醒失败')
    expect(taskApiFailureText('rerun', 0)).toContain('重跑失败')
  })
})
