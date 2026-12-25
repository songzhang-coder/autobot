// Code generated from packages/plugin-contract schema; DO NOT EDIT.

export type StringList = Array<string>

export interface ManifestInterface {
  displayName?: string
  logo?: string
  composerIcon?: string
  category?: string
  shortDescription?: string
  defaultPrompt?: StringList
}

export type EnvKey = string

export type ReservedEnvKey = "CWD" | "WS_WORKSPACE_DEVICE" | "WS_WORKSPACE_DEVICE_LABEL" | "WS_PERMISSION_MODE" | "WS_AGENT_MODE" | "LLM_PROVIDER" | "LLM_BASE_URL" | "LLM_MODEL" | "LLM_API_KEY" | "LLM_AUTH_TOKEN" | "AGENTLOOP_CONTEXT_WINDOW" | "SESSION_KEEPALIVE" | "VOICE_PROTOCOL" | "VOICE_BASE_URL" | "VOICE_MODEL" | "VOICE_API_KEY" | "VOICE_INPUT_CODEC" | "VOICE_OUTPUT_CODEC" | "VOICE_VOICE"

export interface PluginCapabilities {
  workspace?: Array<"read" | "write" | "delete" | "search">
  process?: Array<"pty">
  host?: Array<"view" | "plugins">
  session?: Array<"model" | "ingress" | "voice" | "voice.bridge">
}

export type Argv = Array<string>

export interface ActionCommand {
  linux?: Argv
  windows?: Argv
  macos?: Argv
  android?: Argv
  default?: Argv
}

export interface ActionSession {
  id: string
  cwd: string
  workspace: string
}

export interface ActionTerminal {
  id: string
  os: string
  workspace: string
}

export interface ActionRequest {
  v: 1
  action: string
  input: Record<string, unknown>
  session: ActionSession | null
  terminal: ActionTerminal
  env: Record<string, string>
}

export interface ActionError {
  code?: string
  message: string
}

export interface EnvPatch {
  session?: Record<string, string>
  user?: Record<string, unknown>
}

export interface ActionEnvelope {
  v: 1
  result?: Record<string, unknown>
  envPatch?: EnvPatch
  error?: ActionError
}

export interface RuntimeAction {
  command: ActionCommand
  timeoutMs?: number
  description?: string
  view?: string
  /** 通道可过滤的工具类型；`file` 按文件交付。 */
  toolType?: "file"
}

export interface PluginRuntime {
  actions?: Record<string, RuntimeAction>
  listen?: string
}

export interface QuestionOption {
  label: string
  description?: string
}

export interface QuestionItem {
  question: string
  header?: string
  options?: Array<QuestionOption>
  multiSelect?: boolean
  input?: "choice" | "text" | "password"
  envKey?: string
}

export interface QuestionInput {
  title?: string
  questions: Array<QuestionItem>
}

export interface QuestionResult {
  answers: Record<string, string>
}

export interface AutoAIExtension {
  apiVersion: "3"
  capabilities?: PluginCapabilities
  runtime?: PluginRuntime
  autoUpdate?: boolean
  platforms?: Array<"linux" | "windows" | "macos" | "android">
}

export interface Manifest {
  name: string
  version: string
  description?: string
  displayName?: string
  author?: {
    name?: string
    email?: string
    url?: string
  }
  interface?: ManifestInterface
  skills?: string
  mcpServers?: string
  autoai: AutoAIExtension
}

export interface WidgetContent {
  action?: string
  items?: string
  entry?: string
  value?: string
  label?: string
  refreshSec?: number
}

export interface ViewContribution {
  id: string
  title?: string
  icon?: string
  order?: number
  content: WidgetContent
  watchEnvKeys?: StringList
  hidden?: boolean
  hostEntry?: "settings" | "remote"
}

export interface SessionFieldContribution {
  id: string
  title?: string
  icon?: string
  placeholder?: string
  order?: number
  envKey: string
  action: string
  content: WidgetContent
  parent?: string
}

export interface CommandContribution {
  id: string
  description?: string
  insertText?: string
}

export interface OverlayContribution {
  id: string
  title?: string
  /** 输入框上方唯一槽位。 */
  slot: "form"
  order?: number
  content: WidgetContent
  view?: string
}

export interface Subscription {
  event: string
  action: string
  when?: Record<string, StringList>
  title?: string
  order?: number
}

export interface EnvContribution {
  schema: string
}

export interface SettingsForm {
  keys: Array<EnvKey>
  action: string
}

/** 插件登记 channel 插槽：动作返回 { slots: [{ id, title, status? }] }。 */
export interface ChannelSlotsContribution {
  action: string
  /** 本插件提供的设置页 views[].id；插槽只负责弹出该页。 */
  view?: string
}

/** 插件登记唤醒插槽：动作返回 { slots: [{ id, title, status? }] }。 */
export interface WakeSlotsContribution {
  action: string
  /** 本插件提供的设置页 views[].id；插槽只负责弹出该页。 */
  view?: string
}

/** 插件登记模型插槽：动作返回 { slots: [{ id, title, status? }] }。 */
export interface LlmSlotsContribution {
  action: string
  /** 本插件提供的设置页 views[].id；插槽只负责弹出该页。 */
  view?: string
}

/** 插件登记工作环境插槽：动作返回 { slots: [{ id, title, status? }] }。 */
export interface WorkspaceSlotsContribution {
  action: string
  /** 本插件提供的设置页 views[].id；插槽只负责弹出该页。 */
  view?: string
}

export interface UI {
  apiVersion: "3"
  settings?: SettingsForm
  commands?: Array<CommandContribution>
  env?: EnvContribution
  sessionFields?: Array<SessionFieldContribution>
  views?: Array<ViewContribution>
  overlays?: Array<OverlayContribution>
  channelSlots?: ChannelSlotsContribution
  wakeSlots?: WakeSlotsContribution
  llmSlots?: LlmSlotsContribution
  workspaceSlots?: WorkspaceSlotsContribution
  on?: Array<Subscription>
}
