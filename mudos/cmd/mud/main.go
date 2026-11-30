// cmd/mud/main.go - MudHub Multi-World Gateway
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"mudos/internal/fedlink"
	"mudos/internal/gateway"
	"mudos/internal/platformlink"
	"mudos/internal/signaling"
)

func main() {
	if err := run(); err != nil {
		log.Fatalf("❌ %v", err)
	}
}

func run() error {
	legacyHub := flag.String("hub", "none", "已停用（保留以免既有啟動指令失敗）")
	fedOptions := fedlink.RegisterFlags(flag.CommandLine)
	authOptions := platformlink.RegisterFlags(flag.CommandLine)
	port := flag.String("port", "8080", "HTTP server port")
	worldsDir := flag.String("worlds", "mudlib/worlds", "directory containing world subdirectories")
	commonDir := flag.String("common", "mudlib/common", "common mudlib overlay directory (read-only base)")
	dataDir := flag.String("data", "data", "root writable data directory (per-world data stored under <data>/<world_id>)")
	logDir := flag.String("log", "", "root writable log directory (defaults to <data>/<world_id>/log)")
	master := flag.String("master", "master.c", "master object path inside each world")
	staticDir := flag.String("static", "web", "unified static web directory (defaults to web, fallback web/static)")
	uploadedDir := flag.String("uploaded-worlds", "", "directory of uploaded worlds, e.g. <data>/worlds; empty (default) loads none")
	disabled := flag.String("disable-worlds", "", "comma separated world IDs that must not be loaded")
	flag.Parse()

	log.Printf("🌐 正在啟動 MudHub Multi-World Gateway (worlds=%s, common=%s, data=%s)...", *worldsDir, *commonDir, *dataDir)

	reg, err := gateway.LoadWorlds(gateway.Config{
		WorldsDir:       *worldsDir,
		CommonDir:       *commonDir,
		DataDir:         *dataDir,
		LogDir:          *logDir,
		MasterFile:      *master,
		CleanUpInterval: 5 * time.Minute,
		UploadedDir:     *uploadedDir,
		DisabledWorlds:  strings.FieldsFunc(*disabled, func(r rune) bool { return r == ',' || r == ' ' }),
	})
	if err != nil {
		return fmt.Errorf("無法啟動世界註冊表: %w", err)
	}
	defer reg.StopAll()

	hub := signaling.NewGatewayHub(reg)
	go hub.Run()

	if *legacyHub != "none" && *legacyHub != "" {
		log.Println("⚠️ -hub 已停用：舊跨服通道沒有認證，已移除。跨服通訊請改用 -federation-url")
	}

	resolvedStatic := *staticDir
	if resolvedStatic == "" {
		for _, candidate := range []string{"web", "web/static", filepath.Join(*commonDir, "web", "static")} {
			if info, statErr := os.Stat(candidate); statErr == nil && info.IsDir() {
				resolvedStatic = candidate
				break
			}
		}
	} else if _, statErr := os.Stat(resolvedStatic); os.IsNotExist(statErr) && *commonDir != "" {
		resolvedStatic = filepath.Join(*commonDir, "web", "static")
	}

	mux := http.NewServeMux()
	// 各世界資料位於 <data>/<world_id>，金鑰放在它們之外
	fed, err := fedlink.Start(fedlink.Config{
		Options: *fedOptions, DefaultKeyPath: filepath.Join(*dataDir, "node.key"), Port: *port,
		Hub: hub, Worlds: reg.Runtimes(),
	})
	if err != nil {
		return fmt.Errorf("無法啟動跨服通訊: %w", err)
	}
	defer fed.Stop()
	fed.Register(mux)
	auth, err := platformlink.Start(platformlink.Config{
		Options: *authOptions, DefaultAccountsPath: filepath.Join(*dataDir, "platform", "accounts.json"),
		Hub: hub, Worlds: reg.Runtimes(),
	})
	if err != nil {
		return fmt.Errorf("無法啟動平台認證: %w", err)
	}
	defer auth.Stop()
	auth.Register(mux)
	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		signaling.HandleWS(hub, w, r)
	})
	gateway.RegisterHTTPHandlers(mux, reg, resolvedStatic)

	log.Printf("🚀 Multi-World Gateway 就緒，已載入 %d 個世界，監聽 :%s", len(reg.List()), *port)
	// SIGINT / SIGTERM（容器重新部署）時讓線上玩家存檔後再結束
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	context.AfterFunc(ctx, stop) // 第二次訊號立即結束程序
	return signaling.Serve(ctx, &http.Server{Addr: ":" + *port, Handler: mux}, nil, hub, signaling.ShutdownTimeout)
}
