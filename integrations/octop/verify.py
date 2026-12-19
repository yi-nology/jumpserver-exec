#!/usr/bin/env python3
"""用 Octop 同款的 Python MCP SDK 验证本服务的 stdio 与 streamable_http 面。

Octop 的连接器底层是官方 Python SDK（mcp>=2.0,<3）：
  - stdio：command/args/env 拉起本机进程
  - streamable_http：url/headers 连 /mcp（Bearer）
这个脚本按同样方式握手、列工具、调一次只读工具，证明「Octop 接得上」。

用法：
  python3 integrations/octop/verify.py
  python3 integrations/octop/verify.py --stdio-only
  python3 integrations/octop/verify.py --http-only --binary ./bin/jumpserver-exec
"""
from __future__ import annotations

import argparse
import asyncio
import os
import socket
import subprocess
import sys
import time
import urllib.request
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
DEFAULT_BINARY = ROOT / "bin" / "jumpserver-exec"
TOOL = "jmsx_pool_status"


def _require_mcp() -> bool:
    try:
        import mcp  # noqa: F401
    except ImportError:
        print("缺 Python MCP SDK。安装（与 Octop 同款）：", file=sys.stderr)
        print("  python3 -m venv /tmp/octop-venv", file=sys.stderr)
        print("  /tmp/octop-venv/bin/pip install 'mcp>=2.0,<3'", file=sys.stderr)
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


async def _stdio(binary: Path) -> int:
    from mcp import ClientSession, StdioServerParameters
    from mcp.client.stdio import stdio_client

    params = StdioServerParameters(command=str(binary), args=[], env=_clean_env())
    async with stdio_client(params) as (read, write):
        async with ClientSession(read, write) as session:
            init = await session.initialize()
            tools = await session.list_tools()
            names = sorted(t.name for t in tools.tools)
            print(f"stdio: protocol={_protocol_of(init)} tools={len(names)}")
            if TOOL not in names:
                raise SystemExit(f"stdio: 工具列表里没有 {TOOL}")
            result = await session.call_tool(TOOL, {})
            print(f"stdio: {TOOL} is_error={_is_error(result)}")
            return len(names)


async def _http(binary: Path) -> int:
    from mcp import ClientSession

    port = _free_port()
    token = "verify"
    env = dict(os.environ)
    env["JMS_HTTP_ADDR"] = f"127.0.0.1:{port}"
    env["JMS_HTTP_TOKEN"] = token
    env.pop("JMS_RPC_ADDR", None)
    env.pop("JMS_RPC_TOKEN", None)
    proc = subprocess.Popen(
        [str(binary), "serve", "http"],
        env=env,
        stdout=subprocess.DEVNULL,
        stderr=subprocess.PIPE,
    )
    base = f"http://127.0.0.1:{port}"
    try:
        _wait_health(base + "/api/v1/health", proc)
        async with _http_streams(base + "/mcp", token) as (read, write):
            async with ClientSession(read, write) as session:
                init = await session.initialize()
                tools = await session.list_tools()
                names = sorted(t.name for t in tools.tools)
                print(f"http: protocol={_protocol_of(init)} tools={len(names)}")
                if TOOL not in names:
                    raise SystemExit(f"http: 工具列表里没有 {TOOL}")
                result = await session.call_tool(TOOL, {})
                print(f"http: {TOOL} is_error={_is_error(result)}")
                return len(names)
    finally:
        proc.terminate()
        try:
            proc.wait(timeout=5)
        except subprocess.TimeoutExpired:
            proc.kill()


def main() -> None:
    parser = argparse.ArgumentParser(description="Octop 同款 MCP SDK 互操作验证")
    parser.add_argument("--binary", default=str(DEFAULT_BINARY), help="二进制路径")
    parser.add_argument("--stdio-only", action="store_true")
    parser.add_argument("--http-only", action="store_true")
    args = parser.parse_args()

    binary = Path(args.binary)
    if not binary.is_file():
        raise SystemExit(f"找不到二进制：{binary}（先跑 ./script/build.sh）")
    if not _require_mcp():
        raise SystemExit(2)

    counts: list[int] = []
    if not args.http_only:
        counts.append(asyncio.run(_stdio(binary)))
    if not args.stdio_only:
        counts.append(asyncio.run(_http(binary)))
    print(f"OK: stdio/http 都与 Python MCP SDK 握手成功（工具数 {counts}）")


if __name__ == "__main__":
    main()
