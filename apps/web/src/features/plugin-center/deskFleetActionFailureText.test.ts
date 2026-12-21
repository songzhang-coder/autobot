import { describe, expect, it } from 'bun:test'
import { deskFleetActionFailureText } from './deskFleetActionFailureText'

// P89-A：云桌机群面板（WorkspaceManager → DeskFleetPanel）「添加节点 / 排水迁移 / 退役 / 拉取镜像」
// 过去失败时只走 userFacingError(err)：401/403/404/503/令牌过期等会把后端英文原文直接弹 toast，
// 用户看不出原因，也不知道下一步该点「刷新」、重新签发安装命令还是找管理员。
describe('deskFleetActionFailureText（P89）', () => {
  it('登录失效时提示刷新页面重新登录后再操作', () => {
    const text = deskFleetActionFailureText('add-node', 'HTTP 401 unauthorized')
    expect(text).toContain('添加节点失败')
    expect(text).toContain('重新登录')
    expect(text).toContain('添加节点')
  })

  it('无权限时提示需要管理员权限并联系管理员', () => {
    const text = deskFleetActionFailureText('retire', 'HTTP 403 forbidden')
    expect(text).toContain('退役节点失败')
    expect(text).toContain('权限')
    expect(text).toContain('管理员')
  })

  it('节点不存在或已退役时提示点「刷新」更新节点列表', () => {
    const unknown = deskFleetActionFailureText('drain', 'unknown node')
    expect(unknown).toContain('排水并迁移失败')
    expect(unknown).toContain('刷新')
    expect(unknown).toContain('节点')

    const retired = deskFleetActionFailureText('pull-image', 'node retired')
    expect(retired).toContain('拉取镜像失败')
    expect(retired).toContain('已退役')
    expect(retired).toContain('刷新')
  })

  it('机群存储不可用时给出中文原因与后续动作', () => {
    const text = deskFleetActionFailureText('add-node', 'node store unavailable')
    expect(text).toContain('添加节点失败')
    expect(text).toContain('云桌机群')
    expect(text).toContain('node store unavailable')
  })

  it('加入令牌失效时提示重新点「添加节点」签发新命令', () => {
    const expired = deskFleetActionFailureText('add-node', 'join token expired')
    expect(expired).toContain('令牌')
    expect(expired).toContain('添加节点')
    expect(expired).toContain('重新')
  })

  it('拉取镜像失败时提示确认节点在线与镜像仓库可达', () => {
    const text = deskFleetActionFailureText('pull-image', 'docker pull autoai/user-desktop:latest: manifest unknown')
    expect(text).toContain('拉取镜像失败')
    expect(text).toContain('镜像')
    expect(text).toContain('镜像仓库')
  })

  it('超时与网络不可达各自给出可执行提示', () => {
    const timeout = deskFleetActionFailureText('drain', 'request timeout after 15s')
    expect(timeout).toContain('超时')
    expect(timeout).toContain('重试')

    const network = deskFleetActionFailureText('add-node', new TypeError('Failed to fetch'))
    expect(network).toContain('无法连接网关')
    expect(network).toContain('重试')
  })

  it('5xx 服务端异常提示稍后重试并查看网关日志', () => {
    const text = deskFleetActionFailureText('retire', 'HTTP 502 bad gateway')
    expect(text).toContain('服务暂时不可用')
    expect(text).toContain('网关日志')
  })

  it('未知错误保留原文兜底并给下一步', () => {
    const text = deskFleetActionFailureText('retire', 'boom')
    expect(text).toContain('退役节点失败：boom')
    expect(text).toContain('重试')
    expect(text).not.toContain('undefined')
  })

  it('空错误不输出 undefined，并提示未知错误与重试', () => {
    const text = deskFleetActionFailureText('add-node', '')
    expect(text).toContain('未知错误')
    expect(text).toContain('重试')
    expect(text).not.toContain('undefined')
    expect(text).not.toContain('（）')
  })
})
