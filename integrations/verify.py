#!/usr/bin/env python3
"""用官方 Python MCP SDK 验证本服务的 stdio 与 streamable_http 面。

各客户端（ZCode / MiniMax / CodeBuddy / Qoder / WorkBuddy / 豆包工作）底层都是
MCP 协议；握手 + tools/list + 调一次只读探针，就能证明「配置写得对、服务起得来」。

用法：
  python3 integrations/verify.py                  # stdio + 本机 spawn 的 http
  python3 integrations/verify.py --stdio-only
  python3 integrations/verify.py --zcode-plugin integrations/dist/zcode/jms-exec-ops
"""
from __future__ import annotations

import argparse
import asyncio
import json
import os
import shutil
import socket
import subprocess
import sys
import time
import urllib.request
from pathlib import Path

HERE = Path(__file__).resolve().parent
ROOT = HERE.parent
MANIFEST = json.loads((HERE / "server.json").read_text(encoding="utf-8"))
DEFAULT_BINARY = ROOT / "bin" / MANIFEST["binary_name"]
PROBE_TOOL = MANIFEST["probe"]["tool"]
PROBE_ARGS = MANIFEST["probe"].get("args", {})


def _require_mcp() -> bool:
    try:
        import mcp  # noqa: F401
    except ImportError:
        print("缺 Python MCP SDK。安装（与 Octop 同款）：", file=sys.stderr)
        print("  python3 -m venv /tmp/mcp-venv", file=sys.stderr)
        print("  /tmp/mcp-venv/bin/pip install 'mcp>=2.0,<3'", file=sys.stderr)
        return False
    return True


def _clean_env() -> dict[str, str]:
    env = dict(os.environ)
    for key in ("JMS_HTTP_ADDR", "JMS_HTTP_TOKEN", "JMS_RPC_ADDR", "JMS_RPC_TOKEN"):
        env.pop(key, None)
    return env

def _free_port() -> int:
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        return int(sock.getsockname()[1])


def _wait_health(url: str, proc: subprocess.Popen[bytes], timeout: float = 15.0) -> None:
    deadline = time.time() + timeout
    last: Exception | None = None
    while time.time() < deadline:
        if proc.poll() is not None:
            err = (proc.stderr.read() or b"").decode("utf-8", "replace").strip()
            raise SystemExit(f"HTTP 面进程退了（exit {proc.returncode}）：{err[:500]}")
        try:
            with urllib.request.urlopen(url, timeout=1) as resp:
                if resp.status == 200:
                    return
        except Exception as exc:  # noqa: BLE001 - 探测期间的任何失败都只记下来
            last = exc
        time.sleep(0.2)
    raise SystemExit(f"HTTP 面没起来：{url}（{last}）")


def _protocol_of(init: object) -> str:
    # mcp 2.x 属性名改蛇形 protocol_version（驼峰仅是 JSON 别名）；1.x 是 protocolVersion。
    return str(getattr(init, "protocol_version", None) or getattr(init, "protocolVersion", "?"))


def _is_error(result: object) -> bool:
    # mcp 2.x 是 is_error；1.x 是 isError。只读驼峰会拿到 None 把失败静默读成 False。
    if hasattr(result, "is_error"):
        return bool(getattr(result, "is_error"))
    return bool(getattr(result, "isError", False))


def _http_streams(url: str, token: str):
    from contextlib import asynccontextmanager

    @asynccontextmanager
    async def _open():
        try:
            from mcp.client.streamable_http import create_mcp_http_client, streamable_http_client
        except ImportError:
            from mcp.client.streamable_http import streamablehttp_client as _legacy
            async with _legacy(url, headers={"Authorization": f"Bearer {token}"}) as (read, write, _):
                yield read, write
            return
        async with create_mcp_http_client(headers={"Authorization": f"Bearer {token}"}) as client:
            async with streamable_http_client(url, http_client=client) as (read, write):
                yield read, write

    return _open()


def _report(where: str, names: list[str], init: object) -> None:
    print(f"{where}: protocol={_protocol_of(init)} tools={len(names)}")
    if PROBE_TOOL not in names:
        raise SystemExit(f"{where}: 工具列表里没有 {PROBE_TOOL}（拿到 {len(names)} 个）")
    print(f"{where}: 探针 {PROBE_TOOL} 在列；样例 {names[:5]}")


async def _stdio(binary: Path) -> tuple[int, bool]:
    from mcp import ClientSession, StdioServerParameters
    from mcp.client.stdio import stdio_client

    params = StdioServerParameters(command=str(binary), args=[], env=_clean_env())
    async with stdio_client(params) as (read, write):
        async with ClientSession(read, write) as session:
            init = await session.initialize()
            names = sorted(t.name for t in (await session.list_tools()).tools)
            _report("stdio", names, init)
            result = await session.call_tool(PROBE_TOOL, PROBE_ARGS)
            failed = _is_error(result)
            print(f"stdio: {PROBE_TOOL} is_error={failed}")
            return len(names), failed


async def _http(binary: Path) -> tuple[int, bool]:
    from mcp import ClientSession

    port = _free_port()
    token = "verify-token"
    env = dict(os.environ)
    env["JMS_HTTP_ADDR"] = f"127.0.0.1:{port}"
    env["JMS_HTTP_TOKEN"] = token
    env.pop("JMS_RPC_ADDR", None)
    env.pop("JMS_RPC_TOKEN", None)
    proc = subprocess.Popen([str(binary), "serve", "http"], env=env,
                            stdout=subprocess.DEVNULL, stderr=subprocess.PIPE)
    base = f"http://127.0.0.1:{port}"
    try:
        _wait_health(base + "/api/v1/health", proc)
        async with _http_streams(base + "/mcp", token) as (read, write):
            async with ClientSession(read, write) as session:
                init = await session.initialize()
                names = sorted(t.name for t in (await session.list_tools()).tools)
                _report("http", names, init)
                result = await session.call_tool(PROBE_TOOL, PROBE_ARGS)
                failed = _is_error(result)
                print(f"http: {PROBE_TOOL} is_error={failed}")
                return len(names), failed
    finally:
        proc.terminate()
        try:
            proc.wait(timeout=5)
        except subprocess.TimeoutExpired:
            proc.kill()


def _zcode_plugin(path: Path) -> None:
    zcode = shutil.which("zcode")
    if not zcode:
        print("找不到 zcode CLI；跳过插件校验")
        return
    proc = subprocess.run([zcode, "plugins", "validate", str(path)], text=True,
                          stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
    print(proc.stdout.strip())
    if proc.returncode != 0:
        raise SystemExit(f"zcode plugins validate 失败（exit {proc.returncode}）")


def main() -> int:
    parser = argparse.ArgumentParser(description="MCP 握手验证（stdio + streamable_http）")
    parser.add_argument("--binary", default=str(DEFAULT_BINARY), help="二进制路径")
    parser.add_argument("--stdio-only", action="store_true")
    parser.add_argument("--http-only", action="store_true")
    parser.add_argument("--zcode-plugin", help="额外跑 zcode plugins validate <目录>")
    parser.add_argument("--strict", action="store_true", help="探针 isError=True 时以非零退出")
    args = parser.parse_args()

    if args.zcode_plugin:
        _zcode_plugin(Path(args.zcode_plugin).expanduser().resolve())

    if args.stdio_only and args.http_only:
        raise SystemExit("--stdio-only 与 --http-only 不能同时给")
    binary = Path(args.binary).expanduser().resolve()
    if not binary.is_file():
        raise SystemExit(f"找不到二进制：{binary}（先跑 ./script/build.sh）")
    if not _require_mcp():
        return 2

    counts: list[int] = []
    errors: list[bool] = []
    if not args.http_only:
        count, failed = asyncio.run(_stdio(binary))
        counts.append(count); errors.append(failed)
    if not args.stdio_only:
        count, failed = asyncio.run(_http(binary))
        counts.append(count); errors.append(failed)
    if any(errors):
        print("WARNING: 探针返回 isError=True（凭据/地址/权限或部署状态可能有问题）；--strict 会使其失败")
        if args.strict:
            raise SystemExit(1)
    print(f"OK: stdio/http 都与 Python MCP SDK 握手成功（工具数 {counts}）")
    return 0


if __name__ == "__main__":
    sys.exit(main())
