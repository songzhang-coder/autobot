package linuxhost

import (
	"context"
)

// LocalNodeID 网关本机供给节点 id（单机部署或未注册 Worker 时使用）。
const LocalNodeID = "local"

// DeskSpec 创建/复用一台云桌容器的参数。
type DeskSpec struct {
	Name   string
	UserID string
	Flavor string
	// DeskScope 这台云桌面的助手后缀，容器名、家目录和状态文件都带它；空则是旧的按用户命名的云桌面。
	DeskScope    string
	WorkDir      string
	CursorAgent  string
	Image        string
	RuntimeURL   string
	RuntimeToken string
	PublishHost  string
	// SitePublishPort 这个助手在该节点上的看板预览口；拉桌时只把这一口映进它自己的容器。
	SitePublishPort  int
	SitePublishPorts []int // 该用户在本机已申请的预览口（旧的按用户桌面用）；空则不映射看板口
	ChromeCDPPort    int   // 容器内 CDP；0 用默认 17080（不再映射到宿主）
}

// DeskHandle 已启动或复用的云桌。
type DeskHandle struct {
	Name             string
	WorkDir          string
	SitePublishPort  int   // 主预览口（SitePublishPorts 首个，兼容旧读方）
	SitePublishPorts []int `json:",omitempty"`
	ChromeCDPPort    int
	RuntimeToken     string
	PublishHost      string
	Reused           bool
	NodeID           string
}

// DeskInfo ListRunning 一行。
type DeskInfo struct {
	Name      string
	UserID    string
	Flavor    string
	StartedAt string // RFC3339Nano，可空
}

// DeskProvisioner 云桌容器供给：本机 Docker 或远程 desk-worker。
type DeskProvisioner interface {
	NodeID() string
	PublishHost() string
	StartOrReuse(ctx context.Context, spec DeskSpec) (*DeskHandle, error)
	Stop(ctx context.Context, name string) error
	Remove(ctx context.Context, name string) error
	ListRunning(ctx context.Context) ([]DeskInfo, error)
	PrepareHome(ctx context.Context, workDir string) error
	PullImage(ctx context.Context, image string) error
	// SyncHome 将 src 目录同步到本节点 dest（迁移用）；Local 用本机拷贝，Remote 由 Worker 收盘。
	SyncHome(ctx context.Context, destDir string, files map[string][]byte) error
}
