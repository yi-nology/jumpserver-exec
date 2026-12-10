#!/usr/bin/env python3
"""从 skills/ 组装各客户端的插件与技能包到 integrations/dist/。

产物（dist/ 不入库）：
  zcode/marketplace/plugins/<plugin>/      .zcode-plugin + .claude-plugin + .mcp.json + skills/
  codebuddy/marketplace/plugins/<plugin>/  .codebuddy-plugin + mcp.json + skills/
  minimax/skills/<s>/   直接可拷到 ~/.minimax/skills/
  workbuddy/<s>.zip     Agent Skills 标准包（上传用）
  doubao-work/<s>.zip   同上
  manifest.json         产物清单 + sha256

用法：
  ./script/build.sh
  python3 integrations/build.py --binary ./bin/jumpserver-exec
"""
from __future__ import annotations

import argparse
import hashlib
import json
import shutil
import sys
import zipfile
from pathlib import Path

HERE = Path(__file__).resolve().parent
ROOT = HERE.parent
MANIFEST = json.loads((HERE / "server.json").read_text(encoding="utf-8"))
PLUGIN = MANIFEST["server_name"] + "-ops"
DEFAULT_BINARY = ROOT / "bin" / MANIFEST["binary_name"]


def _sha256(path: Path) -> str:
    digest = hashlib.sha256()
    with path.open("rb") as handle:
        for chunk in iter(lambda: handle.read(1 << 20), b""):
            digest.update(chunk)
    return digest.hexdigest()


def _copy_skills(dest: Path) -> None:
    for skill in MANIFEST["skills"]:
        src = ROOT / "skills" / skill
        if not src.is_dir():
            raise SystemExit(f"skills/{skill} 不存在；先改 integrations/server.json 或补技能")
        shutil.copytree(src, dest / skill)


def _stamp(path: Path, binary: Path) -> None:
    text = path.read_text(encoding="utf-8")
    if "__BINARY__" not in text:
        raise SystemExit(f"{path} 里没有 __BINARY__ 占位符")
    path.write_text(text.replace("__BINARY__", str(binary)), encoding="utf-8")


def _write_marketplace(market: Path, manifest: dict) -> None:
    for rel in ("marketplace.json", ".claude-plugin/marketplace.json"):
        path = market / rel
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(json.dumps(manifest, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")


def build_zcode(out: Path, binary: Path) -> Path:
    market = out / "zcode" / "marketplace"
    plugin = market / "plugins" / PLUGIN
    shutil.copytree(HERE / "zcode" / "plugin", plugin)
    _copy_skills(plugin / "skills")
    _stamp(plugin / ".mcp.json", binary)
    _write_marketplace(market, {
        "name": f"{MANIFEST['server_name']}-local",
        "plugins": [{"name": PLUGIN, "source": f"./plugins/{PLUGIN}",
                     "description": MANIFEST["description"], "version": "1.0.0"}],
    })
    return market


def build_codebuddy(out: Path, binary: Path) -> Path:
    market = out / "codebuddy" / "marketplace"
    plugin = market / "plugins" / PLUGIN
    shutil.copytree(HERE / "codebuddy" / "plugin", plugin)
    _copy_skills(plugin / "skills")
    _stamp(plugin / "mcp.json", binary)
    manifest_dir = market / ".codebuddy-plugin"
    manifest_dir.mkdir(parents=True)
    manifest = {
        "name": f"{MANIFEST['server_name']}-local",
        "owner": {"name": "yi-nology"},
        "plugins": [{"name": PLUGIN, "source": f"./plugins/{PLUGIN}",
                     "description": MANIFEST["description"], "version": "1.0.0"}],
    }
    (manifest_dir / "marketplace.json").write_text(
        json.dumps(manifest, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")
    return market


def build_minimax(out: Path) -> Path:
    dest = out / "minimax" / "skills"
    dest.mkdir(parents=True)
    _copy_skills(dest)
    return dest


MIMO_PLUGIN_ID = MANIFEST.get("mimo", {}).get("plugin_id", MANIFEST["binary_name"])


def build_mimo(out: Path, binary: Path) -> Path:
    """MiMo Desktop 插件包（本地安装形态）：清单 command 注入二进制绝对路径。"""
    dest = out / "mimo" / MIMO_PLUGIN_ID
    shutil.copytree(HERE / "mimo" / "plugin", dest)
    _copy_skills(dest / "skills")
    _stamp(dest / "mimo-plugin.json", binary)
    return dest


def build_mimo_shelf(out: Path) -> Path:
    """小米 MiMo 官方货架的提交形态：manifest.json + 包 zip（清单不注入本机路径）。

    货架条目还要 manifestSha256 / manifestSig / keyid —— 签名密钥在小米手里，
    这里只产出待签材料（见 integrations/mimo/README.md「发布到官方」一节）。
    """
    root = out / "mimo-shelf"
    dest = root / "plugins" / MIMO_PLUGIN_ID
    dest.mkdir(parents=True)
    template = HERE / "mimo" / "plugin" / "mimo-plugin.json"
    (dest / "manifest.json").write_bytes(template.read_bytes())
    version = json.loads(template.read_text(encoding="utf-8"))["version"]
    stage = root / ".stage" / MIMO_PLUGIN_ID
    shutil.copytree(HERE / "mimo" / "plugin", stage)
    _copy_skills(stage / "skills")
    zip_path = dest / f"{MIMO_PLUGIN_ID}-{version}.zip"
    with zipfile.ZipFile(zip_path, "w", zipfile.ZIP_DEFLATED) as archive:
        for path in sorted(stage.rglob("*")):
            if not path.is_file():
                continue
            info = zipfile.ZipInfo(str(path.relative_to(stage)), (1980, 1, 1, 0, 0, 0))
            info.compress_type = zipfile.ZIP_DEFLATED
            archive.writestr(info, path.read_bytes())
    shutil.rmtree(root / ".stage")
    return root


def _zip_skill(skill: str, dest: Path) -> Path:
    src = ROOT / "skills" / skill
    dest.parent.mkdir(parents=True, exist_ok=True)
    with zipfile.ZipFile(dest, "w", zipfile.ZIP_DEFLATED) as archive:
        for path in sorted(src.rglob("*")):
            if not path.is_file():
                continue
            info = zipfile.ZipInfo(f"{skill}/{path.relative_to(src)}", (1980, 1, 1, 0, 0, 0))
            info.compress_type = zipfile.ZIP_DEFLATED
            archive.writestr(info, path.read_bytes())
    return dest


def main() -> int:
    parser = argparse.ArgumentParser(description="组装各客户端接入物")
    parser.add_argument("--binary", default=str(DEFAULT_BINARY), help=f"默认 {DEFAULT_BINARY}")
    parser.add_argument("--out", default=str(HERE / "dist"), help="产物目录（默认 integrations/dist）")
    args = parser.parse_args()

    binary = Path(args.binary).expanduser().resolve()
    if not binary.is_file():
        raise SystemExit(f"找不到二进制：{binary}（先跑 ./script/build.sh）")
    raw = Path(args.out).expanduser()
    if raw.is_symlink():
        raise SystemExit(f"{raw} 是符号链接；换一个 --out")
    out = raw.resolve()
    if out.exists():
        if not out.is_dir():
            raise SystemExit(f"{out} 不是目录；换一个 --out")
        if any(out.iterdir()):
            marker = out / "manifest.json"
            ours = False
            if marker.is_file():
                try:
                    ours = json.loads(marker.read_text(encoding="utf-8")).get("server") == MANIFEST["server_name"]
                except (OSError, json.JSONDecodeError):
                    ours = False
            if not ours:
                raise SystemExit(f"{out} 非空且不是本服务上次的产物；拒绝清空，换一个 --out")
            shutil.rmtree(out)
    out.mkdir(parents=True, exist_ok=True)

    artifacts: list[dict] = []
    for path, client, kind in [
        (build_zcode(out, binary), "zcode", "plugin"),
        (build_codebuddy(out, binary), "codebuddy", "plugin"),
        (build_minimax(out), "minimax", "skills"),
        (build_mimo(out, binary), "mimo", "plugin"),
        (build_mimo_shelf(out), "mimo-shelf", "plugin-submit"),
    ]:
        for file in sorted(path.rglob("*")):
            if file.is_file():
                artifacts.append({"client": client, "kind": kind,
                                  "path": str(file.relative_to(out)),
                                  "sha256": _sha256(file), "bytes": file.stat().st_size})

    for client in ("workbuddy", "doubao-work"):
        for skill in MANIFEST["skills"]:
            zip_path = _zip_skill(skill, out / client / f"{skill}.zip")
            artifacts.append({"client": client, "kind": "skill-zip",
                              "path": str(zip_path.relative_to(out)),
                              "sha256": _sha256(zip_path), "bytes": zip_path.stat().st_size})

    manifest = {"server": MANIFEST["server_name"], "plugin": PLUGIN,
                "binary": str(binary), "artifacts": artifacts}
    (out / "manifest.json").write_text(json.dumps(manifest, indent=2, ensure_ascii=False) + "\n",
                                       encoding="utf-8")
    print(f"产物：{out}（{len(artifacts)} 个文件）")
    for entry in artifacts:
        if entry["kind"] != "skills":
            print(f"  {entry['client']:12s} {entry['path']}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
