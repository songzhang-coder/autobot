// Code generated from packages/plugin-contract schema; DO NOT EDIT.

package plugincontract

var SchemaJSON = []byte("{\"$schema\":\"https://json-schema.org/draft/2020-12/schema\",\"$id\":\"https://autoai.example/schemas/plugin-v3.schema.json\",\"$ref\":\"#/$defs/Manifest\",\"$defs\":{\"StringList\":{\"type\":\"array\",\"items\":{\"type\":\"string\",\"minLength\":1},\"uniqueItems\":true},\"ManifestInterface\":{\"type\":\"object\",\"additionalProperties\":true,\"properties\":{\"displayName\":{\"type\":\"string\"},\"logo\":{\"type\":\"string\"},\"composerIcon\":{\"type\":\"string\"},\"category\":{\"type\":\"string\"},\"shortDescription\":{\"type\":\"string\"},\"defaultPrompt\":{\"$ref\":\"#/$defs/StringList\"}}},\"EnvKey\":{\"type\":\"string\",\"pattern\":\"^[A-Z][A-Z0-9_]*$\"},\"ReservedEnvKey\":{\"type\":\"string\",\"enum\":[\"CWD\",\"WS_WORKSPACE_DEVICE\",\"WS_WORKSPACE_DEVICE_LABEL\",\"WS_PERMISSION_MODE\",\"WS_AGENT_MODE\",\"LLM_PROVIDER\",\"LLM_BASE_URL\",\"LLM_MODEL\",\"LLM_API_KEY\",\"LLM_AUTH_TOKEN\",\"AGENTLOOP_CONTEXT_WINDOW\",\"SESSION_KEEPALIVE\",\"VOICE_PROTOCOL\",\"VOICE_BASE_URL\",\"VOICE_MODEL\",\"VOICE_API_KEY\",\"VOICE_INPUT_CODEC\",\"VOICE_OUTPUT_CODEC\",\"VOICE_VOICE\"]},\"PluginCapabilities\":{\"type\":\"object\",\"additionalProperties\":false,\"properties\":{\"workspace\":{\"type\":\"array\",\"items\":{\"type\":\"string\",\"enum\":[\"read\",\"write\",\"delete\",\"search\"]},\"uniqueItems\":true},\"process\":{\"type\":\"array\",\"items\":{\"type\":\"string\",\"enum\":[\"pty\"]},\"uniqueItems\":true},\"host\":{\"type\":\"array\",\"items\":{\"type\":\"string\",\"enum\":[\"view\",\"plugins\"]},\"uniqueItems\":true},\"session\":{\"type\":\"array\",\"items\":{\"type\":\"string\",\"enum\":[\"model\",\"ingress\",\"voice\",\"voice.bridge\"]},\"uniqueItems\":true}}},\"Argv\":{\"type\":\"array\",\"items\":{\"type\":\"string\",\"minLength\":1},\"minItems\":1},\"ActionCommand\":{\"type\":\"object\",\"additionalProperties\":false,\"minProperties\":1,\"properties\":{\"linux\":{\"$ref\":\"#/$defs/Argv\"},\"windows\":{\"$ref\":\"#/$defs/Argv\"},\"macos\":{\"$ref\":\"#/$defs/Argv\"},\"android\":{\"$ref\":\"#/$defs/Argv\"},\"default\":{\"$ref\":\"#/$defs/Argv\"}}},\"ActionRequest\":{\"type\":\"object\",\"additionalProperties\":false,\"required\":[\"v\",\"action\",\"input\",\"session\",\"terminal\",\"env\"],\"properties\":{\"v\":{\"type\":\"integer\",\"const\":1},\"action\":{\"type\":\"string\",\"minLength\":1},\"input\":{\"type\":\"object\",\"additionalProperties\":true},\"session\":{\"type\":[\"object\",\"null\"],\"additionalProperties\":false,\"required\":[\"id\",\"cwd\",\"workspace\"],\"properties\":{\"id\":{\"type\":\"string\"},\"cwd\":{\"type\":\"string\"},\"workspace\":{\"type\":\"string\"}}},\"terminal\":{\"type\":\"object\",\"additionalProperties\":false,\"required\":[\"id\",\"os\",\"workspace\"],\"properties\":{\"id\":{\"type\":\"string\"},\"os\":{\"type\":\"string\"},\"workspace\":{\"type\":\"string\"}}},\"env\":{\"type\":\"object\",\"additionalProperties\":{\"type\":\"string\"}}}},\"ActionError\":{\"type\":\"object\",\"additionalProperties\":false,\"required\":[\"message\"],\"properties\":{\"code\":{\"type\":\"string\"},\"message\":{\"type\":\"string\",\"minLength\":1}}},\"EnvPatch\":{\"type\":\"object\",\"additionalProperties\":false,\"properties\":{\"session\":{\"type\":\"object\",\"propertyNames\":{\"$ref\":\"#/$defs/EnvKey\"},\"additionalProperties\":{\"type\":\"string\"}},\"user\":{\"type\":\"object\",\"propertyNames\":{\"$ref\":\"#/$defs/EnvKey\"},\"additionalProperties\":true}}},\"ActionEnvelope\":{\"type\":\"object\",\"additionalProperties\":false,\"required\":[\"v\"],\"properties\":{\"v\":{\"type\":\"integer\",\"const\":1},\"result\":{\"type\":\"object\",\"additionalProperties\":true},\"envPatch\":{\"$ref\":\"#/$defs/EnvPatch\"},\"error\":{\"$ref\":\"#/$defs/ActionError\"}}},\"RuntimeAction\":{\"type\":\"object\",\"additionalProperties\":false,\"required\":[\"command\"],\"properties\":{\"command\":{\"$ref\":\"#/$defs/ActionCommand\"},\"timeoutMs\":{\"type\":\"integer\",\"minimum\":1,\"maximum\":3600000},\"description\":{\"type\":\"string\",\"minLength\":1},\"view\":{\"type\":\"string\",\"minLength\":1},\"toolType\":{\"type\":\"string\",\"enum\":[\"file\"]}}},\"PluginRuntime\":{\"type\":\"object\",\"additionalProperties\":false,\"properties\":{\"actions\":{\"type\":\"object\",\"additionalProperties\":{\"$ref\":\"#/$defs/RuntimeAction\"}},\"listen\":{\"type\":\"string\",\"minLength\":1}}},\"QuestionOption\":{\"type\":\"object\",\"additionalProperties\":false,\"required\":[\"label\"],\"properties\":{\"label\":{\"type\":\"string\",\"minLength\":1},\"description\":{\"type\":\"string\"}}},\"QuestionItem\":{\"type\":\"object\",\"additionalProperties\":false,\"required\":[\"question\"],\"properties\":{\"question\":{\"type\":\"string\",\"minLength\":1},\"header\":{\"type\":\"string\"},\"options\":{\"type\":\"array\",\"items\":{\"$ref\":\"#/$defs/QuestionOption\"}},\"multiSelect\":{\"type\":\"boolean\"},\"input\":{\"type\":\"string\",\"enum\":[\"choice\",\"text\",\"password\"]},\"envKey\":{\"type\":\"string\"}}},\"QuestionInput\":{\"type\":\"object\",\"additionalProperties\":false,\"required\":[\"questions\"],\"properties\":{\"title\":{\"type\":\"string\"},\"questions\":{\"type\":\"array\",\"minItems\":1,\"items\":{\"$ref\":\"#/$defs/QuestionItem\"}}}},\"QuestionResult\":{\"type\":\"object\",\"additionalProperties\":false,\"required\":[\"answers\"],\"properties\":{\"answers\":{\"type\":\"object\",\"additionalProperties\":{\"type\":\"string\"}}}},\"AutoAIExtension\":{\"type\":\"object\",\"additionalProperties\":false,\"required\":[\"apiVersion\"],\"properties\":{\"apiVersion\":{\"const\":\"3\",\"type\":\"string\"},\"capabilities\":{\"$ref\":\"#/$defs/PluginCapabilities\"},\"runtime\":{\"$ref\":\"#/$defs/PluginRuntime\"},\"autoUpdate\":{\"type\":\"boolean\"},\"platforms\":{\"type\":\"array\",\"items\":{\"type\":\"string\",\"enum\":[\"linux\",\"windows\",\"macos\",\"android\"]},\"uniqueItems\":true}}},\"Manifest\":{\"type\":\"object\",\"additionalProperties\":false,\"required\":[\"name\",\"version\",\"autoai\"],\"properties\":{\"name\":{\"type\":\"string\",\"pattern\":\"^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$\"},\"version\":{\"type\":\"string\",\"minLength\":1},\"description\":{\"type\":\"string\"},\"displayName\":{\"type\":\"string\"},\"author\":{\"type\":\"object\",\"additionalProperties\":false,\"properties\":{\"name\":{\"type\":\"string\"},\"email\":{\"type\":\"string\"},\"url\":{\"type\":\"string\"}}},\"interface\":{\"$ref\":\"#/$defs/ManifestInterface\"},\"skills\":{\"type\":\"string\"},\"mcpServers\":{\"type\":\"string\"},\"autoai\":{\"$ref\":\"#/$defs/AutoAIExtension\"}}},\"WidgetContent\":{\"type\":\"object\",\"additionalProperties\":false,\"properties\":{\"action\":{\"type\":\"string\"},\"items\":{\"type\":\"string\"},\"entry\":{\"type\":\"string\"},\"value\":{\"type\":\"string\"},\"label\":{\"type\":\"string\"},\"refreshSec\":{\"type\":\"integer\",\"minimum\":0}}},\"ViewContribution\":{\"type\":\"object\",\"additionalProperties\":false,\"required\":[\"id\",\"content\"],\"properties\":{\"id\":{\"type\":\"string\"},\"title\":{\"type\":\"string\"},\"icon\":{\"type\":\"string\"},\"order\":{\"type\":\"integer\"},\"content\":{\"$ref\":\"#/$defs/WidgetContent\"},\"watchEnvKeys\":{\"$ref\":\"#/$defs/StringList\"},\"hidden\":{\"type\":\"boolean\"},\"hostEntry\":{\"type\":\"string\",\"enum\":[\"settings\",\"remote\"]}}},\"SessionFieldContribution\":{\"type\":\"object\",\"additionalProperties\":false,\"required\":[\"id\",\"envKey\",\"action\",\"content\"],\"properties\":{\"id\":{\"type\":\"string\"},\"title\":{\"type\":\"string\"},\"icon\":{\"type\":\"string\"},\"placeholder\":{\"type\":\"string\"},\"order\":{\"type\":\"integer\"},\"envKey\":{\"type\":\"string\",\"minLength\":1},\"action\":{\"type\":\"string\",\"minLength\":1},\"content\":{\"$ref\":\"#/$defs/WidgetContent\"},\"parent\":{\"type\":\"string\"}}},\"CommandContribution\":{\"type\":\"object\",\"additionalProperties\":false,\"required\":[\"id\"],\"properties\":{\"id\":{\"type\":\"string\"},\"description\":{\"type\":\"string\"},\"insertText\":{\"type\":\"string\"}}},\"OverlayContribution\":{\"type\":\"object\",\"additionalProperties\":false,\"required\":[\"id\",\"slot\",\"content\"],\"properties\":{\"id\":{\"type\":\"string\"},\"title\":{\"type\":\"string\"},\"slot\":{\"type\":\"string\",\"enum\":[\"form\"]},\"order\":{\"type\":\"integer\"},\"content\":{\"$ref\":\"#/$defs/WidgetContent\"},\"view\":{\"type\":\"string\"}}},\"Subscription\":{\"type\":\"object\",\"additionalProperties\":false,\"required\":[\"event\",\"action\"],\"properties\":{\"event\":{\"type\":\"string\",\"pattern\":\"^[a-z][a-z0-9]*([._-][a-z0-9]+)*$\"},\"action\":{\"type\":\"string\",\"minLength\":1},\"when\":{\"type\":\"object\",\"additionalProperties\":{\"$ref\":\"#/$defs/StringList\"}},\"title\":{\"type\":\"string\"},\"order\":{\"type\":\"integer\"}}},\"EnvContribution\":{\"type\":\"object\",\"additionalProperties\":false,\"required\":[\"schema\"],\"properties\":{\"schema\":{\"type\":\"string\",\"minLength\":1}}},\"SettingsForm\":{\"type\":\"object\",\"additionalProperties\":false,\"required\":[\"keys\",\"action\"],\"properties\":{\"keys\":{\"type\":\"array\",\"items\":{\"$ref\":\"#/$defs/EnvKey\"},\"minItems\":1,\"uniqueItems\":true},\"action\":{\"type\":\"string\",\"minLength\":1}}},\"ChannelSlotsContribution\":{\"type\":\"object\",\"additionalProperties\":false,\"required\":[\"action\"],\"properties\":{\"action\":{\"type\":\"string\",\"minLength\":1,\"description\":\"列出当前 channel 插槽；返回 { slots: [{ id, title, status? }] }\"},\"view\":{\"type\":\"string\",\"minLength\":1,\"description\":\"本插件提供的设置页 views[].id；插槽只负责弹出该页\"}}},\"WakeSlotsContribution\":{\"type\":\"object\",\"additionalProperties\":false,\"required\":[\"action\"],\"properties\":{\"action\":{\"type\":\"string\",\"minLength\":1,\"description\":\"列出当前唤醒插槽；返回 { slots: [{ id, title, status? }] }\"},\"view\":{\"type\":\"string\",\"minLength\":1,\"description\":\"本插件提供的设置页 views[].id；插槽只负责弹出该页\"}}},\"LlmSlotsContribution\":{\"type\":\"object\",\"additionalProperties\":false,\"required\":[\"action\"],\"properties\":{\"action\":{\"type\":\"string\",\"minLength\":1,\"description\":\"列出当前模型插槽；返回 { slots: [{ id, title, status? }] }\"},\"view\":{\"type\":\"string\",\"minLength\":1,\"description\":\"本插件提供的设置页 views[].id；插槽只负责弹出该页\"}}},\"WorkspaceSlotsContribution\":{\"type\":\"object\",\"additionalProperties\":false,\"required\":[\"action\"],\"properties\":{\"action\":{\"type\":\"string\",\"minLength\":1,\"description\":\"列出当前工作环境插槽；返回 { slots: [{ id, title, status? }] }\"},\"view\":{\"type\":\"string\",\"minLength\":1,\"description\":\"本插件提供的设置页 views[].id；插槽只负责弹出该页\"}}},\"UI\":{\"type\":\"object\",\"additionalProperties\":false,\"required\":[\"apiVersion\"],\"properties\":{\"apiVersion\":{\"const\":\"3\",\"type\":\"string\"},\"settings\":{\"$ref\":\"#/$defs/SettingsForm\"},\"commands\":{\"type\":\"array\",\"items\":{\"$ref\":\"#/$defs/CommandContribution\"}},\"env\":{\"$ref\":\"#/$defs/EnvContribution\"},\"sessionFields\":{\"type\":\"array\",\"items\":{\"$ref\":\"#/$defs/SessionFieldContribution\"}},\"views\":{\"type\":\"array\",\"items\":{\"$ref\":\"#/$defs/ViewContribution\"}},\"overlays\":{\"type\":\"array\",\"items\":{\"$ref\":\"#/$defs/OverlayContribution\"}},\"channelSlots\":{\"$ref\":\"#/$defs/ChannelSlotsContribution\"},\"wakeSlots\":{\"$ref\":\"#/$defs/WakeSlotsContribution\"},\"llmSlots\":{\"$ref\":\"#/$defs/LlmSlotsContribution\"},\"workspaceSlots\":{\"$ref\":\"#/$defs/WorkspaceSlotsContribution\"},\"on\":{\"type\":\"array\",\"items\":{\"$ref\":\"#/$defs/Subscription\"}}}}}}")

type StringList []string

type ManifestInterface struct {
	DisplayName      string     `json:"displayName,omitempty"`
	Logo             string     `json:"logo,omitempty"`
	ComposerIcon     string     `json:"composerIcon,omitempty"`
	Category         string     `json:"category,omitempty"`
	ShortDescription string     `json:"shortDescription,omitempty"`
	DefaultPrompt    StringList `json:"defaultPrompt,omitempty"`
}

type EnvKey string

type ReservedEnvKey string

type PluginCapabilities struct {
	Workspace []string `json:"workspace,omitempty"`
	Process   []string `json:"process,omitempty"`
	Host      []string `json:"host,omitempty"`
	Session   []string `json:"session,omitempty"`
}

type Argv []string

type ActionCommand struct {
	Linux   Argv `json:"linux,omitempty"`
	Windows Argv `json:"windows,omitempty"`
	Macos   Argv `json:"macos,omitempty"`
	Android Argv `json:"android,omitempty"`
	Default Argv `json:"default,omitempty"`
}

type ActionSession struct {
	ID        string `json:"id"`
	Cwd       string `json:"cwd"`
	Workspace string `json:"workspace"`
}

type ActionTerminal struct {
	ID        string `json:"id"`
	Os        string `json:"os"`
	Workspace string `json:"workspace"`
}

type ActionRequest struct {
	V        int               `json:"v"`
	Action   string            `json:"action"`
	Input    map[string]any    `json:"input"`
	Session  *ActionSession    `json:"session"`
	Terminal ActionTerminal    `json:"terminal"`
	Env      map[string]string `json:"env"`
}

type ActionError struct {
	Code    string `json:"code,omitempty"`
	Message string `json:"message"`
}

type EnvPatch struct {
	Session map[string]string `json:"session,omitempty"`
	User    map[string]any    `json:"user,omitempty"`
}

type ActionEnvelope struct {
	V        int            `json:"v"`
	Result   map[string]any `json:"result,omitempty"`
	EnvPatch EnvPatch       `json:"envPatch,omitempty"`
	Error    ActionError    `json:"error,omitempty"`
}

type RuntimeAction struct {
	Command     ActionCommand `json:"command"`
	TimeoutMs   int           `json:"timeoutMs,omitempty"`
	Description string        `json:"description,omitempty"`
	View        string        `json:"view,omitempty"`
	// ToolType 通道可过滤的工具类型；file 表示按文件交付。
	ToolType string `json:"toolType,omitempty"`
}

type PluginRuntime struct {
	Actions map[string]RuntimeAction `json:"actions,omitempty"`
	Listen  string                   `json:"listen,omitempty"`
}

type QuestionOption struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

type QuestionItem struct {
	Question    string           `json:"question"`
	Header      string           `json:"header,omitempty"`
	Options     []QuestionOption `json:"options,omitempty"`
	MultiSelect bool             `json:"multiSelect,omitempty"`
	Input       string           `json:"input,omitempty"`
	EnvKey      string           `json:"envKey,omitempty"`
}

type QuestionInput struct {
	Title     string         `json:"title,omitempty"`
	Questions []QuestionItem `json:"questions"`
}

type QuestionResult struct {
	Answers map[string]string `json:"answers"`
}

type AutoAIExtension struct {
	APIVersion   string             `json:"apiVersion"`
	Capabilities PluginCapabilities `json:"capabilities,omitempty"`
	Runtime      PluginRuntime      `json:"runtime,omitempty"`
	AutoUpdate   bool               `json:"autoUpdate,omitempty"`
	Platforms    []string           `json:"platforms,omitempty"`
}

type Manifest struct {
	Name        string `json:"name"`
	Version     string `json:"version"`
	Description string `json:"description,omitempty"`
	DisplayName string `json:"displayName,omitempty"`
	Author      struct {
		Name  string `json:"name,omitempty"`
		Email string `json:"email,omitempty"`
		Url   string `json:"url,omitempty"`
	} `json:"author,omitempty"`
	Interface  ManifestInterface `json:"interface,omitempty"`
	Skills     string            `json:"skills,omitempty"`
	MCPServers string            `json:"mcpServers,omitempty"`
	AutoAI     AutoAIExtension   `json:"autoai"`
}

type WidgetContent struct {
	Action     string `json:"action,omitempty"`
	Items      string `json:"items,omitempty"`
	Entry      string `json:"entry,omitempty"`
	Value      string `json:"value,omitempty"`
	Label      string `json:"label,omitempty"`
	RefreshSec int    `json:"refreshSec,omitempty"`
}

type ViewContribution struct {
	ID           string        `json:"id"`
	Title        string        `json:"title,omitempty"`
	Icon         string        `json:"icon,omitempty"`
	Order        int           `json:"order,omitempty"`
	Content      WidgetContent `json:"content"`
	WatchEnvKeys StringList    `json:"watchEnvKeys,omitempty"`
	Hidden       bool          `json:"hidden,omitempty"`
	HostEntry    string        `json:"hostEntry,omitempty"`
}

type SessionFieldContribution struct {
	ID          string        `json:"id"`
	Title       string        `json:"title,omitempty"`
	Icon        string        `json:"icon,omitempty"`
	Placeholder string        `json:"placeholder,omitempty"`
	Order       int           `json:"order,omitempty"`
	EnvKey      string        `json:"envKey"`
	Action      string        `json:"action"`
	Content     WidgetContent `json:"content"`
	Parent      string        `json:"parent,omitempty"`
}

type CommandContribution struct {
	ID          string `json:"id"`
	Description string `json:"description,omitempty"`
	InsertText  string `json:"insertText,omitempty"`
}

type OverlayContribution struct {
	ID      string        `json:"id"`
	Title   string        `json:"title,omitempty"`
	Slot    string        `json:"slot"`
	Order   int           `json:"order,omitempty"`
	Content WidgetContent `json:"content"`
	View    string        `json:"view,omitempty"`
}

type Subscription struct {
	Event  string                `json:"event"`
	Action string                `json:"action"`
	When   map[string]StringList `json:"when,omitempty"`
	Title  string                `json:"title,omitempty"`
	Order  int                   `json:"order,omitempty"`
}

type EnvContribution struct {
	Schema string `json:"schema"`
}

type SettingsForm struct {
	Keys   []EnvKey `json:"keys"`
	Action string   `json:"action"`
}

// ChannelSlotsContribution 插件登记 channel 插槽；动作返回 { slots: [{ id, title, status? }] }。
type ChannelSlotsContribution struct {
	Action string `json:"action"`
	View   string `json:"view,omitempty"`
}

// WakeSlotsContribution 插件登记唤醒插槽；动作返回 { slots: [{ id, title, status? }] }。
type WakeSlotsContribution struct {
	Action string `json:"action"`
	View   string `json:"view,omitempty"`
}

// LlmSlotsContribution 插件登记模型插槽；动作返回 { slots: [{ id, title, status? }] }。
type LlmSlotsContribution struct {
	Action string `json:"action"`
	View   string `json:"view,omitempty"`
}

// WorkspaceSlotsContribution 插件登记工作环境插槽；动作返回 { slots: [{ id, title, status? }] }。
type WorkspaceSlotsContribution struct {
	Action string `json:"action"`
	View   string `json:"view,omitempty"`
}

type UI struct {
	APIVersion     string                     `json:"apiVersion"`
	Settings       SettingsForm               `json:"settings,omitempty"`
	Commands       []CommandContribution      `json:"commands,omitempty"`
	Env            EnvContribution            `json:"env,omitempty"`
	SessionFields  []SessionFieldContribution `json:"sessionFields,omitempty"`
	Views          []ViewContribution         `json:"views,omitempty"`
	Overlays       []OverlayContribution      `json:"overlays,omitempty"`
	ChannelSlots   ChannelSlotsContribution   `json:"channelSlots,omitempty"`
	WakeSlots      WakeSlotsContribution      `json:"wakeSlots,omitempty"`
	LlmSlots       LlmSlotsContribution       `json:"llmSlots,omitempty"`
	WorkspaceSlots WorkspaceSlotsContribution `json:"workspaceSlots,omitempty"`
	On             []Subscription             `json:"on,omitempty"`
}
