package main

import (
	"net/http"
	"path/filepath"
	"time"

	"mudos/internal/fedlink"
	"mudos/internal/gateway"
	"mudos/internal/platformlink"
	"mudos/internal/publish"
	"mudos/internal/repository"
	"mudos/internal/signaling"
)

// publishCooldown 避免單一帳號持續佔用唯一的抓取名額
const publishCooldown = 30 * time.Second

// publishAPI 組裝世界發佈所需的元件
func publishAPI(cfg gateway.Config, reg *gateway.Registry, hub *signaling.Hub, mode publish.Mode, publicHost string,
	limits publish.Limits, auth *platformlink.Service, fed *fedlink.Service) (*publish.API, error) {
	uploader := &repository.Uploader{
		// 暫存目錄與版本目錄在同一個檔案系統，安裝版本時只需改名
		StagingDir: filepath.Join(cfg.UploadedDir, ".staging"),
		Host:       publicHost,
		BuiltinIDs: builtinIDs(cfg.WorldsDir, reg),
		Policy:     repository.DefaultUploadPolicy(),
	}
	if err := uploader.Sweep(); err != nil {
		return nil, err
	}
	manager, err := publish.New(publish.Config{
		Gateway: cfg, Registry: reg, Hub: hub, Fetcher: uploader, AccountsPath: auth.AccountsPath(), Limits: limits,
		Wire: func(rt gateway.WorldRuntime) {
			auth.WireWorld(rt)
			fed.WireWorld(hub, rt)
		},
	})
	if err != nil {
		return nil, err
	}
	return &publish.API{
		Manager: manager, Mode: mode, PublisherName: uploader.PublisherName, Cooldown: publishCooldown,
		CheckOrigin: auth.CheckOrigin,
		Authenticate: func(r *http.Request) (publish.Account, bool) {
			id, ok := auth.Authenticate(r)
			return publish.Account{ID: id.AccountID, Name: id.Name, Admin: id.Admin}, ok
		},
	}, nil
}

// builtinIDs 只列出從內建世界目錄載入的世界。上傳世界也在 reg 中，列入會使作者無法再次發佈。
func builtinIDs(worldsDir string, reg *gateway.Registry) []string {
	var ids []string
	for _, rt := range reg.Runtimes() {
		rel, err := filepath.Rel(worldsDir, rt.Driver().Config.MudLibPath)
		if err == nil && filepath.IsLocal(rel) {
			ids = append(ids, rt.WorldID())
		}
	}
	return ids
}
