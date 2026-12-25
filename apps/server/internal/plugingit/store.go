package plugingit

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"

	"autoai/agent/internal/agentloop/plugins"
	"autoai/agent/internal/gitlab"
)

// 商店 = 插件群组下未归档的仓库；每个仓库展示 main 分支上的清单。

// storeTTL 群组仓库列表的缓存时长。
const storeTTL = time.Minute

// storeManifestWorkers 一页里并发读取清单的仓库数。
const storeManifestWorkers = 8

// StoreItem 商店里的一个插件；Error 为该仓库 main 上的清单没能读取或校验的原因。
type StoreItem struct {
	Name             string   `json:"name"`
	DisplayName      string   `json:"displayName"`
	Description      string   `json:"description"`
	Version          string   `json:"version"`
	ShortDescription string   `json:"shortDescription"`
	DefaultPrompt    []string `json:"defaultPrompt"`
	ProjectID        int64    `json:"projectId"`
	AvatarURL        string   `json:"avatarUrl"`
	Error            string   `json:"error,omitempty"`
}

// StorePage 商店的一页；Total 为过滤后的插件总数。
type StorePage struct {
	Items    []StoreItem
	Total    int
	Page     int
	PageSize int
}

type storeList struct {
	mu       sync.Mutex
	projects []gitlab.Project
	at       time.Time
}

// Store 商店一页：按仓库路径排序，query 按插件名、展示名与说明过滤（不区分大小写）；page 从 1 开始。
func (s *Service) Store(ctx context.Context, query string, page, pageSize int) (StorePage, error) {
	if !s.Enabled() {
		return StorePage{}, errors.New("没有配置插件商店（GitLab 地址、令牌与插件群组）")
	}
	projects, err := s.storeProjects(ctx)
	if err != nil {
		return StorePage{}, err
	}
	q := strings.ToLower(strings.TrimSpace(query))
	matched := make([]gitlab.Project, 0, len(projects))
	for _, p := range projects {
		name := PluginName(p.Path)
		if FilterStoreName(name) {
			continue
		}
		if q == "" || strings.Contains(strings.ToLower(p.Path+" "+p.Name+" "+p.Description), q) {
			matched = append(matched, p)
		}
	}
	start := min((page-1)*pageSize, len(matched))
	end := min(start+pageSize, len(matched))
	items := make([]StoreItem, end-start)
	sem := make(chan struct{}, storeManifestWorkers)
	var wg sync.WaitGroup
	for i, p := range matched[start:end] {
		wg.Add(1)
		go func(i int, p gitlab.Project) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			items[i] = s.storeItem(ctx, p)
		}(i, p)
	}
	wg.Wait()
	return StorePage{Items: items, Total: len(matched), Page: page, PageSize: pageSize}, nil
}

func (s *Service) invalidateStore(name string) {
	s.store.mu.Lock()
	s.store.projects = nil
	s.store.mu.Unlock()
	if name != "" {
		s.latest.Delete(name)
		s.storeItems.Delete(name)
		return
	}
	s.storeItems.Range(func(key, _ any) bool {
		s.storeItems.Delete(key)
		return true
	})
}

// storeItemEntry 商店条目缓存：同一插件在 storeTTL 内直接复用已读到的清单。
type storeItemEntry struct {
	item StoreItem
	at   time.Time
}

func (s *Service) storeProjects(ctx context.Context) ([]gitlab.Project, error) {
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	if s.store.projects != nil && time.Since(s.store.at) < storeTTL {
		return s.store.projects, nil
	}
	projects, err := s.admin.GroupProjects(ctx, s.group, "")
	if err != nil {
		return nil, err
	}
	sort.Slice(projects, func(i, j int) bool { return projects[i].Path < projects[j].Path })
	s.store.projects, s.store.at = projects, time.Now()
	return projects, nil
}

// storeItem 仓库信息加上 main 分支上的清单。清单按插件名缓存，打开商店时不再逐个问最新提交。
func (s *Service) storeItem(ctx context.Context, p gitlab.Project) StoreItem {
	name := PluginName(p.Path)
	if v, ok := s.storeItems.Load(name); ok {
		if e := v.(storeItemEntry); time.Since(e.at) < storeTTL {
			item := e.item
			item.ProjectID = p.ID
			item.AvatarURL = p.AvatarURL
			return item
		}
	}
	item := StoreItem{
		Name: name, DisplayName: p.Name, Description: p.Description,
		DefaultPrompt: []string{}, ProjectID: p.ID, AvatarURL: p.AvatarURL,
	}
	raw, err := s.admin.RawFile(ctx, s.group+"/"+RepoPath(name), mainBranch, plugins.ManifestRelPath, repoFileMaxBytes)
	if err != nil {
		item.Error = err.Error()
		return item
	}
	man, err := plugins.ParseManifest(raw)
	if err != nil {
		item.Error = err.Error()
		return item
	}
	item.DisplayName = man.DisplayName()
	item.Version = man.Version
	if d := strings.TrimSpace(man.Description); d != "" {
		item.Description = d
	}
	item.ShortDescription = man.Interface.ShortDescription
	if len(man.Interface.DefaultPrompt) > 0 {
		item.DefaultPrompt = man.Interface.DefaultPrompt
	}
	s.storeItems.Store(name, storeItemEntry{item: item, at: time.Now()})
	return item
}
