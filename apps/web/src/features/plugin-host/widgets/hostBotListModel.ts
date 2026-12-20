/** 助手左栏显示模型（P52-B 从 HostBotList 抽出）：登录且加载态结束后才显示。 */
export function shouldShowBotList(
  loggedIn: boolean,
  user: string,
  loading: boolean,
  botCount: number,
): boolean {
  return !!loggedIn && !!String(user || '').trim() && !(loading && botCount === 0)
}
