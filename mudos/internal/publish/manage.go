package publish

// 管理者的下架與恢復上架。只作用於上傳世界；內建世界用部署設定 -disable-worlds。

import (
	"context"
	"fmt"
	"log"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"mudos/internal/worldstore"
)

const (
	maxReasonRunes = 200
	takedownNotice = "這個世界已被管理者下架"
)

// Usage 是名額使用情形
type Usage struct {
	Total int `json:"total"`
	Used  int `json:"used"`
	// PerAccount 為 0 表示該帳號不受單一帳號上限限制
	PerAccount int `json:"per_account"`
	Owned      int `json:"owned"`
}

// Usage 回傳 account 看到的名額使用情形
func (m *Manager) Usage(account Account) (Usage, error) {
	entries, err := m.store.Entries()
	if err != nil {
		return Usage{}, err
	}
	u := Usage{Total: m.cfg.Limits.Total, Used: len(entries), PerAccount: m.cfg.Limits.PerAccount}
	if account.Admin {
		u.PerAccount = 0
	}
	for _, e := range entries {
		if e.OwnerID == account.ID {
			u.Owned++
		}
	}
	return u, nil
}

// All 回傳所有上傳世界，供管理者使用
func (m *Manager) All() ([]World, error) {
	entries, err := m.store.Entries()
	if err != nil {
		return nil, err
	}
	out := []World{}
	for _, e := range entries {
		out = append(out, m.describe(e))
	}
	return out, nil
}

func (m *Manager) describe(e worldstore.Entry) World {
	rt, loaded := m.cfg.Registry.Get(e.WorldID)
	// 同 ID 的內建世界在執行不代表這個上傳世界在執行
	return World{Entry: e, Running: loaded && m.isUploadedRuntime(rt)}
}

// managed 取得管理者要操作的項目。呼叫端必須持有 mu
func (m *Manager) managed(admin Account, worldID string) (worldstore.Entry, error) {
	if !admin.Admin {
		return worldstore.Entry{}, rejected("需要管理者權限")
	}
	e, found, err := m.store.Find(worldID)
	if err != nil {
		return e, err
	}
	if !found {
		return e, rejected("找不到上傳世界 %q", worldID)
	}
	return e, nil
}

// cleanReason 讓下架原因成為一行有長度上限的文字
func cleanReason(reason string) (string, error) {
	reason = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, reason))
	if utf8.RuneCountInString(reason) > maxReasonRunes {
		return "", rejected("原因最多 %d 個字", maxReasonRunes)
	}
	if reason == "" {
		reason = "未說明原因"
	}
	return reason, nil
}

// TakeDown 下架一個上傳世界：玩家回到大廳，之後不再載入，擁有者無法發佈它。
// 程式與存檔都保留，名額與 ID 仍被佔用。可能需要等進行中的版本切換完成。
func (m *Manager) TakeDown(admin Account, worldID, reason string) (string, error) {
	reason, err := cleanReason(reason)
	if err != nil {
		return "", err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	e, err := m.managed(admin, worldID)
	if err != nil {
		return "", err
	}
	e.TakenDown, e.TakedownReason, e.TakedownBy = true, reason, admin.Name
	// 先寫入清單：卸載途中當機，重啟後也不會再載入
	if err := m.store.Put(e); err != nil {
		return "", fmt.Errorf("無法寫入世界清單: %w", err)
	}
	log.Printf("⛔ 管理者 %s 下架世界 %s（擁有者 %s）：%s", admin.Name, worldID, e.OwnerName, reason)
	if !m.describe(e).Running {
		return "已下架", nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), unloadTimeout)
	defer cancel()
	if err := m.cfg.Hub.UnloadWorldWithNotice(ctx, worldID, takedownNotice); err != nil {
		log.Printf("⚠️ 下架世界 %s: %v", worldID, err)
		return "已下架。世界沒有正常結束，部分玩家可能沒有存檔；卡住的程式到伺服器重啟才會消失", nil
	}
	return "已下架，世界內的玩家已回到大廳", nil
}

// Restore 解除下架並啟動登記的版本。回傳值說明世界是否已經啟動。
func (m *Manager) Restore(admin Account, worldID string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, err := m.managed(admin, worldID)
	if err != nil {
		return "", err
	}
	if !e.TakenDown {
		return "", rejected("世界 %q 沒有被下架", worldID)
	}
	e.TakenDown, e.TakedownReason, e.TakedownBy = false, "", ""
	if err := m.store.Put(e); err != nil {
		return "", fmt.Errorf("無法寫入世界清單: %w", err)
	}
	log.Printf("♻️ 管理者 %s 解除世界 %s 的下架", admin.Name, worldID)
	if e.Disabled {
		return "已解除下架。世界先前無法啟動而停用，擁有者重新發佈後才會啟動", nil
	}
	if slices.Contains(m.cfg.Gateway.DisabledWorlds, worldID) {
		return "已解除下架。伺服器設定停用了這個世界，未啟動", nil
	}
	if _, loaded := m.cfg.Registry.Get(worldID); loaded {
		return "已解除下架。已有同 ID 的世界載入中，未啟動", nil
	}
	if err := m.run(e); err != nil {
		failure := m.startFailure(e, err)
		// 停用而非維持下架：讓擁有者能發佈修正版
		if disableErr := m.store.Disable(worldID, "恢復上架時無法啟動"); disableErr != nil {
			log.Printf("❌ 無法停用世界 %s: %v", worldID, disableErr)
		}
		return "已解除下架，但世界無法啟動，已停用。" + failure.Error(), nil
	}
	return "已恢復上架", nil
}
