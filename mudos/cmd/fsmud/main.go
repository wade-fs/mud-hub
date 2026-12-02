// cmd/webmud/main.go
package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"io/fs"
	"log"
	"mudos/internal/confine"
	"net/http"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"mudos"
	"mudos/driver"
	"mudos/internal/emailverify"
	"mudos/internal/fedlink"
	"mudos/internal/gateway"
	"mudos/internal/manifest"
	"mudos/internal/platformlink"
	"mudos/internal/signaling"
)

func main() {
	legacyHub := flag.String("hub", "none", "已停用（保留以免既有啟動指令失敗）")
	fedOptions := fedlink.RegisterFlags(flag.CommandLine)
	authOptions := platformlink.RegisterFlags(flag.CommandLine)
	port := flag.String("port", "8080", "HTTP server port")
	mudlib := flag.String("mudlib", "", "mudlib directory (required)")
	common := flag.String("common", "", "common mudlib overlay directory (read-only base)")
	dataDir := flag.String("data", "", "writable /data directory (defaults to <mudlib>/data)")
	logDir := flag.String("log", "", "writable /log directory (defaults to <data>/log)")
	master := flag.String("master", "master.c", "Master of world in mudlib directory")
	simul := flag.String("simul", "", "SimulEfun file path (optional, master's get_simul_efun takes precedence)")
	gInclude := flag.String("ginclude", "", "Global include file (e.g. globals.h)")
	legacy := flag.Bool("legacy", false, "Enable legacy mode (strip modifiers, etc.)")
	envFile := flag.String("env-file", ".env", "KEY=VALUE file with SMTP_* and SUPER_ADMIN_EMAIL; variables already in the environment win; a missing file is fine")
	emailDev := flag.Bool("email-dev", false, "development only: without SMTP settings, print verification codes to the log")
	flag.Parse()

	if *mudlib == "" {
		log.Fatalf("❌ 請以 -mudlib 指定世界目錄，例如 -mudlib mudlib/worlds/formosa-saga -common mudlib/common")
	}

	log.Printf("正在初始化 WebMUD 伺服器 (%s 模式)...", *mudlib)

	worldManifest, err := checkManifest(*mudlib)
	if err != nil {
		log.Fatalf("❌ 無法啟動世界: %v", err)
	}

	resolvedData := *dataDir
	if resolvedData == "" {
		resolvedData = resolveDefaultDataPath(*mudlib)
	}

	// 單一世界模式沒有 data 根目錄可掃描，只比對資料目錄自身的紀錄
	worldDirName := filepath.Base(filepath.Clean(*mudlib))
	recordIdentity := worldManifest != nil && resolvedData != ""
	if recordIdentity {
		if err := manifest.CheckIdentity(*worldManifest, worldDirName, resolvedData, ""); err != nil {
			log.Fatalf("❌ 無法啟動世界: %v", err)
		}
	}

	// email 認證：測試模式用記憶體信箱（LPC 測試可用 email_test_code 取碼）
	var mailer *emailverify.Service
	if os.Getenv("MUD_TEST_MODE") == "1" {
		mailer = emailverify.NewTest("admin@example.test")
	} else {
		if err := emailverify.LoadEnvFile(*envFile); err != nil {
			log.Fatalf("❌ 無法讀取 -env-file %s: %v", *envFile, err)
		}
		mailer = emailverify.NewFromConfig(emailverify.ConfigFromEnv(), *emailDev)
	}

	// 1. 準備 MUD 引擎配置
	config := driver.DriverConfig{
		Email:               mailer,
		MudLibPath:          *mudlib,
		CommonPath:          *common,
		DataPath:            resolvedData,
		LogPath:             *logDir,
		MasterFile:          *master,
		SimulEfunFile:       *simul,
		GlobalInclude:       *gInclude,
		StripModifiers:      *legacy,
		WritablePaths:       manifestWritablePaths(worldManifest),
		MudOSCompat:         worldManifest != nil && worldManifest.Engine.MudOSCompat,
		HeartBeatTick:       0,               // 預設關閉，由各物件自行開啟
		CleanUpInterval:     5 * time.Minute, // 5分鐘執行一次 GC
		EmbeddedFS:          mudos.Assets,
	}

	// 針對 legacy 模式的特別調整
	if *legacy {
		config.HeartBeatTick = 2 * time.Second
		config.CleanUpInterval = 15 * time.Minute
		if config.SimulEfunFile == "" {
			config.SimulEfunFile = "/adm/obj/simul_efun.c"
		}
		if config.GlobalInclude == "" {
			config.GlobalInclude = "globals.h"
		}
	}

	// 2. 初始化 MUD 腳本引擎
	d := driver.New(config)

	if err := d.Start(); err != nil {
		log.Fatalf("致命錯誤: %v", err)
	}
	log.Println("MUD 引擎啟動成功！")

	if recordIdentity {
		if err := manifest.SaveIdentity(*worldManifest, worldDirName, resolvedData); err != nil {
			log.Printf("⚠️ 無法寫入世界身分紀錄: %v", err)
		}
	}

	// 4. 初始化 WebSocket 與 P2P 信令中心
	hub := signaling.NewHub(d)
	go hub.Run()

	// 同步玩家名稱至信令中心
	d.Exec(func() {
		d.OnUsernameUpdate = func(sid, newName string) {
			hub.UpdateClientUsername(sid, newName)
		}
	})

	// 5. 跨服通訊 (Federation)
	if *legacyHub != "none" && *legacyHub != "" {
		log.Println("⚠️ -hub 已停用：舊跨服通道沒有認證，已移除。跨服通訊請改用 -federation-url")
	}
	var worldInfo manifest.Manifest
	if worldManifest != nil {
		worldInfo = *worldManifest
	}
	worldInfo.WorldID = cmp.Or(worldInfo.WorldID, worldDirName)
	defaultKey := ""
	if resolvedData != "" {
		// 資料目錄的上一層：持久化磁碟上、但在遊戲腳本可存取範圍之外
		defaultKey = filepath.Join(filepath.Dir(filepath.Clean(resolvedData)), "node.key")
	}
	worlds := []gateway.WorldRuntime{gateway.NewDriverRuntime(worldInfo, d, "")}
	defaultAccounts := ""
	if resolvedData != "" {
		defaultAccounts = filepath.Join(filepath.Dir(filepath.Clean(resolvedData)), "platform", "accounts.json")
	}
	auth, err := platformlink.Start(platformlink.Config{
		Options: *authOptions, DefaultAccountsPath: defaultAccounts, Hub: hub, Worlds: worlds,
	})
	if err != nil {
		log.Fatalf("❌ 無法啟動平台認證: %v", err)
	}
	defer auth.Stop()
	auth.Register(http.DefaultServeMux)

	fed, err := fedlink.Start(fedlink.Config{
		Options: *fedOptions, DefaultKeyPath: defaultKey, Port: *port, Hub: hub, Worlds: worlds,
	})
	if err != nil {
		log.Fatalf("❌ 無法啟動跨服通訊: %v", err)
	}
	defer fed.Stop()
	fed.Register(http.DefaultServeMux)

	// 6. 設定 HTTP 與 WebSocket 路由
	http.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		signaling.HandleWS(hub, w, r)
	})

	// 混合模式網頁服務
	setupStaticServer(http.DefaultServeMux, *mudlib, *common)

	// 7. 啟動 Web 伺服器
	log.Printf("Web 伺服器監聽中 :%s\n", *port)
	// SIGINT / SIGTERM（容器重新部署）時讓線上玩家存檔後再結束
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	context.AfterFunc(ctx, stop) // 第二次訊號立即結束程序
	if err := signaling.Serve(ctx, &http.Server{Addr: ":" + *port}, nil, hub, signaling.ShutdownTimeout); err != nil {
		log.Fatalf("❌ %v", err)
	}
	log.Println("👋 伺服器已停止")
}

func setupStaticServer(mux *http.ServeMux, mudlib, common string) {
	// 若世界層擁有獨立主題資源 (web/theme/)，掛載於 /theme/
	themeSubdir := filepath.Join("web", "theme")
	if info, err := os.Stat(filepath.Join(mudlib, themeSubdir)); err == nil && info.IsDir() {
		log.Printf("🎨 [WEB] 掛載世界主題目錄: %s -> /theme/\n", filepath.Join(mudlib, themeSubdir))
		// 以世界目錄為界：主題目錄與其中的檔案都可能是世界夾帶的連結
		mux.HandleFunc("/theme/", func(w http.ResponseWriter, r *http.Request) {
			request := strings.TrimPrefix(r.URL.Path, "/theme/")
			if request == "" || !confine.ServeFile(w, r, mudlib, themeSubdir, request) {
				http.NotFound(w, r)
			}
		})
	}

	// 靜態網頁層：base 是管理者設定的目錄，dir 是其下（可能來自世界內容）的子目錄
	type layer struct{ base, dir string }
	var staticLayers []layer
	candidates := []layer{{mudlib, filepath.Join("web", "static")}}
	if common != "" {
		candidates = append(candidates, layer{common, filepath.Join("web", "static")})
	}
	candidates = append(candidates, layer{"web", ""}, layer{filepath.Join("web", "static"), ""})
	for _, c := range candidates {
		if info, err := os.Stat(filepath.Join(c.base, c.dir)); err == nil && info.IsDir() {
			staticLayers = append(staticLayers, c)
		}
	}

	var fallbackHandler http.Handler
	if len(staticLayers) == 0 {
		embedPath := strings.TrimPrefix(filepath.ToSlash(filepath.Join(mudlib, "web", "static")), "/")
		log.Printf("📦 [WEB] 使用內建嵌入網頁檔案: %s\n", embedPath)
		subFS, err := fs.Sub(mudos.Assets, embedPath)
		if err != nil && common != "" {
			commonEmbed := strings.TrimPrefix(filepath.ToSlash(filepath.Join(common, "web", "static")), "/")
			subFS, err = fs.Sub(mudos.Assets, commonEmbed)
		}
		if err != nil {
			log.Printf("⚠️ 無法開啟嵌入網頁目錄: %v\n", err)
		} else {
			fallbackHandler = http.FileServer(http.FS(subFS))
		}
	} else {
		log.Printf("🌐 [WEB] 使用疊層磁碟網頁目錄: %v\n", staticLayers)
	}

	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		cleanReq := path.Clean("/" + r.URL.Path)
		relReq := strings.TrimPrefix(cleanReq, "/")
		if relReq == "" {
			relReq = "index.html"
		}

		for _, l := range staticLayers {
			if confine.ServeFile(w, r, l.base, l.dir, relReq) {
				return
			}
		}

		if fallbackHandler != nil {
			fallbackHandler.ServeHTTP(w, r)
			return
		}
		http.NotFound(w, r)
	})
}

// manifestWritablePaths 取出 manifest 的 engine.writable_paths（單一世界模式也要有，行為才與 Gateway 一致）
func manifestWritablePaths(mf *manifest.Manifest) []string {
	if mf == nil {
		return nil
	}
	return mf.Engine.WritablePaths
}

// checkManifest 驗證世界的 manifest。沒有 manifest 的 mudlib（如 testlib、嵌入式 mudlib）照舊可用。
// 單一世界模式沒有其他世界可退，manifest 不合格時不啟動。
// 沒有 manifest 時回傳 (nil, nil)。
func checkManifest(mudlibPath string) (*manifest.Manifest, error) {
	mf, err := manifest.Load(mudlibPath, filepath.Base(filepath.Clean(mudlibPath)))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	for _, warning := range mf.Warnings {
		log.Printf("⚠️ manifest: %s", warning)
	}
	return &mf, nil
}

// resolveDefaultDataPath 預設將可寫入的資料目錄放在與 mudlib/ 同層的 data/<world_id>/
func resolveDefaultDataPath(mudlibPath string) string {
	clean := filepath.Clean(mudlibPath)
	base := filepath.Base(clean)
	if base == "" || base == "." || base == "testlib" {
		return ""
	}

	worldID := base
	if mf, err := manifest.Load(clean, base); err == nil {
		worldID = mf.WorldID
	}

	// 若路徑為 .../mudlib/worlds/<world>，data 與 mudlib 同層 (<root>/data/<world_id>)
	parent := filepath.Dir(clean)
	if filepath.Base(parent) == "worlds" {
		mudlibRoot := filepath.Dir(parent)
		if filepath.Base(mudlibRoot) == "mudlib" {
			return filepath.Join(filepath.Dir(mudlibRoot), "data", worldID)
		}
	}
	return filepath.Join("data", worldID)
}
