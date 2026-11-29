package federation

import (
	"bufio"
	"bytes"
	"encoding/hex"
	"fmt"
	"io/fs"
	"log"
	"os"
	"strings"
	"sync"
	"time"
)

// 檢查清單檔是否變更的最短間隔，避免洪水訊息造成大量磁碟讀取
const listCheckInterval = time.Second

// NodeList 是節點 ID 清單檔：每行一個 node_id，# 之後為註解。修改後不需重啟。
type NodeList struct {
	path string
	// denyOnError 讀取或解析失敗時清單視為無效（用於允許清單）；
	// 否則沿用上次成功讀到的內容（用於封鎖清單）
	denyOnError bool
	now         func() time.Time

	mu      sync.Mutex
	ids     map[string]bool
	valid   bool
	checked time.Time
	modTime time.Time
	size    int64
}

func parseNodeList(raw []byte) (map[string]bool, error) {
	ids := map[string]bool{}
	sc := bufio.NewScanner(bytes.NewReader(raw))
	for line := 1; sc.Scan(); line++ {
		text, _, _ := strings.Cut(sc.Text(), "#")
		if text = strings.ToLower(strings.TrimSpace(text)); text == "" {
			continue
		}
		// 打錯的 ID 會讓封鎖失效或讓節點被意外拒絕，因此整份拒絕
		if decoded, err := hex.DecodeString(text); err != nil || len(decoded) != 32 {
			return nil, fmt.Errorf("第 %d 行不是節點 ID（64 個十六進位字元）", line)
		}
		ids[text] = true
	}
	return ids, sc.Err()
}

// OpenNodeList 讀取清單。啟動時檔案必須存在且格式正確。
func OpenNodeList(path string, denyOnError bool) (*NodeList, error) {
	l := &NodeList{path: path, denyOnError: denyOnError, now: time.Now}
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if err := l.load(info); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	l.checked = l.now()
	return l, nil
}

func (l *NodeList) load(info fs.FileInfo) error {
	if !info.Mode().IsRegular() {
		return fmt.Errorf("不是一般檔案")
	}
	raw, err := os.ReadFile(l.path)
	if err != nil {
		return err
	}
	ids, err := parseNodeList(raw)
	if err != nil {
		return err
	}
	l.ids, l.valid, l.modTime, l.size = ids, true, info.ModTime(), info.Size()
	return nil
}

func (l *NodeList) refresh() {
	now := l.now()
	if now.Sub(l.checked) < listCheckInterval {
		return
	}
	l.checked = now
	info, err := os.Stat(l.path)
	if err == nil {
		if l.valid && info.ModTime().Equal(l.modTime) && info.Size() == l.size {
			return
		}
		err = l.load(info)
	}
	if err != nil {
		if l.denyOnError {
			if l.valid {
				log.Printf("⚠️ federation: 允許清單 %s 無法使用，拒絕所有節點: %v", l.path, err)
			}
			l.valid = false
		} else {
			log.Printf("⚠️ federation: 無法更新封鎖清單 %s，沿用先前內容: %v", l.path, err)
		}
	}
}

// Lookup 回報 nodeID 是否在清單中；ok 為 false 表示清單目前無效
func (l *NodeList) Lookup(nodeID string) (listed, ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.refresh()
	return l.ids[strings.ToLower(nodeID)], l.valid
}

// NodeFilter 組合封鎖與允許清單；兩者皆可為 nil
type NodeFilter struct {
	Block, Allow *NodeList
}

// Admits 回報是否接受 nodeID
func (f NodeFilter) Admits(nodeID string) bool {
	if f.Block != nil {
		if listed, ok := f.Block.Lookup(nodeID); !ok || listed {
			return false
		}
	}
	if f.Allow != nil {
		if listed, ok := f.Allow.Lookup(nodeID); !ok || !listed {
			return false
		}
	}
	return true
}
