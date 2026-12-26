#!/usr/bin/env python3
"""publish-mcp.py 的回归测试：清理不删「还有人指着」的目录、current 的换靶。

    python3 script/test_publish_mcp.py

为什么盯这两件事：清理会**删目录**。它曾经只保护 ~/.minimax/mcp.json 指着的那一份，
于是插件缓存里钉着旧目录的连接被连根清掉，下一次启动就是 ENOENT。
不启动任何二进制（launches 不在覆盖范围内）。
"""
import contextlib
import importlib.util
import io
import json
import os
import shutil
import sys
import tempfile
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
BIN_NAME = "jumpserver-exec"


def load(root, config):
    """按给定的运行时根与 MCP 配置载入脚本（它在 import 时读这两个环境变量）。"""
    old = {k: os.environ.get(k) for k in ("JMS_RUNTIME_ROOT", "JMS_MCP_CONFIG")}
    os.environ["JMS_RUNTIME_ROOT"], os.environ["JMS_MCP_CONFIG"] = root, config
    try:
        spec = importlib.util.spec_from_file_location(
            "publish_mcp", os.path.join(HERE, "publish-mcp.py"))
        mod = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(mod)
    finally:
        for k, v in old.items():
            if v is None:
                os.environ.pop(k, None)
            else:
                os.environ[k] = v
    return mod


class Sandbox:
    """临时运行时根 + 临时 MCP 配置。不看真机上的任何连接文件。"""

    def __init__(self, test):
        self.dir = tempfile.mkdtemp(prefix="publish-test-")
        self.root = os.path.join(self.dir, "jumpserver-exec-runtime")
        os.makedirs(self.root)
        self.config = os.path.join(self.dir, "mcp.json")
        self.write_config({})
        self.mod = load(self.root, self.config)
        self.mod.READER_GLOBS = []
        os.environ.pop("JMS_RUNTIME_READERS", None)
        test.addCleanup(shutil.rmtree, self.dir, True)

    def write_config(self, servers):
        with open(self.config, "w", encoding="utf-8") as f:
            json.dump({"mcpServers": servers}, f)

    def stamp(self, name):
        d = os.path.join(self.root, name)
        os.makedirs(d, exist_ok=True)
        with open(os.path.join(d, BIN_NAME), "w", encoding="utf-8") as f:
            f.write("#!/bin/sh\n")
        return d

    def extra_reader(self, name, text):
        path = os.path.join(self.dir, name)
        with open(path, "w", encoding="utf-8") as f:
            f.write(text)
        os.environ["JMS_RUNTIME_READERS"] = path

    def run(self, fn, *args):
        buf = io.StringIO()
        with contextlib.redirect_stdout(buf):
            rc = fn(*args)
        return rc, buf.getvalue()


class PruneTests(unittest.TestCase):
    def setUp(self):
        self.sb = Sandbox(self)
        self.stamps = ["20260101-00000%d" % i for i in range(1, 6)]
        for s in self.stamps:
            self.sb.stamp(s)

    def left(self):
        return self.sb.mod.stamp_dirs()

    def test_keeps_last_three_and_the_one_just_published(self):
        self.sb.mod.prune_old_runtimes(self.stamps[-1])
        self.assertEqual(self.left(), self.stamps[-3:])

    def test_keeps_a_stamp_a_connection_file_still_points_at(self):
        self.sb.write_config({"jms-exec": {
            "command": os.path.join(self.sb.root, self.stamps[0], BIN_NAME)}})
        out = self.sb.run(self.sb.mod.prune_old_runtimes, self.stamps[-1])[1]
        self.assertEqual(self.left(), [self.stamps[0]] + self.stamps[-3:])
        self.assertIn("kept " + self.stamps[0], out)

    def test_keeps_a_stamp_pointed_at_by_an_extra_reader(self):
        cmd = os.path.join(self.sb.root, self.stamps[1], BIN_NAME)
        self.sb.extra_reader("plugin.mcp.json", json.dumps({"mcpServers": {"x": {"command": cmd}}}))
        self.sb.mod.prune_old_runtimes(self.stamps[-1])
        self.assertIn(self.stamps[1], self.left())

    def test_keeps_a_stamp_reached_through_an_alias(self):
        # command 写的是个别名软链（字面上不在运行时根下），解析后落在旧目录里 ⇒ 同样有人用。
        alias = os.path.join(self.sb.dir, "jms-alias")
        os.symlink(os.path.join(self.sb.root, self.stamps[0], BIN_NAME), alias)
        self.sb.write_config({"jms-exec": {"command": alias}})
        self.sb.mod.prune_old_runtimes(self.stamps[-1])
        self.assertIn(self.stamps[0], self.left())

    def test_ignores_other_services_and_the_path(self):
        # 别的服务的运行时目录、PATH 上的命令：不是本服务的版本，不参与保护。
        self.sb.write_config({
            "jumpserver": {"command": "/x/jumpserver-mgmt-runtime/%s/jumpserver-mgmt" % self.stamps[0]},
            "on-path": {"command": "/usr/local/bin/" + BIN_NAME}})
        self.sb.mod.prune_old_runtimes(self.stamps[-1])
        self.assertEqual(self.left(), self.stamps[-3:])

    def test_current_is_not_a_version_and_its_target_is_kept(self):
        self.sb.stamp("20251231-235959")
        self.assertIsNone(self.sb.mod.point_current("20251231-235959"))
        self.sb.mod.prune_old_runtimes(self.stamps[-1])
        # 六个时间戳目录：最近的 3 个 + current 指着的最老那个；current 自己不占名额。
        self.assertEqual(self.left(), ["20251231-235959"] + self.stamps[-3:])

    def test_skips_the_whole_round_when_the_config_is_unreadable(self):
        os.unlink(self.sb.config)
        out = self.sb.run(self.sb.mod.prune_old_runtimes, self.stamps[-1])[1]
        self.assertEqual(self.left(), self.stamps)
        self.assertIn("NOT pruning", out)

    def test_skips_the_whole_round_when_the_config_is_not_json(self):
        with open(self.sb.config, "w", encoding="utf-8") as f:
            f.write("{ not json")
        self.sb.run(self.sb.mod.prune_old_runtimes, self.stamps[-1])
        self.assertEqual(self.left(), self.stamps)

    def test_skips_the_whole_round_when_a_reader_is_unreadable(self):
        # 读不了的连接文件不知道指着谁 ⇒ 往安全的一边：这一轮什么都不删。
        if os.geteuid() == 0:
            self.skipTest("root 读得了任何文件，这条测不出来")
        cmd = os.path.join(self.sb.root, self.stamps[0], BIN_NAME)
        self.sb.extra_reader("locked.mcp.json", json.dumps({"mcpServers": {"x": {"command": cmd}}}))
        locked = os.environ["JMS_RUNTIME_READERS"]
        os.chmod(locked, 0)
        self.addCleanup(os.chmod, locked, 0o600)
        out = self.sb.run(self.sb.mod.prune_old_runtimes, self.stamps[-1])[1]
        self.assertEqual(self.left(), self.stamps)
        self.assertIn("NOT pruning", out)
        rc, out = self.sb.run(self.sb.mod.status)
        self.assertEqual(rc, 1)
        self.assertIn("读不了", out)


class CurrentTests(unittest.TestCase):
    def setUp(self):
        self.sb = Sandbox(self)

    def test_repoint_is_relative_and_leaves_no_temp_file(self):
        for s in ("20260101-000001", "20260101-000002"):
            self.sb.stamp(s)
        self.assertIsNone(self.sb.mod.point_current("20260101-000001"))
        self.assertEqual(os.readlink(self.sb.mod.current_link()), "20260101-000001")  # 相对靶
        self.assertIsNone(self.sb.mod.point_current("20260101-000002"))
        self.assertEqual(self.sb.mod.current_target(), "20260101-000002")
        self.assertEqual(sorted(os.listdir(self.sb.root)),
                         ["20260101-000001", "20260101-000002", "current"])

    def test_never_clobbers_a_real_directory_named_current(self):
        real = os.path.join(self.sb.root, "current")
        os.mkdir(real)
        self.assertTrue(self.sb.mod.point_current("20260101-000001"))
        self.assertTrue(os.path.isdir(real) and not os.path.islink(real))

    def test_point_rejects_bad_input_without_creating_the_link(self):
        self.sb.stamp("20260101-000001")
        self.assertEqual(self.sb.run(self.sb.mod.point, "not-a-stamp")[0], 2)
        self.assertEqual(self.sb.run(self.sb.mod.point, "")[0], 2)
        self.assertEqual(self.sb.run(self.sb.mod.point, "20260101-000000")[0], 1)  # 目录不存在
        self.assertFalse(os.path.lexists(self.sb.mod.current_link()))
        self.assertEqual(self.sb.run(self.sb.mod.point, "20260101-000001")[0], 0)

    def test_status_names_the_connection_file_whose_binary_is_gone(self):
        self.sb.stamp("20260101-000001")
        self.sb.mod.point_current("20260101-000001")
        live = os.path.join(self.sb.mod.current_link(), BIN_NAME)
        dead = os.path.join(self.sb.root, "20260101-000000", BIN_NAME)
        self.sb.write_config({"jms-exec": {"command": live}, "jms-exec-old": {"command": dead}})
        rc, out = self.sb.run(self.sb.mod.status)
        self.assertEqual(rc, 1)
        self.assertIn("jms-exec-old", out)
        self.assertIn("MISSING", out)
        self.sb.write_config({"jms-exec": {"command": live}})
        rc, out = self.sb.run(self.sb.mod.status)
        self.assertEqual((rc, "MISSING" in out), (0, False))

    def test_text_only_reader_is_scanned_for_paths(self):
        self.sb.stamp("20260101-000001")
        cmd = os.path.join(self.sb.root, "20260101-000001", BIN_NAME)
        self.sb.extra_reader("mimocode.jsonc", '{\n  // comment\n  "args": ["%s"]\n}\n' % cmd)
        self.assertEqual([(r[1], r[2], r[3]) for r in self.sb.mod.scan_readers()],
                         [("", "20260101-000001", True)])


class HardeningTests(unittest.TestCase):
    """独立审阅（2026-12-25）逐条打出来的边角：每条对应一个曾经真能踩到的调用序列。"""

    def setUp(self):
        self.sb = Sandbox(self)

    def root(self, stamp):
        return os.path.join(self.sb.root, stamp, BIN_NAME)

    def left(self):
        return self.sb.mod.stamp_dirs()

    def five(self):
        stamps = ["20260101-00000%d" % i for i in range(1, 6)]
        for s in stamps:
            self.sb.stamp(s)
        return stamps

    def test_failed_repoint_leaves_the_old_pointer_in_place(self):
        # 换靶必须「先建新链再 rename」：中途失败时旧靶还在，current 不出现空窗。
        for s in ("20260101-000001", "20260101-000002"):
            self.sb.stamp(s)
        self.sb.mod.point_current("20260101-000001")

        def refusing_symlink(*_a, **_k):
            raise OSError("simulated: symlink failed")

        os_module = self.sb.mod.os                 # 模块里的 os 就是全局 os：用完必须还原
        self.addCleanup(setattr, os_module, "symlink", os.symlink)
        os_module.symlink = refusing_symlink
        self.assertTrue(self.sb.mod.point_current("20260101-000002"))
        self.assertEqual(self.sb.mod.current_target(), "20260101-000001")
        self.assertEqual(sorted(os.listdir(self.sb.root)),
                         ["20260101-000001", "20260101-000002", "current"])

    def test_stale_temp_link_is_cleaned_up(self):
        # 上次崩在 symlink 与 rename 之间留下的临时软链，下次换靶顺手清掉。
        self.sb.stamp("20260101-000001")
        os.symlink("20260101-000001", os.path.join(self.sb.root, ".current.tmp-999999"))
        self.assertIsNone(self.sb.mod.point_current("20260101-000001"))
        self.assertEqual(sorted(os.listdir(self.sb.root)), ["20260101-000001", "current"])

    def test_symlink_shaped_stamp_is_not_a_version(self):
        stamps = self.five()
        elsewhere = os.path.join(self.sb.dir, "elsewhere")
        os.makedirs(elsewhere)
        os.symlink(elsewhere, os.path.join(self.sb.root, "20260101-000000"))
        out = self.sb.run(self.sb.mod.prune_old_runtimes, self.root(stamps[-1]))[1]
        self.assertTrue(os.path.isdir(elsewhere))              # 软链的目标没被碰
        self.assertIn("pruned 2 old runtime dir(s)", out)      # 000001、000002；软链没被数成第三个
        self.assertEqual(self.left(), stamps[-3:])

    def test_prune_only_touches_stamp_shaped_directories(self):
        # 运行时根下不是时间戳形状的目录（哪怕排序在最前）不是版本，清理永不碰它。
        stamps = self.five()
        keep = os.path.join(self.sb.root, "000-notes")
        os.makedirs(keep)
        with open(os.path.join(keep, "keep.txt"), "w", encoding="utf-8") as f:
            f.write("x")
        self.sb.mod.prune_old_runtimes(self.root(stamps[-1]))
        self.assertTrue(os.path.exists(os.path.join(keep, "keep.txt")))
        self.assertEqual(self.left(), stamps[-3:])

    def test_trailing_slash_in_runtime_root_does_not_match_other_services(self):
        stamps = self.five()
        self.sb.mod.RUNTIME_ROOT = self.sb.root + "/"
        self.sb.write_config({
            "other": {"command": "/x/jumpserver-mgmt-runtime/%s/jumpserver-mgmt" % stamps[0]},
            "mine": {"command": self.root(stamps[0])}})
        self.assertEqual(sorted(r[2] for r in self.sb.mod.scan_readers()), [stamps[0]])

    def test_relative_command_is_unknown_not_missing(self):
        # 相对路径以客户端自己的 cwd 为基准，这里判不了 ⇒ "?"，不报假 MISSING。
        rel = "../../%s/20260101-000001/%s" % (os.path.basename(self.sb.root), BIN_NAME)
        self.sb.write_config({"rel": {"command": rel}})
        rc, out = self.sb.run(self.sb.mod.status)
        self.assertEqual((rc, "MISSING" in out), (0, False))
        self.assertIn("?", out)

    def test_argv_array_command_is_recognized(self):
        # MiMo 等客户端把 command 写成 argv 数组：可执行文件在第 0 个。
        stamps = self.five()
        self.sb.write_config({"mimo": {"command": [self.root(stamps[0]), "--flag"]}})
        self.assertEqual([(r[1], r[2], r[3]) for r in self.sb.mod.scan_readers()],
                         [("mimo", stamps[0], True)])
        self.sb.mod.prune_old_runtimes(self.root(stamps[-1]))
        self.assertEqual(self.left(), [stamps[0]] + stamps[-3:])

    def test_alias_entry_is_listed_by_status(self):
        # 经别名软链指进来的条目受保护，--status 也要看得见（标 via alias）。
        self.sb.stamp("20260101-000001")
        alias = os.path.join(self.sb.dir, "jms-alias")
        os.symlink(self.root("20260101-000001"), alias)
        self.sb.write_config({"jms-exec": {"command": alias}})
        rc, out = self.sb.run(self.sb.mod.status)
        self.assertEqual(rc, 0)
        self.assertIn("jms-exec (via alias) 20260101-000001", out)

    def test_escaped_slashes_in_text_reader_still_protect(self):
        # 手写 jsonc 里把斜杠转义成 \/：还原后要能认出路径。
        stamps = self.five()
        cmd = self.root(stamps[1]).replace("/", "\\/")
        self.sb.extra_reader("hand.jsonc", '{\n  // 注释\n  "command": "%s"\n}\n' % cmd)
        self.sb.mod.prune_old_runtimes(self.root(stamps[-1]))
        self.assertEqual(self.left(), [stamps[1]] + stamps[-3:])

    def test_failed_launch_never_tells_you_to_point_a_connection_at_it(self):
        # 新二进制起不来（没说话就退）⇒ 不能还在教人把连接文件指向它，current 也不换靶。
        fake = os.path.join(self.sb.dir, BIN_NAME)
        with open(fake, "w", encoding="utf-8") as f:
            f.write("#!/bin/sh\nexit 7\n")
        os.chmod(fake, 0o755)
        argv, sys.argv = sys.argv, ["publish-mcp.py", fake]
        self.addCleanup(setattr, sys, "argv", argv)
        rc, out = self.sb.run(self.sb.mod.main)
        self.assertEqual(rc, 1)
        self.assertNotIn("mcp update", out)
        self.assertIn("别把连接文件指向它", out)
        self.assertFalse(os.path.lexists(self.sb.mod.current_link()))

    def test_never_overwrites_an_existing_stamp_directory(self):
        # 时间戳只到秒：同一秒内发两次会算出同一个目录名 ⇒ 第二份要等一个新名字，
        # 而不是盖掉第一份（原地覆盖正是发布要避开的那件事）。
        import types
        real_time = self.sb.mod.time
        names = iter(["20260101-000001", "20260101-000001", "20260101-000002"])
        self.sb.mod.time = types.SimpleNamespace(strftime=lambda _fmt: next(names), sleep=lambda _s: None)
        self.addCleanup(setattr, self.sb.mod, "time", real_time)
        self.sb.stamp("20260101-000001")                       # 这一秒已经发过一次
        with open(os.path.join(self.sb.root, "20260101-000001", BIN_NAME), "w", encoding="utf-8") as f:
            f.write("first\n")
        fake = os.path.join(self.sb.dir, BIN_NAME)
        with open(fake, "w", encoding="utf-8") as f:
            f.write("#!/bin/sh\nexit 7\n")
        os.chmod(fake, 0o755)
        argv, sys.argv = sys.argv, ["publish-mcp.py", fake]
        self.addCleanup(setattr, sys, "argv", argv)
        self.sb.run(self.sb.mod.main)
        with open(os.path.join(self.sb.root, "20260101-000001", BIN_NAME), encoding="utf-8") as f:
            self.assertEqual(f.read(), "first\n")              # 第一份原封不动
        self.assertTrue(os.path.exists(os.path.join(self.sb.root, "20260101-000002", BIN_NAME)))


class DispatchTests(unittest.TestCase):
    def test_main_routes_status_and_point(self):
        sb = Sandbox(self)
        argv, sys.argv = sys.argv, ["publish-mcp.py", "--status"]
        self.addCleanup(setattr, sys, "argv", argv)
        self.assertEqual(sb.run(sb.mod.main)[0], 0)          # 没有连接文件指着不存在的东西
        sys.argv = ["publish-mcp.py", "--point", "not-a-stamp"]
        self.assertEqual(sb.run(sb.mod.main)[0], 2)


if __name__ == "__main__":
    unittest.main(verbosity=2)
