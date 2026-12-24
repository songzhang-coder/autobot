package linuxhost

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"

	"autoai/agent/internal/access"
	"autoai/agent/internal/auth"
	"autoai/agent/internal/common/app"
	"autoai/agent/internal/common/httpx"
	"autoai/agent/internal/desktop"
)

// RegisterFleetRoutes 注册云桌机群 API。
func (h *Host) RegisterFleetRoutes(appCtx *app.AppContext, mux *http.ServeMux) {
	if h == nil || appCtx == nil {
		return
	}
	originFn := func() string {
		if o := strings.TrimRight(strings.TrimSpace(appCtx.Config.GuestHTTPOrigin()), "/"); o != "" && !strings.Contains(o, "127.0.0.1") {
			return o
		}
		if o := strings.TrimRight(strings.TrimSpace(os.Getenv("AUTH_PUBLIC_URL")), "/"); o != "" {
			return o
		}
		return appCtx.Config.GuestHTTPOrigin()
	}
	access.Handle(appCtx, mux, "/api/desk/nodes", access.Kinds(access.Web), h.handleNodes)
	access.Handle(appCtx, mux, "/api/desk/nodes/", access.Kinds(access.Web), h.handleNodeByID)
	access.Handle(appCtx, mux, "/api/desk/desks/migrate", access.Kinds(access.Web), h.handleMigrate)
	access.HandlePublic(mux, "/api/desk/worker/install.sh", h.handleWorkerInstallSH(originFn))
	access.HandlePublic(mux, "/api/desk/worker/register", h.handleWorkerRegister)
	access.HandlePublic(mux, "/api/desk/worker/heartbeat", h.handleWorkerHeartbeat)
	access.HandlePublic(mux, "/api/desk/worker/download", h.handleWorkerDownload)
}

func (h *Host) handleNodes(w http.ResponseWriter, r *http.Request) {
	if h.nodes == nil {
		httpx.Error(w, http.StatusServiceUnavailable, fmt.Errorf("node store unavailable"))
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, map[string]any{
			"nodes":       h.nodes.List(),
			"defaultSite": defaultSite(),
			"local": map[string]any{
				"nodeId":      LocalNodeID,
				"publishHost": h.local.PublishHost(),
			},
		})
	case http.MethodPost:
		var body struct {
			Site string `json:"site"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		jt, err := h.nodes.IssueJoinToken(body.Site)
		if err != nil {
			httpx.Error(w, http.StatusBadRequest, err)
			return
		}
		origin := strings.TrimRight(strings.TrimSpace(os.Getenv("AUTH_PUBLIC_URL")), "/")
		if origin == "" {
			origin = strings.TrimRight(strings.TrimSpace(os.Getenv("AUTOAI_HTTP_ORIGIN")), "/")
		}
		cmd := fmt.Sprintf(`curl -fsSL "%s/api/desk/worker/install.sh?token=%s" | sudo bash`, origin, jt.Token)
		writeJSON(w, map[string]any{
			"token":     jt.Token,
			"site":      jt.Site,
			"expiresAt": jt.ExpiresAt,
			"install":   cmd,
		})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (h *Host) handleNodeByID(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/desk/nodes/"), "/")
	parts := strings.Split(rest, "/")
	if len(parts) == 0 || parts[0] == "" {
		http.NotFound(w, r)
		return
	}
	nodeID := parts[0]
	action := ""
	if len(parts) > 1 {
		action = parts[1]
	}
	switch {
	case r.Method == http.MethodGet && action == "":
		n, ok := h.nodes.Get(nodeID)
		if !ok {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		writeJSON(w, n)
	case r.Method == http.MethodPost && action == "drain":
		if err := h.DrainNode(r.Context(), nodeID); err != nil {
			httpx.Error(w, http.StatusBadRequest, err)
			return
		}
		n, _ := h.nodes.Get(nodeID)
		writeJSON(w, n)
	case r.Method == http.MethodPost && action == "retire":
		n, err := h.nodes.SetStatus(nodeID, NodeRetired)
		if err != nil {
			httpx.Error(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, n)
	case r.Method == http.MethodPost && action == "pull-image":
		var body struct {
			Image string `json:"image"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		image := strings.TrimSpace(body.Image)
		if image == "" {
			image = imageForFlavor(desktop.PlatformFlavorUbuntu)
		}
		prov, err := h.ProvisionerFor(nodeID)
		if err != nil {
			httpx.Error(w, http.StatusBadRequest, err)
			return
		}
		if err := prov.PullImage(r.Context(), image); err != nil {
			httpx.Error(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, map[string]any{"ok": true, "image": image})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (h *Host) handleMigrate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	uid, err := auth.ResolveWebUser(r)
	if err != nil || strings.TrimSpace(uid) == "" {
		httpx.Error(w, http.StatusUnauthorized, fmt.Errorf("unauthorized"))
		return
	}
	var body struct {
		UserID   string `json:"userId"`
		Flavor   string `json:"flavor"`
		ToNodeID string `json:"toNodeId"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	if body.UserID != "" && body.UserID != uid {
		httpx.Error(w, http.StatusForbidden, fmt.Errorf("forbidden"))
		return
	}
	st, err := h.MigrateDesk(r.Context(), uid, body.Flavor, body.ToNodeID)
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, st)
}

func (h *Host) handleWorkerRegister(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if h.nodes == nil {
		httpx.Error(w, http.StatusServiceUnavailable, fmt.Errorf("node store unavailable"))
		return
	}
	var body struct {
		JoinToken     string `json:"joinToken"`
		NodeID        string `json:"nodeId"`
		Addr          string `json:"addr"`
		PublishHost   string `json:"publishHost"`
		MaxDesks      int    `json:"maxDesks"`
		WorkerVersion string `json:"workerVersion"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	site, err := h.nodes.ConsumeJoinToken(body.JoinToken)
	if err != nil {
		httpx.Error(w, http.StatusUnauthorized, err)
		return
	}
	n, err := h.nodes.Register(NodeRecord{
		NodeID:        body.NodeID,
		Site:          site,
		Addr:          body.Addr,
		PublishHost:   body.PublishHost,
		MaxDesks:      body.MaxDesks,
		WorkerVersion: body.WorkerVersion,
	})
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, n)
}

func (h *Host) handleWorkerHeartbeat(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		NodeID        string `json:"nodeId"`
		Token         string `json:"token"`
		RunningDesks  int    `json:"runningDesks"`
		DesktopImage  string `json:"desktopImage"`
		WorkerVersion string `json:"workerVersion"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	n, err := h.nodes.Heartbeat(body.NodeID, body.Token, body.RunningDesks, body.DesktopImage, body.WorkerVersion)
	if err != nil {
		httpx.Error(w, http.StatusUnauthorized, err)
		return
	}
	writeJSON(w, n)
}

func (h *Host) handleWorkerDownload(w http.ResponseWriter, r *http.Request) {
	root := ""
	if h.devices != nil {
		root = h.devices.AgentsRoot()
	}
	path := strings.TrimSpace(os.Getenv("AUTOAI_DESK_WORKER_BIN"))
	if path == "" {
		path = root + "/desk-worker-artifacts/desk-worker-linux-amd64"
	}
	http.ServeFile(w, r, path)
}

func (h *Host) handleWorkerInstallSH(publicOrigin func() string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token := strings.TrimSpace(r.URL.Query().Get("token"))
		if token == "" {
			http.Error(w, WorkerInstallFailureText("token_missing"), http.StatusBadRequest)
			return
		}
		if h.nodes == nil {
			http.Error(w, WorkerInstallFailureText("unavailable"), http.StatusServiceUnavailable)
			return
		}
		if _, err := h.nodes.PeekJoinToken(token); err != nil {
			kind := "token_invalid"
			if strings.Contains(err.Error(), "expired") {
				kind = "token_expired"
			}
			http.Error(w, WorkerInstallFailureText(kind), http.StatusUnauthorized)
			return
		}
		origin := ""
		if publicOrigin != nil {
			origin = strings.TrimRight(strings.TrimSpace(publicOrigin()), "/")
		}
		if origin == "" {
			origin = strings.TrimRight(strings.TrimSpace(os.Getenv("AUTH_PUBLIC_URL")), "/")
		}
		if origin == "" {
			origin = strings.TrimRight(strings.TrimSpace(os.Getenv("AUTOAI_HTTP_ORIGIN")), "/")
		}
		w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
		_, _ = fmt.Fprintf(w, workerInstallScript, origin, token)
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(v)
}

// workerInstallScript Ubuntu 24.04 一键加入机群。
const workerInstallScript = `#!/usr/bin/env bash
set -euo pipefail
ORIGIN=%q
JOIN_TOKEN=%q
NODE_ID="$(hostname -s | tr '[:upper:]' '[:lower:]')-$(cat /etc/machine-id 2>/dev/null | head -c 8 || echo node)"
PUBLISH_HOST="$(hostname -I 2>/dev/null | awk '{print $1}')"
LISTEN_PORT="${AUTOAI_DESK_WORKER_PORT:-9876}"
MAX_DESKS="${AUTOAI_DESK_MAX_DESKS:-4}"
HOMES_ROOT="${AUTOAI_DESK_HOMES_ROOT:-/var/lib/autoai/users}"

export DEBIAN_FRONTEND=noninteractive
if ! command -v docker >/dev/null 2>&1; then
  apt-get update -y
  apt-get install -y ca-certificates curl
  install -m 0755 -d /etc/apt/keyrings
  curl -fsSL https://download.docker.com/linux/ubuntu/gpg -o /etc/apt/keyrings/docker.asc
  chmod a+r /etc/apt/keyrings/docker.asc
  . /etc/os-release
  echo "deb [arch=$(dpkg --print-architecture) signed-by=/etc/apt/keyrings/docker.asc] https://download.docker.com/linux/ubuntu ${VERSION_CODENAME} stable" > /etc/apt/sources.list.d/docker.list
  apt-get update -y
  apt-get install -y docker-ce docker-ce-cli containerd.io
  systemctl enable --now docker
fi

mkdir -p /opt/autoai/bin "$HOMES_ROOT" /var/lib/autoai
curl -fsSL "$ORIGIN/api/desk/worker/download" -o /opt/autoai/bin/desk-worker
chmod +x /opt/autoai/bin/desk-worker

cat > /etc/autoai-desk-worker.env <<EOF
AUTOAI_GATEWAY_URL=$ORIGIN
AUTOAI_DESK_JOIN_TOKEN=$JOIN_TOKEN
AUTOAI_DESK_NODE_ID=$NODE_ID
AUTOAI_DESK_PUBLISH_HOST=$PUBLISH_HOST
AUTOAI_DESK_WORKER_ADDR=http://$PUBLISH_HOST:$LISTEN_PORT
AUTOAI_DESK_WORKER_PORT=$LISTEN_PORT
AUTOAI_DESK_MAX_DESKS=$MAX_DESKS
AUTOAI_DESK_HOMES_ROOT=$HOMES_ROOT
EOF

cat > /etc/systemd/system/desk-worker.service <<'UNIT'
[Unit]
Description=AutoAI desk worker
After=docker.service network-online.target
Wants=network-online.target

[Service]
EnvironmentFile=/etc/autoai-desk-worker.env
ExecStart=/opt/autoai/bin/desk-worker
Restart=always
RestartSec=3

[Install]
WantedBy=multi-user.target
UNIT

systemctl daemon-reload
systemctl enable --now desk-worker
echo "desk-worker started as $NODE_ID"
`
