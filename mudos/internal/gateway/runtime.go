package gateway

import (
	"fmt"
	"log"
	"mudos/internal/confine"
	"path/filepath"
	"runtime/debug"

	"mudos/driver"
	"mudos/internal/federation"
	"mudos/internal/manifest"
	"mudos/object"
)

// WorldManifest 世界描述，格式與驗證規則見 internal/manifest
type WorldManifest = manifest.Manifest

// WorldInfo 對外公開的世界資訊與即時狀態（供 /api/worlds 回傳）
type WorldInfo struct {
	WorldID       string                       `json:"world_id"`
	MudlibID      string                       `json:"mudlib_id,omitempty"`
	Version       string                       `json:"version,omitempty"`
	Name          string                       `json:"name"`
	NameEN        string                       `json:"name_en,omitempty"`
	Description   string                       `json:"description,omitempty"`
	Rating        string                       `json:"rating,omitempty"`
	Features      map[string]any               `json:"features,omitempty"`
	I18nOverrides map[string]map[string]string `json:"i18n_overrides,omitempty"`
	OnlineCount   int                          `json:"online_count"`
	HasTheme      bool                         `json:"has_theme"`
	// Uploaded 表示玩家上傳的世界；Publisher 是上傳者的帳號名稱
	Uploaded  bool   `json:"uploaded,omitempty"`
	Publisher string `json:"publisher,omitempty"`
}

// WorldRuntime 抽象單一世界的執行期介面，隔離 Gateway 與底層 Driver 實作
type WorldRuntime interface {
	WorldID() string
	Manifest() WorldManifest
	Info() WorldInfo
	ThemeDir() string
	AttachSession(sessionID, username, lang string, identity *driver.PlatformIdentity, onOutput func(string), onAttached func()) (*driver.PlayerConnection, error)
	DetachSession(pConn *driver.PlayerConnection)
	ProcessCommand(pConn *driver.PlayerConnection, input string)
	SaveWebFile(pConn *driver.PlayerConnection, path, content string) (compileOK bool, resolvedPath string, errMsg string)
	CloseEditor(pConn *driver.PlayerConnection)
	ReceiveFederationChat(chat FederationChat)
	SetCallbacks(onUsernameUpdate func(sid, newName string), onDisconnect func(sid string))
	Driver() *driver.Driver
	Stop()
}

// WorldRegistry 提供依 world_id 查詢與列舉可用世界的能力
type WorldRegistry interface {
	Get(worldID string) (WorldRuntime, bool)
	List() []WorldInfo
}

// themeSubdir 是世界目錄中主題資源的位置
var themeSubdir = filepath.Join("web", "theme")

// DriverRuntime 將 *driver.Driver 包裝為具備 panic 隔離的 WorldRuntime
type DriverRuntime struct {
	manifest WorldManifest
	driver   *driver.Driver
	themeDir string

	uploaded  bool
	publisher string
}

// NewDriverRuntime 建立以 Go Driver 執行的世界實例包裝器
func NewDriverRuntime(manifest WorldManifest, d *driver.Driver, worldDir string) *DriverRuntime {
	themeDir := ""
	if worldDir != "" {
		// 主題目錄本身也可能是世界夾帶的連結
		if theme, err := confine.New(worldDir, themeSubdir); err == nil {
			if info, err := theme.Stat(); err == nil && info.IsDir() {
				themeDir = theme.String()
			}
		}
	}
	return &DriverRuntime{
		manifest: manifest,
		driver:   d,
		themeDir: themeDir,
	}
}

func (r *DriverRuntime) WorldID() string         { return r.manifest.WorldID }
func (r *DriverRuntime) Manifest() WorldManifest { return r.manifest }
func (r *DriverRuntime) ThemeDir() string        { return r.themeDir }
func (r *DriverRuntime) Driver() *driver.Driver  { return r.driver }

func (r *DriverRuntime) Info() WorldInfo {
	online := 0
	if r.driver != nil {
		online = r.driver.OnlineCount()
	}
	return WorldInfo{
		WorldID:       r.manifest.WorldID,
		MudlibID:      r.manifest.MudlibID,
		Version:       r.manifest.Version,
		Name:          r.manifest.Name,
		NameEN:        r.manifest.NameEN,
		Description:   r.manifest.Description,
		Rating:        r.manifest.Rating,
		Features:      r.manifest.Features,
		I18nOverrides: r.manifest.I18nOverrides,
		OnlineCount:   online,
		HasTheme:      r.themeDir != "",
		Uploaded:      r.uploaded,
		Publisher:     r.publisher,
	}
}

func (r *DriverRuntime) safeRun(op string, fn func()) (panicked bool) {
	defer func() {
		if rec := recover(); rec != nil {
			panicked = true
			log.Printf("🛡️ [Gateway:%s] recovered panic in %s: %v\n%s", r.manifest.WorldID, op, rec, string(debug.Stack()))
		}
	}()
	// recover 在外層：fn panic 時執行鎖仍會由 Exec 的 defer 釋放
	if r.driver != nil {
		r.driver.Exec(fn)
	} else {
		fn()
	}
	return false
}

func (r *DriverRuntime) AttachSession(sessionID, username, lang string, identity *driver.PlatformIdentity, onOutput func(string), onAttached func()) (*driver.PlayerConnection, error) {
	if r.driver == nil {
		return nil, fmt.Errorf("world %s driver is not initialized", r.manifest.WorldID)
	}

	pConn := driver.NewPlayerConnection(nil, nil)
	pConn.SessionID = sessionID
	pConn.Username = username
	pConn.Platform = identity
	pConn.OutputCallback = func(mudText string) {
		defer func() { recover() }()
		if pConn.IsActive() && onOutput != nil {
			onOutput(mudText)
		}
	}

	var userObj *object.LPCObject
	if r.safeRun("AttachSession", func() {
		userObj = r.driver.AcceptConnection(pConn, lang)
		if userObj != nil {
			pConn.Object = userObj
			r.driver.RegisterInteractive(userObj, pConn)
			if onAttached != nil {
				onAttached()
			}
			r.driver.RunCommand(pConn, userObj, "logon", nil)
		}
	}) {
		pConn.Shutdown()
		if pConn.Object != nil {
			r.driver.UnregisterInteractive(pConn.Object)
		}
		return nil, fmt.Errorf("world %s panicked while attaching session", r.manifest.WorldID)
	}

	if userObj == nil {
		pConn.Shutdown()
		return nil, fmt.Errorf("world %s rejected connection", r.manifest.WorldID)
	}
	return pConn, nil
}

func (r *DriverRuntime) DetachSession(pConn *driver.PlayerConnection) {
	if r.driver == nil || pConn == nil {
		return
	}
	r.safeRun("DetachSession", func() {
		pConn.SetActive(false)
		defer pConn.Shutdown()
		obj := pConn.Object
		pConn.Object = nil
		if obj != nil {
			r.driver.RunCommand(pConn, obj, "net_dead", nil)
			r.driver.UnregisterInteractive(obj)
		}
	})
}

func (r *DriverRuntime) ProcessCommand(pConn *driver.PlayerConnection, input string) {
	if r.driver == nil || pConn == nil {
		return
	}
	r.safeRun("ProcessCommand", func() {
		r.driver.ProcessCommand(pConn, input)
	})
}

func (r *DriverRuntime) SaveWebFile(pConn *driver.PlayerConnection, path, content string) (bool, string, string) {
	if r.driver == nil || pConn == nil {
		return false, "", "session not attached"
	}

	var compileOK bool
	var resolvedPath string
	var errMsg string

	if r.safeRun("SaveWebFile", func() {
		obj := pConn.Object
		if obj == nil {
			errMsg = "session not attached"
			return
		}
		resolvedPath = r.driver.ResolvePath(obj.Filename, path)
		allowed, permErr := r.driver.CheckWritePermission(obj, resolvedPath, "save_web_file")
		if !allowed {
			r.driver.TellObject(obj, "❌ 存檔失敗："+permErr+"\n")
			errMsg = permErr
			return
		}

		fullPath, err := r.driver.ResolveWritePath(resolvedPath)
		if err != nil {
			r.driver.TellObject(obj, "❌ 存檔失敗："+err.Error()+"\n")
			errMsg = err.Error()
			return
		}
		if err := fullPath.WriteFile([]byte(content), 0644); err != nil {
			r.driver.TellObject(obj, "❌ 存檔失敗："+err.Error()+"\n")
			errMsg = err.Error()
			return
		}

		r.driver.TellObject(obj, "✅ 檔案 "+resolvedPath+" 已儲存。\n")

		if ob := r.driver.FindObject(resolvedPath); ob != nil {
			r.driver.DestructObject(ob)
		}
		if _, err := r.driver.LoadObject(resolvedPath); err != nil {
			errMsg = err.Error()
			r.driver.TellObject(obj, "❌ 編譯失敗："+errMsg+"\n")
			return
		}

		compileOK = true
		r.driver.TellObject(obj, "✅ 編譯成功。\n")
	}) {
		return false, resolvedPath, "internal panic during save"
	}

	return compileOK, resolvedPath, errMsg
}

func (r *DriverRuntime) CloseEditor(pConn *driver.PlayerConnection) {
	if r.driver == nil || pConn == nil {
		return
	}
	r.safeRun("CloseEditor", func() {
		if pConn.Object == nil {
			return
		}
		r.driver.CallFunction(pConn.Object, "cleanup_editor", nil)
	})
}

// FederationChat 是一則跨服聊天。本機訊息的 NodeID 為空。
type FederationChat struct {
	NodeID     string
	ServerName string
	FromWorld  string
	ToWorld    string // 空字串或 "*" 表示所有世界
	Sender     string
	Text       string
}

// federationDaemon 只負責顯示。它固定由 Driver 指定，遠端無法選擇呼叫哪個物件或函式。
const federationDaemon = "/secure/federation_d.c"

// ReceiveFederationChat 是跨服文字進入 LPC 的唯一入口，所有欄位在此清理。
func (r *DriverRuntime) ReceiveFederationChat(chat FederationChat) {
	if r.driver == nil {
		return
	}
	text := federation.CleanText(chat.Text, federation.MaxChatRunes)
	if text == "" {
		return
	}
	nodeID := federation.CleanText(chat.NodeID, 64)
	serverName := federation.CleanText(chat.ServerName, federation.MaxNameRunes)
	fromWorld := federation.CleanText(chat.FromWorld, 64)
	sender := federation.CleanText(chat.Sender, federation.MaxSenderRunes)
	r.safeRun("ReceiveFederationChat", func() {
		daemon, err := r.driver.LoadObject(federationDaemon)
		if err != nil || daemon == nil {
			return
		}
		r.driver.CallFunction(daemon, "receive_federation_chat", []object.Object{
			&object.String{Value: nodeID},
			&object.String{Value: serverName},
			&object.String{Value: fromWorld},
			&object.String{Value: sender},
			&object.String{Value: text},
		})
	})
}

func (r *DriverRuntime) SetCallbacks(onUsernameUpdate func(sid, newName string), onDisconnect func(sid string)) {
	if r.driver == nil {
		return
	}
	r.driver.Exec(func() {
		r.driver.OnUsernameUpdate = onUsernameUpdate
		r.driver.OnDisconnect = onDisconnect
	})
}

func (r *DriverRuntime) Stop() {
	if r.driver != nil {
		r.driver.Stop()
	}
}
