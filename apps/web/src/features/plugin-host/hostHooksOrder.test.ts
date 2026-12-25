import { describe, expect, it } from 'bun:test'
import { readFileSync, readdirSync, statSync } from 'node:fs'
import { join } from 'node:path'
import { scanHooksAfterEarlyReturn } from './hostHooksOrder'

const ROOT = join(import.meta.dir, '..', '..')
const PLUGIN_HOST = join(ROOT, 'features', 'plugin-host')
const SHARED_UI = join(ROOT, 'shared', 'ui')

function walkTsx(dir: string, out: string[] = []): string[] {
  for (const name of readdirSync(dir)) {
    const full = join(dir, name)
    if (statSync(full).isDirectory()) walkTsx(full, out)
    else if (name.endsWith('.tsx') && !name.includes('.test.')) out.push(full)
  }
  return out
}

describe('hostHooksOrder scanner', () => {
  it('flags a hook called after a braceless early return', () => {
    const src = [
      'export function Bad({ ok }: { ok: boolean }) {',
      '  const a = useState(0)',
      '  if (!ok) return <div />',
      '  const b = useMemo(() => a + 1, [a])',
      '  return <div>{b}</div>',
      '}',
    ].join('\n')
    const result = scanHooksAfterEarlyReturn(src)
    expect(result.components).toEqual(['Bad'])
    expect(result.violations).toEqual([
      { component: 'Bad', hook: 'useMemo', hookLine: 4, earlyReturnLine: 3 },
    ])
  })

  it('flags a hook called after a braced early return (v0.2.101 React #310 shape)', () => {
    const src = [
      'export function AutoAIHostApp() {',
      '  const bots = useBots()',
      '  if (!loggedIn) {',
      '    return <HostAuthGate loggedIn={false} />',
      '  }',
      '  const mainBot = useMemo(() => findBot(bots), [bots])',
      '  return <div>{mainBot}</div>',
      '}',
    ].join('\n')
    const result = scanHooksAfterEarlyReturn(src)
    expect(result.violations).toEqual([
      { component: 'AutoAIHostApp', hook: 'useMemo', hookLine: 6, earlyReturnLine: 4 },
    ])
  })

  it('flags arrow function components as well', () => {
    const src = [
      'export const BadArrow = ({ ok }: { ok: boolean }) => {',
      '  if (!ok) return null',
      '  useEffect(() => { void 1 }, [])',
      '  return <div />',
      '}',
    ].join('\n')
    expect(scanHooksAfterEarlyReturn(src).violations.map((v) => v.hook)).toEqual(['useEffect'])
  })

  it('ignores returns inside callbacks, effects, nested helpers and JSX handlers', () => {
    const src = [
      'export function Safe() {',
      '  const [a, setA] = useState(0)',
      '  useEffect(() => {',
      '    if (!a) return',
      '    setA(1)',
      '  }, [a])',
      '  const helper = () => { if (!a) return 0; return 1 }',
      '  if (a < 0) return null',
      '  // 提前 return 之后是纯函数调用与 JSX 回调，不是 hook',
      '  const pure = compute(a)',
      '  return <button onClick={() => { if (!a) return; setA(2) }}>{pure}{helper()}</button>',
      '}',
    ].join('\n')
    expect(scanHooksAfterEarlyReturn(src).violations).toEqual([])
  })

  it('allows hooks before the early return and non-hook calls after it', () => {
    const src = [
      'export function Good() {',
      '  const [a] = useState(0)',
      '  useEffect(() => {}, [a])',
      '  if (!a) return null',
      '  const bot = mainBotForSession([], "s")',
      '  return <div>{bot?.title}</div>',
      '}',
    ].join('\n')
    const result = scanHooksAfterEarlyReturn(src)
    expect(result.components).toEqual(['Good'])
    expect(result.violations).toEqual([])
  })

  it('does not treat obj.useThing() as a hook call', () => {
    const src = [
      'export function Service() {',
      '  if (!ready) return null',
      '  const x = client.useSomething()',
      '  return <div>{x}</div>',
      '}',
    ].join('\n')
    expect(scanHooksAfterEarlyReturn(src).violations).toEqual([])
  })
})

describe('web components hook order (integration)', () => {
  const files = [...walkTsx(PLUGIN_HOST), ...walkTsx(SHARED_UI)]

  it('scans every plugin-host and shared/ui component with no early-return hook violations', () => {
    expect(files.length).toBeGreaterThanOrEqual(60)
    const violations: Array<{ file: string; detail: unknown }> = []
    let componentCount = 0
    const scanned: string[] = []
    for (const file of files) {
      const result = scanHooksAfterEarlyReturn(readFileSync(file, 'utf8'))
      componentCount += result.components.length
      scanned.push(`${file}: ${result.components.join(', ')}`)
      for (const v of result.violations) violations.push({ file, detail: v })
    }
    expect(componentCount).toBeGreaterThanOrEqual(80)
    expect(violations).toEqual([])
    // 两处关键组件必须在扫描范围内
    const app = readFileSync(join(PLUGIN_HOST, 'AutoAIHostApp.tsx'), 'utf8')
    expect(scanHooksAfterEarlyReturn(app).components).toContain('AutoAIHostApp')
    const modal = readFileSync(join(PLUGIN_HOST, 'widgets', 'HostBotSettingsModal.tsx'), 'utf8')
    expect(scanHooksAfterEarlyReturn(modal).components).toContain('HostBotSettingsModal')
  })
})
