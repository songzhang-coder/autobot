/**
 * 平台与插件约定的事件：事件名 → 参数与请求结果。
 * 内核只做订阅匹配与投递，不读这张表；这里给发送方与订阅方提供类型。
 * 平台源码里出现的事件名都登记在这张表；插件之间自用的事件写在各自技能里。
 */
export interface KnownEvents {
  /** 每轮开始前平台依次执行订阅者，写入的会话环境在本轮生效；任一订阅者失败则本轮不开始。 */
  'turn.started': { payload: Record<string, never>; result: Record<string, unknown> }
  /** 本轮结束后平台依次执行订阅者；助手本尊随后写默认下次醒来。 */
  'turn.ended': { payload: { channel?: string; source?: string }; result: Record<string, unknown> }
  /** 新建会话记录并写入 SESSION_* 标签之后投递，供插件补会话环境。 */
  'session.created': { payload: { sessionId: string }; result: Record<string, unknown> }
    /** 浏览器用户发了一条 prompt，在入队前投递。 */
  'session.user_message': { payload: { text: string }; result: Record<string, unknown> }
  /** 一条用户可见消息已真正发出（网页、手机、IM 已落库推送），异步投递给本会话订阅者。 */
  'reply.sent': {
    payload: { sessionId: string; kind: string; text?: string; title?: string }
    result: Record<string, unknown>
  }
  /** 唤醒出站真正发出前同步投递（请求模式）：订阅者返回的 text 成为发出正文，没有订阅者时原文发出。 */
  'wake.reply.before': {
    payload: { sessionId: string; kind?: string; text: string; title?: string }
    result: { text: string }
  }
  /** 助手本尊覆盖自己的下次醒来块并定闹钟：seconds 为间隔秒数，until 为 RFC3339，text 为 assistant 块；不改插件块。 */
  'session.sleep': { payload: { seconds?: number; until?: string; text?: string }; result: Record<string, unknown> }
  /**
   * 助手本尊登记站立 cron 唤醒（跨轮保留）：expr 为 5 段 cron；tz 缺省 Asia/Shanghai；text 为触发焦点；id 缺省 default。
   * 空 expr 删除该 id；clear:true 清空全部。不收工。
   */
  'session.cron': {
    payload: { id?: string; expr?: string; tz?: string; text?: string; clear?: boolean }
    result: Record<string, unknown>
  }
  /** 助手本尊写回岗位职责，正文即新的 PROMPT_SESSION_RULES。 */
  'session.duty': { payload: { text?: string }; result: Record<string, unknown> }
  /** 打开文件：file 相对会话 CWD，line 从 1 起。 */
  'file.open': { payload: { file: string; line?: number }; result: Record<string, unknown> }
  /** 打开目录：dir 相对工作区根。 */
  'folder.open': { payload: { dir: string }; result: Record<string, unknown> }
  /** 打开 http(s) 链接；没有订阅者时宿主用系统浏览器打开。 */
  'url.open': { payload: { url: string }; result: Record<string, unknown> }
  /** 打开插件页签：plugin 为插件名，view 为 views[].id。 */
  'view.open': { payload: { plugin: string; view?: string }; result: Record<string, unknown> }
  /**
   * 向用户提问：订阅者弹出表单，等用户作答（最长 60 秒）后返回。
   * 作答返回 answers 与 message；跳过返回 skipped；60 秒内未作答返回 unanswered，本轮结束，之后的回答作为下一条用户消息续接会话。
   */
  question: {
    payload: {
      title?: string
      questions: Array<{
        question: string
        header?: string
        options?: Array<{ label: string; description?: string }>
        multiSelect?: boolean
        input?: 'choice' | 'text' | 'password'
        envKey?: string
      }>
    }
    result: {
      answers?: Record<string, string>
      secrets?: Record<string, string>
      skipped?: true
      unanswered?: true
      superseded?: true
      message: string
    }
  }
  /** 通知模式下订阅者执行失败时推给会话页面：data 为 {event, plugin, action, error}。 */
  'event.failed': {
    payload: { event: string; plugin: string; action: string; error: string }
    result: Record<string, never>
  }
}

export type KnownEvent = keyof KnownEvents

/** notify 投给全部订阅者、不等结果；request 交给一个订阅者并返回其结果。 */
export type EventMode = 'notify' | 'request'
