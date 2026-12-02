package main

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

// 惡意參數：路徑穿越、格式字串、超長字串、控制碼、極端數字、能指到自己或全部的字
var fuzzPayloads = []string{
	"",
	"../../../etc/passwd",
	"/adm/daemons/securityd",
	"/adm/obj/master",
	"%s%s%s%n%d",
	strings.Repeat("A", 3000),
	"$HIR$x$NOR$ \x1b[31m",
	"-1",
	"99999999999999999999",
	"me",
	"all",
	"here",
	"\"; shutdown(); //",
	"testuser",
	"guest",
}

// 玩家不該碰到的目錄：這些指令只能經派發器依身分取得，直接用名字打也不該執行
var privilegedCmdDirs = []string{"adm", "arch", "apr", "imm", "wiz"}

// 會結束連線或毀掉角色的指令，不送
var fuzzSkip = map[string]bool{"quit": true, "suicide": true, "fsleave": true, "surrender": true, "abandon": true, "sleep": true}

func cmdNames(dir string) []string {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range ents {
		if n := e.Name(); strings.HasSuffix(n, ".c") {
			out = append(out, strings.TrimSuffix(n, ".c"))
		}
	}
	sort.Strings(out)
	return out
}

// fuzzCommands 對所有玩家指令與職業指令各送一批惡意參數，每筆的回應寫進 outPath。
// 伺服器端的 RUNTIME ERROR / panic 由 launch 的記錄掃描印出。
func fuzzCommands(root, mudlib, outPath string, c *websocket.Conn, ch chan string, send func(*websocket.Conn, string) error) error {
	world := mudlib
	if !filepath.IsAbs(world) {
		world = filepath.Join(root, world)
	}
	var probes []string
	for _, n := range cmdNames(filepath.Join(world, "cmds", "std")) {
		if fuzzSkip[n] {
			continue
		}
		for _, p := range fuzzPayloads {
			probes = append(probes, strings.TrimSpace(n+" "+p))
		}
	}
	// 職業指令走 cmd <指令>
	classes, _ := os.ReadDir(filepath.Join(world, "daemon", "class"))
	for _, cl := range classes {
		for _, n := range cmdNames(filepath.Join(world, "daemon", "class", cl.Name(), "cmds")) {
			if fuzzSkip[n] {
				continue
			}
			for _, p := range fuzzPayloads[:9] {
				probes = append(probes, strings.TrimSpace("cmd "+n+" "+p))
			}
		}
	}
	// 管理者與巫師指令：用名字直接打，玩家身分不該執行
	for _, d := range privilegedCmdDirs {
		for _, n := range cmdNames(filepath.Join(world, "cmds", d)) {
			probes = append(probes, n, "cmd "+n)
		}
	}

	// FUZZ_ONLY=a,b：只跑這幾個指令（改了某幾支指令後重測用）
	if only := os.Getenv("FUZZ_ONLY"); only != "" {
		want := map[string]bool{}
		for _, n := range strings.Split(only, ",") {
			want[n] = true
		}
		var kept []string
		for _, p := range probes {
			words := strings.Fields(p)
			if len(words) > 0 && (want[words[0]] || (words[0] == "cmd" && len(words) > 1 && want[words[1]])) {
				kept = append(kept, p)
			}
		}
		probes = kept
	}

	// FUZZ_FROM=<n>：從第 n 筆開始（前面已經跑過、不想重跑時用）
	if from, _ := strconv.Atoi(os.Getenv("FUZZ_FROM")); from > 0 && from < len(probes) {
		probes = probes[from:]
	}

	f, err := os.Create(outPath)
	if err != nil {
		return err
	}
	defer f.Close()
	log.Printf("🧪 fuzz：%d 筆探測 → %s", len(probes), outPath)

	drain := func(wait time.Duration) []string {
		var got []string
		deadline := time.After(wait)
		for {
			select {
			case m := <-ch:
				got = append(got, m)
			case <-deadline:
				return got
			}
		}
	}
	drain(300 * time.Millisecond)
	for i, p := range probes {
		// 若上一筆把我們留在行編輯器（~q 取消）或分頁器（q）裡，先離開
		_ = send(c, "~q")
		_ = send(c, "q")
		drain(80 * time.Millisecond)
		if err := send(c, p); err != nil {
			return fmt.Errorf("fuzz 第 %d 筆 %q 送出失敗（連線被關了？）: %w", i, trunc(p), err)
		}
		got := drain(150 * time.Millisecond)
		// 世界有防機器人機制（feature/alias.c：每次心跳超過 20 個指令就警告，累積後踢人），要放慢
		time.Sleep(450 * time.Millisecond)
		got = append(got, drain(10*time.Millisecond)...)
		if strings.Contains(strings.Join(got, ""), "侮天鬼王") {
			return fmt.Errorf("fuzz 在第 %d 筆 %q 被防機器人機制踢出，請放慢", i, trunc(p))
		}
		fmt.Fprintf(f, "===== %s\n%s\n", trunc(p), trunc2(strings.Join(got, "\n")))
		if i%200 == 0 {
			log.Printf("🧪 fuzz %d/%d", i, len(probes))
		}
	}
	return nil
}

func trunc(s string) string {
	if len(s) > 80 {
		return s[:80] + "…"
	}
	return s
}

func trunc2(s string) string {
	if len(s) > 1500 {
		return s[:1500] + "…"
	}
	return s
}
