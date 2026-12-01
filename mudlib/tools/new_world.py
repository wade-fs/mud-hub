#!/usr/bin/env python3
"""Scaffold a new world from mudlib/worlds/_template.

兩種用途：
- 給了發佈帳號：要放進自己 git 儲存庫、在網頁上傳的世界。預設建立在本儲存庫之外。
- 沒有發佈帳號：內建世界，建立在 mudlib/worlds/<world_id>/。

在終端機執行時，缺少的值以提問取得，建立前顯示摘要，可修改任一項。
不在終端機（或加上 -y）時不提問。
"""

from __future__ import annotations

import argparse
import json
import re
import shutil
import sys
import tempfile
from dataclasses import dataclass
from pathlib import Path

from world_utils import (
    ACCOUNT_PATTERN,
    DEFAULT_PUBLISH_HOST,
    DRIVER_API_VERSION,
    MANIFEST_VERSION,
    MUDLIB_DIR,
    RESERVED_WORLD_IDS,
    WORLD_ID_PATTERN,
    WORLDS_DIR,
)

REPO_DIR = MUDLIB_DIR.parent
TEMPLATE_DIR = WORLDS_DIR / "_template"

# 目標目錄可以是剛 clone 下來的儲存庫：只有這些檔案時照常建立，範本不會覆蓋它們
ALLOWED_IN_TARGET = {".git", ".gitignore", "README.md", "LICENSE"}


@dataclass
class WorldSpec:
    world_id: str = ""
    name: str = ""
    account: str = ""  # 空字串表示內建世界
    host: str = DEFAULT_PUBLISH_HOST
    directory: Path | None = None  # None 表示使用預設位置

    @property
    def display_name(self) -> str:
        return self.name or self.world_id

    @property
    def publisher(self) -> str:
        return f"{self.account}@{self.host}" if self.account else ""

    @property
    def target(self) -> Path:
        if self.directory is not None:
            return self.directory.expanduser().resolve()
        if not self.account:
            return WORLDS_DIR / self.world_id
        # 上傳用的世界不放在本儲存庫內：mudlib/worlds/ 下的目錄會打包進正式映像
        cwd = Path.cwd().resolve()
        base = REPO_DIR.parent if cwd.is_relative_to(REPO_DIR) else cwd
        return base / self.world_id


# 以下檢查回傳錯誤訊息；空字串表示通過。規則與伺服器相同。


def check_world_id(world_id: str) -> str:
    if not re.fullmatch(WORLD_ID_PATTERN, world_id):
        return "world_id 只能用小寫英數字、- 和 _，以英數字開頭，最多 64 字"
    if world_id in RESERVED_WORLD_IDS:
        return f"{world_id!r} 是保留名稱"
    if WORLDS_DIR.is_dir() and any(p.name.lower() == world_id for p in WORLDS_DIR.iterdir()):
        return f"mudlib/worlds/ 已有 {world_id!r}"
    return ""


def check_name(name: str) -> str:
    return "名稱不可包含控制字元" if not name.isprintable() else ""


def check_account(account: str) -> str:
    if account and not re.fullmatch(ACCOUNT_PATTERN, account):
        return "帳號只能用小寫英數字和 _，3 到 32 字"
    return ""


def check_host(host: str) -> str:
    if not host or any(c in "/@?#" or c.isspace() for c in host):
        return "只填主機名稱，例如 mud.example.com"
    return ""


def check_target(spec: WorldSpec) -> str:
    target = spec.target
    if target.is_relative_to(TEMPLATE_DIR):
        return "不可建立在範本目錄內"
    if target.is_relative_to(WORLDS_DIR) and target != WORLDS_DIR / spec.world_id:
        return f"mudlib/worlds/ 下的目錄名稱必須是 world_id（{WORLDS_DIR / spec.world_id}）"
    if target.exists():
        if not target.is_dir():
            return f"{target} 已存在且不是目錄"
        others = sorted(p.name for p in target.iterdir() if p.name not in ALLOWED_IN_TARGET)
        if others:
            return f"{target} 不是空目錄（有 {', '.join(others[:3])}）"
    return ""


def check_spec(spec: WorldSpec) -> list[str]:
    errors = [
        check_world_id(spec.world_id),
        check_name(spec.name),
        check_account(spec.account),
        check_host(spec.host) if spec.account else "",
    ]
    if not errors[0]:
        errors.append(check_target(spec))
    return [e for e in errors if e]


def split_publisher(value: str, spec: WorldSpec) -> None:
    """接受「帳號」或大廳顯示的「帳號@主機」。"""
    account, at, host = value.strip().partition("@")
    spec.account = account
    if at:
        spec.host = host


def create_world(spec: WorldSpec) -> Path:
    errors = check_spec(spec)
    if errors:
        raise ValueError("；".join(errors))
    if not TEMPLATE_DIR.is_dir():
        raise FileNotFoundError(f"Missing template directory: {TEMPLATE_DIR}")

    target = spec.target
    target.parent.mkdir(parents=True, exist_ok=True)
    # 先在暫存目錄做完整份內容，失敗時目標不會留下半套檔案。
    # 名稱以 . 開頭：即使中斷後留在 mudlib/worlds/ 也不會被載入或打包。
    with tempfile.TemporaryDirectory(prefix=".new-world-", dir=target.parent) as work:
        staged = Path(work) / "world"
        shutil.copytree(TEMPLATE_DIR, staged, ignore=shutil.ignore_patterns("*.o"))

        mf_path = staged / "manifest.json"
        mf = json.loads(mf_path.read_text(encoding="utf-8"))
        mf["manifest_version"] = MANIFEST_VERSION
        mf["world_id"] = spec.world_id
        mf["mudlib_id"] = spec.world_id
        mf["version"] = "0.1.0"
        mf["requires"] = {"driver_api": DRIVER_API_VERSION}
        mf["name"] = spec.display_name
        if spec.publisher:
            mf["publisher"] = spec.publisher
        mf_path.write_text(json.dumps(mf, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")

        # 主題的 title 會蓋過世界名稱，之後改 manifest 的 name 就不會生效，因此拿掉
        theme_mf = staged / "web" / "theme" / "manifest.json"
        if theme_mf.is_file():
            theme = json.loads(theme_mf.read_text(encoding="utf-8"))
            theme.pop("title", None)
            theme_mf.write_text(json.dumps(theme, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")

        if target.exists():
            for item in staged.iterdir():
                item.rename(target / item.name)
        else:
            staged.rename(target)
    return target


# ── 互動 ─────────────────────────────────────────────


def ask(prompt: str, current: str, check, allow_empty: bool = False) -> str:
    """提問直到答案通過檢查。直接按 Enter 沿用目前的值。"""
    while True:
        hint = f" [{current}]" if current else ""
        answer = input(f"{prompt}{hint}: ").strip() or current
        error = "" if allow_empty and not answer else check(answer)
        if not error:
            return answer
        print(f"  ✗ {error}")


def ask_world_id(spec: WorldSpec) -> None:
    current = spec.world_id if not check_world_id(spec.world_id) else ""
    spec.world_id = ask("世界代號 world_id（發佈後不能改）", current, check_world_id)


def ask_name(spec: WorldSpec) -> None:
    spec.name = ask("世界名稱（大廳顯示）", spec.display_name, check_name)


def ask_account(spec: WorldSpec, allow_clear: bool = False) -> None:
    clear = "；輸入 - 清除" if allow_clear and spec.account else "；建立內建世界請留空"
    while True:
        hint = f" [{spec.account}]" if spec.account else ""
        answer = input(f"發佈用的平台帳號（要在網頁上傳才需要{clear}）{hint}: ").strip()
        if answer == "-":
            spec.account = ""
            return
        if not answer:
            answer = spec.account
        trial = WorldSpec(account=spec.account, host=spec.host)
        split_publisher(answer, trial)
        error = check_account(trial.account) or (check_host(trial.host) if trial.account else "")
        if not error:
            spec.account, spec.host = trial.account, trial.host
            return
        print(f"  ✗ {error}")


def ask_host(spec: WorldSpec) -> None:
    spec.host = ask("發佈的伺服器主機名稱", spec.host, check_host)


def ask_directory(spec: WorldSpec) -> None:
    answer = input(f"建立位置 [{spec.target}]（輸入 - 使用預設位置）: ").strip()
    if answer == "-":
        spec.directory = None
    elif answer:
        spec.directory = Path(answer)


def confirm(spec: WorldSpec) -> bool:
    """顯示摘要並允許修改。回傳 False 表示取消。"""
    editors = [ask_world_id, ask_name, lambda s: ask_account(s, allow_clear=True), ask_host, ask_directory]
    while True:
        errors = check_spec(spec)
        print("\n請確認：")
        print(f"  1) world_id   {spec.world_id}")
        print(f"  2) 名稱       {spec.display_name}")
        print(f"  3) 發佈帳號   {spec.account or '（無：內建世界）'}")
        print(f"  4) 伺服器     {spec.host if spec.account else '（不使用）'}")
        print(f"  5) 建立位置   {spec.target}")
        if spec.publisher:
            print(f'     manifest.json 將加入 "publisher": "{spec.publisher}"')
        if spec.target.is_relative_to(WORLDS_DIR):
            print("     注意：mudlib/worlds/ 下的世界提交後會打包進正式映像。")
        for error in errors:
            print(f"  ✗ {error}")
        choices = "輸入 1-5 修改，q 取消" if errors else "Enter 或 y 建立，1-5 修改，q 取消"
        answer = input(f"{choices}: ").strip().lower()
        if answer in ("", "y", "yes") and not errors:
            return True
        if answer in ("q", "quit"):
            return False
        if answer in ("1", "2", "3", "4", "5"):
            editors[int(answer) - 1](spec)


def print_next_steps(spec: WorldSpec, dest: Path) -> None:
    print(f"Created world '{spec.world_id}' at {dest}")
    run = f"./bin/mudhub -common mudlib/common -mudlib {dest} -master master.c"
    print(f"本機試玩（在 mud-hub 目錄，先 make mudhub）: {run}")
    if spec.publisher:
        print("發佈：")
        print(f"  1. 把 {dest} 的內容提交並推送到公開的 https git 儲存庫（世界要在儲存庫根目錄）")
        print(f"  2. 用帳號 {spec.account} 登入 https://{spec.host} ，在「我的世界」輸入網址與分支或標籤")
    else:
        print("檢查: make test-worlds")


def main() -> int:
    parser = argparse.ArgumentParser(description="Create a new world skeleton from _template.")
    parser.add_argument("world_id", nargs="?", help="New world ID (lowercase letters, digits, '-' or '_')")
    parser.add_argument("--name", help="Human-readable world title", default=None)
    parser.add_argument("--publisher", help="platform account (or account@host) that will upload this world")
    parser.add_argument("--host", help=f"host name of the server to publish to (default {DEFAULT_PUBLISH_HOST})")
    parser.add_argument("--dir", help="directory to create the world in")
    parser.add_argument("-y", "--yes", action="store_true", help="do not ask anything")
    args = parser.parse_args()

    spec = WorldSpec(world_id=args.world_id or "", name=args.name or "")
    if args.publisher is not None:
        split_publisher(args.publisher, spec)
    if args.host is not None:
        spec.host = args.host
    if args.dir is not None:
        spec.directory = Path(args.dir)

    interactive = sys.stdin.isatty() and not args.yes
    try:
        if interactive:
            # 命令列給的值若不合格，在這裡重新提問
            if not spec.world_id or check_world_id(spec.world_id):
                if spec.world_id:
                    print(f"  ✗ {check_world_id(spec.world_id)}")
                    spec.world_id = ""
                ask_world_id(spec)
            if args.name is None or check_name(spec.name):
                ask_name(spec)
            if args.publisher is None or check_account(spec.account):
                ask_account(spec)
            if not confirm(spec):
                print("已取消，未建立任何檔案。")
                return 1
        elif not spec.world_id:
            parser.error("world_id is required when not asking interactively")
        dest = create_world(spec)
    except (KeyboardInterrupt, EOFError):
        print("\n已取消，未建立任何檔案。")
        return 130
    except Exception as exc:
        print(f"[ERROR] {exc}", file=sys.stderr)
        return 1

    print_next_steps(spec, dest)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
