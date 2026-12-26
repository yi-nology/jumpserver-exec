#!/usr/bin/env python3
"""把本仓编译出来的二进制发布到运行时目录，并维护一个稳定指针 `current`。

为什么有这个脚本：MCP 运行时是按**路径**启动二进制的，而「原地覆盖」一个
已经在那个路径上的二进制，会让它下一次启动就起不来（被系统杀掉，没有
stderr）。所以每次发布都落在一个**全新的、带时间戳的目录**里 ——
旧的还留着，回滚只要把指针改回去。

稳定指针：发布成功后 `<运行时根>/current` 软链原子地指向新目录。连接文件
（MCP 配置、插件缓存……）指向 `current/<BIN_NAME>` ⇒ 发版后**不用再逐份改**，
重启会话就是新版；只有要钉住某一版（对照 / 灰度）才指向时间戳目录。

用法：
    ./script/build.sh && python3 script/publish-mcp.py
    python3 script/publish-mcp.py <二进制路径>      # 默认取 ./bin/<BIN_NAME>
    python3 script/publish-mcp.py --status          # 谁指着哪个版本、指向的还在不在
    python3 script/publish-mcp.py --point <时间戳>  # current 指到已有目录（回滚 / 首次采用）

发布到哪里：
    <运行时根>/<时间戳>/<BIN_NAME>，运行时根默认 ~/.local/jumpserver-exec-runtime
    （JMS_RUNTIME_ROOT 可改）。旧目录保留最近几份；**还有连接文件指着的、
    current 指着的，永远不删** —— 回滚与别人的启动都靠它们。
"""
import glob
import json
import os
import re
import shutil
import subprocess
import sys
import time

BIN_NAME = "jumpserver-exec"
# MCP 配置里那个 server 的名字：默认跟 README §2.2 的约定走（jms-exec，
# 不是二进制名 jumpserver-exec），否则默认读不到按文档接线的 mcp.json。
# ⚠️ 可用 JMS_MCP_SERVER 覆盖：配置里的名字是**部署的事**（部署可能配成别的名字）。
SERVER_NAME = os.environ.get("JMS_MCP_SERVER", "jms-exec")

# 仓根由脚本自己的位置推出来 ⇒ 整个目录可以随便改名或搬走，不用改路径。
ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))

# 运行时目录：每个仓一个（管理面与执行面是**两个** MCP 服务，两条发布线）。
RUNTIME_ROOT = os.path.expanduser(
    os.environ.get("JMS_RUNTIME_ROOT",
                    os.path.join("~", ".local", "jumpserver-exec-runtime")))

# ⚠️ 凭据不在本仓里：它从**运行环境**读，运行环境没有就从 MCP 运行时自己的
# 配置文件读（同一个地方，服务自己也是从那儿拿的）。环境变量优先 ——
# 显式给的 JUMPSERVER_TOKEN 是运维在说「用这一个」。
#
# ⚠️ JUMPSERVER_URL 在这里**也没有兜底**：它以前默认写死过一个地址，于是这个
# 脚本成了最后往部署配置里写地址的地方 —— 地址换掉之后，那个值就指着空气
# 了。地址要么来自环境，要么来自同一份 MCP 配置；两处都没有时，服务自己会
# 说（"JUMPSERVER_URL is required"），而不是被一个脚本指着别处。
MCP_CONFIG = os.path.expanduser(
    os.environ.get("JMS_MCP_CONFIG", os.path.join("~", ".minimax", "mcp.json")))

# 稳定指针：<运行时根>/current 软链 → <时间戳目录>。连接文件指它，发版后不用改。
CURRENT_NAME = "current"
# 时间戳目录的形状。清理与 --status 只认这个形状（current 是指针，不是版本）。
STAMP_RE = re.compile(r"\d{8}-\d{6}")
# 连接文件还可能在哪（glob；MCP 配置另算）。清理与 --status 按这张表找
# 「谁还指着哪个版本」⇒ 指着的目录不删。
# ⚠️ 表外（不认识的客户端）保护不到：用 JMS_RUNTIME_READERS 追加，os.pathsep 隔开。
READER_GLOBS = [
    "~/.zcode/cli/config.json",
    "~/.zcode/cli/plugins/cache/*/*/*/.mcp.json",
    "~/.qoder/settings.json",
    "~/.qoder-cn/settings.json",
    "~/.codebuddy.json",
    "~/.config/mimocode/mimocode.jsonc",
]


def bastion_env():
    """服务运行时所在的环境。"""
    env = dict(os.environ)
    if not env.get("JUMPSERVER_TOKEN") or not env.get("JUMPSERVER_URL"):
        try:
            with open(MCP_CONFIG, encoding="utf-8") as f:
                cfg = json.load(f)
            servers = cfg.get("mcpServers") or cfg.get("servers") or {}
            srv = servers[SERVER_NAME]
            srv_env = (srv.get("env") or {})
            token = srv_env.get("JUMPSERVER_TOKEN", "")
            if token and not env.get("JUMPSERVER_TOKEN"):
                env["JUMPSERVER_TOKEN"] = token
            url = srv_env.get("JUMPSERVER_URL", "")
            if url and not env.get("JUMPSERVER_URL"):
                env["JUMPSERVER_URL"] = url
        except Exception as e:
            # 不是吞掉：缺了 token，服务就会**没有凭据**地启动，而症状
            # （一个不答话的二进制）离原因十万八千里。
            print(f"could not read the credentials for {SERVER_NAME} from "
                  f"{MCP_CONFIG}: {e}", file=sys.stderr)
            print(f"  (用 JMS_MCP_SERVER 指定配置里那个 server 的名字；"
                  f"或直接给 JUMPSERVER_TOKEN / JUMPSERVER_URL)",
                  file=sys.stderr)
    return env


def launches(path, env):
    """二进制能不能起来并应答 initialize。返回 (ok, 原因)。

    ⚠️ 「没答话」有**两种**原因：**起不来**（被系统杀掉）与**起来了但拒绝
    服务**（缺 JUMPSERVER_URL 之类，它自己会退出并说明原因）⇒ 两件事说成
    同一句「起不来」，会把人引到错的地方 ⇒ 失败时把它自己说的话带出来。
    """
    p = subprocess.Popen([path], stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                         stderr=subprocess.PIPE, env=env, text=True, bufsize=1)
    try:
        p.stdin.write('{"jsonrpc":"2.0","id":1,"method":"initialize","params":'
                      '{"protocolVersion":"2025-06-18","capabilities":{},'
                      '"clientInfo":{"name":"publish","version":"1"}}}\n')
        p.stdin.flush()
        if p.stdout.readline():
            return True, ""
        try:
            p.wait(timeout=3)
        except Exception:
            return False, "不应答 initialize（进程还活着）"
        err = (p.stderr.read() or "").strip().splitlines()
        if not err:
            return False, "它退了，但没有输出"
        text = "\n".join(err)
        if "panic:" in text or "goroutine " in text:
            return False, "它崩了：" + err[0]
        # 它自己说明了为什么不做 ⇒ 二进制起得来，缺的是配置。
        return True, "它按设计拒绝服务（缺配置）：" + err[0]
    except Exception as e:
        return False, f"起不来：{e}"
    finally:
        p.kill()
        for stream in (p.stdin, p.stdout, p.stderr):
            try:
                stream.close()          # 管道不关会留下 ResourceWarning
            except OSError:
                pass


def provenance(path):
    """这个二进制是从哪儿来的：哪个 commit，以及是不是从一个**脏**工作树编的。

    为什么要在意："vcs.modified=true" 意味着二进制是从有未提交改动的工作树
    链出来的。它照样能跑，通常也带着你刚写的代码 —— 但它不是任何一个 commit
    的可追溯产物，而这两件事从外面看一模一样（同样的工具数、同样的行为）。
    ⇒ 读出出处、打印出来，工作树脏的时候**说出来**。
    """
    try:
        out = subprocess.run(["go", "version", "-m", path], capture_output=True,
                             text=True, timeout=60).stdout
    except Exception:
        return None, None
    rev = mod = None
    for line in out.splitlines():
        line = line.strip()
        if not line.startswith("build"):
            continue
        if "vcs.revision=" in line:
            rev = line.split("vcs.revision=")[1].split()[0]
        elif "vcs.modified=" in line:
            mod = line.split("vcs.modified=")[1].split()[0]
    return rev, mod


def point_current(stamp):
    """把 <运行时根>/current 原子地指向 <stamp>。成功返回 None，失败返回原因。

    先写临时软链再 rename：读的一方要么看到旧靶、要么看到新靶，不会撞上
    「current 不存在」的瞬间。靶是**相对**的 ⇒ 运行时根整体搬走软链仍然有效。
    ⚠️ 建不了软链（Windows 无特权、文件系统不支持）不算发布失败 —— 时间戳
    路径照样能用 —— 但要把原因说出来，别让连接文件去指一个不存在的 current。
    """
    root = runtime_root()
    link = os.path.join(root, CURRENT_NAME)
    tmp = os.path.join(root, f".{CURRENT_NAME}.tmp-{os.getpid()}")
    if os.path.lexists(link) and not os.path.islink(link):
        return f"{tilde(link)} 已存在且不是软链，没动它"
    # 上一次崩在 symlink 与 rename 之间会留下临时软链：这个名字只可能是我们的，顺手清掉。
    for stale in glob.glob(os.path.join(root, f".{CURRENT_NAME}.tmp-*")):
        if stale != tmp:
            try:
                os.unlink(stale)
            except OSError:
                pass
    try:
        if os.path.lexists(tmp):
            os.unlink(tmp)
        os.symlink(stamp, tmp)
        os.replace(tmp, link)
    except OSError as e:
        if os.path.lexists(tmp):
            try:
                os.unlink(tmp)
            except OSError:
                pass
        return str(e)
    return None


def status():
    """谁指着哪个版本、指向的二进制还在不在。

    退出码 1 = 有连接文件指着**不存在**的二进制（下一次启动就是 ENOENT），
    或有已知的连接文件读不了（它指着谁不知道 ⇒ 这份清单不完整）。
    """
    cur = current_target()
    print(f"  current → {cur or '(none)'}   {tilde(current_link())}")
    marks = [f"{s} ←current" if s == cur else s for s in stamp_dirs()]
    print("  stamps  : " + ("  ".join(marks) or "(none)"))
    docs, texts, failed = load_readers()
    for path in failed:
        print(f"  ⚠️ 读不了 {tilde(path)}：它指着哪一版不知道（清理遇到这种情况会整轮不删）")
    rows, last, missing = scan_readers((docs, texts, failed)), None, len(failed)
    for path, name, ref, exists in rows:
        if path != last:
            print(f"  {tilde(path)}")
            last = path
        missing += exists is False
        mark = {True: "ok", False: "MISSING", None: "?"}[exists]
        print(f"      {(name or '(text)'):<18} {ref:<16} {mark}")
    if not rows:
        print("  没有已知的连接文件指向这个运行时目录（JMS_RUNTIME_READERS 可追加）。")
    print("\n  指向 current：发版后不用改。指向时间戳目录：钉死的那一版，清理不会删它。")
    return 1 if missing else 0


def point(stamp):
    """--point：把 current 指到一个**已有**的时间戳目录（回滚 / 首次采用）。不发布、不清理。"""
    if not stamp or not STAMP_RE.fullmatch(stamp):
        print("    usage: publish-mcp.py --point <YYYYMMDD-HHMMSS>")
        return 2
    if not os.path.exists(os.path.join(runtime_root(), stamp, BIN_NAME)):
        print(f"    MISSING {tilde(os.path.join(runtime_root(), stamp, BIN_NAME))}")
        return 1
    why = point_current(stamp)
    if why:
        print(f"    FAIL current 没有换靶：{why}")
        return 1
    print(f"    OK   current → {stamp}   {tilde(current_link())}")
    return 0


def main():
    args = sys.argv[1:]
    if "--status" in args:
        return status()
    if "--point" in args:
        at = args.index("--point")
        return point(args[at + 1] if len(args) > at + 1 else "")

    env = bastion_env()
    src = args[0] if args else os.path.join(ROOT, "bin", BIN_NAME)
    if not os.path.exists(src):
        print(f"    MISSING {BIN_NAME}: {src} 不存在 —— 先跑 ./script/build.sh")
        return 1
    print(f"  using build: {src}")

    # 发布到一个**新**路径：原地覆盖正是那个会失去执行权限的动作。
    # ⚠️ 同一秒内发两次会算出同一个目录名 ⇒ 第二份就成了原地覆盖 ⇒ 等一个新名字。
    stamp = time.strftime("%Y%m%d-%H%M%S")
    dest = os.path.join(runtime_root(), stamp)
    while os.path.lexists(dest):
        time.sleep(0.2)
        stamp = time.strftime("%Y%m%d-%H%M%S")
        dest = os.path.join(runtime_root(), stamp)
    os.makedirs(dest)

    dst = os.path.join(dest, BIN_NAME)
    shutil.copy(src, dst)
    os.chmod(dst, 0o755)
    good, why = launches(dst, env)
    rev, mod = provenance(dst)
    tag = ""
    if rev:
        tag = f"  [{rev[:12]}{' +DIRTY' if mod == 'true' else ''}]"
    print(f"    {'OK  ' if good else 'FAIL'} {dst}   (from {src}){tag}")
    if why:
        # ⚠️ 「它按设计拒绝服务」也要说出来：OK 不等于「它应答了 initialize」。
        print(f"         {why}")

    if mod == "true":
        print()
        print("  ⚠️  这个二进制来自**脏**工作树（vcs.modified=true）：")
        print("     ⇒ 它不是任何一个 commit 的可追溯产物，")
        print("       尽管它通常带着你刚写的代码。")
        print("     ⇒ 先提交，再构建发布一次，得到的二进制才写着自己的 commit。")

    # 新目录确认起得来，current 才换靶 ⇒ 跟随者永远指着一个「发布时能起」的版本。
    stable = ""
    if good:
        why_not = point_current(stamp)
        if why_not:
            print(f"\n  ⚠️  current 没有换靶：{why_not}")
            print("     ⇒ 连接文件只能指向上面的时间戳路径。")
        else:
            stable = current_link() + os.sep + BIN_NAME

    print()
    if not good:
        print("  ⚠️ 新二进制没起来：别把连接文件指向它，先看上面的失败原因。")
    elif stable:
        print("  连接文件指向这个（一次就好，发版后不用再改）：")
        print(f"    mcp update name={SERVER_NAME} command={stable}")
        print("  钉住这一版（对照 / 灰度）才指向时间戳路径：")
        print(f"    {dst}")
    else:
        print("  current 没能换靶（上面有原因），连接文件只能指向时间戳路径：")
        print(f"    mcp update name={SERVER_NAME} command={dst}")

    prune_old_runtimes(dest)
    return 0 if good else 1


# ⚠️ 每次发布都留下一份几十 MB 的运行时副本 ⇒ 没有这一步，目录每轮长一份。
#
# ⚠️ 保留四样东西：最近的几份、**任何已知连接文件仍指向的那几份**（不只是
# MCP 配置 —— 插件缓存、别的客户端的配置也算；否则它们指着的目录会被连根
# 清掉，下一次启动就是 ENOENT）、**current 指着的那一份**（跟随者都靠它
# 启动）、以及刚刚发布的这一份 ⇒ 删的都是**没人指向**的旧副本。
KEEP_RUNTIMES = 3


def prune_old_runtimes(keep):
    root = runtime_root()
    if not os.path.isdir(root):
        return
    # 只认时间戳形状的目录：current 是指针不是版本，不参与「最近几份」的计数。
    stamps = stamp_dirs()
    # 连接文件指着的那些留着，哪怕它们更老。
    #
    # ⚠️ MCP 配置**读不到**时，这一轮整个跳过：发布与改配置之间的那段时间里，
    # 配置指的正是**旧**的那份 ⇒ 删了它，MCP 服务就没东西可启动了。
    pointed, err = referenced_stamps()
    if err:
        print(f"    NOT pruning old runtimes: {err}")
        return
    old = set(stamps[:-KEEP_RUNTIMES]) - {os.path.basename(keep)}
    # current 指着的那份留着：所有跟随者都靠它启动。
    stale = old - set(pointed) - {current_target()}
    for d in sorted(stale):
        p = os.path.join(root, d)
        # ⚠️ 删的是**可再生的构建产物**（不是留痕、不是配置、不是源码）⇒ 永久删除。
        shutil.rmtree(p, ignore_errors=True)
    if stale:
        print(f"    pruned {len(stale)} old runtime dir(s), kept the last {KEEP_RUNTIMES}")
    # 因「还有人指着」而留下的要说出来：那是连接文件在钉版本，不是清理漏了。
    for stamp, files in sorted(pointed.items()):
        if stamp in old:
            more = f" (+{len(files) - 1} more)" if len(files) > 1 else ""
            print(f"    kept {stamp}: still pointed at by {tilde(files[0])}{more}")


def runtime_root():
    # normpath：去掉尾斜杠 —— 否则目录名（basename）成了空串，扫描会认下所有服务的条目。
    return os.path.normpath(os.path.expanduser(RUNTIME_ROOT))


def current_link():
    return os.path.join(runtime_root(), CURRENT_NAME)


def current_target():
    """current 现在指向的时间戳目录；没有指针（或它不是软链）时是 None。"""
    try:
        target = os.readlink(current_link())
    except OSError:
        return None
    return os.path.basename(os.path.normpath(target))


def stamp_dirs():
    """运行时根下时间戳形状的目录，按名字排序（名字就是时间）。"""
    root = runtime_root()
    if not os.path.isdir(root):
        return []
    # 软链不算版本：它删不掉（rmtree 不跟软链），计进去只会让「pruned N」虚高。
    return sorted(d for d in os.listdir(root)
                  if STAMP_RE.fullmatch(d) and os.path.isdir(os.path.join(root, d))
                  and not os.path.islink(os.path.join(root, d)))


def tilde(path):
    home = os.path.expanduser("~")
    return "~" + path[len(home):] if path.startswith(home + os.sep) else path


def commands(node, key=""):
    """递归找出所有带字符串 command 的条目：产出 (条目名, command)。"""
    if isinstance(node, dict):
        cmd = node.get("command")
        if isinstance(cmd, list):
            cmd = cmd[0] if cmd and isinstance(cmd[0], str) else None   # argv 数组形态（MiMo 等）
        if isinstance(cmd, str) and cmd:
            yield key, cmd
        for k, v in node.items():
            yield from commands(v, k)
    elif isinstance(node, list):
        for v in node:
            yield from commands(v, key)


def reader_files():
    """要看的连接文件：MCP 配置 + 已知客户端的配置/插件缓存 + JMS_RUNTIME_READERS。"""
    extra = os.environ.get("JMS_RUNTIME_READERS", "").split(os.pathsep)
    seen = []
    for pattern in [MCP_CONFIG] + READER_GLOBS + [p for p in extra if p]:
        for path in sorted(glob.glob(os.path.expanduser(pattern))):
            if os.path.isfile(path) and path not in seen:
                seen.append(path)
    return seen


def resolved_ref(cmd):
    """command **解析后**（经别名软链 / `..` 也算）落在运行时根的哪个版本目录；不在则是 None。"""
    real = os.path.realpath(os.path.expanduser(cmd))
    root = os.path.realpath(runtime_root()) + os.sep
    if not real.startswith(root):
        return None
    name = os.path.basename(os.path.dirname(real))
    return name if STAMP_RE.fullmatch(name) or name == CURRENT_NAME else None


def load_readers():
    """读所有连接文件：({文件: 解析后的 JSON}, {文件: 原文}, [读不了的文件])。"""
    docs, texts, failed = {}, {}, []
    for path in reader_files():
        try:
            with open(path, encoding="utf-8") as f:
                raw = f.read()
        except OSError:
            failed.append(path)      # 读不了的**不猜**：调用方要么整轮不删，要么明说
            continue
        texts[path] = raw
        try:
            docs[path] = json.loads(raw)
        except ValueError:
            pass                     # 不是 JSON（jsonc 等）：按文本扫
    return docs, texts, failed


def scan_readers(readers=None):
    """扫连接文件里指向**本服务**运行时目录的 command。

    返回 [(文件, 条目名, 引用, 二进制在不在)]：引用是时间戳目录名或 "current"。
    「在不在」是 True / False；说不准时是 None —— 文本扫描（jsonc 这类解析不了的）
    给不出完整路径，相对路径的 command 以客户端自己的 cwd 为基准、这里判不了。
    只认「<运行时根目录名>/<引用>/」这个形状，或**解析后**落进运行时根的别名路径
    ⇒ 别的服务的运行时目录、PATH 上的命令都不在列。
    """
    docs, texts, _failed = readers or load_readers()
    shape = re.compile(r"[^\"'\s]*" + re.escape(os.path.basename(runtime_root()))
                       + r"/(\d{8}-\d{6}|current)/[^\"'\s]*")

    def exists(cmd):
        return os.path.exists(os.path.expanduser(cmd)) if cmd[0] in "/~" else None

    rows = []
    for path, doc in docs.items():
        for name, cmd in commands(doc):
            m = shape.search(cmd)
            alias = None if m else resolved_ref(cmd)
            if m:
                rows.append((path, name, m.group(1), exists(cmd)))
            elif alias:
                rows.append((path, f"{name} (via alias)".strip(), alias, exists(cmd)))
    for path, raw in texts.items():
        if path in docs:
            continue
        # 不是 JSON（jsonc 等）：只认得出路径，给不出条目名；转义的斜杠先还原。
        for m in shape.finditer(raw.replace("\\/", "/")):
            cmd = m.group(0)
            rows.append((path, "", m.group(1), exists(cmd)))
    return rows


def referenced_stamps():
    """还有哪些连接文件指着哪个时间戳目录：{时间戳: [文件…]}；出错时第二个值是原因。"""
    docs, texts, failed = load_readers()
    if failed:
        # 判不出来就往安全的一边：不知道它指着谁 ⇒ 这一轮什么都不删。
        return {}, "cannot read " + ", ".join(tilde(p) for p in failed)
    # ⚠️ MCP 配置**读不到 / 不是 JSON** 时，这一轮整个跳过：发布与改配置之间的那段时间里，
    # 配置指的正是**旧**的那份 ⇒ 删了它，MCP 服务就没东西可启动了。
    if MCP_CONFIG not in docs:
        return {}, f"cannot read {MCP_CONFIG}: not JSON (or missing)"
    pointed = {}
    for path, _name, ref, _exists in scan_readers((docs, texts, failed)):
        if STAMP_RE.fullmatch(ref):
            pointed.setdefault(ref, []).append(path)
    return {stamp: sorted(set(files)) for stamp, files in pointed.items()}, None


if __name__ == "__main__":
    sys.exit(main())
