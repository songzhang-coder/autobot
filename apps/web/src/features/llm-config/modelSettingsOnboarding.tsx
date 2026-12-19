/** 模型设置首次上手说明（A：用户第一次配置模型时的三步指引）。 */
export const MODEL_SETTINGS_ONBOARDING_STEPS = [
  '点「添加服务商」，选择预设或手动填入 Base URL、模型名与 API Key。',
  '保存后点「测试连通性」；通过后点「设为默认」，未单独选择模型的会话会使用它。',
  '回到会话发一条消息验证；密钥只保存在网关服务端，不会在页面或接口响应中显示。',
] as const

export function ModelSettingsOnboarding() {
  return (
    <aside className="llm-onboarding" role="note" aria-label="模型配置上手">
      <h3 className="llm-onboarding-title">第一次配置模型？按三步走</h3>
      <ol className="llm-onboarding-steps">
        {MODEL_SETTINGS_ONBOARDING_STEPS.map((step) => (
          <li key={step}>{step}</li>
        ))}
      </ol>
    </aside>
  )
}
