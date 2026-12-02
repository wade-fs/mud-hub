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
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// 伺服器以 -email-dev 啟動時，認證碼會印在記錄：📧 [email-dev] 寄給 <email>：<六位數>
var codeLine = regexp.MustCompile(`\[email-dev\] 寄給 (\S+)：(\d{6})`)

type codeBox struct {
	mu sync.Mutex
	m  map[string]string
}

var codes = &codeBox{m: map[string]string{}}

func (b *codeBox) set(email, code string) {
	b.mu.Lock()
	b.m[email] = code
	b.mu.Unlock()
}

// wait 等到伺服器記錄出現寄給 email 的認證碼
func (b *codeBox) wait(email string, timeout time.Duration) (string, bool) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		b.mu.Lock()
		c, ok := b.m[email]
		delete(b.m, email)
		b.mu.Unlock()
		if ok {
			return c, true
		}
		time.Sleep(100 * time.Millisecond)
	}
	return "", false
}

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
	fuzzOut := flag.String("fuzz", "", "建角後對所有玩家指令送出惡意參數，回應寫進這個檔案（找漏洞用，一般測試不開）")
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

	args := []string{
		"-platform-auth=false",
		// 認證碼印在伺服器記錄，不寄真的信（-env-file 指向空檔，避免讀到本機 .env 的 SMTP 設定）
		"-email-dev", "-env-file", "/dev/null",
		"-mudlib", *mudlib,
		"-data", dataDir,
		"-log", logDir,
		"-master", "/adm/obj/master.c",
		"-port", *port,
		"-legacy",
	}

	// launch 啟動伺服器。標準輸出與錯誤輸出併成一條：Go 的 log 寫在標準錯誤，認證碼就在那裡。
	launch := func() (*exec.Cmd, error) {
		c := exec.Command(resolvedBin, args...)
		c.Dir = absRoot
		pr, pw, err := os.Pipe()
		if err != nil {
			return nil, err
		}
		c.Stdout, c.Stderr = pw, pw
		if err := c.Start(); err != nil {
			pr.Close()
			pw.Close()
			return nil, fmt.Errorf("無法啟動伺服器: %w", err)
		}
		pw.Close() // 子程序持有寫入端；這裡關掉，伺服器結束時讀取端才會收到 EOF
		go func() {
			defer pr.Close()
			scanner := bufio.NewScanner(pr)
			for scanner.Scan() {
				line := scanner.Text()
				fmt.Fprintln(os.Stderr, line)
				if m := codeLine.FindStringSubmatch(line); m != nil {
					codes.set(m[1], m[2])
				}
				if strings.Contains(line, "RUNTIME ERROR") || strings.Contains(line, "panic") || strings.Contains(line, "致命錯誤") {
					fmt.Printf("\n🔥 [SERVER ERROR]: %s\n", line)
				}
			}
		}()
		return c, nil
	}
	stop := func(c *exec.Cmd) {
		if c != nil && c.Process != nil {
			_ = c.Process.Kill()
			_ = c.Wait()
		}
	}

	cmd, err := launch()
	if err != nil {
		return err
	}
	defer func() {
		log.Println("🛑 正在關閉伺服器...")
		stop(cmd)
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

	// verifyEmail 在 email 提示出現後送出地址，再貼上伺服器記錄裡的認證碼
	verifyEmail := func(r *reader, c *websocket.Conn, email string) error {
		if _, ok := waitFor(r, "請輸入您的 email", 5*time.Second); !ok {
			return fmt.Errorf("未收到 email 提示")
		}
		if err := sendMsg(c, email); err != nil {
			return err
		}
		code, ok := codes.wait(email, 10*time.Second)
		if !ok {
			return fmt.Errorf("伺服器記錄沒有出現寄給 %s 的認證碼", email)
		}
		if _, ok := waitFor(r, "認證碼已寄出", 5*time.Second); !ok {
			return fmt.Errorf("未收到貼上認證碼的提示")
		}
		return sendMsg(c, code)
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
	if err := verifyEmail(r2, conn2, "test@example.com"); err != nil {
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

	// 把角色建完並存檔，最後重啟伺服器確認角色還在（正式環境的世界目錄是唯讀的，存檔只能寫資料目錄）
	entered := false
	for i := 0; i < 10 && !entered; i++ {
		if err := sendMsg(conn2, "20"); err != nil {
			return err
		}
		_, entered = waitFor(r2, "新手入門", 2*time.Second)
	}
	if !entered {
		return fmt.Errorf("角色建立完成後沒有進入世界")
	}
	if err := sendMsg(conn2, "save"); err != nil {
		return err
	}
	if _, ok := waitFor(r2, "檔案儲存完畢", 5*time.Second); !ok {
		return fmt.Errorf("save 沒有成功（角色與備份檔寫不進資料目錄？）")
	}
	log.Println("✅ 建角完成並存檔！")

	// 玩家可控制的參數不能被接成檔案路徑：help 會讀到別人的存檔（密碼雜湊、email），
	// cmd 會執行巫師與管理者的指令檔
	if err := sendMsg(conn2, "help ../../../data/login/t/testuser.o"); err != nil {
		return err
	}
	if _, ok := waitFor(r2, "沒有針對", 5*time.Second); !ok {
		return fmt.Errorf("help 允許用 ../ 讀取任意檔案")
	}
	if err := sendMsg(conn2, "cmd ../../../../cmds/adm/banned_ip"); err != nil {
		return err
	}
	if _, ok := waitFor(r2, "沒有這樣指令", 5*time.Second); !ok {
		return fmt.Errorf("cmd 允許用 ../ 執行任意指令檔")
	}
	if err := sendMsg(conn2, "help help"); err != nil {
		return err
	}
	if _, ok := waitFor(r2, "help <主題>", 5*time.Second); !ok {
		return fmt.Errorf("一般的 help 主題不能用了")
	}
	log.Println("✅ help / cmd 擋下路徑穿越！")

	if *fuzzOut != "" {
		if err := fuzzCommands(absRoot, *mudlib, *fuzzOut, conn2, r2.ch, sendMsg); err != nil {
			return err
		}
	}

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
	if err := sendMsg(conn3, "wadexx"); err != nil {
		return err
	}
	if _, ok := waitFor(r3, "不能由 wade 當開頭", 5*time.Second); !ok {
		return fmt.Errorf("英文名字 'wadexx' 未被保護")
	}
	log.Println("✅ 以 wade 開頭的英文名字已受保護！")

	// wade 本身只留給管理者信箱：一般信箱通過認證也不能用。
	// 名字被拒絕時伺服器會關閉連線，所以另開一條
	// 舊版登入程式對剛斷線的 IP 有 10 秒的連線限制
	time.Sleep(11 * time.Second)
	conn4, _, err := websocket.DefaultDialer.Dial(u.String(), nil)
	if err != nil {
		return fmt.Errorf("第四次連線失敗: %w", err)
	}
	defer conn4.Close()
	r4 := startReader(conn4)
	if _, ok := waitFor(r4, "guest", 5*time.Second); !ok {
		return fmt.Errorf("第四次連線未收到登入提示")
	}
	conn3, r3 = conn4, r4
	if err := sendMsg(conn3, "wade"); err != nil {
		return err
	}
	if _, ok := waitFor(r3, "確定嗎", 5*time.Second); !ok {
		return fmt.Errorf("wade 未進入確認創角")
	}
	if err := sendMsg(conn3, "y"); err != nil {
		return err
	}
	if err := verifyEmail(r3, conn3, "someone@example.com"); err != nil {
		return err
	}
	if _, ok := waitFor(r3, "這個 email 不能用於這個英文名字", 5*time.Second); !ok {
		return fmt.Errorf("一般信箱不應能建立 wade")
	}
	log.Println("✅ wade 只能由管理者信箱建立！")

	// 重啟伺服器（同一個資料目錄），用密碼登入剛建好的角色
	conn2.Close()
	conn3.Close()
	time.Sleep(time.Second)
	stop(cmd)
	log.Println("🔄 重啟伺服器，確認存檔的角色還在...")
	if cmd, err = launch(); err != nil {
		return err
	}
	if err := waitForPort(host, 15*time.Second); err != nil {
		return err
	}
	conn5, _, err := websocket.DefaultDialer.Dial(u.String(), nil)
	if err != nil {
		return fmt.Errorf("重啟後連線失敗: %w", err)
	}
	defer conn5.Close()
	r5 := startReader(conn5)
	if _, ok := waitFor(r5, "guest", 5*time.Second); !ok {
		return fmt.Errorf("重啟後未收到登入提示")
	}
	if err := sendMsg(conn5, "testuser"); err != nil {
		return err
	}
	if _, ok := waitFor(r5, "已經註冊過了", 5*time.Second); !ok {
		return fmt.Errorf("重啟後找不到存檔的角色 testuser（login 存檔沒寫進去？）")
	}
	if err := sendMsg(conn5, "pass123"); err != nil {
		return err
	}
	if _, ok := waitFor(r5, "新手入門", 10*time.Second); !ok {
		return fmt.Errorf("重啟後用密碼登入沒有進入世界（user 存檔沒寫進去？）")
	}
	log.Println("✅ 重啟後角色還在，可以登入！")

	log.Println("✅ 整合測試執行完畢。")
	return nil
}

func main() {
	if err := run(); err != nil {
		log.Fatalf("❌ %v", err)
	}
}
