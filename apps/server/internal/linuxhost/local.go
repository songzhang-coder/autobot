package linuxhost

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// LocalProvisioner 本机 Docker 供给（网关同机或 desk-worker 进程内复用）。
type LocalProvisioner struct {
	nodeID       string
	publishHost  string
	agentsRoot   string
	loopbackPort int
	homesRoot    string // 空则用 agentsRoot/users
}

// NewLocalProvisioner 构造本机供给器。
func NewLocalProvisioner(nodeID, publishHost, agentsRoot string, loopbackPort int) *LocalProvisioner {
	if strings.TrimSpace(nodeID) == "" {
		nodeID = LocalNodeID
	}
	return &LocalProvisioner{
		nodeID:       nodeID,
		publishHost:  strings.TrimSpace(publishHost),
		agentsRoot:   agentsRoot,
		loopbackPort: loopbackPort,
	}
}

// SetHomesRoot Worker 上家目录根（如 /var/lib/autoai/users）；空则走 agentsRoot/users。
func (p *LocalProvisioner) SetHomesRoot(root string) {
	if p != nil {
		p.homesRoot = strings.TrimSpace(root)
	}
}

func (p *LocalProvisioner) NodeID() string {
	if p == nil {
		return LocalNodeID
	}
	return p.nodeID
}

func (p *LocalProvisioner) PublishHost() string {
	if p == nil {
		return sitePublishHost()
	}
	if p.publishHost != "" {
		return p.publishHost
	}
	return sitePublishHost()
}

func (p *LocalProvisioner) StartOrReuse(ctx context.Context, spec DeskSpec) (*DeskHandle, error) {
	if p == nil {
		return nil, fmt.Errorf("local provisioner unavailable")
	}
	if strings.TrimSpace(spec.WorkDir) == "" {
		return nil, fmt.Errorf("workDir required")
	}
	flavor := normalizeFlavor(spec.Flavor)
	scope := strings.TrimSpace(spec.DeskScope)
	userDir := userDirFromWorkDirScoped(spec.WorkDir, flavor, scope)
	publishHost := firstNonEmpty(spec.PublishHost, p.PublishHost())
	runtimeURL := strings.TrimSpace(spec.RuntimeURL)
	ports := spec.SitePublishPorts
	if len(ports) == 0 && spec.SitePublishPort > 0 {
		ports = []int{spec.SitePublishPort}
	}
	rc, err := startOrReuseContainerScopedWithURL(ctx, spec.UserID, flavor, scope, userDir, p.agentsRoot, p.loopbackPort, spec.RuntimeToken, publishHost, runtimeURL, ports)
	if err != nil {
		return nil, err
	}
	return &DeskHandle{
		Name:             rc.name,
		WorkDir:          rc.userDir,
		SitePublishPort:  rc.sitePublishPort,
		SitePublishPorts: rc.sitePublishPorts,
		ChromeCDPPort:    rc.chromeCDPPort,
		RuntimeToken:     rc.runtimeToken,
		PublishHost:      firstNonEmpty(rc.publishHost, publishHost),
		Reused:           rc.reused,
		NodeID:           p.NodeID(),
	}, nil
}

func userDirFromWorkDir(workDir, flavor string) string {
	return userDirFromWorkDirScoped(workDir, flavor, "")
}

func userDirFromWorkDirScoped(workDir, flavor, scope string) string {
	workDir = filepath.Clean(workDir)
	suffix := string(filepath.Separator) + deskDirBase(flavor, scope)
	if strings.HasSuffix(workDir, suffix) {
		return strings.TrimSuffix(workDir, suffix)
	}
	return filepath.Dir(workDir)
}

func (p *LocalProvisioner) Stop(ctx context.Context, name string) error {
	return stopContainer(ctx, name)
}

func (p *LocalProvisioner) Remove(ctx context.Context, name string) error {
	removeDesktopContainer(ctx, name)
	return nil
}

func (p *LocalProvisioner) ListRunning(ctx context.Context) ([]DeskInfo, error) {
	rows, err := dockerDesktops{}.ListRunning(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]DeskInfo, 0, len(rows))
	for _, r := range rows {
		info := DeskInfo{Name: r.Name, UserID: r.UserID}
		if !r.StartedAt.IsZero() {
			info.StartedAt = r.StartedAt.Format(time.RFC3339Nano)
		}
		out = append(out, info)
	}
	return out, nil
}

func (p *LocalProvisioner) PrepareHome(ctx context.Context, workDir string) error {
	_ = ctx
	return prepareWorkspaceVolume(workDir)
}

func (p *LocalProvisioner) PullImage(ctx context.Context, image string) error {
	return pullImage(ctx, image)
}

func (p *LocalProvisioner) SyncHome(ctx context.Context, destDir string, files map[string][]byte) error {
	_ = ctx
	if err := prepareWorkspaceVolume(destDir); err != nil {
		return err
	}
	for rel, body := range files {
		rel = filepath.Clean("/" + rel)
		rel = strings.TrimPrefix(rel, "/")
		if rel == "" || strings.Contains(rel, "..") {
			continue
		}
		dst := filepath.Join(destDir, rel)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(dst, body, 0o644); err != nil {
			return err
		}
	}
	return nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
