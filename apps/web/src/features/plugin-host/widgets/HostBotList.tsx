/**
 * 助手左栏容器（P104-2 拆分）：实现见 `useHostBotList.tsx`，纯状态模型见 `hostBotListState.ts`。
 * 本文件只做 re-export，导出符号与签名保持不变。
 */
export { HOST_BOT_DRAWER_ID, useHostBotList } from './useHostBotList'
export type { HostBotEditHandle } from './useHostBotList'
export type { HostBotsChange, HostBotSettingsOpen } from './hostBotListState'
