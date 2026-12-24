import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { describe, expect, test } from 'bun:test'
import { shouldSkipInstall } from '../../../../scripts/lib/build-web-options.ts'

const repoRoot = join(import.meta.dir, '..', '..', '..', '..')

function read(rel: string): string {
  return readFileSync(join(repoRoot, rel), 'utf8')
}

describe('Docker 构建配置一致性', () => {
  const dockerfile = read('Dockerfile')
  const pkg = JSON.parse(read('package.json')) as {
    packageManager?: string
    engines?: { bun?: string }
  }
    const ci = read('.github/workflows/ci.yml')
  const release = read('.github/workflows/release-assets.yml')
  const imageWorkflow = read('.github/workflows/docker-image.yml')
  const ghcrCheck = read('scripts/check-ghcr-image.sh')

  test('Dockerfile 不声明 # syntax= 前端指令', () => {
    expect(dockerfile).not.toMatch(/^\s*#\s*syntax=/m)
  })

  test('webbuild 阶段 COPY scripts 且版本与 CI/packageManager 一致', () => {
    expect(dockerfile).toMatch(/^COPY\s+scripts\s+scripts\s*$/m)
    const m = dockerfile.match(
      /^FROM\s+(?:--platform=\S+\s+)?oven\/bun:([0-9][\w.-]*)\s+AS\s+webbuild/m,
    )
    expect(m).not.toBeNull()
    const ver = m![1]
    expect(pkg.packageManager).toBe(`bun@${ver}`)
    const ciVersions = [...ci.matchAll(/bun-version:\s*(\S+)/g)].map((x) => x[1])
    const relVersions = [...release.matchAll(/bun-version:\s*(\S+)/g)].map((x) => x[1])
    expect(ciVersions.length).toBeGreaterThan(0)
    expect(relVersions.length).toBeGreaterThan(0)
    for (const v of [...ciVersions, ...relVersions]) expect(v).toBe(ver)
  })

    test('Dockerfile 跳过内层 bun install', () => {
    expect(dockerfile).toMatch(/AUTOBOT_BUILD_WEB_SKIP_INSTALL=1\s+bun\s+run\s+build:web/)
  })

  test('Dockerfile 内置目标架构 runtime（多架构映射 + 校验 sha256/版本）', () => {
    expect(dockerfile).toMatch(/^ARG\s+RUNTIME_VERSION=/m)
    expect(dockerfile).toMatch(/^COPY\s+docker\/runtime\/\s+\/tmp\/runtime-local\/\s*$/m)
    expect(dockerfile).toContain('/app/.ws-agents/runtime-artifacts')
    // 目标架构 → 制品平台名：amd64→linux-x64、arm64→linux-arm64，未知架构必须报错退出。
    expect(dockerfile).toMatch(/amd64\)\s+PLATFORM=linux-x64/)
    expect(dockerfile).toMatch(/arm64\)\s+PLATFORM=linux-arm64/)
    expect(dockerfile).toContain('unsupported TARGETARCH')
    // 构建期用清单里的 sha256 校验二进制，并比对清单版本。
    expect(dockerfile).toContain('sha256sum -c -')
    expect(dockerfile).toContain('MANIFEST_VERSION')
        // 最终镜像设置制品目录 env，供网关 /api/runtime/version 与新建会话使用。
    expect(dockerfile).toMatch(/AUTOAI_RUNTIME_ARTIFACTS=\/app\/\.ws-agents\/runtime-artifacts/)
    // runtime 二进制依赖 libasound.so.2；最终镜像必须装上，否则内置 runtime 启动即失败。
    expect(dockerfile).toMatch(/apt-get\s+install[^\n]*\blibasound2\b/)
  })

  test('docker-image 工作流构建并推送 amd64 + arm64 manifest list', () => {
    expect(imageWorkflow).toMatch(/platforms:\s*linux\/amd64,linux\/arm64/)
    expect(imageWorkflow).toMatch(/runs-on:\s*ubuntu-22\.04-arm/)
    expect(imageWorkflow).toMatch(/docker\/setup-qemu-action@v(3|4)\b/)
    // 兼容 v6/v7：dependabot 升级 major 时同步更新依赖与断言。
    expect(imageWorkflow).toMatch(/docker\/build-push-action@v(6|7)\b/)
    // runtime 以原生 runner 构建后放进 docker/runtime/<platform>/，由 Dockerfile 内置。
    expect(imageWorkflow).toMatch(/name:\s*runtime-\$\{\{\s*matrix\.platform\s*\}\}/)
    expect(imageWorkflow).toMatch(/docker\/runtime\/\$\{platform\}/)
  })

    test('GHCR 校验脚本带 OCI index Accept（只带 docker v2 会 404）', () => {
    expect(ghcrCheck).toContain('application/vnd.oci.image.index.v1+json')
    expect(ghcrCheck).toMatch(/--expect-platforms/)
    expect(ghcrCheck).toMatch(/--expect-digest/)
  })

  test('容器入口补齐 machine-id（否则容器内「添加本机」runtime 起不来）', () => {
    const entrypoint = read('docker/entrypoint.sh')
    expect(dockerfile).toMatch(/^COPY\s+docker\/entrypoint\.sh\s+\/usr\/local\/bin\/autobot-entrypoint\s*$/m)
    expect(dockerfile).toMatch(/^ENTRYPOINT\s+\["\/usr\/local\/bin\/autobot-entrypoint"\]\s*$/m)
    expect(entrypoint).toContain('/etc/machine-id')
    expect(entrypoint).toContain('exec "$@"')
  })
})

describe('shouldSkipInstall', () => {
  test('默认不跳过', () => {
    expect(shouldSkipInstall(['bun', 'scripts/build-web.ts'], {})).toBe(false)
  })

  test('--skip-install 跳过', () => {
    expect(shouldSkipInstall(['bun', 'scripts/build-web.ts', '--skip-install'], {})).toBe(true)
  })

  test('AUTOBOT_BUILD_WEB_SKIP_INSTALL=1 跳过', () => {
    expect(
      shouldSkipInstall(['bun', 'scripts/build-web.ts'], { AUTOBOT_BUILD_WEB_SKIP_INSTALL: '1' }),
    ).toBe(true)
  })

  test('环境变量非 1 不跳过', () => {
    expect(
      shouldSkipInstall(['bun', 'scripts/build-web.ts'], { AUTOBOT_BUILD_WEB_SKIP_INSTALL: '0' }),
    ).toBe(false)
  })
})

describe('FAQ Docker 内置 runtime 说明（P39-B）', () => {
  test('中英文 FAQ 不再声称镜像不含 runtime', () => {
    const faq = read('docs/faq.md')
    expect(faq).toContain('镜像内置 runtime')
    expect(faq).not.toContain('镜像内不内置 runtime 二进制')
    expect(faq).toContain('bundles the runtime')
    expect(faq).not.toContain('does not bundle the runtime binary')
  })
})
