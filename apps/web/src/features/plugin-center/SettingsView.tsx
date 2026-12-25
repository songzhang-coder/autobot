import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { readEnv, type BotScope, type SettingsContribution } from './api'
import { runAction as runPluginAction } from './plugin-sdk'
import { Linkify } from './Linkify'
import { ManagedListEditor } from './ManagedListEditor'
import { SettingItem } from './SettingItem'
import { WorkspaceManager } from './WorkspaceManager'
import { splitSchema, type CollectionField, type ScalarField } from './schemaFields'
import { settingsLoadFailureText } from './pluginFailureText'

/** 一个插件设置分区：由一条设置贡献拆出的普通字段与集合字段。 */
export type Section = {
  id: string
  plugin: string
  namespace: string
  title: string
  description: string
  scalars: ScalarField[]
  collections: CollectionField[]
}

/** 按搜索词过滤后的分区：只保留命中的字段。 */
export type VisibleSection = Section & { total: number }

/** 从卡片「可配置」跳转过来时要定位的插件；seq 递增保证重复点击同一插件也会重新定位。 */
export type SettingsFocus = { plugin: string; seq: number }

type SettingsViewProps = {
  contributions: SettingsContribution[]
  query: string
  focus: SettingsFocus | null
  scope: BotScope
}

/** 设置贡献转分区；没有可渲染字段的贡献不出现在设置页。 */
export function toSections(contributions: SettingsContribution[]): Section[] {
  const out: Section[] = []
  for (const c of contributions) {
    const { scalars, collections } = splitSchema(c.schemaDoc)
    if (!scalars.length && !collections.length) continue
    const doc = c.schemaDoc
    out.push({
      id: `${c.plugin}:${c.namespace}`,
      plugin: c.plugin,
      namespace: c.namespace,
      title: c.title || doc?.title || c.plugin,
      description: String(doc?.['x-scalarDescription'] || doc?.description || '').trim(),
      scalars,
      collections,
    })
  }
  return out
}

/** 文本是否包含搜索词（已小写）。 */
function hit(q: string, ...texts: string[]): boolean {
  return texts.some((t) => t.toLowerCase().includes(q))
}

/** 搜索过滤：分区标题或插件名命中时整区保留，否则只保留标题/说明/键名命中的字段。 */
export function filterSections(sections: Section[], query: string): VisibleSection[] {
  const q = query.trim().toLowerCase()
  const out: VisibleSection[] = []
  for (const s of sections) {
    const whole = !q || hit(q, s.title, s.plugin)
    const scalars = whole ? s.scalars : s.scalars.filter((f) => hit(q, f.title, f.description, f.key))
    const collections = whole ? s.collections : s.collections.filter((f) => hit(q, f.title, f.description, f.key))
    const total = scalars.length + collections.length
    if (total) out.push({ ...s, scalars, collections, total })
  }
  return out
}

/**
 * 插件设置页签（参考 VS Code 设置页）：
 * - 左侧目录列出各插件，点击滚动到对应分区，滚动时高亮当前分区；窄屏隐藏目录；
 * - 右侧按插件分区平铺全部设置项，修改自动保存；
 * - 顶部搜索框按插件名、字段名、说明过滤设置项。
 */
export function SettingsView({ contributions, query, focus, scope }: SettingsViewProps) {
  const sections = useMemo(() => toSections(contributions), [contributions])
  const visible = useMemo(() => filterSections(sections, query), [sections, query])
  const [active, setActive] = useState('')
  const scroller = useRef<HTMLDivElement | null>(null)
  const anchors = useRef(new Map<string, HTMLElement>())

  /** 把内容区滚动到指定分区顶部。 */
  const scrollTo = useCallback((id: string) => {
    const box = scroller.current
    const el = anchors.current.get(id)
    if (!box || !el) return
    box.scrollTo({ top: el.offsetTop, behavior: 'smooth' })
    setActive(id)
  }, [])

  /** 滚动时取顶部已越过的最后一个分区作为当前分区。 */
  const onScroll = useCallback(() => {
    const box = scroller.current
    if (!box) return
    const top = box.scrollTop + 24
    let current = visible[0]?.id || ''
    for (const s of visible) {
      const el = anchors.current.get(s.id)
      if (el && el.offsetTop <= top) current = s.id
    }
    setActive(current)
  }, [visible])

  useEffect(() => {
    onScroll()
  }, [onScroll])

  useEffect(() => {
    if (!focus) return
    const target = visible.find((s) => s.plugin === focus.plugin)
    if (target) scrollTo(target.id)
  }, [focus, visible, scrollTo])

  const count = visible.reduce((n, s) => n + s.total, 0)

  if (!sections.length) {
    return <p className="pc-empty">已安装的插件都没有可配置项</p>
  }

  return (
    <div className="pc-settings">
      <nav className="pc-toc" aria-label="插件目录">
        {visible.map((s) => (
          <button
            key={s.id}
            type="button"
            className={'pc-toc-item' + (active === s.id ? ' is-active' : '')}
            onClick={() => scrollTo(s.id)}
          >
            <span className="pc-toc-label">{s.title}</span>
            {query.trim() ? <span className="pc-toc-count">{s.total}</span> : null}
          </button>
        ))}
      </nav>
      <div className="pc-settings-body" ref={scroller} onScroll={onScroll}>
        {query.trim() ? <p className="pc-settings-count">找到 {count} 个设置</p> : null}
        {!visible.length ? <p className="pc-empty">没有匹配的设置</p> : null}
        {visible.map((s) => (
          <section
            key={s.id}
            className="pc-settings-section"
            ref={(el) => {
              if (el) anchors.current.set(s.id, el)
              else anchors.current.delete(s.id)
            }}
          >
            <h2 className="pc-settings-heading">{s.title}</h2>
            {s.description ? (
              <p className="pc-settings-desc">
                <Linkify text={s.description} />
              </p>
            ) : null}
            <PluginSectionBody section={s} scope={scope} />
          </section>
        ))}
      </div>
    </div>
  )
}

/**
 * 分区字段：声明了 x-load-action 的字段先执行该动作（写出只读展示值），再读取该插件的设置对象作为普通字段初值（缺省取 schema default），
 * 保存成功的值回写到本地缓存，搜索过滤后重新出现的字段显示最新值；集合字段各自加载。
 */
export function PluginSectionBody({ section, scope }: { section: VisibleSection; scope: BotScope }) {
  const [values, setValues] = useState<Record<string, unknown> | null>(null)
  const [error, setError] = useState('')
  const [revision, setRevision] = useState(0)

  const loadKey = section.scalars.map((f) => f.loadAction || '').join(',')
  const needsEnv = section.scalars.some((f) => f.widget !== 'workspaces')

  useEffect(() => {
    let cancelled = false
    setValues(null)
    setError('')
    if (!needsEnv) {
      setValues({})
      return
    }
    const loaders = [...new Set(loadKey.split(',').filter(Boolean))]
    ;(async () => {
      for (const action of loaders) {
        try {
          await runPluginAction(action, undefined, section.namespace, scope)
        } catch (err: unknown) {
          if (!cancelled) setError(err instanceof Error ? err.message : String(err))
        }
      }
      try {
        const env = await readEnv(section.namespace, scope)
        if (!cancelled) setValues(env)
      } catch (err: unknown) {
        if (!cancelled) setError(err instanceof Error ? err.message : String(err))
      }
    })()
    return () => {
      cancelled = true
    }
  }, [section.namespace, revision, loadKey, needsEnv, scope])

  const reload = useCallback(() => setRevision((n) => n + 1), [])

  const onSaved = useCallback((key: string, value: string) => {
    setValues((prev) => ({ ...(prev || {}), [key]: value }))
  }, [])

  return (
    <>
      {error ? (
        <div className="pc-setting-error-row">
          <p className="pc-setting-error" role="alert">
            {settingsLoadFailureText(error)}
          </p>
          <button type="button" className="pc-btn is-sm" onClick={reload}>
            重试加载
          </button>
        </div>
      ) : null}
      {section.scalars
        .filter((f) => f.widget === 'workspaces')
        .map((f) => (
          <WorkspaceManager
            key={f.key}
            botId={scope.botId}
            category={section.title}
            title={f.title}
            description={f.description}
          />
        ))}
      {section.scalars.some((f) => f.widget !== 'workspaces') && !values && !error ? (
        <p className="pc-setting-hint">加载中…</p>
      ) : null}
      {values
        ? section.scalars
            .filter((f) => f.widget !== 'workspaces')
            .map((f) => (
              <SettingItem
                key={f.key}
                namespace={section.namespace}
                scope={scope}
                category={section.title}
                field={f}
                initialValue={values[f.key] == null ? f.defaultValue : String(values[f.key])}
                onSaved={onSaved}
                onActionDone={reload}
              />
            ))
        : null}
      {section.collections.map((c) => (
        <ManagedListEditor
          key={c.key}
          namespace={section.namespace}
          scope={scope}
          category={section.title}
          fieldKey={c.key}
          title={c.title}
          description={c.description}
          prop={c.prop}
        />
      ))}
    </>
  )
}
