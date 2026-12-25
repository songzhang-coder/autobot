/**
 * 组件 hook 顺序静态守卫（P108-2 从 autoAIHostAppHooks.test.ts 抽出并泛化）。
 *
 * 规则：在 React 组件 / hook 函数体的顶层，一旦出现提前 `return`（含 `if (...) return` 与
 * `if (...) { return ... }`），之后再调用任何 `useXxx(...)` 都可能让两次渲染的 hook 数量不同
 * （v0.2.101 的 React #310 白屏即此模式）。本扫描器只统计组件函数体自己层级的 return / hook 调用：
 * - 回调/effect 内部的 `return`（`braceDepth > 0` 且所在块不是顶层 if/else 控制块）不算提前 return；
 * - 嵌套函数、箭头回调、JSX 表达式里的事件回调里的 return 不算；
 * - 提前 return 之后调用的纯函数（如 mainBotForSession）不是 hook，不算违规；
 * - `obj.useSomething()`（前有 `.`）不算 hook 调用。
 *
 * 这是轻量词法扫描器，不依赖 TypeScript 编译器；最终语义仍由 `HostBotSettingsModal` 这类
 * 「弹窗只调用一个自建 hook、自身不直接调 React hook」的写法与 SSR 渲染冒烟兜底。
 */

export type HookOrderViolation = {
  component: string
  hook: string
  hookLine: number
  earlyReturnLine: number
}

export type HookOrderScanResult = {
  /** 扫描到的组件 / hook 函数名（含未发现违规的）。 */
  components: string[]
  violations: HookOrderViolation[]
}

type Tok = { v: string; line: number; kind: 'id' | 'punct' }

const ID_START = /[A-Za-z_$]/
const ID_PART = /[A-Za-z0-9_$]/
const CONTROL_KEYWORDS = new Set(['if', 'for', 'while', 'switch', 'catch'])
const REGEX_PREV_OK = new Set([
  '=', '(', ',', ':', '[', '!', '&', '|', '?', '{', '}', ';', '=>', '+', '-', '*', '%', '<', '>', '~', '^',
])
const REGEX_PREV_KEYWORDS = new Set([
  'return', 'case', 'typeof', 'instanceof', 'in', 'of', 'new', 'delete', 'void', 'throw', 'else', 'do', 'yield', 'await',
])
const HOOK_NAME = /^use[A-Z][A-Za-z0-9]*$/

function isComponentOrHookName(name: string): boolean {
  return /^[A-Z]/.test(name) || HOOK_NAME.test(name)
}

function tokenize(src: string): Tok[] {
  const out: Tok[] = []
  let i = 0
  let line = 1
  const n = src.length

  const regexAllowed = (): boolean => {
    const prev = out[out.length - 1]
    if (!prev) return true
    if (prev.kind === 'punct') return REGEX_PREV_OK.has(prev.v)
    if (prev.kind === 'id') return REGEX_PREV_KEYWORDS.has(prev.v)
    return false
  }

  while (i < n) {
    const ch = src[i]
    if (ch === '\n') {
      line++
      i++
      continue
    }
    if (/\s/.test(ch)) {
      i++
      continue
    }
    if (ch === '/' && src[i + 1] === '/') {
      while (i < n && src[i] !== '\n') i++
      continue
    }
    if (ch === '/' && src[i + 1] === '*') {
      i += 2
      while (i < n && !(src[i] === '*' && src[i + 1] === '/')) {
        if (src[i] === '\n') line++
        i++
      }
      i += 2
      continue
    }
    if (ch === '"' || ch === "'") {
      const q = ch
      const startLine = line
      i++
      while (i < n && src[i] !== q) {
        if (src[i] === '\\') i++
        else if (src[i] === '\n') line++
        i++
      }
      i++
      out.push({ v: '""', line: startLine, kind: 'id' })
      continue
    }
    if (ch === '`') {
      const startLine = line
      i++
      let tplDepth = 0
      while (i < n) {
        const c = src[i]
        if (c === '\\') {
          i += 2
          continue
        }
        if (c === '\n') line++
        if (c === '`' && tplDepth === 0) {
          i++
          break
        }
        if (c === '$' && src[i + 1] === '{') {
          tplDepth++
          i += 2
          continue
        }
        if (c === '}' && tplDepth > 0) {
          tplDepth--
          i++
          continue
        }
        i++
      }
      out.push({ v: '""', line: startLine, kind: 'id' })
      continue
    }
    if (ch === '/' && regexAllowed()) {
      const startLine = line
      i++
      let inClass = false
      while (i < n) {
        const c = src[i]
        if (c === '\\') {
          i += 2
          continue
        }
        if (c === '[') inClass = true
        else if (c === ']') inClass = false
        else if (c === '/' && !inClass) {
          i++
          break
        } else if (c === '\n') break
        i++
      }
      while (i < n && /[a-z]/i.test(src[i])) i++
      out.push({ v: '/re/', line: startLine, kind: 'id' })
      continue
    }
    if (ID_START.test(ch)) {
      let j = i + 1
      while (j < n && ID_PART.test(src[j])) j++
      out.push({ v: src.slice(i, j), line, kind: 'id' })
      i = j
      continue
    }
    if (/[0-9]/.test(ch)) {
      let j = i + 1
      while (j < n && /[0-9a-fA-FxX_.n]/.test(src[j])) j++
      out.push({ v: src.slice(i, j), line, kind: 'id' })
      i = j
      continue
    }
    if (ch === '=' && src[i + 1] === '>') {
      out.push({ v: '=>', line, kind: 'punct' })
      i += 2
      continue
    }
    if (ch === '?' && src[i + 1] === '.') {
      out.push({ v: '?.', line, kind: 'punct' })
      i += 2
      continue
    }
    if (ch === '.' && src[i + 1] === '.' && src[i + 2] === '.') {
      out.push({ v: '...', line, kind: 'punct' })
      i += 3
      continue
    }
    out.push({ v: ch, line, kind: 'punct' })
    i++
  }
  return out
}

/** 括号配对表：open index -> close index（() [] {}）。 */
function bracketMap(toks: Tok[]): Map<number, number> {
  const pairs: Record<string, string> = { '(': ')', '[': ']', '{': '}' }
  const map = new Map<number, number>()
  const stack: number[] = []
  for (let k = 0; k < toks.length; k++) {
    const t = toks[k]
    if (t.kind !== 'punct') continue
    if (t.v === '(' || t.v === '[' || t.v === '{') {
      stack.push(k)
    } else if (t.v === ')' || t.v === ']' || t.v === '}') {
      for (let s = stack.length - 1; s >= 0; s--) {
        const open = stack[s]
        if (pairs[toks[open].v] === t.v) {
          map.set(open, k)
          stack.length = s
          break
        }
      }
    }
  }
  return map
}

type FnBody = { name: string; open: number; close: number }

function findFunctionBodies(toks: Tok[], brackets: Map<number, number>): FnBody[] {
  const bodies: FnBody[] = []
  for (let k = 0; k < toks.length; k++) {
    const t = toks[k]
    // function Name(...) { ... }
    if (t.kind === 'id' && t.v === 'function') {
      const nameTok = toks[k + 1]
      if (!nameTok || nameTok.kind !== 'id' || !isComponentOrHookName(nameTok.v)) continue
      let j = k + 2
      // 跳过泛型参数 <T, ...>
      if (toks[j]?.v === '<') {
        let angle = 0
        while (j < toks.length) {
          if (toks[j].v === '<') angle++
          else if (toks[j].v === '>') {
            angle--
            if (angle === 0) {
              j++
              break
            }
          }
          j++
        }
      }
      if (toks[j]?.v !== '(') continue
      const closeParen = brackets.get(j)
      if (closeParen === undefined) continue
      // 跳过返回类型注解，找到函数体 '{'（在括号外）
      let b = closeParen + 1
      while (b < toks.length && toks[b].v !== '{' && toks[b].v !== ';') b++
      if (b >= toks.length || toks[b].v !== '{') continue
      const closeBody = brackets.get(b)
      if (closeBody === undefined) continue
      bodies.push({ name: nameTok.v, open: b, close: closeBody })
      continue
    }
    // const Name = (...) => { ... } / const Name: T = (...) => { ... }
    if (t.kind === 'id' && (t.v === 'const' || t.v === 'let')) {
      const nameTok = toks[k + 1]
      if (!nameTok || nameTok.kind !== 'id' || !isComponentOrHookName(nameTok.v)) continue
      let j = k + 2
      if (toks[j]?.v === ':') {
        // 跳过类型注解，找顶层 '='
        let depth = 0
        j++
        while (j < toks.length) {
          const v = toks[j].v
          if (v === '<' || v === '(' || v === '[' || v === '{') depth++
          else if (v === '>' || v === ')' || v === ']' || v === '}') depth--
          else if (v === '=' && depth <= 0) break
          j++
          if (j - k > 80) break
        }
      }
      if (toks[j]?.v !== '=') continue
      j++
      if (toks[j]?.kind === 'id' && toks[j].v === 'async') j++
      // 找 => 后紧跟 '{'
      let steps = 0
      while (j < toks.length && steps < 120 && toks[j].v !== ';' && toks[j].v !== '}') {
        if (toks[j].v === '=>' && toks[j + 1]?.v === '{') {
          const closeBody = brackets.get(j + 1)
          if (closeBody !== undefined) bodies.push({ name: nameTok.v, open: j + 1, close: closeBody })
          break
        }
        if (toks[j].v === '(' || toks[j].v === '<' || toks[j].v === '{' || toks[j].v === '[') {
          const close = brackets.get(j)
          if (close !== undefined) {
            j = close + 1
            steps++
            continue
          }
        }
        j++
        steps++
      }
    }
  }
  return bodies
}

function analyzeBody(toks: Tok[], body: FnBody): { earlyReturnLine: number; violations: HookOrderViolation[] } {
  const violations: HookOrderViolation[] = []
  let earlyReturnLine = 0
  let braceDepth = 0
  let parenDepth = 0
  const blockStack: boolean[] = [] // true = 顶层 if/else 控制块
  const parenAfterControl: boolean[] = []

  for (let k = body.open + 1; k < body.close; k++) {
    const t = toks[k]
    const prev = toks[k - 1]

    if (t.kind === 'punct') {
      if (t.v === '(') {
        const before = toks[k - 1]
        parenAfterControl.push(
          braceDepth === 0 && parenDepth === 0 && !!before && before.kind === 'id' && CONTROL_KEYWORDS.has(before.v),
        )
        parenDepth++
        continue
      }
      if (t.v === ')') {
        parenDepth--
        parenAfterControl.pop()
        continue
      }
      if (t.v === '[') {
        parenDepth++
        continue
      }
      if (t.v === ']') {
        parenDepth--
        continue
      }
      if (t.v === '{') {
        let isControl = false
        if (braceDepth === 0 && parenDepth === 0) {
          if (prev && prev.kind === 'id' && (prev.v === 'else' || prev.v === 'try' || prev.v === 'finally' || prev.v === 'do')) {
            isControl = true
          } else if (prev && prev.v === ')') {
            // 找到与这个 ')' 配对的 '('，看它前面是不是 if/for/...
            let depth = 0
            for (let b = k - 1; b >= body.open; b--) {
              if (toks[b].v === ')') depth++
              else if (toks[b].v === '(') {
                depth--
                if (depth === 0) {
                  const before = toks[b - 1]
                  if (before && before.kind === 'id' && CONTROL_KEYWORDS.has(before.v)) isControl = true
                  break
                }
              }
            }
          }
        }
        braceDepth++
        blockStack.push(isControl)
        continue
      }
      if (t.v === '}') {
        braceDepth--
        blockStack.pop()
        continue
      }
      continue
    }

    if (t.kind === 'id' && t.v === 'return') {
      if (prev && (prev.v === '.' || prev.v === '?.')) continue
      if (parenDepth !== 0) continue
      const topLevel = braceDepth === 0
      const inTopControlBlock = braceDepth === 1 && blockStack[0] === true
      if (topLevel || inTopControlBlock) {
        if (!earlyReturnLine) earlyReturnLine = t.line
      }
      continue
    }

    if (
      braceDepth === 0 &&
      parenDepth === 0 &&
      HOOK_NAME.test(t.v) &&
      prev?.v !== '.' &&
      prev?.v !== '?.' &&
      (toks[k + 1]?.v === '(' || toks[k + 1]?.v === '<')
    ) {
      if (earlyReturnLine) {
        violations.push({
          component: body.name,
          hook: t.v,
          hookLine: t.line,
          earlyReturnLine,
        })
      }
    }
  }

  return { earlyReturnLine, violations }
}

/** 扫描一份 TSX/TS 源码，返回扫描到的组件与「提前 return 之后的 hook 调用」违规列表。 */
export function scanHooksAfterEarlyReturn(src: string): HookOrderScanResult {
  const toks = tokenize(src)
  const brackets = bracketMap(toks)
  const bodies = findFunctionBodies(toks, brackets)
  const components: string[] = []
  const violations: HookOrderViolation[] = []
  for (const body of bodies) {
    components.push(body.name)
    violations.push(...analyzeBody(toks, body).violations)
  }
  return { components, violations }
}
