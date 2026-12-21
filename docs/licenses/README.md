# 第三方许可证

> **非法律意见声明**：本目录中的清单与分类是工程侧的依赖许可信息汇总，**不构成法律意见**。已完成工程合规自查结论，见 [third-party-inventory.md](third-party-inventory.md) 的「合规自查结论与分发义务」与仓库根 [NOTICE](../../NOTICE)；涉及 H.264/OpenH264 专利、二进制再分发、出口/加密声明与署名义务时，如对具体分发场景或司法辖区有疑问，请咨询专业律师。

- 汇总清单（人工阅读）：[third-party-inventory.md](third-party-inventory.md)
- 许可类型摘要（快速阅读）：[../third-party-licenses.md](../third-party-licenses.md)
- 仓库根声明：[NOTICE](../../NOTICE)
- 分发物携带：Docker 运行镜像 `/app/LICENSE`、`/app/NOTICE`，以及 Release 的 `autobot-web-<version>.tar.gz` 根目录 `LICENSE`、`NOTICE`（由 `Dockerfile` 与 `scripts/upload-release-assets.sh` 打包）。

运行时依赖的许可证以各清单为准：

| 清单 | 范围 |
|---|---|
| `apps/server/go.mod` / `go.sum` | Go 网关 |
| `apps/runtime/Cargo.toml` / `Cargo.lock` | 无头 runtime |
| `apps/web/package.json`、根 `package.json`、`bun.lock` | Web / 工作区 |
| `apps/mobile/pubspec.yaml` / `pubspec.lock` | Flutter 移动端（已纳入扫描；含 pub.dev hosted 包与 Flutter SDK/引擎声明提示） |

## 重新扫描（维护者）

在干净检出上执行，把摘要更新进 `third-party-inventory.md`；**不要提交**自动生成的逐包全文（HTML/CSV/Markdown 全表，体积大且易产生噪音）：

```bash
# Rust：导出逐包「名称 版本 许可证表达式」，再按表达式计数
# （--all-features 覆盖 headless/x11/audio 与各目标平台依赖；需要 cargo）
(cd apps/runtime && cargo metadata --format-version 1 --locked --all-features) \
  | python3 -c 'import json,sys; [print(p["name"], p["version"], p.get("license","")) for p in json.load(sys.stdin)["packages"]]' \
  | sort -u

# 可选：需要完整文本时再用 cargo-about 生成（不提交）
# (cd apps/runtime && cargo about generate about.hbs > /tmp/runtime-third-party.html)

# Go：核对模块缓存里的 LICENSE 文件（GOMODCACHE 下）
go list -m -f '{{.Path}} {{.Version}}' all
# 可选完整报告：go install github.com/google/go-licenses@latest
# (cd apps/server && go-licenses csv ./...)

# Bun / npm：读取本地安装树的 license 字段（先 bun install）
python3 - <<'PY'
import glob, json
seen = {}
for pj in glob.glob('node_modules/.bun/*/node_modules/*/package.json') + \
          glob.glob('node_modules/.bun/*/node_modules/@*/*/package.json'):
    try:
        d = json.load(open(pj))
    except Exception:
        continue
    if 'name' in d:
        seen[(d['name'], d.get('version'))] = d.get('license')
for (n, v), l in sorted(seen.items()):
    print(n, v, l)
PY

# Flutter / Dart：解析 apps/mobile/pubspec.lock 的 hosted 包，从 pub.dev 元数据读取 license 标签
# 需要网络访问 pub.dev；逐个请求间休眠 0.15s；失败可按 third-party-inventory.md 说明重试。
python3 - <<'PY'
import json, re, time, urllib.request
text = open('apps/mobile/pubspec.lock', encoding='utf-8').read()
pkgs, cur = [], None
for line in text.splitlines():
    m = re.match(r'^  (\w+):$', line)
    if m:
        cur = {'name': m.group(1)}
        pkgs.append(cur)
        continue
    m = re.match(r'^    (dependency|source|version):\s*"?([^"]+)"?$', line)
    if cur is not None and m:
        cur[m.group(1)] = m.group(2).strip()
for p in pkgs:
    if p.get('source') != 'hosted':
        continue
    url = f"https://pub.dev/api/packages/{p['name']}/score"
    req = urllib.request.Request(url, headers={'User-Agent': 'autoai-license-scan/1.0'})
    with urllib.request.urlopen(req, timeout=20) as r:
        tags = json.loads(r.read().decode()).get('tags', [])
    lic = [t.split(':', 1)[1] for t in tags
           if t.startswith('license:') and t not in ('license:fsf-libre', 'license:osi-approved')]
    print(p['name'], p['version'], ', '.join(lic) or 'UNKNOWN')
    time.sleep(0.15)
PY
```

若某个包返回 `UNKNOWN`（缺少 pub.dev score license 标签，如 `path_provider_linux`、`path_provider_windows`），可读取 `https://pub.dev/api/packages/<name>/versions/<version>` 的 `archive_url` 下载归档并核对 `LICENSE` 文件；本次这两个包已按此方式确认为 `BSD-3-Clause`。

**CI 取舍**：未把 pub.dev 联网扫描加入 CI。原因：需要外部网络与 56 次 API 请求，易受限速/网络波动导致误报；许可证清单的变更应与 `pubspec.lock` 变更同时人工复核。维护者更新 lock 后按上述命令重跑并更新 `third-party-inventory.md` 摘要即可；现有 `secrets`/`go`/`web`/`runtime`/`flutter` CI 保持不变。

本仓库**不附带** Cursor CLI 或其它专有 Agent 二进制；其许可证由用户自行安装的发行版覆盖。
