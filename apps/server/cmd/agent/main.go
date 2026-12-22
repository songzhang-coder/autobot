package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"autoai/agent/internal/agentloop/tools"
	"autoai/agent/internal/auth"
	"autoai/agent/internal/bots"
	"autoai/agent/internal/channel"
	"autoai/agent/internal/common/app"
	"autoai/agent/internal/common/config"
	"autoai/agent/internal/common/store"
	"autoai/agent/internal/desktop"
	"autoai/agent/internal/gateway"
	"autoai/agent/internal/install"
	"autoai/agent/internal/kernel"
	"autoai/agent/internal/live"
	"autoai/agent/internal/llmconfig"
	"autoai/agent/internal/nodes"
	"autoai/agent/internal/plugingit"
	"autoai/agent/internal/runtimepkg"
	"autoai/agent/internal/secretbox"
	"autoai/agent/internal/session"
	"autoai/agent/internal/webhook"

	"github.com/gorilla/websocket"
)

// version 可由构建 -ldflags 注入，未注入时为 dev。
var version = "dev"

// main 负责组装 Go 版 Agent 服务的基础设施和领域模块。
func main() {
	if runSubcommand() {
		return
	}
	ctx := context.Background()
	cfg := config.Load()
	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{}))
	if err := secretbox.InitFromEnv(); err != nil {
		logger.Error("secret key config invalid", "error", err)
		os.Exit(1)
	}
	st, err := store.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		logger.Error("open store failed", "error", err)
		os.Exit(1)
	}
	defer st.Close()

	runtimeManager := channel.NewManager(st, cfg)
	appCtx := &app.AppContext{
		Config:  cfg,
		Logger:  logger,
		Store:   st,
		Runtime: runtimeManager,
	}
	deskManager := runtimeManager.DesktopManager()
	pluginGit := plugingit.New(st, cfg.GitLabURL, cfg.GitLabAdminToken, cfg.GitLabPluginGroup, cfg.PluginMaintainers)
	pluginKernel := kernel.New(st, pluginGit, deskManager, cfg.DefaultModel)
	if err := pluginKernel.CheckDefaultModel(); err != nil {
		logger.Error("default model config invalid", "error", err)
		os.Exit(1)
	}
	runtimeManager.SetKernel(pluginKernel)
	botsMod := bots.NewModule()
	botsMod.SetWorkspaceEnsurer(runtimeManager)
	runtimeManager.SetAssistantLife(botsMod)
	runtimeMod := runtimepkg.NewModule(runtimeManager, pluginGit, pluginKernel)
	ingressMod := channel.NewIngressModule(pluginKernel)
	ingressMod.SetListenStarter(func(ctx context.Context, req channel.ListenStartRequest) (channel.ListenHandle, error) {
		channelRaw, _ := json.Marshal(req.ChannelBindings)
		if req.ChannelBindings == nil {
			channelRaw = []byte("[]")
		}
		wakeRaw, _ := json.Marshal(req.WakeBindings)
		if req.WakeBindings == nil {
			wakeRaw = []byte("[]")
		}
		return runtimeMod.StartListenAction(ctx, req.User, req.SessionID, req.Plugin, req.Action, string(channelRaw), string(wakeRaw), req.BotID)
	})
	authMod := auth.NewModule()
	llmConfigMod := llmconfig.NewModule()
	var nodesMod *nodes.Module
	nodeOpts := nodes.Options{
		Enabled:             cfg.V2Node,
		HeartbeatSec:        cfg.V2NodeHeartbeatSec,
		LeaseSec:            cfg.V2NodeLeaseSec,
		RateLimitPerSec:     cfg.V2NodeRateLimitPerSec,
		MaxConnsPerNode:     cfg.V2NodeMaxConnsPerNode,
		MaxConnsTotal:       cfg.V2NodeMaxConnsTotal,
		OutboxPruneInterval: cfg.V2NodeOutboxPruneInterval,
		OutboxRetention:     time.Duration(cfg.V2NodeOutboxRetentionDays) * 24 * time.Hour,
		PermissionSweepSec:  cfg.V2NodePermissionSweepSec,
		TokenSweepSec:       cfg.V2NodeTokenSweepSec,
		// M5.4 / S6：模型凭据到期告警扫描间隔（默认 1h）。
		ProviderKeySweepSec: cfg.V2NodeKeySweepSec,
		// M5.3 / S1：节点 mTLS（默认 off，不改变既有部署）。
		TLSMode:         cfg.V2NodeTLSMode,
		TLSCertFile:     cfg.V2NodeTLSCertFile,
		TLSKeyFile:      cfg.V2NodeTLSKeyFile,
		TLSClientCAFile: cfg.V2NodeTLSClientCAFile,
		TLSListen:       cfg.V2NodeTLSListen,
	}
	nodesMod = nodes.NewModule(nodeOpts)
	llmConfigMod.SetChangeHook(nodesMod.OnProviderChange)
	// v2 节点桥（M4.2）：浏览器 prompt/abort 分流到归属节点；节点事件映射为 v4 信封实时推给浏览器。
	runtimeManager.SetNodeBridge(nodesMod)
	nodesMod.SetEventSink(runtimeManager)
	nodesMod.SetPermissionSink(runtimeManager)
	deskMod := desktop.NewModule(deskManager, runtimeManager)
	deskMod.SetFleetHost(runtimeManager.LinuxHost())
	deskMod.SetBuildVersion(version)
	authMod.SetOnUserReady(deskMod.OnUserReady)
	webhookMod := webhook.NewModule(webhook.Options{
		Enabled:    cfg.V2Webhook,
		WindowSec:  cfg.V2WebhookWindowSec,
		RatePerMin: cfg.V2WebhookRatePerMin,
	})
	webhookMod.SetHub(nodesMod.Hub())
	modules := []app.AppModule{
		authMod,
		webhookMod,
		llmConfigMod,
		nodesMod,
		botsMod,
		session.NewModule(pluginKernel),
		runtimeMod,
		deskMod,
		ingressMod,
	}
	// 插件动作执行器注入：Agent 工具与 WS 通道共用 runtimepkg 的 ExecutePluginAction。
	runtimeManager.SetPluginActionRunner(func(ctx context.Context, user, sessionID string, call tools.PluginActionCall) (map[string]any, error) {
		for _, mod := range modules {
			rp, ok := mod.(*runtimepkg.Module)
			if !ok {
				continue
			}
			req := runtimepkg.PluginActionRequest{
				SessionID: sessionID,
				Plugin:    call.Plugin,
				Action:    call.Action,
				Input:     call.Input,
				Progress:  call.Progress,
			}
			res := rp.ExecutePluginAction(ctx, user, req)
			if res.Err != "" {
				return nil, errors.New(res.Err)
			}
			return res.Data, nil
		}
		return nil, errors.New("runtime module unavailable")
	})
	if devices := deskManager.Devices(); devices != nil {
		devices.SetVoiceAttacher(func(ctx context.Context, sessionID, userID string, conn *websocket.Conn) error {
			hub := runtimeManager.VoiceHub()
			if hub == nil {
				return fmt.Errorf("voice hub unavailable")
			}
			return hub.AttachClient(ctx, sessionID, userID, conn)
		})
		liveSvc := live.New(devices, runtimeManager.VoiceHub(), runtimeManager)
		deskMod.SetLiveController(liveSvc)
		runtimeManager.SetLiveStarter(liveSvc)
	}
	server := gateway.NewServer(appCtx, modules, pluginKernel)
	if err := server.Init(); err != nil {
		logger.Error("init gateway failed", "error", err)
		os.Exit(1)
	}
	runCtx, stop := signal.NotifyContext(ctx, syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	runtimeManager.Start(runCtx)
	errCh := make(chan error, 1)
	go func() {
		errCh <- server.Start(runCtx)
	}()
	select {
	case <-runCtx.Done():
		// SIGTERM：先向仍在线的页面说明即将续跑，再停模块（TimeoutStopSec 内完成）。
		logger.Info("graceful shutdown")
		shutCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		runtimeManager.Stop(shutCtx)
		_ = server.Stop(shutCtx)
		cancel()
	case err := <-errCh:
		if err != nil {
			logger.Error("gateway stopped", "error", err)
			os.Exit(1)
		}
	}
}

// runSubcommand 处理 install / update / uninstall / version / help；返回 true 表示已处理完毕。
func runSubcommand() bool {
	if len(os.Args) < 2 {
		return false
	}
	name := strings.TrimSpace(os.Args[1])
	switch name {
	case "install", "update":
		opts, err := install.ParseArgs(os.Args[2:])
		if err != nil {
			fmt.Fprintln(os.Stderr, name+":", err)
			os.Exit(2)
		}
		if err := install.Run(opts, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, name+":", err)
			os.Exit(1)
		}
		return true
	case "uninstall":
		opts, err := install.ParseArgs(os.Args[2:])
		if err != nil {
			fmt.Fprintln(os.Stderr, "uninstall:", err)
			os.Exit(2)
		}
		if err := install.Uninstall(opts, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, "uninstall:", err)
			os.Exit(1)
		}
		return true
	case "ca":
		// M5.3 / S1-D2：节点 mTLS 自签 CA（init/show/issue），绝不打印私钥内容。
		if err := nodes.RunCACommand(os.Args[2:], os.Stdout); err != nil {
			if errors.Is(err, nodes.ErrCAUsage) {
				fmt.Fprintln(os.Stderr, "ca: 用法：agent-go ca init|show|issue [--dir DIR] [--node-id rt-…] [--cert PATH]")
				os.Exit(2)
			}
			fmt.Fprintln(os.Stderr, "ca:", err)
			os.Exit(1)
		}
		return true
	case "version", "--version", "-v":
		fmt.Printf("autoai %s\n", version)
		return true
	case "backfill-code-changes":
		// 回扫历史 Edit/Write 的 old_string/new_string，重算 session_code_changes 增删行。
		cfg := config.Load()
		st, err := store.Open(context.Background(), cfg.DatabaseURL)
		if err != nil {
			fmt.Fprintln(os.Stderr, "backfill-code-changes:", err)
			os.Exit(1)
		}
		defer st.Close()
		updated, scanned, err := st.BackfillSessionCodeChangeLineStats(context.Background())
		if err != nil {
			fmt.Fprintln(os.Stderr, "backfill-code-changes:", err)
			os.Exit(1)
		}
		fmt.Printf("backfill-code-changes: scanned=%d updated=%d\n", scanned, updated)
		return true
	case "help", "--help", "-h":
		printUsage()
		return true
	case "serve", "server":
		// 显式启动：与不带子命令一致。
		return false
	default:
		if strings.HasPrefix(name, "-") {
			printUsage()
			os.Exit(2)
		}
		fmt.Fprintf(os.Stderr, "未知子命令 %q\n\n", name)
		printUsage()
		os.Exit(2)
	}
	return false
}

func printUsage() {
	fmt.Print(`autoai —— WebSocket Agent 网关（外置 Web 工作台）

用法：
  autoai                     启动网关（默认明文 HTTP，WS_PORT=8765；WS_TLS=1 开启 TLS。install 装成的服务默认 443 + TLS）
  autoai install [选项]      安装/升级为 systemd 服务（铺二进制 + 前端）
  autoai update [选项]       同 install（升级网关与前端）
  autoai uninstall [--purge] 卸载（默认保留配置与数据）
  autoai version             打印版本
  autoai backfill-code-changes  回扫历史文件变更增删行
  autoai help                本帮助

install / update 选项：
  --web PATH       前端包（.tar.gz 或目录）；省略则在可执行文件同目录找 autoai-*-web.tar.gz
  --scope SCOPE    system（默认，装成系统服务，需要 root）/ user（装到当前用户目录 + systemd --user）
  --prefix DIR     程序目录（默认 /opt/autoai；用户作用域为 $XDG_DATA_HOME/autoai）
  --conf-dir DIR   配置与证书目录（默认 {prefix}/etc）
  --state-dir DIR  数据目录（默认 {prefix}/data）
  --no-systemd     只铺文件，不装 systemd 单元
  --no-start       安装但不立即启动
`)
}
