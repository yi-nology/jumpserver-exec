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
import shutil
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
}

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
    """打印用：把 env 里的凭据与 Authorization 头打码。"""
    shown = copy.deepcopy(entry)
    for key in shown.get("env", {}):
        upper = key.upper()
        if any(part in upper for part in ("TOKEN", "PASSWORD", "SECRET", "KEY", "AUTH", "CREDENTIAL")):
            shown["env"][key] = "***"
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
        if key in ("env", "headers") and isinstance(value, dict) and isinstance(old.get(key), dict):
            merged[key] = {**old[key], **value}
        else:
            merged[key] = value
    for key in ("enabled", "configured"):
        if key in old:
            merged[key] = old[key]
    return merged


def apply(path: Path, container: list[str], name: str, entry: dict, write: bool) -> bool:
    path = path.resolve()  # 符号链接：写目标，保留链接本身
    if path.exists():
        try:
            doc = json.loads(path.read_text(encoding="utf-8"))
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
        entry = build_entry(client, args, binary)
        apply(path, container, SERVER, entry, args.write)
    return 0


if __name__ == "__main__":
    sys.exit(main())
