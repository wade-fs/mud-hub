// worldctl 從 Git 儲存庫部署衍生世界。只能在伺服器主機上執行。
//
// 部署的世界在伺服器程序內以完整信任執行，沒有沙盒：部署前請自行審閱內容。
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"time"

	"mudos/internal/repository"
)

const usage = `用法: worldctl <指令> [選項]
指令:
  check  <目錄>                         檢查世界目錄是否符合匯入規則
  deploy [-id <ID>] -ref <ref> <儲存庫>  從儲存庫部署世界（預設沿用來源的 world_id）
  status <ID>                           顯示來源、commit 與部署後的本機修改
  update -ref <ref> <ID>                更新到同一來源的另一版本（請先停止伺服器）
選項:
  -worlds <目錄>    伺服器的世界目錄 (預設 mudlib/worlds)
  -data <目錄>      伺服器的資料根目錄 (預設 data)
  -accounts <檔案>  平台帳號檔 (預設 <data>/platform/accounts.json)
  -subdir <路徑>    世界位於儲存庫的子目錄時指定
  -yes              不詢問確認
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	if err := run(ctx, os.Args[1:], os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "錯誤:", err)
		os.Exit(1)
	}
}

type options struct {
	deployer repository.Deployer
	request  repository.Request
	id       string
	yes      bool
	args     []string
}

func parse(command string, args []string) (*options, error) {
	o := &options{}
	fs := flag.NewFlagSet(command, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&o.deployer.WorldsDir, "worlds", "mudlib/worlds", "")
	fs.StringVar(&o.deployer.DataDir, "data", "data", "")
	fs.StringVar(&o.deployer.Accounts, "accounts", "", "")
	fs.StringVar(&o.request.Subdir, "subdir", "", "")
	fs.StringVar(&o.request.Ref, "ref", "", "")
	fs.StringVar(&o.id, "id", "", "")
	fs.BoolVar(&o.yes, "yes", false, "")
	// 允許選項寫在位置參數之後
	for {
		if err := fs.Parse(args); err != nil {
			return nil, fmt.Errorf("%w\n%s", err, usage)
		}
		if fs.NArg() == 0 {
			return o, nil
		}
		o.args = append(o.args, fs.Arg(0))
		args = fs.Args()[1:]
	}
}

func run(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("缺少指令\n" + usage)
	}
	command := args[0]
	o, err := parse(command, args[1:])
	if err != nil {
		return err
	}
	need := func(ok bool) error {
		if !ok {
			return errors.New("參數不足或多餘\n" + usage)
		}
		return nil
	}
	switch command {
	case "check":
		if err := need(len(o.args) == 1); err != nil {
			return err
		}
		m, err := repository.CheckDir(o.args[0], repository.DefaultLimits)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "通過: world_id=%s version=%s\n", m.WorldID, m.Version)
		for _, warning := range m.Warnings {
			fmt.Fprintln(out, "警告:", warning)
		}
		return nil
	case "deploy":
		if err := need(len(o.args) == 1 && o.request.Ref != ""); err != nil {
			return err
		}
		o.request.Repository = o.args[0]
		plan, err := o.deployer.Prepare(ctx, o.request, o.id)
		if err != nil {
			return err
		}
		defer plan.Close()
		return apply(plan, o, in, out, "部署完成。重新啟動伺服器後生效。")
	case "status":
		if err := need(len(o.args) == 1); err != nil {
			return err
		}
		r, changes, err := o.deployer.Status(o.args[0])
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "世界 ID : %s\n來源    : %s (%s)\ncommit  : %s\n部署時間: %s\n", r.WorldID, r.SourceID, r.Repository, r.Commit, r.DeployedAt.Local().Format(time.DateTime))
		if changes.Empty() {
			fmt.Fprintln(out, "本機修改: 無")
		}
		for _, group := range []struct {
			label string
			files []string
		}{{"新增", changes.Added}, {"修改", changes.Modified}, {"刪除", changes.Deleted}} {
			for _, name := range group.files {
				fmt.Fprintf(out, "%s: %q\n", group.label, name)
			}
		}
		return nil
	case "update":
		if err := need(len(o.args) == 1 && o.request.Ref != "" && o.id == "" && o.request.Subdir == ""); err != nil {
			return err
		}
		plan, err := o.deployer.PrepareUpdate(ctx, o.args[0], o.request.Ref)
		if err != nil {
			return err
		}
		defer plan.Close()
		return apply(plan, o, in, out, "更新完成，舊版本保留在世界目錄下的 .backups/。重新啟動伺服器後生效。")
	default:
		return fmt.Errorf("未知指令 %q\n%s", command, usage)
	}
}

// apply 顯示摘要、取得確認並套用
func apply(plan *repository.Plan, o *options, in io.Reader, out io.Writer, done string) error {
	r := plan.Record
	fmt.Fprintf(out, "世界 ID : %s\n來源    : %s (%s)\n", r.WorldID, r.SourceID, r.Repository)
	if plan.Previous != "" {
		fmt.Fprintf(out, "目前    : %s\n", plan.Previous)
	}
	fmt.Fprintf(out, "commit  : %s\n檔案數  : %d\n功能    : %s\n", r.Commit, len(r.Files), strings.Join(plan.Features, ", "))
	if slices.Contains(plan.Features, "platform_auth") {
		note := "此世界會取得玩家的平台帳號 ID 與名稱"
		if plan.Previous != "" && !slices.Contains(plan.OldFeatures, "platform_auth") {
			note += "（本次更新新增）"
		}
		fmt.Fprintln(out, "注意    :", note)
	}
	fmt.Fprintln(out, "警告    : 此程式碼將以完整信任在伺服器內執行，沒有沙盒，也能在玩家的瀏覽器執行腳本。請先審閱內容。")
	if !o.yes {
		fmt.Fprint(out, "輸入 yes 繼續: ")
		line, _ := bufio.NewReader(in).ReadString('\n')
		if strings.TrimSpace(line) != "yes" {
			return errors.New("已取消，沒有任何變更")
		}
	}
	if err := plan.Apply(); err != nil {
		return err
	}
	fmt.Fprintln(out, done)
	return nil
}
