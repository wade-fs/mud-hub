package repository

import (
	"context"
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
)

const backupDir = ".backups"

// Changes 是部署之後本機的修改
type Changes struct {
	Added, Modified, Deleted []string
}

func (c Changes) Empty() bool { return len(c.Added)+len(c.Modified)+len(c.Deleted) == 0 }

// ErrLocalChanges 表示更新會蓋掉本機修改
var ErrLocalChanges = errors.New("世界在部署後有本機修改（包含 Web IDE 編輯），更新會蓋掉它們")

func (d *Deployer) record(id string) (Record, error) {
	var r Record
	if id == "" || id != filepath.Base(id) || strings.HasPrefix(id, ".") {
		return r, fmt.Errorf("world_id %q 不合法", id)
	}
	raw, err := os.ReadFile(d.recordPath(id))
	if errors.Is(err, fs.ErrNotExist) {
		return r, fmt.Errorf("%q 不是由 worldctl 部署的世界", id)
	}
	if err != nil {
		return r, err
	}
	if err := json.Unmarshal(raw, &r); err != nil || r.WorldID != id {
		return r, fmt.Errorf("部署紀錄 %s 損毀", d.recordPath(id))
	}
	return r, nil
}

func (d *Deployer) changes(r Record) (Changes, error) {
	var c Changes
	info, err := os.Lstat(d.worldDir(r.WorldID))
	if err != nil {
		return c, err
	}
	if !info.IsDir() {
		return c, fmt.Errorf("%s 不是目錄", d.worldDir(r.WorldID))
	}
	current, err := hashTree(d.worldDir(r.WorldID))
	if err != nil {
		return c, err
	}
	for name, sum := range current {
		if old, ok := r.Files[name]; !ok {
			c.Added = append(c.Added, name)
		} else if old != sum {
			c.Modified = append(c.Modified, name)
		}
	}
	for name := range r.Files {
		if _, ok := current[name]; !ok {
			c.Deleted = append(c.Deleted, name)
		}
	}
	for _, list := range [][]string{c.Added, c.Modified, c.Deleted} {
		slices.Sort(list)
	}
	return c, nil
}

// Status 回傳部署紀錄與本機修改
func (d *Deployer) Status(id string) (Record, Changes, error) {
	r, err := d.record(id)
	if err != nil {
		return r, Changes{}, err
	}
	c, err := d.changes(r)
	return r, c, err
}

func (d *Deployer) requireUnchanged(r Record) error {
	c, err := d.changes(r)
	if err != nil {
		return err
	}
	if !c.Empty() {
		return fmt.Errorf("%w（新增 %d、修改 %d、刪除 %d；用 worldctl status 查看）", ErrLocalChanges, len(c.Added), len(c.Modified), len(c.Deleted))
	}
	return nil
}

// PrepareUpdate 準備將衍生世界更新到同一來源的另一個版本。
// 舊目錄會保留在備份目錄；運行資料不受影響。應在伺服器停止時套用。
func (d *Deployer) PrepareUpdate(ctx context.Context, id, ref string) (*Plan, error) {
	old, err := d.record(id)
	if err != nil {
		return nil, err
	}
	if err := d.requireUnchanged(old); err != nil {
		return nil, err
	}
	repo, err := normalizeSource(old.Repository)
	if err != nil {
		return nil, err
	}
	current, err := manifest.Load(d.worldDir(id), id)
	if err != nil {
		return nil, err
	}
	plan, err := d.stage(ctx, Request{Repository: repo, Ref: ref, Subdir: old.Subdir}, repo, id, &old)
	if err != nil {
		return nil, err
	}
	if plan.Record.Commit == old.Commit {
		plan.Close()
		return nil, fmt.Errorf("已經是 commit %s", old.Commit)
	}
	plan.Previous, plan.OldFeatures = old.Commit, features(current)
	plan.commit = func() error {
		unlock, err := d.lock()
		if err != nil {
			return err
		}
		defer unlock()
		now, err := d.record(id)
		if err != nil {
			return err
		}
		if now.Commit != old.Commit {
			return errors.New("世界在準備期間已被更新")
		}
		if err := d.requireUnchanged(now); err != nil {
			return err
		}
		backups := filepath.Join(d.WorldsDir, backupDir)
		if err := os.MkdirAll(backups, 0o755); err != nil {
			return err
		}
		backup := filepath.Join(backups, fmt.Sprintf("%s-%s-%.12s", id, time.Now().UTC().Format("20060102T150405.000000000"), old.Commit))
		if err := os.Rename(d.worldDir(id), backup); err != nil {
			return err
		}
		restore := func(cause error) error {
			if err := os.Rename(backup, d.worldDir(id)); err != nil {
				return fmt.Errorf("%w；且無法復原，舊版本在 %s: %v", cause, backup, err)
			}
			return cause
		}
		if err := os.Rename(plan.staging, d.worldDir(id)); err != nil {
			return restore(err)
		}
		if err := d.writeRecord(plan.Record); err != nil {
			if moveErr := os.Rename(d.worldDir(id), plan.staging); moveErr != nil {
				return fmt.Errorf("%w；舊版本在 %s", err, backup)
			}
			return restore(err)
		}
		return nil
	}
	return plan, nil
}
