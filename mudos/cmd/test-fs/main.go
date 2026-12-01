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
	received := make(chan string, 100)
	go func() {
		for {
			_, message, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var msg WsMsg
			if err := json.Unmarshal(message, &msg); err == nil {
				if msg.Type == "mud_text" || msg.Type == "chat" {
					fmt.Printf("🖥️  [Server]: %s\n", msg.Payload)
					received <- msg.Payload
				}
			}
		}
	}()

	// 輔助函式：等待特定字串出現
	waitFor := func(keyword string, timeout time.Duration) bool {
		deadline := time.Now().Add(timeout)
		for time.Now().Before(deadline) {
			select {
			case msg := <-received:
				if strings.Contains(msg, keyword) {
					return true
				}
			case <-time.After(100 * time.Millisecond):
				continue
			}
		}
		return false
	}

	// 4. 模擬登入流程
	sendMsg := func(text string) error {
		payload, _ := json.Marshal(WsMsg{Type: "cmd", Payload: text})
		return conn.WriteMessage(websocket.TextMessage, payload)
	}

	if !waitFor("guest", 5*time.Second) {
		return fmt.Errorf("未收到登入提示")
	}

	// A. 輸入 guest
	log.Println("⌨️  [Client]: 正在輸入 'guest'...")
	if err := sendMsg("guest"); err != nil {
		return fmt.Errorf("送出 guest 失敗: %w", err)
	}

	if !waitFor("請按 Enter 鍵繼續", 5*time.Second) {
		return fmt.Errorf("未偵測到 '請按 Enter 鍵繼續' 提示")
	}

	// B. 關鍵測試：純 Enter
	time.Sleep(500 * time.Millisecond)
	log.Println("⌨️  [Client]: 正在按下 'Enter' (空字串)...")
	if err := sendMsg(""); err != nil {
		return fmt.Errorf("送出空字串失敗: %w", err)
	}

	if waitFor("最新消息", 5*time.Second) {
		log.Println("✅ 成功通過 '純 Enter' 測試，看到最新消息！")
	} else {
		return fmt.Errorf("'純 Enter' 測試失敗，未看到最新消息")
	}

	// C. 測試 refresh 崩潰 (模擬斷線)
	log.Println("🔄 正在模擬網頁 refresh (斷線並重新連線)...")
	conn.Close()
	time.Sleep(1 * time.Second)

	log.Println("🔌 重新連線...")
	conn2, _, err := websocket.DefaultDialer.Dial(u.String(), nil)
	if err != nil {
		return fmt.Errorf("重新連線失敗，伺服器可能已崩潰: %w", err)
	}
	log.Println("✅ 重新連線成功，伺服器未崩潰！")
	conn2.Close()

	log.Println("✅ 整合測試執行完畢。")
	return nil
}

func main() {
	if err := run(); err != nil {
		log.Fatalf("❌ %v", err)
	}
}
