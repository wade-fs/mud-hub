// cmd/test-fs/main.go
package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

type WsMsg struct {
	Type    string `json:"type"`
	Payload string `json:"payload"`
}

func resolveRepoRoot(mudlib string) (string, error) {
	if filepath.IsAbs(mudlib) {
		return ".", nil
	}
	for _, dir := range []string{".", ".."} {
		if info, err := os.Stat(filepath.Join(dir, mudlib)); err == nil && info.IsDir() {
			return dir, nil
		}
	}
	return "", fmt.Errorf("找不到 mudlib 目錄 %q（已檢查 . 與 ..）", mudlib)
}

func waitForPort(addr string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		conn, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
		if err == nil {
			conn.Close()
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return fmt.Errorf("伺服器在 %s 內未就緒 (%s)", timeout, addr)
}

func run() error {
	port := flag.String("port", "28765", "HTTP/WebSocket server port")
	mudlib := flag.String("mudlib", "mudlib/worlds/fantasy-space", "mudlib directory relative to repo root")
	binPath := flag.String("bin", "bin/mudhub", "mudhub binary path relative to repo root")
	flag.Parse()

	repoRoot, err := resolveRepoRoot(*mudlib)
	if err != nil {
		return err
	}
	absRoot, err := filepath.Abs(repoRoot)
	if err != nil {
		return err
	}

	tmpDir, err := os.MkdirTemp("", "test-fs-*")
	if err != nil {
		return fmt.Errorf("建立暫存資料目錄失敗: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	dataDir := filepath.Join(tmpDir, "data")
	logDir := filepath.Join(tmpDir, "log")

	// 1. 啟動 bin/mudhub 伺服器 (Legacy FS 模式)
	log.Printf("🚀 正在啟動 Legacy FS 伺服器進行整合測試 (port=%s, mudlib=%s)...", *port, *mudlib)

	resolvedBin := *binPath
	if !filepath.IsAbs(resolvedBin) {
		resolvedBin = filepath.Join(absRoot, resolvedBin)
	}

	cmd := exec.Command(
		resolvedBin,
		"-platform-auth=false",
		"-mudlib", *mudlib,
		"-data", dataDir,
		"-log", logDir,
		"-master", "/adm/obj/master.c",
		"-port", *port,
		"-legacy",
	)
	cmd.Dir = absRoot

	// 為了能觀察內部錯誤，我們捕獲輸出
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = os.Stderr

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("無法啟動伺服器: %w", err)
	}

	// 非同步讀取伺服器日誌
	go func() {
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			line := scanner.Text()
			if strings.Contains(line, "RUNTIME ERROR") || strings.Contains(line, "panic") || strings.Contains(line, "致命錯誤") {
				fmt.Printf("\n🔥 [SERVER ERROR]: %s\n", line)
			}
		}
	}()

	defer func() {
		log.Println("🛑 正在關閉伺服器...")
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()

	// 2. 等待伺服器就緒
	host := "127.0.0.1:" + *port
	if err := waitForPort(host, 15*time.Second); err != nil {
		return err
	}

	// 3. 建立 WebSocket 連線
	log.Printf("🔌 正在建立 WebSocket 連線至 %s...", host)
	u := url.URL{Scheme: "ws", Host: host, Path: "/ws"}
	conn, _, err := websocket.DefaultDialer.Dial(u.String(), nil)
	if err != nil {
		return fmt.Errorf("連線失敗: %w", err)
	}
	defer conn.Close()

	// 讀取回傳並匹配關鍵字
	type reader struct {
		ch   chan string
		conn *websocket.Conn
	}
	startReader := func(c *websocket.Conn) *reader {
		r := &reader{ch: make(chan string, 100), conn: c}
		go func() {
			for {
				_, message, err := c.ReadMessage()
				if err != nil {
					return
				}
				var msg WsMsg
				if err := json.Unmarshal(message, &msg); err == nil {
					if msg.Type == "mud_text" || msg.Type == "chat" {
						fmt.Printf("🖥️  [Server]: %s\n", msg.Payload)
						r.ch <- msg.Payload
					}
				}
			}
		}()
		return r
	}

	waitFor := func(r *reader, keyword string, timeout time.Duration) (string, bool) {
		deadline := time.Now().Add(timeout)
		for time.Now().Before(deadline) {
			select {
			case msg := <-r.ch:
				if strings.Contains(msg, keyword) {
					return msg, true
				}
			case <-time.After(100 * time.Millisecond):
				continue
			}
		}
		return "", false
	}

	sendMsg := func(c *websocket.Conn, text string) error {
		payload, _ := json.Marshal(WsMsg{Type: "cmd", Payload: text})
		return c.WriteMessage(websocket.TextMessage, payload)
	}

	r1 := startReader(conn)

	// 4. 模擬 guest 登入流程（不再需要按 Enter 鍵繼續）
	if _, ok := waitFor(r1, "guest", 5*time.Second); !ok {
		return fmt.Errorf("未收到登入提示")
	}

	log.Println("⌨️  [Client]: 正在輸入 'guest'...")
	if err := sendMsg(conn, "guest"); err != nil {
		return fmt.Errorf("送出 guest 失敗: %w", err)
	}

	sawNews := false
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && !sawNews {
		select {
		case msg := <-r1.ch:
			if strings.Contains(msg, "請按 Enter 鍵繼續") {
				return fmt.Errorf("登入流程仍出現 '請按 Enter 鍵繼續'")
			}
			if strings.Contains(msg, "最新消息") {
				sawNews = true
			}
		case <-time.After(100 * time.Millisecond):
		}
	}
	if !sawNews {
		return fmt.Errorf("guest 登入後未直接進入世界看到最新消息")
	}
	log.Println("✅ guest 登入已取消 '請按 Enter 鍵繼續'，直接進入世界並看到最新消息！")

	// 5. 測試 refresh 斷線重連 + 創角保護中文「菠蘿麵包」與屬性輸入無 ^M
	log.Println("🔄 正在模擬網頁 refresh (斷線並重新連線)...")
	conn.Close()
	time.Sleep(1 * time.Second)

	log.Println("🔌 重新連線 (測試創角中文保護與屬性提示)...")
	conn2, _, err := websocket.DefaultDialer.Dial(u.String(), nil)
	if err != nil {
		return fmt.Errorf("重新連線失敗，伺服器可能已崩潰: %w", err)
	}
	defer conn2.Close()
	r2 := startReader(conn2)

	if _, ok := waitFor(r2, "guest", 5*time.Second); !ok {
		return fmt.Errorf("重新連線後未收到登入提示")
	}
	if err := sendMsg(conn2, "testuser"); err != nil {
		return err
	}
	if _, ok := waitFor(r2, "確定嗎", 5*time.Second); !ok {
		return fmt.Errorf("未收到確定創角提示")
	}
	if err := sendMsg(conn2, "y"); err != nil {
		return err
	}
	if _, ok := waitFor(r2, "您的中文名字", 5*time.Second); !ok {
		return fmt.Errorf("未收到中文名字提示")
	}
	if err := sendMsg(conn2, "菠蘿麵包"); err != nil {
		return err
	}
	if _, ok := waitFor(r2, "這種名字會造成其他人的困擾", 5*time.Second); !ok {
		return fmt.Errorf("中文名字 '菠蘿麵包' 未被保護")
	}
	log.Println("✅ 中文名字 '菠蘿麵包' 已受保護！")

	if err := sendMsg(conn2, "測試人物"); err != nil {
		return err
	}
	if _, ok := waitFor(r2, "請設定您的密碼", 5*time.Second); !ok {
		return fmt.Errorf("未收到設定密碼提示")
	}
	if err := sendMsg(conn2, "pass123"); err != nil {
		return err
	}
	if _, ok := waitFor(r2, "確認您沒記錯", 5*time.Second); !ok {
		return fmt.Errorf("未收到確認密碼提示")
	}
	if err := sendMsg(conn2, "pass123"); err != nil {
		return err
	}
	if _, ok := waitFor(r2, "電子郵件地址", 5*time.Second); !ok {
		return fmt.Errorf("未收到電子郵件提示")
	}
	if err := sendMsg(conn2, "test@example.com"); err != nil {
		return err
	}
	if _, ok := waitFor(r2, "男性(m)", 5*time.Second); !ok {
		return fmt.Errorf("未收到性別提示")
	}
	if err := sendMsg(conn2, "m"); err != nil {
		return err
	}
	if _, ok := waitFor(r2, "膂力", 5*time.Second); !ok {
		return fmt.Errorf("未收到天賦設定提示")
	}
	if err := sendMsg(conn2, "20"); err != nil {
		return err
	}
	attrMsg, ok := waitFor(r2, "定性", 5*time.Second)
	if !ok {
		return fmt.Errorf("未收到下一項天賦設定提示")
	}
	if strings.Contains(attrMsg, "^M") {
		return fmt.Errorf("屬性提示仍包含 ^M 字元: %q", attrMsg)
	}
	log.Println("✅ 屬性提示無 ^M！")

	// 6. 測試英文 wade 受保護
	conn3, _, err := websocket.DefaultDialer.Dial(u.String(), nil)
	if err != nil {
		return fmt.Errorf("第三次連線失敗: %w", err)
	}
	defer conn3.Close()
	r3 := startReader(conn3)
	if _, ok := waitFor(r3, "guest", 5*time.Second); !ok {
		return fmt.Errorf("第三次連線未收到登入提示")
	}
	if err := sendMsg(conn3, "wade"); err != nil {
		return err
	}
	if _, ok := waitFor(r3, "不能由 wade 當開頭", 5*time.Second); !ok {
		return fmt.Errorf("英文名字 'wade' 未被保護")
	}
	log.Println("✅ 英文名字 'wade' 已受保護！")

	log.Println("✅ 整合測試執行完畢。")
	return nil
}

func main() {
	if err := run(); err != nil {
		log.Fatalf("❌ %v", err)
	}
}
