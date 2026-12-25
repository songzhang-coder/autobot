// Package plugingit 插件 = GitLab 群组里的仓库（商店）；用户的已装插件记在数据库，
// 文件是每个终端工作空间 autoai-plugins/<name>/ 下的 git 克隆。
// 本包给平台用户开同名 GitLab 账号（PAT 存数据库），终端就绪时经 desk 把凭据副本写进工作空间；
// 安装、更新、卸载改数据库，再让工作空间按数据库对齐。
package plugingit

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"autoai/agent/internal/common/store"
	"autoai/agent/internal/gitlab"
)

// DefaultTopic 带这个标签的仓库是新用户默认安装的插件。
const DefaultTopic = "default"

// 插件维护者给群组 Owner：GitLab 18 起归档仓库（下架）要求 Owner。
const (
	developer = 30
	owner     = 50
)

// Service 插件 GitLab 服务。
type Service struct {
	admin       *gitlab.Client
	group       string
	maintainers []string
	rows        InstalledStore
	prepared    preparedSet
	syncs       syncSet
	seeds       seedSet
	store       storeList
	files       repoFileCache
	latest      sync.Map // 插件名 → latestEntry
	storeItems  sync.Map // 插件名 → storeItemEntry
}

func New(rows InstalledStore, gitlabURL, adminToken, group string, maintainers []string) *Service {
	return &Service{rows: rows, admin: gitlab.New(gitlabURL, adminToken), group: strings.Trim(group, "/"), maintainers: maintainers}
}

func (s *Service) Enabled() bool { return s != nil && s.admin.Enabled() && s.group != "" }

func (s *Service) Group() string { return s.group }

func (s *Service) GitLabURL() string { return s.admin.BaseURL() }

// reservedPaths GitLab 不允许作仓库路径的名字；这些插件的仓库路径是 <name>-plugin。
var reservedPaths = map[string]bool{
	"badges": true, "blame": true, "blob": true, "builds": true, "commits": true, "create": true, "create_dir": true,
	"edit": true, "files": true, "find_file": true, "new": true, "preview": true, "raw": true, "refs": true,
	"tree": true, "update": true, "upload": true, "wikis": true,
}

// RepoPath 插件名对应的仓库路径。
func RepoPath(name string) string {
	if reservedPaths[name] {
		return name + "-plugin"
	}
	return name
}

// PluginName 仓库路径对应的插件名（RepoPath 的逆）。
func PluginName(repoPath string) string {
	if base, ok := strings.CutSuffix(repoPath, "-plugin"); ok && reservedPaths[base] {
		return base
	}
	return repoPath
}

// CloneURL 插件仓库的克隆地址。
func (s *Service) CloneURL(name string) string {
	return s.admin.BaseURL() + "/" + s.group + "/" + RepoPath(name) + ".git"
}

// Account 用户的 GitLab 账号与个人访问令牌。
type Account struct {
	Username string
	UserID   int64
	Token    string
}

var usernameUnsafe = regexp.MustCompile(`[^a-z0-9_.-]+`)

// Username 平台用户 id 对应的 GitLab 用户名。
func Username(userID string) string {
	u := usernameUnsafe.ReplaceAllString(strings.ToLower(strings.TrimSpace(userID)), "-")
	u = strings.Trim(u, "-._")
	if u == "" {
		u = "user"
	}
	return u
}

// Account 读取用户的 GitLab 账号；还没有就开一个：建同名用户、加入插件群组、签发令牌，写入数据库。
func (s *Service) Account(ctx context.Context, userID string) (Account, error) {
	if !s.Enabled() {
		return Account{}, errors.New("插件 GitLab 未配置（GITLAB_URL / GITLAB_ADMIN_TOKEN）")
	}
	if s.rows == nil {
		return Account{}, errors.New("插件账号存储未配置")
	}
	if row, ok, err := s.rows.GetUserGitLabAccount(ctx, userID); err != nil {
		return Account{}, err
	} else if ok {
		return Account{Username: row.Username, UserID: row.UserID, Token: row.Token}, nil
	}
	return s.provision(ctx, userID)
}

// ResetAccount 令牌失效时删掉数据库记录，下次 Account 重新签发。
func (s *Service) ResetAccount(ctx context.Context, userID string) {
	if s.rows != nil {
		_ = s.rows.DeleteUserGitLabAccount(ctx, userID)
	}
}

func (s *Service) saveAccount(ctx context.Context, userID string, acc Account) error {
	return s.rows.PutUserGitLabAccount(ctx, userID, store.UserGitLabAccount{
		Username: acc.Username, UserID: acc.UserID, Token: acc.Token,
	})
}

func (s *Service) provision(ctx context.Context, userID string) (Account, error) {
	username := Username(userID)
	user, ok, err := s.admin.FindUser(ctx, username)
	if err != nil {
		return Account{}, err
	}
	if !ok {
		if user, err = s.admin.CreateUser(ctx, username, userID, username+"@autoai.local", randomPassword()); err != nil {
			return Account{}, fmt.Errorf("创建 GitLab 账号 %s 失败: %w", username, err)
		}
	}
	if err := s.syncMember(ctx, userID, user.ID); err != nil {
		return Account{}, err
	}
	token, err := s.admin.CreateUserToken(ctx, user.ID, "autoai", []string{"api", "read_repository", "write_repository"}, time.Now().AddDate(0, 11, 0))
	if err != nil {
		return Account{}, fmt.Errorf("签发 GitLab 令牌失败: %w", err)
	}
	acc := Account{Username: user.Username, UserID: user.ID, Token: token}
	if err := s.saveAccount(ctx, userID, acc); err != nil {
		return Account{}, err
	}
	return acc, nil
}

// syncMember 把用户加入插件群组，角色按维护者名单：名单内 Owner，其余 Developer。
func (s *Service) syncMember(ctx context.Context, userID string, gitlabUserID int64) error {
	group, err := s.admin.GetGroup(ctx, s.group)
	if err != nil {
		return fmt.Errorf("读取插件群组 %s 失败: %w", s.group, err)
	}
	level := developer
	for _, m := range s.maintainers {
		if strings.EqualFold(strings.TrimSpace(m), userID) {
			level = owner
		}
	}
	if err := s.admin.EnsureGroupMember(ctx, group.ID, gitlabUserID, level); err != nil {
		return fmt.Errorf("加入插件群组失败: %w", err)
	}
	return nil
}

func randomPassword() string {
	b := make([]byte, 18)
	_, _ = rand.Read(b)
	return "Aa1!" + hex.EncodeToString(b)
}

// DefaultPlugins 群组里打了 DefaultTopic 标签的插件名。
func (s *Service) DefaultPlugins(ctx context.Context) ([]string, error) {
	projects, err := s.admin.GroupProjects(ctx, s.group, DefaultTopic)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(projects))
	for _, p := range projects {
		name := PluginName(p.Path)
		if FilterStoreName(name) {
			continue
		}
		out = append(out, name)
	}
	return out, nil
}

// tokenValid 令牌还能用（GitLab 返回 401 时视为失效）。
func (s *Service) tokenValid(ctx context.Context, token string) bool {
	resp, err := s.admin.WithToken(token).Raw(ctx, "GET", "/api/v4/user", nil, "")
	if err != nil {
		return true
	}
	defer resp.Body.Close()
	return resp.StatusCode != 401
}
