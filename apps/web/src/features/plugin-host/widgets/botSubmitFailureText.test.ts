import { describe, expect, it } from 'bun:test'
import { botSubmitFailureText } from './botSubmitFailureText'

describe('botSubmitFailureText（P86）', () => {
  it('登录过期给出重新登录的下一步', () => {
    const text = botSubmitFailureText('edit', new Error('HTTP 401 unauthorized'))
    expect(text).toContain('保存助手设置失败')
    expect(text).toContain('重新登录')
    expect(botSubmitFailureText('create', new Error('登录状态已失效'))).toContain('重新登录')
  })

  it('无权限说明找管理员确认角色', () => {
    const text = botSubmitFailureText('create', new Error('HTTP 403 forbidden'))
    expect(text).toContain('创建助手失败')
    expect(text).toContain('权限')
    expect(text).toContain('管理员')
  })

  it('目标不存在提示刷新列表重新选择', () => {
    const text = botSubmitFailureText('edit', new Error('HTTP 404 not found'))
    expect(text).toContain('不存在')
    expect(text).toContain('刷新列表')
  })

  it('同名冲突提示换名称（不被 400 分支抢走）', () => {
    const text = botSubmitFailureText('create', new Error('HTTP 409 conflict: assistant already exists'))
    expect(text).toContain('同名')
    expect(text).toContain('换一个名称')
  })

  it('表单不合法提示检查名称/工作环境/唤醒时段', () => {
    const text = botSubmitFailureText('create', new Error('HTTP 422 unprocessable: name required'))
    expect(text).toContain('不合法')
    expect(text).toContain('工作环境')
    expect(text).toContain('唤醒时段')
  })

  it('限流/超时/断网各自给可执行提示', () => {
    expect(botSubmitFailureText('edit', new Error('HTTP 429 too many requests'))).toContain('稍等')
    expect(botSubmitFailureText('edit', new Error('request timeout'))).toContain('超时')
    expect(botSubmitFailureText('edit', new Error('Failed to fetch'))).toContain('网络')
  })

  it('5xx 与服务端异常给稍后重试', () => {
    expect(botSubmitFailureText('create', new Error('HTTP 503 service unavailable'))).toContain(
      '稍后重试',
    )
  })

  it('未知错误保留原文兜底并给下一步，空错误不输出 undefined', () => {
    const text = botSubmitFailureText('edit', new Error('bot-submit-7'))
    expect(text).toContain('bot-submit-7')
    expect(text).toContain('稍后重试')
    const empty = botSubmitFailureText('create', new Error('   '))
    expect(empty).toContain('未知错误')
    expect(empty).not.toContain('undefined')
  })
})
