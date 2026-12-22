// desk-worker：物理机云桌供给进程，受网关调度。
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"autoai/agent/internal/linuxhost"
)

const workerVersion = "2.0.0-alpha.3"

func main() {
	gateway := strings.TrimRight(strings.TrimSpace(os.Getenv("AUTOAI_GATEWAY_URL")), "/")
	nodeID := strings.TrimSpace(os.Getenv("AUTOAI_DESK_NODE_ID"))
	publishHost := strings.TrimSpace(os.Getenv("AUTOAI_DESK_PUBLISH_HOST"))
	addr := strings.TrimSpace(os.Getenv("AUTOAI_DESK_WORKER_ADDR"))
	port := strings.TrimSpace(os.Getenv("AUTOAI_DESK_WORKER_PORT"))
	if port == "" {
		port = "9876"
	}
	maxDesks, _ := strconv.Atoi(strings.TrimSpace(os.Getenv("AUTOAI_DESK_MAX_DESKS")))
	if maxDesks <= 0 {
		maxDesks = 4
	}
	homes := strings.TrimSpace(os.Getenv("AUTOAI_DESK_HOMES_ROOT"))
	if homes == "" {
		homes = "/var/lib/autoai/users"
	}
	agentsRoot := strings.TrimSpace(os.Getenv("AUTOAI_DESK_AGENTS_ROOT"))
	if agentsRoot == "" {
		agentsRoot = "/var/lib/autoai"
	}
	_ = os.MkdirAll(homes, 0o755)
	_ = os.MkdirAll(agentsRoot+"/cursor-agent", 0o755)

	if publishHost == "" {
		publishHost = "127.0.0.1"
	}
	if addr == "" {
		addr = "http://" + publishHost + ":" + port
	}
	if nodeID == "" {
		nodeID = "worker-" + publishHost
	}

	token := strings.TrimSpace(os.Getenv("AUTOAI_DESK_NODE_TOKEN"))
	join := strings.TrimSpace(os.Getenv("AUTOAI_DESK_JOIN_TOKEN"))
	if token == "" && join != "" && gateway != "" {
		reg, err := register(gateway, join, nodeID, addr, publishHost, maxDesks)
		if err != nil {
			log.Fatalf("register: %v", err)
		}
		token = reg.Token
		_ = os.WriteFile("/var/lib/autoai/desk-worker-token", []byte(token), 0o600)
		log.Printf("registered node %s site=%s", reg.NodeID, reg.Site)
	}
	if token == "" {
		if raw, err := os.ReadFile("/var/lib/autoai/desk-worker-token"); err == nil {
			token = strings.TrimSpace(string(raw))
		}
	}
	if token == "" {
		log.Fatal("AUTOAI_DESK_NODE_TOKEN or AUTOAI_DESK_JOIN_TOKEN required")
	}

	local := linuxhost.NewLocalProvisioner(nodeID, publishHost, agentsRoot, 0)
	local.SetHomesRoot(homes)

	mux := http.NewServeMux()
	auth := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			if strings.TrimSpace(got) != token {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			next(w, r)
		}
	}
	mux.HandleFunc("/v1/desks/start", auth(func(w http.ResponseWriter, r *http.Request) {
		var spec linuxhost.DeskSpec
		if err := json.NewDecoder(r.Body).Decode(&spec); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		h, err := local.StartOrReuse(r.Context(), spec)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		writeJSON(w, h)
	}))
	mux.HandleFunc("/v1/desks/stop", auth(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Name string `json:"name"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if err := local.Stop(r.Context(), body.Name); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		writeJSON(w, map[string]any{"ok": true})
	}))
	mux.HandleFunc("/v1/desks/remove", auth(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Name string `json:"name"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		_ = local.Remove(r.Context(), body.Name)
		writeJSON(w, map[string]any{"ok": true})
	}))
	mux.HandleFunc("/v1/desks", auth(func(w http.ResponseWriter, r *http.Request) {
		desks, err := local.ListRunning(r.Context())
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		writeJSON(w, map[string]any{"desks": desks})
	}))
	mux.HandleFunc("/v1/home/prepare", auth(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			WorkDir string `json:"workDir"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if err := local.PrepareHome(r.Context(), body.WorkDir); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		writeJSON(w, map[string]any{"ok": true})
	}))
	mux.HandleFunc("/v1/home/sync", auth(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			WorkDir string            `json:"workDir"`
			Files   map[string][]byte `json:"files"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if err := local.SyncHome(r.Context(), body.WorkDir, body.Files); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		writeJSON(w, map[string]any{"ok": true})
	}))
	mux.HandleFunc("/v1/images/pull", auth(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Image string `json:"image"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if err := local.PullImage(r.Context(), body.Image); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		writeJSON(w, map[string]any{"ok": true})
	}))
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
		_, _ = w.Write([]byte("ok"))
	})

	if gateway != "" {
		go heartbeatLoop(gateway, nodeID, token, local)
	}

	log.Printf("desk-worker listening :%s node=%s", port, nodeID)
	log.Fatal(http.ListenAndServe(":"+port, mux))
}

func register(gateway, join, nodeID, addr, publishHost string, maxDesks int) (*linuxhost.NodeRecord, error) {
	body, _ := json.Marshal(map[string]any{
		"joinToken":     join,
		"nodeId":        nodeID,
		"addr":          addr,
		"publishHost":   publishHost,
		"maxDesks":      maxDesks,
		"workerVersion": workerVersion,
	})
	resp, err := http.Post(gateway+"/api/desk/worker/register", "application/json", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("%s: %s", resp.Status, raw)
	}
	var n linuxhost.NodeRecord
	if err := json.Unmarshal(raw, &n); err != nil {
		return nil, err
	}
	return &n, nil
}

func heartbeatLoop(gateway, nodeID, token string, local *linuxhost.LocalProvisioner) {
	t := time.NewTicker(15 * time.Second)
	defer t.Stop()
	for range t.C {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		desks, _ := local.ListRunning(ctx)
		cancel()
		body, _ := json.Marshal(map[string]any{
			"nodeId":        nodeID,
			"token":         token,
			"runningDesks":  len(desks),
			"workerVersion": workerVersion,
		})
		resp, err := http.Post(gateway+"/api/desk/worker/heartbeat", "application/json", bytes.NewReader(body))
		if err != nil {
			log.Printf("heartbeat: %v", err)
			continue
		}
		_ = resp.Body.Close()
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
