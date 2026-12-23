#!/usr/bin/env python3
"""校验 runtime 发布资产的 sidecar 清单（autoai-runtime-<os>-<arch>[.exe].json）。

v2 Release 的 5 份 `.json` 是客户端/网关判断 runtime 版本与校验下载的依据
（`apps/server/internal/desktop/runtime_manifest.go` 直接 `json.Unmarshal`）。
`SHA256SUMS.txt` 只校验清单文件的字节哈希，不能发现清单内容非法（例如 R23b
`v2.0.0-alpha.4` 的 Windows 清单 sha256 带 `\\` 前缀），所以这里逐份解析并交叉核对。

用法：
  verify-runtime-manifests.py --dir <下载目录> --version <版本>
退出码：0 全部通过；1 有任一清单/资产不合法；2 用法错误。
"""

from __future__ import annotations

import argparse
import hashlib
import json
import os
import re
import sys

HEX64 = re.compile(r"^[0-9a-f]{64}$")
PLATFORMS = {
    # 资产后缀 -> (os, arch)
    "linux-x64": ("linux", "x64"),
    "linux-arm64": ("linux", "arm64"),
    "darwin-x64": ("darwin", "x64"),
    "darwin-arm64": ("darwin", "arm64"),
    "windows-x64.exe": ("windows", "x64"),
}


def sha256_file(path: str) -> str:
    h = hashlib.sha256()
    with open(path, "rb") as fh:
        for chunk in iter(lambda: fh.read(1024 * 1024), b""):
            h.update(chunk)
    return h.hexdigest()


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--dir", required=True, help="包含 runtime 二进制与 .json 的目录")
    ap.add_argument("--version", required=True, help="期望版本，例如 2.0.0-alpha.4")
    args = ap.parse_args()

    errors: list[str] = []
    passed = 0
    for suffix, (want_os, want_arch) in PLATFORMS.items():
        name = f"autoai-runtime-{suffix}"
        bin_path = os.path.join(args.dir, name)
        man_path = bin_path + ".json"
        if not os.path.isfile(bin_path):
            errors.append(f"{name}: 缺少二进制")
            continue
        if not os.path.isfile(man_path):
            errors.append(f"{name}.json: 缺少清单")
            continue
        try:
            with open(man_path, encoding="utf-8") as fh:
                man = json.load(fh)
        except Exception as exc:  # noqa: BLE001
            errors.append(f"{name}.json: 不是合法 JSON: {exc}")
            continue
        if not isinstance(man, dict):
            errors.append(f"{name}.json: 顶层不是对象")
            continue
        actual_size = os.path.getsize(bin_path)
        actual_sha = sha256_file(bin_path)
        checks = [
            ("clientKind", man.get("clientKind"), "autoai-runtime"),
            ("version", man.get("version"), args.version),
            ("os", man.get("os"), want_os),
            ("arch", man.get("arch"), want_arch),
            ("size", man.get("size"), actual_size),
        ]
        for field, got, want in checks:
            if got != want:
                errors.append(f"{name}.json: {field}={got!r} 期望 {want!r}")
        sha = man.get("sha256")
        if not isinstance(sha, str) or not HEX64.match(sha):
            errors.append(
                f"{name}.json: sha256 不是 64 位小写 hex（{sha!r}，"
                f"{len(sha) if isinstance(sha, str) else 'n/a'} 字节）"
            )
        elif sha != actual_sha:
            errors.append(f"{name}.json: sha256={sha} 与资产实际 {actual_sha} 不一致")
        published = man.get("publishedAt")
        if not isinstance(published, str) or not published.endswith("Z"):
            errors.append(f"{name}.json: publishedAt={published!r} 不是 UTC ISO 时间")
        if not any(e.startswith(name + ".json:") for e in errors):
            passed += 1
            print(f"PASS  {name}.json (version={man.get('version')} size={actual_size} sha256={actual_sha})")

    if errors:
        print("----")
        for err in errors:
            print(f"ERROR {err}")
        print(f"FAIL {len(errors)} error(s), {passed}/{len(PLATFORMS)} manifests ok")
        return 1
    print(f"OK {passed}/{len(PLATFORMS)} runtime manifests valid")
    return 0


if __name__ == "__main__":
    sys.exit(main())
