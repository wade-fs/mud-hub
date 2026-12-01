#!/usr/bin/env python3
"""Scaffold a new world from mudlib/worlds/_template.

兩種用途：
- 自己的世界：放進自己的 GitHub 儲存庫，日後可併入網站。預設建立在本儲存庫之外。
  同意併入的世界在 manifest.json 有 "publish": "<主機>"。建立時不需要任何帳號。
- 內建世界：建立在 mudlib/worlds/<world_id>/。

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
    builtin: bool = False
    publish: bool = False  # 是否同意併入網站（只用於自己的世界）
    host: str = DEFAULT_PUBLISH_HOST
    directory: Path | None = None  # None 表示使用預設位置

    @property
    def display_name(self) -> str:
        return self.name or self.world_id

    @property
    def consent(self) -> str:
        """要寫進 manifest publish 的值；空字串表示不寫。"""
        return self.host if self.publish and not self.builtin else ""

    @property
    def target(self) -> Path:
        if self.directory is not None:
            return self.directory.expanduser().resolve()
        if self.builtin:
            return WORLDS_DIR / self.world_id
        # 自己的世界不放在本儲存庫內：mudlib/worlds/ 下的目錄會打包進正式映像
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


def check_host(host: str) -> str:
    if not host or any(c in "/@?#" or c.isspace() for c in host):
        return "只填主機名稱，例如 mud.example.com"
    return ""


def check_target(spec: WorldSpec) -> str:
    target = spec.target
    if target.is_relative_to(TEMPLATE_DIR):
        return "不可建立在範本目錄內"
    if spec.builtin and target != WORLDS_DIR / spec.world_id:
        return f"內建世界必須建立在 {WORLDS_DIR / spec.world_id}"
    if not spec.builtin and target.is_relative_to(WORLDS_DIR):
        return "自己的世界不可放在 mudlib/worlds/（那裡的世界會打包進正式映像）"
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
        check_host(spec.host) if spec.consent else "",
        "內建世界不需要併入網站" if spec.builtin and spec.publish else "",
    ]
    if not errors[0]:
        errors.append(check_target(spec))
    return [e for e in errors if e]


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
        if spec.consent:
            mf["publish"] = spec.consent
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


def ask_purpose(spec: WorldSpec) -> None:
    print("用途：")
    print("  1) 自己的世界：放在自己的 GitHub 儲存庫，日後可併入網站")
    print("  2) 內建世界：放在 mudlib/worlds/，隨 mud-hub 部署")
    current = "2" if spec.builtin else "1"
    spec.builtin = ask("選擇", current, lambda a: "" if a in ("1", "2") else "請輸入 1 或 2") == "2"
    if spec.builtin:
        spec.publish = False


def ask_publish(spec: WorldSpec) -> None:
    if spec.builtin:
        print("  內建世界隨 mud-hub 部署，不需要併入網站。")
        return
    print(f'要併入 {spec.host}，manifest.json 需要 "publish": "{spec.host}"，表示儲存庫同意併入。')
    print("寫入並推到公開的 GitHub 儲存庫後，網站上任何登入者都能併入它。還沒建設完可以先不寫。")
    answer = ask("現在就寫入同意標記嗎？(y/n)", "y" if spec.publish else "n",
                 lambda a: "" if a.lower() in ("y", "n") else "請輸入 y 或 n")
    spec.publish = answer.lower() == "y"


def ask_directory(spec: WorldSpec) -> None:
    answer = input(f"建立位置 [{spec.target}]（輸入 - 使用預設位置）: ").strip()
    if answer == "-":
        spec.directory = None
    elif answer:
        spec.directory = Path(answer)


def confirm(spec: WorldSpec) -> bool:
    """顯示摘要並允許修改。回傳 False 表示取消。"""
    editors = [ask_world_id, ask_name, ask_purpose, ask_publish, ask_directory]
    while True:
        errors = check_spec(spec)
        if spec.consent:
            consent = f"同意併入 {spec.host}"
        else:
            consent = "（不使用）" if spec.builtin else "暫不併入"
        print("\n請確認：")
        print(f"  1) world_id   {spec.world_id}")
        print(f"  2) 名稱       {spec.display_name}")
        print(f"  3) 用途       {'內建世界' if spec.builtin else '自己的世界'}")
        print(f"  4) 併入網站   {consent}")
        print(f"  5) 建立位置   {spec.target}")
        if spec.consent:
            print(f'     manifest.json 將加入 "publish": "{spec.consent}"')
        if spec.builtin:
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
    if spec.builtin:
        print("檢查: make test-worlds")
        return
    print("併入網站（建設完成後）：")
    if not spec.consent:
        print(f'  - 在 manifest.json 加上 "publish": "{spec.host}"')
    print(f"  - 把 {dest} 的內容推到公開 GitHub 儲存庫的預設分支（世界要在儲存庫根目錄）")
    print(f"  - 登入 https://{spec.host} ，在「併入世界」貼上儲存庫網址；之後推送新版本再按「更新」")


def main() -> int:
    parser = argparse.ArgumentParser(description="Create a new world skeleton from _template.")
    parser.add_argument("world_id", nargs="?", help="New world ID (lowercase letters, digits, '-' or '_')")
    parser.add_argument("--name", help="Human-readable world title", default=None)
    parser.add_argument("--builtin", action="store_true", help="create a built-in world under mudlib/worlds/")
    parser.add_argument("--publish", action="store_true",
                        help='opt in to being imported: write "publish" into manifest.json')
    parser.add_argument("--host", help=f"host name of the server to publish to (default {DEFAULT_PUBLISH_HOST})")
    parser.add_argument("--dir", help="directory to create the world in")
    parser.add_argument("-y", "--yes", action="store_true", help="do not ask anything")
    args = parser.parse_args()

    spec = WorldSpec(world_id=args.world_id or "", name=args.name or "", builtin=args.builtin, publish=args.publish)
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
            if not args.builtin and not args.publish:
                ask_purpose(spec)
                if not spec.builtin:
                    ask_publish(spec)
            if not confirm(spec):
                print("已取消，未建立任何檔案。")
                return 1
        else:
            if not spec.world_id:
                parser.error("world_id is required when not asking interactively")
            # 沿用原本的指令列用法：沒有指定同意併入，也沒有指定儲存庫外的位置，就是內建世界
            outside = spec.directory is not None and not spec.target.is_relative_to(WORLDS_DIR)
            if not spec.publish and not outside:
                spec.builtin = True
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
