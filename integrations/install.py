#!/usr/bin/env python3
"""把本服务安全合并进各 AI 客户端的 MCP 配置。

默认 dry-run：只打印目标文件与条目。--write 才落盘：
  - 先备份为 <file>.bak-<UTC 时间戳>（0600）
  - 同名条目内保留用户的额外键，env/headers 逐项合并；换传输类型才整体替换
  - 条目与现状完全相同则不动文件
  - 同目录临时文件 + os.replace 原子写入

用法：
  python3 integrations/install.py --client zcode --url https://jumpserver.example.com
  python3 integrations/install.py --client minimax --url ... --write
  python3 integrations/install.py --client codebuddy --url ... --write   # 在项目根跑，写 ./.mcp.json
  python3 integrations/install.py --client codebuddy --scope user --url ... --write   # 顶层 mcpServers
  python3 integrations/install.py --client codebuddy --scope local --url ... --write  # projects.<cwd>
  python3 integrations/install.py --client qoder --url ... --write
  python3 integrations/install.py --client zcode --transport http --http-url http://127.0.0.1:8732/mcp --write
"""
from __future__ import annotations

import argparse
import copy
import json
import os
import re
import shutil
import subprocess
import sys
from datetime import datetime, timezone
from pathlib import Path

HERE = Path(__file__).resolve().parent
ROOT = HERE.parent
MANIFEST = json.loads((HERE / "server.json").read_text(encoding="utf-8"))
SERVER = MANIFEST["server_name"]
DEFAULT_BINARY = ROOT / "bin" / MANIFEST["binary_name"]

CLIENTS = {
    "zcode": {"path": Path.home() / ".zcode" / "cli" / "config.json", "container": ["mcp", "servers"]},
    "minimax": {"path": Path.home() / ".minimax" / "mcp.json", "container": ["mcpServers"]},
    "codebuddy": {"path": Path.cwd() / ".mcp.json", "container": ["mcpServers"]},
    "qoder": {"path": Path.home() / ".qoder" / "settings.json", "container": ["mcpServers"]},
    "mimo": {"path": Path.home() / ".config" / "mimocode" / "mimocode.jsonc", "container": ["mcp"]},
}

MIMO_META = HERE / "mimo" / "plugin" / "mimo-plugin.json"
MIMO_SKILLS_ROOT = Path.home() / ".config" / "mimocode" / "skills"
MIMO_EXTENSIONS = (Path.home() / "Library" / "Application Support" / "Xiaomi MiMo" / "extensions.json")
# 独立于归档单体仓的 ~/.local/jms-runtime，也独立于 publish-mcp.py 的
# ~/.local/jumpserver-exec-runtime（后者按时间戳只留最近 3 份，会误删版本目录）。
MIMO_RUNTIME_ROOT = Path.home() / ".local" / "jumpserver-exec-mimo-runtime"


def _mimo_ids() -> tuple[str, str]:
    plugin = MANIFEST.get("mimo", {}).get("plugin_id", MANIFEST["binary_name"])
    # mcp_id 固定为 mcp：plugin_id 已是唯一插件键，再用 exec 会拼出
    # jumpserver-exec_exec_jmsx_exec 这种重复段。
    mcp = MANIFEST.get("mimo", {}).get("mcp_id", "mcp")
    return plugin, mcp


def _mimo_runtime_binary(binary: Path, runtime_root: Path, write: bool) -> Path:
    """把二进制放到版本化运行目录（原地覆盖运行中的二进制会被 SIGKILL，见 docs/DEVELOPMENT.md）。"""
    version = "unknown"
    try:
        proc = subprocess.run([str(binary), "version"], text=True, capture_output=True, timeout=10)
        tail = (proc.stdout or proc.stderr).strip().split()
        if tail:
            version = tail[-1].lstrip("v")
    except (OSError, subprocess.SubprocessError):
        pass
    dest = runtime_root / binary.name / version / binary.name
    if dest.is_file():
        if dest.stat().st_size == binary.stat().st_size and dest.read_bytes() == binary.read_bytes():
            print(f"运行目录已是同版本同内容：{dest}")
            return dest
        raise SystemExit(f"{dest} 已存在但内容不同（同版本不同构建？）；删掉该目录或改版本后再装")
    print(f"{'将复制' if not write else '已复制'}二进制 → {dest}")
    if write:
        dest.parent.mkdir(parents=True, exist_ok=True)
        tmp = dest.with_name(dest.name + ".tmp")
        shutil.copy2(binary, tmp)
        os.chmod(tmp, 0o700)
        os.replace(tmp, dest)
    return dest


def _mimo_install_skills(skills_root: Path, write: bool) -> tuple[list[str], list[str]]:
    """把仓库 skills/ 装进 MiMoCode 全局技能根（插件布局：<技能根>/<插件id>/<技能id>/）。"""
    plugin, _ = _mimo_ids()
    dirs: list[str] = []
    names: list[str] = []
    for skill in MANIFEST["skills"]:
        src = ROOT / "skills" / skill
        if not src.is_dir():
            raise SystemExit(f"skills/{skill} 不存在；先改 integrations/server.json 或补技能")
        target = skills_root / plugin / skill
        dirs.append(f"{plugin}/{skill}")
        front = (src / "SKILL.md").read_text(encoding="utf-8").splitlines()
        name = next((line.split(":", 1)[1].strip() for line in front
                     if line.startswith("name:") and ":" in line), skill)
        names.append(name)
        if target.exists():
            if write:
                shutil.rmtree(target)
        print(f"{'将安装' if not write else '已安装'}技能 → {target}")
        if write:
            target.parent.mkdir(parents=True, exist_ok=True)
            shutil.copytree(src, target)
    return dirs, names


def _mimo_register_extension(extensions_path: Path, skill_dirs: list[str],
                             engine_names: list[str], write: bool) -> None:
    """把插件登记进 MiMo Desktop 的扩展注册表（备份后按现有条目形状合并）。"""
    plugin, mcp = _mimo_ids()
    if not extensions_path.is_file():
        print(f"跳过插件登记：找不到 {extensions_path}（非 macOS 或 MiMo 未初始化）；"
              f"技能与 MCP 配置不受影响")
        return
    try:
        doc = json.loads(extensions_path.read_text(encoding="utf-8"))
    except json.JSONDecodeError as exc:
        raise SystemExit(f"{extensions_path} 不是合法 JSON（{exc}）；拒绝改写") from exc
    if not isinstance(doc, dict) or not isinstance(doc.get("extensions"), list):
        raise SystemExit(f"{extensions_path} 形状不对（缺 extensions 数组）；拒绝改写")
    version = json.loads(MIMO_META.read_text(encoding="utf-8"))["version"]
    entry = {
        "id": plugin,
        "kind": "plugin",
        "origin": "local",
        "version": version,
        "enabled": True,
        "authKeys": [],
        "requiredSecretKeys": [],
        "placements": {
            "skillDirs": skill_dirs,
            "mcpKeys": [f"{plugin}:{mcp}"],
            "secretKeys": [],
            "stateKeys": [f"plugin:{plugin}", *[f"skill:{d}" for d in skill_dirs]],
            "engineSkillNames": engine_names,
        },
        "installedAt": int(datetime.now(timezone.utc).timestamp() * 1000),
    }
    doc["extensions"] = [e for e in doc["extensions"] if e.get("id") != plugin] + [entry]
    doc["generation"] = int(doc.get("generation", 0)) + 1
    print(f"{'将登记' if not write else '已登记'}插件 → {extensions_path}（id={plugin}）")
    if not write:
        return
    stamp = datetime.now(timezone.utc).strftime("%Y%m%d-%H%M%S-%f")
    backup = extensions_path.with_name(f"{extensions_path.name}.bak-{stamp}")
    shutil.copy2(extensions_path, backup)
    print(f"备份：{backup}")
    tmp = extensions_path.with_name(extensions_path.name + ".tmp")
    tmp.write_text(json.dumps(doc, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")
    os.chmod(tmp, 0o600)
    os.replace(tmp, extensions_path)

def _env_pairs(pairs: list[str]) -> dict[str, str]:
    extra: dict[str, str] = {}
    for pair in pairs:
        key, sep, value = pair.partition("=")
        if not sep or not key:
            raise SystemExit(f"--env 要 KEY=VALUE，收到 {pair!r}")
        extra[key] = value
    return extra


def _secret(env_name: str, overrides: dict[str, str] | None = None) -> str:
    value = (overrides or {}).get(env_name) or os.environ.get(env_name, "")
    if not value:
        raise SystemExit(f"环境变量 {env_name} 为空；用 --token-env / --http-token-env 指定，"
                         f"或通过 --env {env_name}=... 提供")
    return value


def build_entry(client: str, args: argparse.Namespace, binary: Path) -> dict:
    if args.transport == "http":
        if args.env:
            raise SystemExit("--env 只用于 stdio 条目；HTTP 模式请用 --http-token-env")
        token = _secret(args.http_token_env)
        headers = {"Authorization": f"Bearer {token}"}
        if client == "mimo":
            return {"type": "remote", "url": args.http_url, "headers": headers, "enabled": True}
        if client == "codebuddy":
            return {"type": "streamable-http", "url": args.http_url, "headers": headers}
        entry = {"type": "http", "url": args.http_url, "headers": headers}
        if client == "zcode":
            entry["enabled"] = True
        if client == "minimax":
            entry.update({"enabled": True, "configured": True, "builtin": False,
                          "description": MANIFEST["description"]})
        return entry

    extra = _env_pairs(args.env)
    token = _secret(args.token_env, extra)
    env = {"JUMPSERVER_URL": args.url, MANIFEST["token_key"]: token}
    env.update(extra)
    if client == "mimo":
        return {"type": "local", "command": [str(binary)], "environment": env, "enabled": True}
    base = {"command": str(binary), "args": [], "env": env}
    if client == "minimax":
        return {"type": "stdio", "enabled": True, "configured": True, "builtin": False,
                "description": MANIFEST["description"], **base}
    if client == "codebuddy":
        return {"type": "stdio", **base}
    entry = dict(base)
    if client == "qoder":
        entry = {"type": "stdio", **entry}
    return entry


def _container(doc: dict, path: list[str]) -> dict:
    node = doc
    for key in path[:-1]:
        nxt = node.get(key)
        if nxt is None:
            nxt = node[key] = {}
        if not isinstance(nxt, dict):
            raise SystemExit(f"配置里 {key} 不是对象，拒绝改写")
        node = nxt
    leaf = node.setdefault(path[-1], {})
    if not isinstance(leaf, dict):
        raise SystemExit(f"配置里 {'.'.join(path)} 不是对象，拒绝改写")
    return leaf


def _redacted(entry: dict) -> dict:
    """打印用：把 env/environment 里的凭据与 Authorization 头打码。"""
    shown = copy.deepcopy(entry)
    for container in ("env", "environment"):
        for key in shown.get(container, {}):
            upper = key.upper()
            if any(part in upper for part in ("TOKEN", "PASSWORD", "SECRET", "KEY", "AUTH", "CREDENTIAL")):
                shown[container][key] = "***"
    if "Authorization" in shown.get("headers", {}):
        shown["headers"]["Authorization"] = "Bearer ***"
    return shown


def _kind(entry: dict) -> str | None:
    raw = entry.get("type")
    if isinstance(raw, str):
        if raw.lower() in ("streamable-http", "streamablehttp", "streamable_http", "remote"):
            return "http"
        return raw.lower()
    return "stdio" if "command" in entry else "http" if "url" in entry else None


def _merge_entry(old: object, new: dict) -> dict:
    """同传输类型时保留用户已有条目里的额外键，并逐项合并 env/headers；换传输则整体替换。"""
    if not isinstance(old, dict) or _kind(old) != _kind(new):
        return new
    merged = dict(old)
    for key, value in new.items():
        if key in ("env", "headers", "environment") and isinstance(value, dict) and isinstance(old.get(key), dict):
            merged[key] = {**old[key], **value}
        else:
            merged[key] = value
    for key in ("enabled", "configured"):
        if key in old:
            merged[key] = old[key]
    return merged


def _load_json_doc(path: Path) -> tuple[dict, bool]:
    """读 JSON；mimocode.jsonc 允许整行 // 注释与块注释，剥掉后重试一次。

    返回 (doc, had_comments)。含注释时写回会丢注释 ⇒ apply 只打印、拒绝落盘。
    """
    text = path.read_text(encoding="utf-8")
    try:
        return json.loads(text), False
    except json.JSONDecodeError:
        stripped = re.sub(r"^\s*//.*$", "", text, flags=re.M)
        stripped = re.sub(r"/\*.*?\*/", "", stripped, flags=re.S)
        return json.loads(stripped), True


def apply(path: Path, container: list[str], name: str, entry: dict, write: bool) -> bool:
    path = path.resolve()  # 符号链接：写目标，保留链接本身
    had_comments = False
    if path.exists():
        try:
            doc, had_comments = _load_json_doc(path)
        except json.JSONDecodeError as exc:
            raise SystemExit(f"{path} 不是合法 JSON（{exc}）；先修好再装，拒绝覆盖") from exc
        if not isinstance(doc, dict):
            raise SystemExit(f"{path} 顶层不是对象，拒绝改写")
    else:
        doc = {}
        if not write:
            print(f"[dry-run] {path} 不存在；--write 会新建（0600）")

    servers = _container(doc, container)
    merged = _merge_entry(servers.get(name), entry)
    if servers.get(name) == merged:
        print(f"{path}: {'.'.join(container)}.{name} 已是目标形状，无变化")
        return False

    print(f"目标：{path} → {'.'.join(container)}.{name}")
    print(json.dumps(_redacted(merged), indent=2, ensure_ascii=False))
    if not write:
        print("[dry-run] 未写入；加 --write 落盘")
        return False
    if had_comments:
        raise SystemExit(f"{path} 含注释；写回会丢注释 —— 请把上面这段手工合并进 "
                         f"{'.'.join(container)}.{name}，或先去掉注释再 --write")

    if path.exists():
        stamp = datetime.now(timezone.utc).strftime("%Y%m%d-%H%M%S-%f")
        backup = path.with_name(f"{path.name}.bak-{stamp}")
        shutil.copy2(path, backup)
        os.chmod(backup, 0o600)
        print(f"备份：{backup}")
    servers[name] = merged
    path.parent.mkdir(parents=True, exist_ok=True)
    tmp = path.with_name(f"{path.name}.tmp")
    tmp.write_text(json.dumps(doc, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")
    os.chmod(tmp, 0o600)
    os.replace(tmp, path)
    print(f"已写入（0600）：{path}")
    return True


def main() -> int:
    parser = argparse.ArgumentParser(description="把本服务合并进 AI 客户端的 MCP 配置")
    parser.add_argument("--client", action="append", choices=sorted(CLIENTS), help="可重复；不传则只列目标")
    parser.add_argument("--config", help="覆盖默认配置文件（只允许配一个客户端）")
    parser.add_argument("--scope", choices=["project", "user", "local"], default="project",
                        help="codebuddy: user 写 ~/.codebuddy.json 顶层 mcpServers；"
                             "local 写 projects.<cwd>.mcpServers")
    parser.add_argument("--transport", choices=["stdio", "http"], default="stdio")
    parser.add_argument("--url", help="堡垒机地址（stdio 的 JUMPSERVER_URL）")
    parser.add_argument("--http-url", default="http://127.0.0.1:8732/mcp", help="serve http 的 /mcp 地址")
    parser.add_argument("--token-env", default=MANIFEST["token_env"], help="stdio 凭据所在环境变量")
    parser.add_argument("--http-token-env", default="JMS_HTTP_TOKEN", help="HTTP Bearer 所在环境变量")
    parser.add_argument("--binary", default=str(DEFAULT_BINARY), help=f"默认 {DEFAULT_BINARY}")
    parser.add_argument("--env", action="append", default=[], metavar="KEY=VALUE", help="额外的 stdio 环境变量")
    parser.add_argument("--write", action="store_true", help="真正落盘（默认 dry-run）")
    parser.add_argument("--mimo-skills-root", default=str(MIMO_SKILLS_ROOT),
                        help="mimo: 技能安装根（默认 ~/.config/mimocode/skills）")
    parser.add_argument("--mimo-extensions", default=str(MIMO_EXTENSIONS),
                        help="mimo: 扩展注册表路径（传空串跳过登记）")
    parser.add_argument("--mimo-runtime-root", default=str(MIMO_RUNTIME_ROOT),
                        help="mimo: 二进制运行目录根（默认 ~/.local/jumpserver-exec-mimo-runtime）")
    args = parser.parse_args()

    if not args.client:
        print(f"server: {SERVER}（{MANIFEST['display_name']}）")
        for name, spec in CLIENTS.items():
            print(f"  {name:10s} {spec['path']}")
        print("用 --client <名字> 生成条目；默认 dry-run。")
        return 0
    if args.config and len(args.client) != 1:
        raise SystemExit("--config 只能配一个 --client")
    if args.scope != "project":
        if args.config:
            raise SystemExit("--scope user/local 不接受 --config")
        if any(client != "codebuddy" for client in args.client):
            raise SystemExit("--scope user/local 只对 codebuddy 有意义")

    binary = Path(args.binary).expanduser().resolve()
    if args.transport == "stdio":
        if not args.url:
            raise SystemExit("stdio 需要 --url（堡垒机地址）")
        if not binary.is_file():
            raise SystemExit(f"找不到二进制：{binary}（先跑 ./script/build.sh，或改 --binary）")

    for client in args.client:
        spec = CLIENTS[client]
        container = list(spec["container"])
        if args.scope in ("user", "local"):
            base = os.environ.get("CODEBUDDY_CONFIG_DIR") or str(Path.home())
            path = Path(base).expanduser() / ".codebuddy.json"
            container = (["mcpServers"] if args.scope == "user"
                         else ["projects", str(Path.cwd().resolve()), "mcpServers"])
        else:
            path = Path(args.config).expanduser() if args.config else spec["path"]
        target_binary = binary
        if client == "mimo":
            plugin, mcp = _mimo_ids()
            name = f"{plugin}:{mcp}"
            target_binary = _mimo_runtime_binary(binary, Path(args.mimo_runtime_root).expanduser(), args.write)
        else:
            name = SERVER
        entry = build_entry(client, args, target_binary)
        apply(path, container, name, entry, args.write)
        if client == "mimo":
            skill_dirs, engine_names = _mimo_install_skills(
                Path(args.mimo_skills_root).expanduser(), args.write)
            if args.mimo_extensions:
                _mimo_register_extension(Path(args.mimo_extensions).expanduser(),
                                         skill_dirs, engine_names, args.write)
    return 0


if __name__ == "__main__":
    sys.exit(main())
