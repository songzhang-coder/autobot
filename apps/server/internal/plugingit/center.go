package plugingit

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strconv"
	"strings"
	"time"

	"autoai/agent/internal/agentloop/plugins"
	"autoai/agent/internal/desktop"
	"autoai/agent/internal/gitlab"
)

// PlatformPluginName 已并入平台的原「plugin」插件名；商店与默认安装不再提供。
const PlatformPluginName = "plugin"

// MeInfo 当前用户的插件 GitLab 身份。
type MeInfo struct {
	Username  string `json:"username"`
	GitLabURL string `json:"gitlabUrl"`
	Group     string `json:"group"`
	Dir       string `json:"dir"`
}

// Me 当前用户插件 GitLab 账号摘要。
func (s *Service) Me(ctx context.Context, user string) (MeInfo, error) {
	if !s.Enabled() {
		return MeInfo{}, errors.New("插件 GitLab 未配置")
	}
	acc, err := s.Account(ctx, user)
	if err != nil {
		return MeInfo{}, err
	}
	return MeInfo{
		Username:  acc.Username,
		GitLabURL: s.GitLabURL(),
		Group:     s.group,
		Dir:       plugins.WorkspaceDir,
	}, nil
}

// LocalClone 工作空间里一个插件克隆的 git 状态。
type LocalClone struct {
	Name    string   `json:"name"`
	Dirty   bool     `json:"dirty"`
	Ahead   int      `json:"ahead"`
	Behind  int      `json:"behind"`
	Changes []string `json:"changes,omitempty"`
}

// LocalStatus 当前终端上这个 bot 的 autoai-plugins/<botID>/* git 状态。
// fetch：force 立即 fetch；none 不联网；其它为 auto（脚本侧节流由终端侧 git 状态决定，此处 force/none/auto 透传）。
func (s *Service) LocalStatus(ctx context.Context, desk desktop.Desktop, botID, fetch string) ([]LocalClone, error) {
	if desk == nil {
		return nil, errors.New("工作环境未就绪")
	}
	mode := strings.TrimSpace(fetch)
	switch mode {
	case "1", "force":
		mode = "force"
	case "0", "none":
		mode = "none"
	default:
		mode = "auto"
	}
	script := localStatusScript(botID, mode)
	res, err := desk.Exec(ctx, desktop.ExecReq{Argv: []string{"bash", "-c", script}, Dir: ".", TimeoutMs: 180_000})
	if err != nil {
		return nil, err
	}
	if res.ExitCode != 0 && strings.TrimSpace(res.Stdout) == "" {
		msg := strings.TrimSpace(res.Stderr)
		if msg == "" {
			msg = "读取本地插件状态失败"
		}
		return nil, errors.New(msg)
	}
	return parseLocalStatus(res.Stdout), nil
}

func localStatusScript(botID, fetch string) string {
	// 每行：name\tdirty\tahead\tbehind；dirty=1/0。各插件目录并行采集。
	return fmt.Sprintf(`set +e
root=%q
[ -d "$root" ] || exit 0
fetch_mode=%q
tmpdir=$(mktemp -d)
trap 'rm -rf "$tmpdir"' EXIT
for d in "$root"/*/; do
  [ -d "$d/.git" ] || continue
  name=$(basename "$d")
  case "$name" in
    ''|*[!a-z0-9-]* ) continue ;;
  esac
  man="$d/.codex-plugin/plugin.json"
  [ -f "$man" ] || continue
  (
    dirty=0
    if [ -n "$(git -C "$d" status --porcelain 2>/dev/null)" ]; then dirty=1; fi
    if [ "$fetch_mode" = "force" ]; then
      git -C "$d" fetch -q 2>/dev/null
    elif [ "$fetch_mode" = "auto" ]; then
      fh="$d/.git/FETCH_HEAD"
      now=$(date +%%s)
      mtime=0
      if [ -f "$fh" ]; then mtime=$(stat -c %%Y "$fh" 2>/dev/null || stat -f %%m "$fh" 2>/dev/null || echo 0); fi
      if [ $((now - mtime)) -ge 60 ]; then git -C "$d" fetch -q 2>/dev/null; fi
    fi
    counts=$(git -C "$d" rev-list --left-right --count 'HEAD...@{u}' 2>/dev/null)
    ahead=0; behind=0
    set -- $counts
    if [ $# -eq 2 ]; then ahead=$1; behind=$2; fi
    printf '%%s\t%%s\t%%s\t%%s\n' "$name" "$dirty" "$ahead" "$behind"
  ) </dev/null >"$tmpdir/$name" 2>/dev/null &
done
wait
if [ -n "$(ls -A "$tmpdir" 2>/dev/null)" ]; then
  cat "$tmpdir"/*
fi
`, path.Join(plugins.WorkspaceDir, strings.TrimSpace(botID)), fetch)
}

func parseLocalStatus(stdout string) []LocalClone {
	var out []LocalClone
	for _, line := range strings.Split(stdout, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.Split(line, "\t")
		if len(parts) < 4 || !plugins.SafeName(parts[0]) {
			continue
		}
		ahead, _ := strconv.Atoi(parts[2])
		behind, _ := strconv.Atoi(parts[3])
		out = append(out, LocalClone{
			Name:   parts[0],
			Dirty:  parts[1] == "1",
			Ahead:  ahead,
			Behind: behind,
		})
	}
	return out
}

// userClient 以用户 PAT 访问 GitLab。
func (s *Service) userClient(ctx context.Context, user string) (*gitlab.Client, error) {
	acc, err := s.Account(ctx, user)
	if err != nil {
		return nil, err
	}
	return s.admin.WithToken(acc.Token), nil
}

// IsMaintainer 用户是否为插件群组 Maintainer（access_level >= 40）及以上。
func (s *Service) IsMaintainer(ctx context.Context, user string) (bool, error) {
	if !s.Enabled() {
		return false, nil
	}
	for _, m := range s.maintainers {
		if strings.EqualFold(strings.TrimSpace(m), strings.TrimSpace(user)) ||
			strings.EqualFold(Username(m), Username(user)) {
			return true, nil
		}
	}
	cli, err := s.userClient(ctx, user)
	if err != nil {
		return false, nil
	}
	u, err := cli.CurrentUser(ctx)
	if err != nil {
		return false, nil
	}
	level, ok, err := cli.GroupMemberAccess(ctx, s.group, u.ID)
	if err != nil || !ok {
		return false, nil
	}
	return level >= 40, nil
}

// ListMergeRequests 群组打开的合并请求一页。
func (s *Service) ListMergeRequests(ctx context.Context, user, query string, page int) (gitlab.MRPage, error) {
	if !s.Enabled() {
		return gitlab.MRPage{}, errors.New("插件 GitLab 未配置")
	}
	cli, err := s.userClient(ctx, user)
	if err != nil {
		return gitlab.MRPage{}, err
	}
	if page < 1 {
		page = 1
	}
	return cli.GroupMergeRequests(ctx, s.group, query, page, 50)
}

// MergeMergeRequest 合并；维护者。
func (s *Service) MergeMergeRequest(ctx context.Context, user string, projectID, iid int64) (gitlab.MergeRequest, error) {
	cli, err := s.userClient(ctx, user)
	if err != nil {
		return gitlab.MergeRequest{}, err
	}
	return cli.MergeMR(ctx, projectID, iid)
}

// CloseMergeRequest 关闭合并请求。
func (s *Service) CloseMergeRequest(ctx context.Context, user string, projectID, iid int64) (gitlab.MergeRequest, error) {
	cli, err := s.userClient(ctx, user)
	if err != nil {
		return gitlab.MergeRequest{}, err
	}
	return cli.CloseMR(ctx, projectID, iid)
}

// Archive 下架：归档商店仓库。target 为插件名或 project id。
func (s *Service) Archive(ctx context.Context, user, target string) (map[string]any, error) {
	if !s.Enabled() {
		return nil, errors.New("插件 GitLab 未配置")
	}
	cli, err := s.userClient(ctx, user)
	if err != nil {
		return nil, err
	}
	ref := strings.TrimSpace(target)
	if ref == "" {
		return nil, errors.New("缺少插件名或 project id")
	}
	if _, err := strconv.ParseInt(ref, 10, 64); err != nil {
		name := ref
		if !plugins.SafeName(name) {
			return nil, fmt.Errorf("插件名 %q 无效", name)
		}
		ref = s.group + "/" + RepoPath(name)
	}
	p, err := cli.ArchiveProject(ctx, ref)
	if err != nil {
		return nil, err
	}
	s.invalidateStore(PluginName(p.Path))
	return map[string]any{"name": PluginName(p.Path), "archived": p.Archived}, nil
}

// SubmitMergeRequest 在工作空间插件克隆上提交并尝试推 main；被拒则建 MR 分支。
// 返回推送说明或 MR 链接。
func (s *Service) SubmitMergeRequest(ctx context.Context, desk desktop.Desktop, user, botID, name, title string) (string, error) {
	if desk == nil {
		return "", errors.New("工作环境未就绪")
	}
	if !plugins.SafeName(name) {
		return "", fmt.Errorf("插件名 %q 无效", name)
	}
	title = strings.TrimSpace(title)
	if title == "" {
		return "", errors.New("缺少标题")
	}
	acc, err := s.Account(ctx, user)
	if err != nil {
		return "", err
	}
	dir := plugins.PluginCloneDir(botID, name)
	if err := execOK(ctx, desk, "git", "-C", dir, "add", "-A"); err != nil {
		return "", err
	}
	identity := []string{}
	if email := gitConfig(ctx, desk, dir, "user.email"); email == "" {
		identity = []string{"-c", "user.name=" + acc.Username, "-c", "user.email=" + acc.Username + "@autoai.local"}
	}
	commitArgv := append([]string{"git", "-C", dir}, identity...)
	commitArgv = append(commitArgv, "commit", "-q", "-m", title)
	_ = execOK(ctx, desk, commitArgv...) // 无改动时 commit 失败可忽略，仍尝试推送
	if err := execOK(ctx, desk, "git", "-C", dir, "push", "origin", "HEAD:main"); err == nil {
		return fmt.Sprintf("已推到 %s/%s 的 main", s.group, RepoPath(name)), nil
	}
	branch := fmt.Sprintf("mr/%s-%s", acc.Username, time.Now().UTC().Format("20060102150405"))
	res, err := desk.Exec(ctx, desktop.ExecReq{
		Argv: []string{"git", "-C", dir, "push",
			"-o", "merge_request.create",
			"-o", "merge_request.target=main",
			"-o", "merge_request.title=" + title,
			"-o", "merge_request.remove_source_branch",
			"origin", "HEAD:refs/heads/" + branch,
		},
		Dir:       ".",
		TimeoutMs: 120_000,
	})
	if err != nil {
		return "", err
	}
	combined := res.Stderr + res.Stdout
	if res.ExitCode != 0 {
		msg := strings.TrimSpace(combined)
		if msg == "" {
			msg = "推送合并请求失败"
		}
		return "", errors.New(msg)
	}
	if i := strings.Index(combined, "http"); i >= 0 {
		rest := combined[i:]
		end := strings.IndexAny(rest, " \n\r\t")
		if end < 0 {
			end = len(rest)
		}
		url := strings.TrimRight(rest[:end], ".,)")
		if strings.Contains(url, "/merge_requests/") {
			return url, nil
		}
	}
	return "已创建合并请求分支 " + branch, nil
}

func gitConfig(ctx context.Context, desk desktop.Desktop, dir, key string) string {
	res, err := desk.Exec(ctx, desktop.ExecReq{
		Argv:      []string{"git", "-C", dir, "config", key},
		Dir:       ".",
		TimeoutMs: 15_000,
	})
	if err != nil || res.ExitCode != 0 {
		return ""
	}
	return strings.TrimSpace(res.Stdout)
}

// FilterStoreName 商店是否应隐藏该插件名（平台内置生命周期，不再作为插件上架）。
func FilterStoreName(name string) bool {
	return name == PlatformPluginName
}

// EnsureNotPlatformPlugin 安装/创建时拒绝平台保留名。
func EnsureNotPlatformPlugin(name string) error {
	if name == PlatformPluginName {
		return fmt.Errorf("%s 已并入平台，不可再作为插件安装", PlatformPluginName)
	}
	return nil
}
