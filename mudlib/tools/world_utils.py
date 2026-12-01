"""Shared helpers for mudlib/tools CLI scripts."""

from __future__ import annotations

import json
import re
from pathlib import Path
from typing import Any

TOOLS_DIR = Path(__file__).resolve().parent
MUDLIB_DIR = TOOLS_DIR.parent
WORLDS_DIR = MUDLIB_DIR / "worlds"
COMMON_DIR = MUDLIB_DIR / "common"

# Manifest 規則。須與 mudos/internal/manifest 及 mudos/driver/api.go 一致（有測試比對）。
MANIFEST_VERSION = 1
DRIVER_API_VERSION = 1
WORLD_ID_PATTERN = r"[a-z0-9][a-z0-9_-]{0,63}"
MUDLIB_ID_PATTERN = r"[a-z0-9][a-z0-9._-]{0,63}"
VERSION_PATTERN = r"(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)"

# 上傳世界的規則。帳號格式與保留名稱須與 mudos/internal 一致（有測試比對）。
ACCOUNT_PATTERN = r"[a-z0-9_]{3,32}"
RESERVED_WORLD_IDS = ("platform", "worlds")
DEFAULT_PUBLISH_HOST = "mud.1li.tw"


def check_manifest(manifest: dict[str, Any], is_template: bool = False) -> tuple[list[str], list[str]]:
    """Return (errors, warnings) for manifest format rules."""
    errors: list[str] = []
    warnings: list[str] = []

    def matches(pattern: str, value: Any) -> bool:
        return isinstance(value, str) and re.fullmatch(pattern, value) is not None

    fmt = manifest.get("manifest_version", 0)
    if type(fmt) is not int or not 0 <= fmt <= MANIFEST_VERSION:
        return [f"unsupported manifest_version: {fmt!r} (supported: up to {MANIFEST_VERSION})"], warnings
    if fmt == 0:
        warnings.append("manifest.json has no manifest_version (legacy format)")
    else:
        world_id = manifest.get("world_id")
        # 範本的 world_id 由 new_world.py 填入
        if not is_template and not matches(WORLD_ID_PATTERN, world_id):
            errors.append(f"invalid world_id: {world_id!r}")
        mudlib_id = manifest.get("mudlib_id")
        if mudlib_id not in (None, "") and not matches(MUDLIB_ID_PATTERN, mudlib_id):
            errors.append(f"invalid mudlib_id: {mudlib_id!r}")
        if not matches(VERSION_PATTERN, manifest.get("version")):
            errors.append(f"invalid version: {manifest.get('version')!r} (must be MAJOR.MINOR.PATCH)")

    requires = manifest.get("requires", {})
    need = requires.get("driver_api", 0) if isinstance(requires, dict) else None
    if type(need) is not int or not 0 <= need <= DRIVER_API_VERSION:
        errors.append(f"unsupported requires.driver_api: {need!r} (this driver provides {DRIVER_API_VERSION})")
    return errors, warnings


def resolve_world_dir(world_id: str) -> Path:
    world_dir = (WORLDS_DIR / world_id).resolve()
    if not world_dir.is_dir() or world_dir.parent != WORLDS_DIR.resolve():
        raise FileNotFoundError(f"World directory not found: {world_id} ({world_dir})")
    return world_dir


def load_json(path: Path) -> Any:
    return json.loads(path.read_text(encoding="utf-8"))


def load_manifest(world_dir: Path) -> dict[str, Any]:
    mf_path = world_dir / "manifest.json"
    if not mf_path.is_file():
        raise FileNotFoundError(f"Missing manifest.json in {world_dir}")
    data = load_json(mf_path)
    if not isinstance(data, dict):
        raise ValueError(f"manifest.json must be a JSON object: {mf_path}")
    return data


def iter_json_files(directory: Path) -> list[Path]:
    if not directory.is_dir():
        return []
    return sorted(p for p in directory.rglob("*.json") if p.is_file())


def virtual_path_exists(world_dir: Path, vpath: str) -> bool:
    """Check whether a MudHub virtual path exists as .json or .c in world or common."""
    if not isinstance(vpath, str) or not vpath.startswith("/"):
        return False
    rel = vpath.lstrip("/")
    candidates = [rel]
    if not rel.endswith(".json") and not rel.endswith(".c"):
        candidates.extend([f"{rel}.json", f"{rel}.c"])
    for root in (world_dir, COMMON_DIR):
        for cand in candidates:
            target = (root / cand).resolve()
            try:
                target.relative_to(root.resolve())
            except ValueError:
                continue
            if target.is_file():
                return True
    return False
