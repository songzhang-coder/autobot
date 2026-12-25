package linuxhost

import (
	"path/filepath"
	"strings"

	"autoai/agent/internal/desktop"
)

const (
	imageUbuntu = "autoai/user-desktop:latest"
	imageKylin  = "autoai/kylin-desktop:latest"
)

func normalizeFlavor(raw string) string {
	return desktop.NormalizePlatformFlavor(raw)
}

func imageForFlavor(flavor string) string {
	switch normalizeFlavor(flavor) {
	case desktop.PlatformFlavorKylin:
		return imageKylin
	default:
		return imageUbuntu
	}
}

func containerNameFor(userID, flavor string) string {
	return containerNameScoped(userID, flavor, "")
}

// containerNameScoped 这个助手这一品类的容器名；scope 空则是旧的按用户命名的容器。
func containerNameScoped(userID, flavor, scope string) string {
	safe := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			return r
		default:
			return '-'
		}
	}, userID)
	if safe == "" {
		safe = "user"
	}
	flavor = normalizeFlavor(flavor)
	name := "autoai-desk-" + flavor + "-" + safe
	if s := desktop.DeskScopeKey(scope); s != "" {
		name += "-" + s
	}
	return name
}

// legacyContainerName 品类拆分前的容器名；Ensure/Destroy 时拆除，不再复用。
func legacyContainerName(userID string) string {
	safe := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			return r
		default:
			return '-'
		}
	}, userID)
	if safe == "" {
		safe = "user"
	}
	return "autoai-desk-" + safe
}

// deskDirBase 云桌面家目录名：desk-{flavor}，带助手范围时再加 -{scope}。
func deskDirBase(flavor, scope string) string {
	base := "desk-" + normalizeFlavor(flavor)
	if s := desktop.DeskScopeKey(scope); s != "" {
		base += "-" + s
	}
	return base
}

// workspaceDir 云桌面家目录：users/{uid}/desk-{flavor} → 容器 /home/autoai。
func workspaceDir(userDir, flavor string) string {
	return workspaceDirScoped(userDir, flavor, "")
}

// workspaceDirScoped 这个助手这一品类的云桌面家目录。
func workspaceDirScoped(userDir, flavor, scope string) string {
	return filepath.Join(userDir, deskDirBase(flavor, scope))
}

func hostStateFileName(flavor string) string {
	return hostStateFileNameScoped(flavor, "")
}

// hostStateFileNameScoped 这个助手这一品类的云桌面状态文件。
func hostStateFileNameScoped(flavor, scope string) string {
	base := "linuxhost-" + normalizeFlavor(flavor)
	if s := desktop.DeskScopeKey(scope); s != "" {
		return base + "-" + s + ".json"
	}
	return base + ".json"
}
