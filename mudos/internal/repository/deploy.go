package repository

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"mudos/internal/manifest"
	"mudos/internal/platform"
)

// 下列目錄位於世界目錄之下但以 . 開頭，伺服器載入世界時會略過。
// 部署紀錄在世界本身之外，世界腳本改不到它。
const (
	recordDir  = ".deployments"
	stagingDir = ".staging"
	lockName   = ".worldctl.lock"
)

// Deployer 管理一台伺服器上的衍生世界
type Deployer struct {
	WorldsDir string // 伺服器的 -worlds
	DataDir   string // 伺服器的 -data
	// Accounts 是平台帳號檔；空字串時為 <DataDir>/platform/accounts.json
	Accounts string
	Limits   Limits
}

// Record 是部署紀錄
type Record struct {
	WorldID    string            `json:"world_id"`
	Repository string            `json:"repository"`
	Subdir     string            `json:"subdir,omitempty"`
	SourceID   string            `json:"source_world_id"`
	Commit     string            `json:"commit"`
	DeployedAt time.Time         `json:"deployed_at"`
	Files      map[string]string `json:"files"` // 部署完成時各檔案的雜湊
}

// Request 描述要部署的內容
type Request struct {
	Repository string
	Ref        string
	Subdir     string
}

// Plan 是已取得並通過檢查、尚未生效的內容
type Plan struct {
	Record   Record
	Previous string // 更新時原本的 commit
	Features []string
	// OldFeatures 更新前宣告的功能
	OldFeatures []string

	staging string
	work    string
	commit  func() error
}

// Close 丟棄尚未生效的內容。Apply 之後呼叫也安全。
func (p *Plan) Close() { _ = os.RemoveAll(p.work) }

// Apply 讓內容生效
func (p *Plan) Apply() error { return p.commit() }

func (d *Deployer) limits() Limits {
	if d.Limits == (Limits{}) {
		return DefaultLimits
	}
	return d.Limits
}

func (d *Deployer) accountsPath() string {
	if d.Accounts != "" {
		return d.Accounts
	}
	return filepath.Join(d.DataDir, "platform", "accounts.json")
}

func (d *Deployer) worldDir(id string) string { return filepath.Join(d.WorldsDir, id) }

func (d *Deployer) recordPath(id string) string {
	return filepath.Join(d.WorldsDir, recordDir, id+".json")
}

// lock 避免兩個 worldctl 同時修改
func (d *Deployer) lock() (func(), error) {
	path := filepath.Join(d.WorldsDir, lockName)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return nil, fmt.Errorf("另一個 worldctl 正在執行；若確定沒有，請刪除 %s", path)
	}
	if err != nil {
		return nil, err
	}
	f.Close()
	return func() { _ = os.Remove(path) }, nil
}

func exists(path string) (bool, error) {
	_, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// CheckIDUnused 確認 id 合法、非保留名稱，且沒有任何世界在這台伺服器留下資料或角色綁定，
// 避免新世界繼承舊的存檔與角色。worldctl 與玩家上傳共用。
func CheckIDUnused(id, dataDir, accountsPath string) error {
	probe, err := manifest.Parse([]byte(fmt.Sprintf(`{"manifest_version":1,"world_id":%q,"version":"0.0.0","name":"x"}`, id)), id)
	if err != nil || probe.WorldID != id {
		return fmt.Errorf("%w: world_id %q 不合法（小寫英數、- 或 _，開頭為英數，最多 64 字元）", ErrRules, id)
	}
	if slices.Contains(reservedWorldIDs, id) {
		return fmt.Errorf("%w: world_id %q 是保留名稱", ErrRules, id)
	}
	data := filepath.Join(dataDir, id)
	if found, err := exists(data); err != nil {
		return err
	} else if found {
		return fmt.Errorf("%w: %q 已被使用: 資料目錄已存在", ErrRules, id)
	}
	// 與伺服器啟動時相同的檢查：某份舊資料曾由同名世界目錄以其他 ID 建立時，伺服器會拒絕載入
	if err := manifest.CheckIdentity(probe, id, data, dataDir); err != nil {
		return fmt.Errorf("%w: %q 已被使用: %v", ErrRules, id, err)
	}
	if found, err := exists(accountsPath); err != nil {
		return err
	} else if found {
		store, err := platform.OpenStore(accountsPath)
		if err != nil {
			return err
		}
		accounts, err := store.List()
		if err != nil {
			return err
		}
		for _, a := range accounts {
			if _, bound := a.Characters[id]; bound {
				return fmt.Errorf("%w: %q 已被使用: 有平台帳號在此 ID 綁定了角色", ErrRules, id)
			}
		}
	}
	return nil
}

// available 確認 id 在本伺服器完全沒有使用過
func (d *Deployer) available(id string) error {
	if err := CheckIDUnused(id, d.DataDir, d.accountsPath()); err != nil {
		return err
	}
	for _, c := range []struct{ path, why string }{
		{d.worldDir(id), "世界目錄已存在"},
		{d.recordPath(id), "部署紀錄已存在"},
	} {
		if found, err := exists(c.path); err != nil {
			return err
		} else if found {
			return fmt.Errorf("%q 已被使用: %s (%s)。要更新已部署的世界請用 update", id, c.why, c.path)
		}
	}
	// 目錄名稱不一定等於 world_id
	entries, err := os.ReadDir(d.WorldsDir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if strings.EqualFold(e.Name(), id) {
			return fmt.Errorf("%q 已被使用: 世界目錄 %s", id, e.Name())
		}
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if m, err := manifest.Load(d.worldDir(e.Name()), e.Name()); err == nil && strings.EqualFold(m.WorldID, id) {
			return fmt.Errorf("%q 已被使用: 目錄 %s 中的世界", id, e.Name())
		}
	}
	return nil
}

func features(m manifest.Manifest) []string {
	var out []string
	for name, value := range m.Features {
		if enabled, isBool := value.(bool); !isBool || enabled {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

// rewriteManifest 改寫部署世界的身分，保留其他所有欄位
func rewriteManifest(dir, worldID, mudlibID string, source manifest.Source) error {
	path := filepath.Join(dir, manifest.FileName)
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	fields := map[string]any{}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&fields); err != nil {
		return err
	}
	// encoding/json 比對欄位名稱不分大小寫：移除變體，避免它們蓋過改寫後的值
	for key := range fields {
		for _, name := range []string{"world_id", "mudlib_id", "source"} {
			if strings.EqualFold(key, name) {
				delete(fields, key)
			}
		}
	}
	fields["world_id"] = worldID
	fields["mudlib_id"] = mudlibID
	fields["source"] = source
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(fields); err != nil {
		return err
	}
	return os.WriteFile(path, out.Bytes(), 0o644)
}

// hashTree 計算目錄中各檔案的雜湊；連結以其目標表示，不追蹤
func hashTree(dir string) (map[string]string, error) {
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		var sum string
		switch {
		case entry.Type()&fs.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			sum = "link:" + target
		case entry.Type().IsRegular():
			raw, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			digest := sha256.Sum256(raw)
			sum = hex.EncodeToString(digest[:])
		default:
			sum = "special"
		}
		out[filepath.ToSlash(rel)] = sum
		return nil
	})
	return out, err
}

// stage 取得內容、套用規則，並在世界目錄所在的檔案系統上準備好改寫後的副本
func (d *Deployer) stage(ctx context.Context, req Request, repo, worldID string, expect *Record) (plan *Plan, err error) {
	base := filepath.Join(d.WorldsDir, stagingDir)
	if err := os.MkdirAll(base, 0o755); err != nil {
		return nil, err
	}
	work, err := os.MkdirTemp(base, "work-")
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(work)
		}
	}()
	snap, err := fetch(ctx, repo, req.Ref, req.Subdir, work)
	if err != nil {
		return nil, err
	}
	if err := checkEntries(snap.entries, d.limits()); err != nil {
		return nil, err
	}
	staging := filepath.Join(work, "world")
	if err := snap.extract(ctx, staging); err != nil {
		return nil, err
	}
	upstream, err := checkManifest(staging)
	if err != nil {
		return nil, err
	}
	if expect != nil && upstream.WorldID != expect.SourceID {
		return nil, fmt.Errorf("此版本的 world_id 是 %q，原本部署的是 %q；不是同一個世界", upstream.WorldID, expect.SourceID)
	}
	if worldID == "" {
		worldID = upstream.WorldID // 沿用作者的 world_id
	}
	source := manifest.Source{WorldID: upstream.WorldID, Repository: repo, Commit: snap.commit}
	if err := rewriteManifest(staging, worldID, upstream.MudlibID, source); err != nil {
		return nil, err
	}
	final, err := manifest.Load(staging, worldID)
	if err != nil {
		return nil, err
	}
	if final.WorldID != worldID || final.Source != source {
		return nil, errors.New("改寫 manifest 失敗")
	}
	hashes, err := hashTree(staging)
	if err != nil {
		return nil, err
	}
	return &Plan{
		Record: Record{
			WorldID: worldID, Repository: repo, Subdir: req.Subdir, SourceID: upstream.WorldID,
			Commit: snap.commit, DeployedAt: time.Now().UTC(), Files: hashes,
		},
		Features: features(final), staging: staging, work: work,
	}, nil
}

func (d *Deployer) writeRecord(r Record) error {
	if err := os.MkdirAll(filepath.Join(d.WorldsDir, recordDir), 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	tmp := d.recordPath(r.WorldID) + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, d.recordPath(r.WorldID))
}

// Prepare 準備部署一個新的衍生世界 id。呼叫 Apply 之前伺服器上沒有任何變化。
func (d *Deployer) Prepare(ctx context.Context, req Request, id string) (*Plan, error) {
	repo, err := normalizeSource(req.Repository)
	if err != nil {
		return nil, err
	}
	// 指定了 ID 就先檢查，不必抓取就能拒絕
	if id != "" {
		if err := d.available(id); err != nil {
			return nil, err
		}
	}
	plan, err := d.stage(ctx, req, repo, id, nil)
	if err != nil {
		return nil, err
	}
	if id == "" {
		id = plan.Record.WorldID
		if err := d.available(id); err != nil {
			plan.Close()
			return nil, err
		}
	}
	plan.commit = func() error {
		unlock, err := d.lock()
		if err != nil {
			return err
		}
		defer unlock()
		// 準備期間可能有變化；改名到空目錄在部分系統上會成功，必須在鎖內再確認
		if err := d.available(id); err != nil {
			return err
		}
		if err := d.writeRecord(plan.Record); err != nil {
			return err
		}
		if err := os.Rename(plan.staging, d.worldDir(id)); err != nil {
			_ = os.Remove(d.recordPath(id))
			return err
		}
		return nil
	}
	return plan, nil
}
