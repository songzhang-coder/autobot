package desktop

import (
	"fmt"
	"strings"
)

// installSHSections 把安装脚本模板按用途拆成四段：参数与探测、依赖与下载、macOS 打包与配置、安装与重启。
// 只有第 1 段含 %q 占位（ORIGIN / WS_URL / TOKEN），其余是纯常量；顺序拼接即完整脚本。
// 改模板必须保持拼接输出不变：runtime_install_sh_sections_test.go 用固定输入的行数与 sha256 钉住。
func installSHSections(origin, wsURL, token string) []string {
	// 每段各自过一次 Sprintf：第 1 段有 3 个 %q 占位，其余段落为转义的字面 %%s / %%{http_code} 等。
	// 拆分前是整串一次 Sprintf，逐段同参格式化得到的字节与之完全一致（见 sections_test 的 sha256 断言）。
	return []string{
		fmt.Sprintf(installSHPreamble, origin, wsURL, token),
		fmt.Sprintf(installSHLinuxDepsAndDownload),
		fmt.Sprintf(installSHMacAppAndConfig),
		fmt.Sprintf(installSHInstallAndRestart),
	}
}

func renderInstallSH(origin, wsURL, token string) string {
	return strings.Join(installSHSections(origin, wsURL, token), "")
}
