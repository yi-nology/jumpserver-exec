#!/usr/bin/env python3
"""把本仓的 skills/ 组装成 Octop 的 kind: skill 插件 + 私有市场素材。

产物（默认 ./bin/octop-market/）：
  octop/market/plugins/jms-exec-ops/1.0.0/jms-exec-ops-1.0.0.zip
  api/market/plugins              # 供 OCTOP_PORTAL_ORIGIN 使用的目录响应
  stage/jms-exec-ops/             # CLI 安装用的插件目录（octop plugin install 收目录，不收 zip）

用法：
  python3 integrations/octop/build.py --download-origin "$OCTOP_MARKET_REMOTE_ORIGIN"
  python3 integrations/octop/build.py --download-origin http://download.internal:9001
"""
from __future__ import annotations

import argparse
import json
import shutil
import zipfile
from datetime import UTC, datetime
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
SRC = ROOT / "integrations" / "octop" / "plugin"
SKILLS = ROOT / "skills"
DEFAULT_DOWNLOAD_ORIGIN = "http://127.0.0.1:9000"
MAX_ENTRIES = 2000
MAX_UNCOMPRESSED = 64 * 1024 * 1024
MAX_MEMBER = 64 * 1024 * 1024
MAX_ZIP = 32 * 1024 * 1024  # 专家市场 32MiB、插件市场 64MiB；取保守值
MAX_RATIO = 100  # 单成员解压后 >1MiB 时，解压/压缩比不得超过 100


def parse_manifest(path: Path) -> dict[str, str]:
    """只解析 plugin.yaml 的顶层 key: value（不引入 PyYAML）。"""
    data: dict[str, str] = {}
    for raw in path.read_text(encoding="utf-8").splitlines():
        line = raw.strip()
        if not line or line.startswith("#"):
            continue
        key, sep, value = line.partition(":")
        if not sep:
            continue
        data[key.strip()] = value.strip().strip('"').strip("'")
    return data


def validate_plugin(manifest: dict[str, str], plugin_dir: Path) -> None:
    for key in ("id", "version"):
        if not manifest.get(key):
            raise SystemExit(f"plugin.yaml 缺 {key}")
    if manifest.get("kind") != "skill":
        raise SystemExit("plugin.yaml 的 kind 必须是 skill")
    entry = manifest.get("entry", "main.py")
    if not (plugin_dir / entry).is_file():
        raise SystemExit(f"plugin.yaml 的 entry 不存在：{entry}")


def assert_no_symlinks(root: Path) -> None:
    """符号链接在 copytree 里会被跟随；必须在复制前拒绝（否则链到仓外的内容会进 zip）。"""
    for path in root.rglob("*"):
        if path.is_symlink():
            raise SystemExit(f"拒绝符号链接：{path}")


def stage(plugin_dir: Path, dest: Path) -> list[str]:
    assert_no_symlinks(plugin_dir)
    assert_no_symlinks(SKILLS)
    if dest.exists():
        shutil.rmtree(dest)
    dest.mkdir(parents=True)
    shutil.copy2(plugin_dir / "plugin.yaml", dest / "plugin.yaml")
    entry = parse_manifest(plugin_dir / "plugin.yaml").get("entry", "main.py")
    shutil.copy2(plugin_dir / entry, dest / entry)
    skills_dest = dest / "skills"
    shutil.copytree(
        SKILLS,
        skills_dest,
        symlinks=True,
        ignore=shutil.ignore_patterns("__pycache__", ".DS_Store"),
    )
    found = sorted(p.parent.name for p in skills_dest.glob("*/SKILL.md"))
    if not found:
        raise SystemExit("skills/ 下没有任何 <name>/SKILL.md")
    return found


def make_zip(stage_dir: Path, zip_path: Path) -> tuple[int, int]:
    zip_path.parent.mkdir(parents=True, exist_ok=True)
    entries = 0
    total = 0
    with zipfile.ZipFile(zip_path, "w", zipfile.ZIP_DEFLATED) as zf:
        for path in sorted(stage_dir.rglob("*")):
            if path.is_symlink():
                raise SystemExit(f"拒绝符号链接：{path}")
            if path.is_dir():
                continue
            size = path.stat().st_size
            if size > MAX_MEMBER:
                raise SystemExit(f"成员超过 64 MiB：{path}")
            arc = path.relative_to(stage_dir).as_posix()
            zf.write(path, arc)
            entries += 1
            total += size
    if entries > MAX_ENTRIES:
        raise SystemExit(f"成员数 {entries} 超过 {MAX_ENTRIES}")
    if total > MAX_UNCOMPRESSED:
        raise SystemExit(f"解压后 {total} 字节超过 64 MiB")
    if zip_path.stat().st_size > MAX_ZIP:
        raise SystemExit("压缩包超过 32 MiB")
    with zipfile.ZipFile(zip_path) as zf:
        for info in zf.infolist():
            if info.file_size > 1024 * 1024 and info.compress_size:
                if info.file_size / info.compress_size > MAX_RATIO:
                    raise SystemExit(f"压缩比超过 {MAX_RATIO}：{info.filename}")
    return entries, total


def write_catalog(manifest: dict[str, str], download_origin: str, out: Path) -> Path:
    now = datetime.now(UTC).strftime("%Y-%m-%dT%H:%M:%SZ")
    url = (
        f"{download_origin.rstrip('/')}/octop/market/plugins/"
        f"{manifest['id']}/{manifest['version']}/"
        f"{manifest['id']}-{manifest['version']}.zip"
    )
    item = {
        "id": manifest["id"],
        "version": manifest["version"],
        "name": {"zh": manifest.get("name", manifest["id"]), "en": "JumpServer exec ops"},
        "description": {
            "zh": manifest.get("description", ""),
            "en": "Skill plugin: operating machines through the JumpServer bastion",
        },
        "kind": "skill",
        "icon": manifest.get("icon", "🖥️"),
        "group": "ops",
        "requires": [],
        "download_url": url,
        "updated_at": now,
    }
    path = out / "api" / "market" / "plugins"
    path.parent.mkdir(parents=True, exist_ok=True)
    # 同一市场根目录可能同时挂两个 plane：按 id 合并，别把先构建的条目覆盖掉。
    items: list[dict] = []
    if path.is_file():
        try:
            existing = json.loads(path.read_text(encoding="utf-8"))
            items = [
                i for i in existing["data"]["items"]
                if isinstance(i, dict) and i.get("id") != item["id"]
            ]
        except (ValueError, KeyError, TypeError):
            items = []
    items.append(item)
    payload = {"success": True, "data": {"items": items}}
    path.write_text(json.dumps(payload, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    return path


def main() -> None:
    parser = argparse.ArgumentParser(description="构建 Octop skill 插件与私有市场素材")
    parser.add_argument(
        "--download-origin",
        default=DEFAULT_DOWNLOAD_ORIGIN,
        help="安装包源站（协议+主机+端口，不带路径；对应 OCTOP_MARKET_REMOTE_ORIGIN）",
    )
    parser.add_argument(
        "--out",
        default=str(ROOT / "bin" / "octop-market"),
        help="产物根目录（默认 ./bin/octop-market）",
    )
    args = parser.parse_args()
    out = Path(args.out)

    manifest = parse_manifest(SRC / "plugin.yaml")
    validate_plugin(manifest, SRC)
    stage_dir = out / "stage" / manifest["id"]
    skills = stage(SRC, stage_dir)

    zip_path = (
        out
        / "octop"
        / "market"
        / "plugins"
        / manifest["id"]
        / manifest["version"]
        / f"{manifest['id']}-{manifest['version']}.zip"
    )
    entries, total = make_zip(stage_dir, zip_path)
    catalog = write_catalog(manifest, args.download_origin, out)

    print(f"插件：{manifest['id']} {manifest['version']}（kind=skill）")
    print(f"技能：{', '.join(skills)}")
    print(f"目录（CLI 安装用这个）：{stage_dir}")
    print(f"ZIP（控制台上传 / 静态站用这个）：{zip_path}")
    print(f"目录响应：{catalog}（{entries} 个成员，解压 {total} 字节）")
    print(f"CLI：octop plugin install {stage_dir}")
    print("     然后 octop plugin reload")
    print("控制台：插件管理 → 从本地 ZIP 安装 → 选上面的 zip")


if __name__ == "__main__":
    main()
