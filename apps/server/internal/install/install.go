// Package install 提供自安装：把当前可执行文件与前端静态包装到系统目录，
// 写好 systemd 单元与配置模板。
//
// 分发时把 `bun run build:server` 产物与 `dist/web` 放到目标机后执行
// `autoai install`（或 `autoai update`）即可。
package install

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
)

// 安装作用域：system 装成系统服务（需要 root），user 装到当前用户目录并写 systemd --user 单元。
const (
	ScopeSystem = "system"
	ScopeUser   = "user"
)

// Options 描述安装布局。
type Options struct {
	Scope    string
	Prefix   string
	ConfDir  string
	StateDir string
	// WebPackage 前端包路径（.tar.gz / .tgz 或已解压目录）；空则自动在可执行文件同目录查找。
	WebPackage string
	NoSystemd  bool
	NoStart    bool
	Purge      bool
}

// Default 按作用域返回默认布局：所有内容都内聚在 prefix 下（自包含，便于整体搬迁/回滚）。
//
//	system → /opt/autoai/{bin,etc,data,dist/web}
//	user   → $XDG_DATA_HOME/autoai/{bin,etc,data,dist/web}
func Default(scope string) Options {
	if scope == ScopeUser {
		base := filepath.Join(xdgDir("XDG_DATA_HOME", ".local/share"), "autoai")
		return Options{
			Scope:    ScopeUser,
			Prefix:   base,
			ConfDir:  filepath.Join(base, "etc"),
			StateDir: filepath.Join(base, "data"),
		}
	}
	return Options{
		Scope:    ScopeSystem,
		Prefix:   "/opt/autoai",
		ConfDir:  "/opt/autoai/etc",
		StateDir: "/opt/autoai/data",
	}
}

// ParseArgs 解析 `autoai install` / `autoai update` / `autoai uninstall` 的参数。
func ParseArgs(args []string) (Options, error) {
	opts := Default(ScopeSystem)
	fs := flag.NewFlagSet("install", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&opts.Scope, "scope", opts.Scope, "system（默认，需 root）或 user（装到当前用户目录）")
	fs.StringVar(&opts.Prefix, "prefix", opts.Prefix, "程序目录")
	fs.StringVar(&opts.ConfDir, "conf-dir", opts.ConfDir, "配置与证书目录")
	fs.StringVar(&opts.StateDir, "state-dir", opts.StateDir, "数据目录")
	fs.StringVar(&opts.WebPackage, "web", "", "前端包（.tar.gz / 目录）；省略则在可执行文件同目录找 autoai-*-web.tar.gz")
	fs.BoolVar(&opts.NoSystemd, "no-systemd", false, "不安装 systemd 单元（只铺文件）")
	fs.BoolVar(&opts.NoStart, "no-start", false, "安装但不立即启动服务")
	fs.BoolVar(&opts.Purge, "purge", false, "卸载时一并删除配置与数据")
	if err := fs.Parse(args); err != nil {
		return Options{}, err
	}
	if fs.NArg() > 0 {
		return Options{}, fmt.Errorf("未知参数：%s", strings.Join(fs.Args(), " "))
	}
	scope := strings.TrimSpace(opts.Scope)
	if scope != ScopeSystem && scope != ScopeUser {
		return Options{}, fmt.Errorf("未知的 --scope：%s（可选 system / user）", opts.Scope)
	}
	// 作用域改变时，未显式指定的路径回落到该作用域的默认值。
	base := Default(scope)
	seen := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { seen[f.Name] = true })
	opts.Scope = scope
	if !seen["prefix"] {
		opts.Prefix = base.Prefix
	}
	// 未显式指定配置/数据目录时置空，交给 normalize 按最终 prefix 推导（{prefix}/etc、{prefix}/data）。
	if !seen["conf-dir"] {
		opts.ConfDir = ""
	}
	if !seen["state-dir"] {
		opts.StateDir = ""
	}
	return normalize(opts), nil
}

func normalize(opts Options) Options {
	opts.Prefix = strings.TrimRight(strings.TrimSpace(opts.Prefix), "/")
	opts.ConfDir = strings.TrimRight(strings.TrimSpace(opts.ConfDir), "/")
	opts.StateDir = strings.TrimRight(strings.TrimSpace(opts.StateDir), "/")
	if opts.Scope != ScopeUser {
		opts.Scope = ScopeSystem
	}
	defaults := Default(opts.Scope)
	if opts.Prefix == "" {
		opts.Prefix = defaults.Prefix
	}
	// 未显式指定时，配置与数据都落在 prefix 下（{prefix}/etc、{prefix}/data），保持自包含。
	if opts.ConfDir == "" {
		opts.ConfDir = filepath.Join(opts.Prefix, "etc")
	}
	if opts.StateDir == "" {
		opts.StateDir = filepath.Join(opts.Prefix, "data")
	}
	return opts
}

// Run 执行安装/更新：铺程序、铺前端、写配置模板、按需写 systemd 单元。
func Run(opts Options, out io.Writer) error {
	opts = normalize(opts)
	if opts.Scope == ScopeSystem && !opts.NoSystemd && os.Geteuid() != 0 {
		return errors.New("安装 systemd 服务需要 root（或加 --no-systemd 只铺文件）")
	}
	self, err := os.Executable()
	if err != nil {
		return fmt.Errorf("定位当前可执行文件: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(self); err == nil {
		self = resolved
	}

	target := filepath.Join(opts.Prefix, "bin", "agent-go")
	fmt.Fprintf(out, "==> 安装程序到 %s\n", opts.Prefix)
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	if sameFile(self, target) {
		fmt.Fprintf(out, "    当前就在 %s 运行，跳过复制\n", target)
	} else if err := copyExecutable(self, target); err != nil {
		return err
	}

	fmt.Fprintf(out, "==> 准备配置目录 %s\n", opts.ConfDir)
	if err := os.MkdirAll(filepath.Join(opts.ConfDir, "certs"), 0o755); err != nil {
		return err
	}
	envFile := filepath.Join(opts.ConfDir, "agent.env")
	if _, err := os.Stat(envFile); err == nil {
		fmt.Fprintf(out, "    保留已有 %s\n", envFile)
	} else {
		if err := os.WriteFile(envFile, []byte(opts.EnvFile()), 0o600); err != nil {
			return fmt.Errorf("写配置模板: %w", err)
		}
		fmt.Fprintf(out, "    已生成 %s（请填 DATABASE_URL / AUTH_PUBLIC_URL；AUTOAI_HTTP_ORIGIN 已按本机地址写入）\n", envFile)
	}

	fmt.Fprintf(out, "==> 准备数据目录 %s\n", opts.StateDir)
	// 内置 Linux 容器以 uid 1000 运行，需能穿过数据目录进入挂载的用户工作空间。
	if err := os.MkdirAll(opts.StateDir, 0o711); err != nil {
		return err
	}
	if err := os.Chmod(opts.StateDir, 0o711); err != nil {
		return err
	}
	// 桌面安装包（dmg/exe）放这里由网关按 /downloads/<file> 下发。
	if err := os.MkdirAll(filepath.Join(opts.StateDir, "downloads"), 0o755); err != nil {
		return err
	}

	webPkg, err := resolveWebPackage(opts.WebPackage, self)
	if err != nil {
		return err
	}
	if err := installWebAssets(webPkg, opts.WebDir(), out); err != nil {
		return err
	}

	if opts.NoSystemd {
		fmt.Fprintf(out, "\n未安装 systemd 单元（--no-systemd）。手动运行：\n  %s/bin/agent-go\n", opts.Prefix)
		fmt.Fprintf(out, "前端目录：%s（WS_STATIC_DIR）\n", opts.WebDir())
		return nil
	}

	unitPath := opts.UnitPath()
	fmt.Fprintf(out, "==> 写入 systemd 单元 %s\n", unitPath)
	if err := os.MkdirAll(filepath.Dir(unitPath), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(unitPath, []byte(opts.UnitFile()), 0o644); err != nil {
		return fmt.Errorf("写 systemd 单元: %w", err)
	}
	if err := systemctl(opts, out, "daemon-reload"); err != nil {
		return err
	}
	if err := systemctl(opts, out, "enable", "autoai"); err != nil {
		return err
	}
	if !opts.NoStart {
		if err := systemctl(opts, out, "restart", "autoai"); err != nil {
			return err
		}
	}

	fmt.Fprintf(out, "\n安装完成。下一步：\n")
	fmt.Fprintf(out, "  1. 编辑 %s/agent.env（至少 DATABASE_URL；AUTH_PUBLIC_URL 对外域名；AUTOAI_HTTP_ORIGIN 终端可达明文 HTTP）\n", opts.ConfDir)
	scopeFlag := ""
	journalFlag := "-u autoai"
	if opts.Scope == ScopeUser {
		scopeFlag = " --user"
		journalFlag = "--user -u autoai"
	}
	if opts.NoStart {
		fmt.Fprintf(out, "  2. systemctl%s restart autoai\n", scopeFlag)
		fmt.Fprintf(out, "  3. journalctl %s -f\n\n", journalFlag)
	} else {
		fmt.Fprintf(out, "  2. journalctl %s -f\n\n", journalFlag)
	}
	if opts.Scope == ScopeUser {
		fmt.Fprintf(out, "当前是用户态安装（端口 %d）。想让它常驻（退出登录也在跑）：\n", opts.Port())
		fmt.Fprintf(out, "  loginctl enable-linger %s\n\n", currentUserName())
	}
	fmt.Fprint(out, opts.lowPortHint())
	fmt.Fprintf(out, "\n默认 WS_PORT=%d + WS_TLS=1：证书缺失时首次启动会在 %s/certs 自签一份；\n", opts.Port(), opts.ConfDir)
	fmt.Fprintf(out, "自有证书请设置 WS_TLS_CERT / WS_TLS_KEY。\n")
	fmt.Fprintf(out, "前端：%s（WS_STATIC_DIR）；升级可再执行 autoai update --web <包>\n", opts.WebDir())
	fmt.Fprintf(out, "运行依赖（按需用系统包管理器安装）：bash / git / ripgrep，")
	fmt.Fprintf(out, "建议再装 nodejs（>=18）、python3、curl。\n")
	return nil
}

// Uninstall 停止并移除服务；--purge 时一并删除配置与数据。
func Uninstall(opts Options, out io.Writer) error {
	opts = normalize(opts)
	if opts.Scope == ScopeSystem && os.Geteuid() != 0 {
		return errors.New("卸载需要 root")
	}
	_ = systemctl(opts, out, "disable", "--now", "autoai")
	unitPath := opts.UnitPath()
	if err := os.Remove(unitPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	_ = systemctl(opts, out, "daemon-reload")
	if err := os.RemoveAll(opts.Prefix); err != nil {
		return err
	}
	if opts.Purge {
		if err := os.RemoveAll(opts.ConfDir); err != nil {
			return err
		}
		if err := os.RemoveAll(opts.StateDir); err != nil {
			return err
		}
		fmt.Fprintf(out, "已删除程序、配置与数据\n")
		return nil
	}
	fmt.Fprintf(out, "已删除程序；配置 %s 与数据 %s 保留（加 --purge 一并删除）\n", opts.ConfDir, opts.StateDir)
	return nil
}

func systemctl(opts Options, out io.Writer, args ...string) error {
	full := args
	if opts.Scope == ScopeUser {
		full = append([]string{"--user"}, args...)
	}
	cmd := exec.Command("systemctl", full...)
	cmd.Stdout = out
	cmd.Stderr = out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("systemctl %s: %w", strings.Join(full, " "), err)
	}
	return nil
}

func homeDir() string {
	if home := strings.TrimSpace(os.Getenv("HOME")); home != "" {
		return home
	}
	if current, err := user.Current(); err == nil && strings.TrimSpace(current.HomeDir) != "" {
		return current.HomeDir
	}
	return "."
}

// xdgDir 解析 XDG 目录：环境变量优先，其次 $HOME 下的默认相对路径。
func xdgDir(envName, fallback string) string {
	if dir := strings.TrimSpace(os.Getenv(envName)); dir != "" {
		return dir
	}
	return filepath.Join(homeDir(), fallback)
}

func currentUserName() string {
	if current, err := user.Current(); err == nil && strings.TrimSpace(current.Username) != "" {
		return strings.TrimSpace(current.Username)
	}
	return strings.TrimSpace(os.Getenv("USER"))
}

func copyExecutable(src, dst string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return fmt.Errorf("读取当前可执行文件: %w", err)
	}
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, data, 0o755); err != nil {
		return fmt.Errorf("写入 %s: %w", tmp, err)
	}
	if err := os.Rename(tmp, dst); err != nil {
		return fmt.Errorf("替换 %s: %w", dst, err)
	}
	return nil
}

func sameFile(a, b string) bool {
	absA, errA := filepath.Abs(a)
	absB, errB := filepath.Abs(b)
	if errA != nil || errB != nil {
		return false
	}
	return absA == absB
}
