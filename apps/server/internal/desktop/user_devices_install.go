package desktop

import (
	"fmt"
	"strings"
)

func InstallCommand(origin, userID, token, osHint string) string {
	cmds := InstallCommands(origin, userID, token)
	osHint = strings.ToLower(strings.TrimSpace(osHint))
	switch {
	case osHint == "windows" || strings.HasPrefix(osHint, "win"):
		return cmds["windows"]
	case osHint == "darwin" || osHint == "macos" || osHint == "mac":
		return cmds["mac"]
	case osHint == "android":
		return cmds["android"]
	default:
		return cmds["linux"]
	}
}

// InstallCommands 返回 Windows / macOS / Linux / Android 安装命令（unix 系共用 install.sh，由目标机探测 OS/arch）。
func InstallCommands(origin, userID, token string) map[string]string {
	origin = strings.TrimRight(strings.TrimSpace(origin), "/")
	userID = strings.TrimSpace(userID)
	token = strings.TrimSpace(token)
	q := "userId=" + userID + "&token=" + token
	// 网关自签证书：外层带 -k（Win10+ 自带 curl.exe），与脚本内下载一致。
	// Windows：先落盘再 -File 执行，避免 curl|iex 弄坏脚本。
	sh := fmt.Sprintf(`curl -kfsSL "%s/api/runtime/install.sh?%s" | bash`, origin, q)
	win := fmt.Sprintf(
		// ";" 之后无论下载成败都会执行；下载失败时若 TEMP 里留着上一次的 autoai-install.ps1，就会跑旧脚本（旧 token）。
		// 用 $LASTEXITCODE 判断（Windows PowerShell 5.1 没有 &&），下载失败就提示并不执行。
		`curl.exe -kfsSL "%s/api/runtime/install.ps1?%s" -o "$env:TEMP\autoai-install.ps1"; if ($LASTEXITCODE -eq 0) { powershell -NoProfile -ExecutionPolicy Bypass -File "$env:TEMP\autoai-install.ps1" } else { Write-Host "autoai: install script download failed; not running the installer" }`,
		origin, q,
	)
	return map[string]string{
		"windows": win,
		"mac":     sh,
		"linux":   sh,
		"android": sh,
	}
}
