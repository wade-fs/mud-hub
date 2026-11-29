// platformctl 管理平台帳號。密碼由標準輸入讀取，不出現在命令列參數中。
package main

import (
	"bufio"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"mudos/internal/platform"
)

const usage = `用法: platformctl -accounts <accounts.json> <指令> [帳號]
指令:
  create <帳號>    建立帳號（含管理者帳號），密碼由標準輸入讀取一行
  passwd <帳號>    重設密碼並登出該帳號
  disable <帳號>   停用並登出
  enable <帳號>    啟用
  list             列出帳號
`

func main() {
	if err := run(os.Args[1:], os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "錯誤:", err)
		os.Exit(1)
	}
}

func run(args []string, in io.Reader, out io.Writer) error {
	fs := flag.NewFlagSet("platformctl", flag.ContinueOnError)
	path := fs.String("accounts", "", "帳號檔路徑（伺服器啟動記錄中會顯示）")
	if err := fs.Parse(args); err != nil {
		return err
	}
	rest := fs.Args()
	if *path == "" || len(rest) == 0 || (rest[0] != "list" && len(rest) != 2) {
		return fmt.Errorf("參數不足\n%s", usage)
	}
	store, err := platform.OpenStore(*path)
	if err != nil {
		return err
	}
	readPassword := func() (string, error) {
		fmt.Fprint(out, "密碼（輸入會顯示在畫面上，可改用管線傳入）: ")
		line, err := bufio.NewReader(in).ReadString('\n')
		if err != nil && line == "" {
			return "", err
		}
		return strings.TrimRight(line, "\r\n"), nil
	}

	switch command := rest[0]; command {
	case "list":
		accounts, err := store.List()
		if err != nil {
			return err
		}
		for _, a := range accounts {
			state := ""
			if a.Disabled {
				state = " (已停用)"
			}
			fmt.Fprintf(out, "%s%s 角色=%v\n", a.Name, state, a.Characters)
		}
		return nil
	case "create", "passwd":
		password, err := readPassword()
		if err != nil {
			return err
		}
		if command == "create" {
			_, err = store.Create(rest[1], password)
		} else {
			err = store.SetPassword(rest[1], password)
		}
		if err != nil {
			return err
		}
	case "disable", "enable":
		if err := store.SetDisabled(rest[1], command == "disable"); err != nil {
			return err
		}
	default:
		return fmt.Errorf("未知指令 %q\n%s", command, usage)
	}
	fmt.Fprintln(out, "完成")
	return nil
}
