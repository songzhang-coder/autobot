import { describe, expect, test } from 'bun:test'
import { memoryFailureText, memoryHttpFailureText } from './memoryFailureText'

describe('memoryFailureText', () => {
  test('maps HTTP statuses to Chinese reason + next step for each action', () => {
    expect(memoryHttpFailureText('create', 401, '')).toContain('登录状态已失效')
    expect(memoryHttpFailureText('load', 403, '')).toContain('没有权限')
    expect(memoryHttpFailureText('update', 404, '')).toContain('记忆不存在')
    expect(memoryHttpFailureText('forget', 404, '')).toContain('刷新列表')
    const conflict = memoryHttpFailureText('load', 409, '该助手未分配给该节点')
    expect(conflict).toContain('未分配')
    expect(conflict).toContain('节点')
    expect(memoryHttpFailureText('load', 503, '节点离线')).toContain('离线')
    expect(memoryHttpFailureText('create', 504, '')).toContain('超时')
    expect(memoryHttpFailureText('search', 500, '')).toContain('服务暂时不可用')
    expect(memoryHttpFailureText('search', 400, '记忆层非法')).toContain('记忆层非法')
  })

  test('keeps raw detail and action prefix for unexpected errors', () => {
    const create = memoryFailureText('create', new Error('boom detail'))
    expect(create).toContain('新建记忆失败')
    expect(create).toContain('boom detail')
    expect(create).toContain('重试')
    expect(memoryFailureText('update', new TypeError('Failed to fetch'))).toContain('无法连接')
    expect(memoryFailureText('forget', '')).toContain('未知错误')
    expect(memoryFailureText('load', new Error('request timeout'))).toContain('超时')
  })
})
