package linuxhost

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"autoai/agent/internal/desktop"
)

const (
	cpuLimit         = "2"
	memoryLimit      = "8g"
	guestWorkspace   = "/home/autoai"
	guestCursorAgent = "/opt/autoai/cursor-agent"
	desktopUID       = 1000
	desktopGID       = 1000
)

type containerEnv struct {
	displayNum       int
	chromeCDPPort    int
	sitePublishPort  int
	sitePublishPorts []int
	sitePublishHost  string
	runtimeToken     string
}

type runningContainer struct {
	name             string
	userDir          string
	chromeCDPPort    int
	sitePublishPort  int
	sitePublishPorts []int
	runtimeToken     string
	publishHost      string
	reused           bool
}

func hostCursorAgentRoot(agentsRoot string) string {
	return filepath.Join(filepath.Clean(strings.TrimSpace(agentsRoot)), "cursor-agent")
}

// prepareWorkspaceVolume 建挂载根并把属主交给容器用户。只动挂载根。
func prepareWorkspaceVolume(userDir string) error {
	if err := os.MkdirAll(userDir, 0o755); err != nil {
		return err
	}
	return chownWorkspaceRoot(userDir)
}

func desktopOwns(info os.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == desktopUID && int(st.Gid) == desktopGID
}

// lchown 是 os.Lchown 的可替换入口（仅测试注入用）；生产路径默认调用 os.Lchown，
// 失败时仍按原样返回错误，不吞掉 chown 失败。
var lchown = os.Lchown

func chownWorkspaceRoot(userDir string) error {
	info, err := os.Lstat(userDir)
	if err != nil {
		return err
	}
	if desktopOwns(info) {
		return nil
	}
	if err := lchown(userDir, desktopUID, desktopGID); err != nil {
		return fmt.Errorf("workspace %s: %w", userDir, err)
	}
	return nil
}

func inspectContainerEnv(name string) (containerEnv, bool) {
	out, err := exec.Command("docker", "inspect", "-f",
		`{{range .Config.Env}}{{println .}}{{end}}`, name).CombinedOutput()
	if err != nil {
		return containerEnv{}, false
	}
	var env containerEnv
	atoi := func(v string) int {
		n, _ := strconv.Atoi(strings.TrimSpace(v))
		return n
	}
	for _, line := range strings.Split(string(out), "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		switch key {
		case "DISPLAY_NUM":
			env.displayNum = atoi(value)
		case "CHROME_CDP_PORT":
			env.chromeCDPPort = atoi(value)
		case "AUTOAI_SITE_PUBLISH_PORT":
			env.sitePublishPort = atoi(value)
		case "AUTOAI_SITE_PUBLISH_PORTS":
			env.sitePublishPorts = parsePortList(value)
		case "AUTOAI_SITE_PUBLISH_HOST":
			env.sitePublishHost = strings.TrimSpace(value)
		case "AUTOAI_RUNTIME_TOKEN":
			env.runtimeToken = strings.TrimSpace(value)
		}
	}
	if env.displayNum <= 0 {
		env.displayNum = 1
	}
	if env.chromeCDPPort <= 0 {
		env.chromeCDPPort = defaultChromeCDPPort
	}
	if len(env.sitePublishPorts) == 0 && env.sitePublishPort > 0 {
		env.sitePublishPorts = []int{env.sitePublishPort}
	}
	if env.sitePublishPort <= 0 && len(env.sitePublishPorts) > 0 {
		env.sitePublishPort = env.sitePublishPorts[0]
	}
	return env, env.sitePublishPort > 0 || env.runtimeToken != "" || len(env.sitePublishPorts) > 0
}

func parsePortList(raw string) []int {
	var out []int
	seen := map[int]struct{}{}
	for _, tok := range strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ' ' || r == ';'
	}) {
		n, err := strconv.Atoi(strings.TrimSpace(tok))
		if err != nil || n <= 0 {
			continue
		}
		if _, ok := seen[n]; ok {
			continue
		}
		seen[n] = struct{}{}
		out = append(out, n)
	}
	return out
}

func formatPortList(ports []int) string {
	if len(ports) == 0 {
		return ""
	}
	parts := make([]string, 0, len(ports))
	for _, p := range ports {
		if p > 0 {
			parts = append(parts, strconv.Itoa(p))
		}
	}
	return strings.Join(parts, ",")
}

// publishPortsCovered 容器已映射口是否覆盖所需口。
func publishPortsCovered(have, want []int) bool {
	if len(want) == 0 {
		return true
	}
	set := map[int]struct{}{}
	for _, p := range have {
		if p > 0 {
			set[p] = struct{}{}
		}
	}
	for _, p := range want {
		if p <= 0 {
			continue
		}
		if _, ok := set[p]; !ok {
			return false
		}
	}
	return true
}

// shouldCreateDesktopContainer 仅在还没有该用户容器时创建。
func shouldCreateDesktopContainer(exists bool) bool {
	return !exists
}

func containerExists(name string) bool {
	return exec.Command("docker", "inspect", "--format", "{{.Id}}", name).Run() == nil
}

func containerRunning(name string) bool {
	out, err := exec.Command("docker", "inspect", "-f", "{{.State.Running}}", name).CombinedOutput()
	if err != nil {
		return false
	}
	return strings.TrimSpace(string(out)) == "true"
}

// containerHomeSource 容器 /home/autoai 的宿主机源路径。
func containerHomeSource(name string) string {
	out, err := exec.Command("docker", "inspect", "-f",
		`{{range .Mounts}}{{if eq .Destination "/home/autoai"}}{{.Source}}{{end}}{{end}}`, name).CombinedOutput()
	if err != nil {
		return ""
	}
	return filepath.Clean(strings.TrimSpace(string(out)))
}

func removeDesktopContainer(ctx context.Context, name string) {
	if strings.TrimSpace(name) == "" || !containerExists(name) {
		return
	}
	_ = stopContainer(ctx, name)
	removeContainer(ctx, name)
}

func startExistingContainer(ctx context.Context, name string) error {
	out, err := exec.CommandContext(ctx, "docker", "start", name).CombinedOutput()
	if err != nil {
		return fmt.Errorf("docker start %s: %w: %s", name, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// startExistingDesktop 已有容器：停着则 start，已在跑则沿用；令牌用容器里的。
func startExistingDesktop(ctx context.Context, name, userDir, fallbackToken string) (*runningContainer, error) {
	if !containerRunning(name) {
		if err := startExistingContainer(ctx, name); err != nil {
			return nil, err
		}
	}
	if err := ensureContainerOnDeskNetwork(ctx, name); err != nil {
		return nil, err
	}
	env, _ := inspectContainerEnv(name)
	token := strings.TrimSpace(env.runtimeToken)
	if token == "" {
		token = strings.TrimSpace(fallbackToken)
	}
	return &runningContainer{
		name:             name,
		userDir:          userDir,
		chromeCDPPort:    env.chromeCDPPort,
		sitePublishPort:  env.sitePublishPort,
		sitePublishPorts: env.sitePublishPorts,
		runtimeToken:     token,
		publishHost:      env.sitePublishHost,
		reused:           true,
	}, nil
}

// startOrReuseContainer 没有容器才 docker run；已有则只 start。删除只走 Destroy。
func startOrReuseContainer(ctx context.Context, userID, flavor, userDir, agentsRoot string, loopbackPort int, token, publishHostHint string, publishPorts []int) (*runningContainer, error) {
	return startOrReuseContainerWithURL(ctx, userID, flavor, userDir, agentsRoot, loopbackPort, token, publishHostHint, "", publishPorts)
}

// deskContainerTarget 算出云桌面的家目录与容器名；scope 空时退到旧的按用户命名。
func deskContainerTarget(userID, flavor, scope, userDir string) (workDir, name string) {
	return workspaceDirScoped(userDir, flavor, scope), containerNameScoped(userID, flavor, scope)
}

// startOrReuseContainerWithURL 同 startOrReuseContainer；runtimeURL 非空时优先使用（Worker 由网关下发）。
// publishPorts 为该用户已申请的预览口，全部 -p 进容器；令牌与家目录一致且口已覆盖则复用。
func startOrReuseContainerWithURL(ctx context.Context, userID, flavor, userDir, agentsRoot string, loopbackPort int, token, publishHostHint, runtimeURL string, publishPorts []int) (*runningContainer, error) {
	return startOrReuseContainerScopedWithURL(ctx, userID, flavor, "", userDir, agentsRoot, loopbackPort, token, publishHostHint, runtimeURL, publishPorts)
}

// startOrReuseContainerScopedWithURL 同 startOrReuseContainerWithURL；scope 非空时容器名、家目录都带这个助手范围，且不拆旧名容器。
func startOrReuseContainerScopedWithURL(ctx context.Context, userID, flavor, scope, userDir, agentsRoot string, loopbackPort int, token, publishHostHint, runtimeURL string, publishPorts []int) (*runningContainer, error) {
	flavor = normalizeFlavor(flavor)
	workDir, name := deskContainerTarget(userID, flavor, scope, userDir)
	if err := prepareWorkspaceVolume(workDir); err != nil {
		return nil, err
	}
	cursorAgent := hostCursorAgentRoot(agentsRoot)
	if err := os.MkdirAll(cursorAgent, 0o755); err != nil {
		return nil, err
	}
	deskGateway, err := EnsureDeskNetwork(ctx)
	if err != nil {
		return nil, err
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, fmt.Errorf("runtime token is required")
	}
	publishPorts = normalizePublishPorts(publishPorts)

	// 品类拆分前的旧名容器一律拆除，只保留 autoai-desk-{flavor}-{user}；带助手范围的容器不动旧名。
	if flavor == desktop.PlatformFlavorUbuntu && strings.TrimSpace(scope) == "" {
		removeDesktopContainer(ctx, legacyContainerName(userID))
	}

	if containerExists(name) {
		env, _ := inspectContainerEnv(name)
		homeOK := containerHomeSource(name) == filepath.Clean(workDir)
		tokenOK := strings.TrimSpace(env.runtimeToken) == token
		havePorts := env.sitePublishPorts
		if len(havePorts) == 0 {
			havePorts = inspectPublishedHostPorts(name)
		}
		if desktopReuseOK(homeOK, tokenOK, containerStartable(name), havePorts, publishPorts) {
			rc, err := startExistingDesktop(ctx, name, workDir, token)
			if err == nil {
				return rc, nil
			}
		}
		removeDesktopContainer(ctx, name)
	}

	if strings.TrimSpace(runtimeURL) == "" {
		runtimeURL = resolveDeskRuntimeURL(userID, loopbackPort, deskGateway)
	}
	rc, err := createDesktopContainer(ctx, name, userID, flavor, workDir, cursorAgent, runtimeURL, token, publishHostHint, publishPorts)
	if err != nil && containerExists(name) {
		env, _ := inspectContainerEnv(name)
		homeOK := containerHomeSource(name) == filepath.Clean(workDir)
		tokenOK := strings.TrimSpace(env.runtimeToken) == token
		havePorts := env.sitePublishPorts
		if len(havePorts) == 0 {
			havePorts = inspectPublishedHostPorts(name)
		}
		if desktopReuseOK(homeOK, tokenOK, containerStartable(name), havePorts, publishPorts) {
			return startExistingDesktop(ctx, name, workDir, token)
		}
		return nil, err
	}
	return rc, err
}

// desktopReuseOK 令牌与家目录一致、可 start，且已映射口覆盖所需预览口。
func desktopReuseOK(homeOK, tokenOK, startable bool, havePorts, wantPorts []int) bool {
	if !homeOK || !tokenOK || !startable {
		return false
	}
	return publishPortsCovered(havePorts, wantPorts)
}

func normalizePublishPorts(ports []int) []int {
	seen := map[int]struct{}{}
	var out []int
	for _, p := range ports {
		if p <= 0 {
			continue
		}
		if _, ok := seen[p]; ok {
			continue
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	return out
}

func createDesktopContainer(ctx context.Context, name, userID, flavor, workDir, cursorAgent, runtimeURL, token, publishHostHint string, publishPorts []int) (*runningContainer, error) {
	publishHost := strings.TrimSpace(publishHostHint)
	if publishHost == "" {
		publishHost = sitePublishHost()
	}
	displayNum := 1
	image := imageForFlavor(flavor)
	chromeCDPPort := defaultChromeCDPPort
	publishPorts = normalizePublishPorts(publishPorts)

	args := []string{
		"run", "-d",
		"--init",
		"--name", name,
		"--network", deskNetworkName,
		"--label", "autoai.desktop=1",
		"--label", "autoai.user=" + userID,
		"--label", "autoai.flavor=" + normalizeFlavor(flavor),
		"-v", workDir + ":" + guestWorkspace,
		"-v", cursorAgent + ":" + guestCursorAgent + ":ro",
		"--security-opt", "seccomp=unconfined",
		"--device", "/dev/fuse",
		"--cap-add", "SYS_ADMIN",
		"-e", "TZ=Asia/Shanghai",
		"-e", "GEOMETRY=1280x800",
		"-e", "DISPLAY_NUM=" + strconv.Itoa(displayNum),
		"-e", "CHROME_CDP_PORT=" + strconv.Itoa(chromeCDPPort),
		"-e", "AUTOAI_RUNTIME_URL=" + runtimeURL,
		"-e", "AUTOAI_RUNTIME_TOKEN=" + token,
		"-e", "AUTOAI_CJK_FONT=/usr/share/fonts/truetype/autoai/CJKSans.ttc",
		"-e", "AUTOAI_ROOTLESS_DOCKER=1",
		"-e", "AUTOAI_RC_WEBRTC=0",
		"--cpus", cpuLimit,
		"-m", memoryLimit,
	}
	for _, p := range publishPorts {
		args = append(args, "-p", fmt.Sprintf("0.0.0.0:%d:%d", p, p))
	}
	primary := 0
	if len(publishPorts) > 0 {
		primary = publishPorts[0]
		args = append(args,
			"-e", "AUTOAI_SITE_PUBLISH_PORT="+strconv.Itoa(primary),
			"-e", "AUTOAI_SITE_PUBLISH_PORTS="+formatPortList(publishPorts),
		)
	}
	if publishHost != "" {
		args = append(args, "-e", "AUTOAI_SITE_PUBLISH_HOST="+publishHost)
	}
	args = append(args, image)

	out, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		removeContainer(ctx, name)
		if strings.Contains(msg, "Unable to find image") || strings.Contains(msg, "pull access denied") {
			// 仓库不发布 autoai/user-desktop，镜像要在运行 Docker 的机器上自行构建；原始报错看不出该怎么办。
			return nil, fmt.Errorf("找不到云桌面镜像 %s，无法创建 Ubuntu 云桌面；可在运行 Docker 的机器上于仓库根目录执行 bash scripts/build-user-desktop.sh --local 构建该镜像，或改用「添加本机」接入一台运行 autoai-runtime 的机器: %w: %s", image, err, msg)
		}
		if reason := dockerUnavailableReason(err, out); reason != "" {
			// 网络信息已缓存后 Docker 才停掉或失去权限时，失败会发生在 docker run。
			return nil, fmt.Errorf("Docker 不可用（%s），无法创建 Ubuntu 云桌面；可以改用「添加本机」接入一台运行 autoai-runtime 的机器: %w: %s", reason, err, msg)
		}
		return nil, fmt.Errorf("docker run desktop: %w: %s", err, msg)
	}
	return &runningContainer{
		name:             name,
		userDir:          workDir,
		chromeCDPPort:    chromeCDPPort,
		sitePublishPort:  primary,
		sitePublishPorts: publishPorts,
		runtimeToken:     token,
		publishHost:      publishHost,
	}, nil
}

func stopContainer(ctx context.Context, name string) error {
	if strings.TrimSpace(name) == "" {
		return nil
	}
	return exec.CommandContext(ctx, "docker", "stop", "-t", "5", name).Run()
}

func removeContainer(ctx context.Context, name string) {
	_ = exec.CommandContext(ctx, "docker", "rm", "-f", name).Run()
}

func pullImage(ctx context.Context, image string) error {
	image = strings.TrimSpace(image)
	if image == "" {
		return fmt.Errorf("image required")
	}
	out, err := exec.CommandContext(ctx, "docker", "pull", image).CombinedOutput()
	if err != nil {
		return fmt.Errorf("docker pull %s: %w: %s", image, err, strings.TrimSpace(string(out)))
	}
	return nil
}
