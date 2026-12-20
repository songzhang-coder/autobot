package plugingit

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"sort"
	"strings"
	"time"

	"autoai/agent/internal/agentloop/plugins"
	"autoai/agent/internal/common/store"
	"autoai/agent/internal/desktop"
)

// 已装插件 = 数据库 bot_plugins 里的行（插件名、版本、commit、声明文件），按 bot 独立。
// 安装、更新、卸载只改这个 bot 的行；工作空间按该 bot 对齐到 autoai-plugins/<botID>/<name>/。
// 对齐只看安装状态，插件目录里的文件改动由用户自己管理。

// mainBranch 商店版本所在分支。
const mainBranch = "main"

// autoUpdateInterval 同一用户两次检查自动更新插件的最短间隔。
const autoUpdateInterval = 5 * time.Minute

// syncRetryInterval 对齐失败后同一终端再次尝试的最短间隔。
const syncRetryInterval = time.Minute

// seedRetryInterval 初始安装失败后同一用户再次尝试的最短间隔。
const seedRetryInterval = time.Minute

// InstalledStore 已装插件与 GitLab 账号的数据库读写（*store.Store）。
type InstalledStore interface {
	ListBotPlugins(ctx context.Context, user, botID string) ([]store.UserPlugin, error)
	PutBotPlugin(ctx context.Context, user, botID string, p store.UserPlugin) error
	DeleteBotPlugin(ctx context.Context, user, botID, name string) (bool, error)
	BotPluginsSeeded(ctx context.Context, botID string) (bool, error)
	MarkBotPluginsSeeded(ctx context.Context, user, botID string) error
	InheritLegacyPlugins(ctx context.Context, user, botID string) (bool, error)
	ListBotIDsForTerminal(ctx context.Context, user, terminal string) ([]string, error)
	GetUserGitLabAccount(ctx context.Context, user string) (store.UserGitLabAccount, bool, error)
	PutUserGitLabAccount(ctx context.Context, user string, acc store.UserGitLabAccount) error
	DeleteUserGitLabAccount(ctx context.Context, user string) error
}

// Fetch 取商店里插件 main 分支最新提交的声明文件并校验。
func (s *Service) Fetch(ctx context.Context, name string) (store.UserPlugin, error) {
	if !plugins.SafeName(name) {
		return store.UserPlugin{}, fmt.Errorf("插件名 %q 无效", name)
	}
	project := s.group + "/" + RepoPath(name)
	commit, err := s.admin.BranchCommit(ctx, project, mainBranch)
	if err != nil {
		return store.UserPlugin{}, fmt.Errorf("商店里没有插件 %s: %w", name, err)
	}
	tree, err := s.admin.TreeFiles(ctx, project, commit)
	if err != nil {
		return store.UserPlugin{}, fmt.Errorf("读取插件 %s 的文件列表: %w", name, err)
	}
	files, pkg, err := plugins.Collect(tree, func(rel string) ([]byte, error) {
		return s.admin.RawFile(ctx, project, commit, rel, 1<<20)
	})
	if err != nil {
		return store.UserPlugin{}, fmt.Errorf("插件 %s: %w", name, err)
	}
	if pkg.Name != name {
		return store.UserPlugin{}, fmt.Errorf("插件 %s 的清单 name 为 %q", name, pkg.Name)
	}
	return store.UserPlugin{
		Name: name, Version: pkg.Manifest.Version, Commit: commit,
		AutoUpdate: pkg.Manifest.AutoAI.AutoUpdate, Files: files,
	}, nil
}

// Install 给这个 bot 安装或更新到商店最新版本：写数据库，返回新的已装记录。
func (s *Service) Install(ctx context.Context, user, botID, name string) (store.UserPlugin, error) {
	if err := EnsureNotPlatformPlugin(name); err != nil {
		return store.UserPlugin{}, err
	}
	if strings.TrimSpace(botID) == "" {
		return store.UserPlugin{}, errors.New("bot 必填")
	}
	p, err := s.Fetch(ctx, name)
	if err != nil {
		return store.UserPlugin{}, err
	}
	if err := s.rows.PutBotPlugin(ctx, user, botID, p); err != nil {
		return store.UserPlugin{}, err
	}
	return p, nil
}

// Update 这个 bot 的已装插件更新到商店最新版本。
func (s *Service) Update(ctx context.Context, user, botID, name string) (store.UserPlugin, error) {
	if _, ok, err := s.installed(ctx, user, botID, name); err != nil {
		return store.UserPlugin{}, err
	} else if !ok {
		return store.UserPlugin{}, fmt.Errorf("还没有安装 %s", name)
	}
	return s.Install(ctx, user, botID, name)
}

// Uninstall 从数据库删除这个 bot 的已装插件。
func (s *Service) Uninstall(ctx context.Context, user, botID, name string) error {
	if !plugins.SafeName(name) {
		return fmt.Errorf("插件名 %q 无效", name)
	}
	ok, err := s.rows.DeleteBotPlugin(ctx, user, botID, name)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("还没有安装 %s", name)
	}
	return nil
}

// RemoveClone 删除这个 bot 在终端工作空间里的插件目录。
func RemoveClone(ctx context.Context, desk desktop.Desktop, botID, name string) error {
	if !plugins.SafeName(name) || strings.TrimSpace(botID) == "" {
		return fmt.Errorf("插件名 %q 无效", name)
	}
	return desk.Remove(ctx, plugins.PluginCloneDir(botID, name))
}

// latestTTL 商店最新提交的缓存时长：插件中心打开「本地」时在这段时间内看到商店新发布的版本。
const latestTTL = 10 * time.Second

type latestEntry struct {
	commit string
	at     time.Time
}

// LatestCommit 商店里插件 main 分支的最新提交（缓存 latestTTL）。
func (s *Service) LatestCommit(ctx context.Context, name string) (string, error) {
	now := time.Now()
	if v, ok := s.latest.Load(name); ok {
		if e := v.(latestEntry); now.Sub(e.at) < latestTTL {
			return e.commit, nil
		}
	}
	commit, err := s.admin.BranchCommit(ctx, s.group+"/"+RepoPath(name), mainBranch)
	if err != nil {
		return "", err
	}
	s.latest.Store(name, latestEntry{commit: commit, at: now})
	return commit, nil
}

func (s *Service) installed(ctx context.Context, user, botID, name string) (store.UserPlugin, bool, error) {
	rows, err := s.rows.ListBotPlugins(ctx, user, botID)
	if err != nil {
		return store.UserPlugin{}, false, err
	}
	for _, r := range rows {
		if r.Name == name {
			return r, true, nil
		}
	}
	return store.UserPlugin{}, false, nil
}

// SyncFailures 这个 bot 在该终端上次对齐失败的插件 → 原因。
func (s *Service) SyncFailures(user, botID, terminal string) map[string]string {
	return s.syncs.failures(user + "|" + strings.TrimSpace(botID) + "|" + strings.TrimSpace(terminal))
}

// ListBotPlugins 这个 bot 的已装插件（内核解析的来源）。第一次读取时承接尚未迁走的全局安装，或装上商店默认插件。
func (s *Service) ListBotPlugins(ctx context.Context, user, botID string) ([]store.UserPlugin, error) {
	if strings.TrimSpace(botID) == "" {
		return nil, nil
	}
	if err := s.ensureSeeded(ctx, user, botID); err != nil {
		slog.Warn("plugin seed failed", "user", user, "bot", botID, "err", err)
	}
	return s.rows.ListBotPlugins(ctx, user, botID)
}

// ensureSeeded 这个 bot 还没做过初始安装时：先承接该用户尚未迁走的全局插件与设置，否则装上商店默认插件。
// 顺带卸掉已并入平台的「plugin」插件存量。
func (s *Service) ensureSeeded(ctx context.Context, user, botID string) error {
	botID = strings.TrimSpace(botID)
	if !s.Enabled() || botID == "" || s.seeds.done(botID) {
		return nil
	}
	defer s.seeds.lock(botID)()
	if s.seeds.done(botID) || !s.seeds.due(botID, time.Now()) {
		return nil
	}
	if _, err := s.rows.DeleteBotPlugin(ctx, user, botID, PlatformPluginName); err != nil {
		slog.Warn("retire platform plugin record", "user", user, "bot", botID, "err", err)
	}
	if _, err := s.rows.InheritLegacyPlugins(ctx, user, botID); err != nil {
		return err
	}
	seeded, err := s.rows.BotPluginsSeeded(ctx, botID)
	if err != nil {
		return err
	}
	if !seeded {
		if err := s.seed(ctx, user, botID); err != nil {
			s.seeds.fail(botID, time.Now())
			return err
		}
		if err := s.rows.MarkBotPluginsSeeded(ctx, user, botID); err != nil {
			return err
		}
	}
	s.seeds.finish(botID)
	return nil
}

// Sync 对齐绑定到这台终端的每个 bot 的已装插件。
func (s *Service) Sync(ctx context.Context, user string, desk desktop.Desktop) error {
	if desk == nil {
		return nil
	}
	ids, err := s.rows.ListBotIDsForTerminal(ctx, user, desk.Target().Key())
	if err != nil {
		return err
	}
	var first error
	for _, botID := range ids {
		if err := s.SyncBot(ctx, user, botID, desk); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// SyncBot 让终端工作空间与这个 bot 的已装插件对齐：已装集合没变且上次全部成功时直接返回。
func (s *Service) SyncBot(ctx context.Context, user, botID string, desk desktop.Desktop) error {
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return nil
	}
	defer s.syncs.lock(user + "|" + botID)()
	started := time.Now()
	_ = RemoveClone(ctx, desk, botID, PlatformPluginName)
	rows, err := s.ListBotPlugins(ctx, user, botID)
	if err != nil {
		return err
	}
	key := user + "|" + botID + "|" + desk.Target().Key()
	fp := fingerprint(rows)
	if !s.syncs.due(key, fp, time.Now()) {
		return nil
	}
	if s.syncs.autoUpdateDue(botID, time.Now()) {
		desktop.ReportProgress(ctx, "检查插件自动更新")
		rows = s.autoUpdate(ctx, user, botID, rows)
		fp = fingerprint(rows)
	}
	if len(rows) == 0 {
		desktop.ReportProgress(ctx, "工作区无已装插件")
		s.syncs.record(key, fp, nil, time.Now())
		return nil
	}
	desktop.ReportProgress(ctx, fmt.Sprintf("同步插件（%d 个）", len(rows)))
	osName := terminalOS(desk)
	heads := listCloneHeads(ctx, desk, botID)
	failed := map[string]string{}
	aligned := 0
	for _, row := range rows {
		pkg, err := plugins.Load(row.Files)
		if err != nil {
			failed[row.Name] = err.Error()
			desktop.ReportProgress(ctx, "插件 "+row.Name+" 加载失败")
			continue
		}
		if !pkg.Manifest.Supports(osName) {
			continue
		}
		if heads[row.Name] == row.Commit {
			continue
		}
		desktop.ReportProgress(ctx, "安装插件 "+row.Name)
		aligned++
		if err := s.align(ctx, desk, botID, row); err != nil {
			failed[row.Name] = err.Error()
			desktop.ReportProgress(ctx, "插件 "+row.Name+" 失败")
		}
	}
	excludeCaches(ctx, desk, botID)
	s.syncs.record(key, fp, failed, time.Now())
	slog.Info("plugin sync", "user", user, "bot", botID, "terminal", desk.Target().Key(), "plugins", len(rows), "aligned", aligned, "ms", time.Since(started).Milliseconds(), "ok", len(failed) == 0)
	if len(failed) > 0 {
		names := make([]string, 0, len(failed))
		for n := range failed {
			names = append(names, n)
		}
		sort.Strings(names)
		slog.Warn("plugin sync incomplete", "user", user, "bot", botID, "terminal", desk.Target().Key(), "plugins", names)
		parts := make([]string, 0, len(names))
		for _, n := range names {
			parts = append(parts, n+"："+failed[n])
		}
		msg := "插件同步未完成：" + strings.Join(parts, "；")
		desktop.ReportProgress(ctx, msg)
		return fmt.Errorf("%s", msg)
	}
	return nil
}

// listCloneHeads 一次在终端列出 autoai-plugins/<botID>/*/HEAD，避免逐插件 Read 往返。
func listCloneHeads(ctx context.Context, desk desktop.Desktop, botID string) map[string]string {
	script := fmt.Sprintf(`set -e
root=%q
[ -d "$root" ] || exit 0
for d in "$root"/*/; do
  [ -d "$d" ] || continue
  name=$(basename "$d")
  head=$(git -C "$d" rev-parse HEAD 2>/dev/null) || continue
  printf '%%s %%s\n' "$name" "$head"
done`, path.Join(plugins.WorkspaceDir, botID))
	res, err := desk.Exec(ctx, desktop.ExecReq{Argv: []string{"bash", "-c", script}, Dir: ".", TimeoutMs: 60_000})
	if err != nil || res.ExitCode != 0 {
		return nil
	}
	out := map[string]string{}
	for _, line := range strings.Split(res.Stdout, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		name, head, ok := strings.Cut(line, " ")
		if !ok || !plugins.SafeName(name) || !gitSHA.MatchString(strings.TrimSpace(head)) {
			continue
		}
		out[name] = strings.TrimSpace(head)
	}
	return out
}

// AlignInstalled 只对齐这个 bot 在工作空间里的这一个已装插件，不检查自动更新、也不动其它克隆。
func (s *Service) AlignInstalled(ctx context.Context, user, botID string, desk desktop.Desktop, name string) error {
	defer s.syncs.lock(user + "|" + botID)()
	row, ok, err := s.installed(ctx, user, botID, name)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("还没有安装 %s", name)
	}
	if err := s.align(ctx, desk, botID, row); err != nil {
		return err
	}
	s.syncs.clearFailure(user+"|"+botID+"|"+desk.Target().Key(), name)
	return nil
}

// align 插件目录不存在时克隆并停在 commit。
// 旧目录 autoai-plugins/<name> 与目标提交一致时，用它做本地克隆，随后把 origin 指到商店。
// 已有克隆与目标提交不同时，先把 origin 指到商店再 fetch，然后 reset 到目标提交。
func (s *Service) align(ctx context.Context, desk desktop.Desktop, botID string, row store.UserPlugin) error {
	dir := plugins.PluginCloneDir(botID, row.Name)
	head, err := cloneHead(ctx, desk, dir)
	if err != nil {
		if _, statErr := desk.Stat(ctx, dir); statErr == nil {
			return fmt.Errorf("%s 不是 git 克隆: %w", dir, err)
		}
		parent := path.Join(plugins.WorkspaceDir, botID)
		if err := desk.Mkdir(ctx, parent); err != nil {
			return err
		}
		legacy := path.Join(plugins.WorkspaceDir, row.Name)
		if legacyHead, lerr := cloneHead(ctx, desk, legacy); lerr == nil && legacyHead == row.Commit {
			if err := execOK(ctx, desk, "git", "clone", "-q", "--local", legacy, dir); err == nil {
				return s.pointOrigin(ctx, desk, dir, row.Name)
			}
		}
		if err := execOK(ctx, desk, "git", "clone", "-q", s.CloneURL(row.Name), dir); err != nil {
			return err
		}
		return execOK(ctx, desk, "git", "-C", dir, "reset", "-q", "--hard", row.Commit)
	}
	if head == row.Commit {
		return nil
	}
	if err := s.pointOrigin(ctx, desk, dir, row.Name); err != nil {
		return err
	}
	if err := fetchOrigin(ctx, desk, dir); err != nil && !commitPresent(ctx, desk, dir, row.Commit) {
		return err
	}
	return execOK(ctx, desk, "git", "-C", dir, "reset", "-q", "--hard", row.Commit)
}

// pointOrigin 把克隆的 origin 指到商店仓库，随后的 fetch 从商店 main 取目标提交。
func (s *Service) pointOrigin(ctx context.Context, desk desktop.Desktop, dir, name string) error {
	return execOK(ctx, desk, "git", "-C", dir, "remote", "set-url", "origin", s.CloneURL(name))
}

// fetchOrigin 强制更新 origin/main；并发 fetch 抢锁时删掉陈旧远程跟踪引用再取一次。
func fetchOrigin(ctx context.Context, desk desktop.Desktop, dir string) error {
	argv := []string{"git", "-C", dir, "fetch", "-q", "--force", "origin", "+refs/heads/main:refs/remotes/origin/main"}
	err := execOK(ctx, desk, argv...)
	if err == nil || !strings.Contains(err.Error(), "cannot lock ref") {
		return err
	}
	_ = execOK(ctx, desk, "git", "-C", dir, "update-ref", "-d", "refs/remotes/origin/main")
	return execOK(ctx, desk, argv...)
}

// commitPresent 本地对象库是否已有该 commit（并发 fetch 已取到时不必因锁失败而中断）。
func commitPresent(ctx context.Context, desk desktop.Desktop, dir, commit string) bool {
	res, err := desk.Exec(ctx, desktop.ExecReq{
		Argv:      []string{"git", "-C", dir, "cat-file", "-e", commit + "^{commit}"},
		Dir:       ".",
		TimeoutMs: 30_000,
	})
	return err == nil && res.ExitCode == 0
}

// seed 给这个 bot 初始安装商店默认插件；已装的保持不动。至少装上一个（或无可装）即算完成。
func (s *Service) seed(ctx context.Context, user, botID string) error {
	names, err := s.DefaultPlugins(ctx)
	if err != nil {
		return err
	}
	rows, err := s.rows.ListBotPlugins(ctx, user, botID)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, r := range rows {
		seen[r.Name] = true
	}
	attempted, installed := 0, 0
	for _, name := range names {
		if seen[name] {
			continue
		}
		seen[name] = true
		attempted++
		if _, err := s.Install(ctx, user, botID, name); err != nil {
			slog.Warn("plugin seed skipped", "user", user, "bot", botID, "plugin", name, "err", err)
			continue
		}
		installed++
	}
	if attempted > 0 && installed == 0 {
		return errors.New("初始安装插件全部失败")
	}
	return nil
}

// autoUpdate 声明 autoai.autoUpdate 的已装插件跟随商店 main：有新提交时更新数据库。
func (s *Service) autoUpdate(ctx context.Context, user, botID string, rows []store.UserPlugin) []store.UserPlugin {
	for i, row := range rows {
		if !row.AutoUpdate {
			continue
		}
		commit, err := s.LatestCommit(ctx, row.Name)
		if err != nil || commit == row.Commit {
			continue
		}
		p, err := s.Install(ctx, user, botID, row.Name)
		if err != nil {
			slog.Warn("plugin auto update failed", "user", user, "bot", botID, "plugin", row.Name, "err", err)
			continue
		}
		rows[i] = p
	}
	return rows
}

func fingerprint(rows []store.UserPlugin) string {
	parts := make([]string, 0, len(rows))
	for _, r := range rows {
		parts = append(parts, r.Name+"@"+r.Commit)
	}
	sort.Strings(parts)
	return strings.Join(parts, ",")
}

// terminalOS 终端系统：取设备上报值（Linux 工作环境一般为 linux）。
func terminalOS(desk desktop.Desktop) string {
	if d, ok := desk.(interface{ OS() string }); ok {
		return strings.ToLower(strings.TrimSpace(d.OS()))
	}
	return "linux"
}

// cloneHead 工作空间里克隆的当前 commit。
func cloneHead(ctx context.Context, desk desktop.Desktop, dir string) (string, error) {
	return readGitHead(func(rel string) ([]byte, error) {
		data, _, err := desk.Read(ctx, path.Join(dir, ".git", rel))
		return data, err
	})
}
