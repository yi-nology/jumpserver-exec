#!/usr/bin/env python3
"""integrations/ 的自测：不依赖 MCP SDK，也不需要堡垒机。

  python3 integrations/test_integrations.py -v

覆盖：配置合并的保留/幂等/备份/拒写非法 JSON；build.py 产物形状；所有片段可解析。
"""
from __future__ import annotations

import hashlib
import json
import os
import subprocess
import sys
import tempfile
import unittest
import zipfile
from pathlib import Path

HERE = Path(__file__).resolve().parent
ROOT = HERE.parent
INSTALL = HERE / "install.py"
BUILD = HERE / "build.py"
MANIFEST = json.loads((HERE / "server.json").read_text(encoding="utf-8"))
TOKEN_ENV = MANIFEST["token_env"]


def run(cmd: list[str], **kwargs) -> subprocess.CompletedProcess[str]:
    env = dict(os.environ)
    env[TOKEN_ENV] = "test-token"
    return subprocess.run(cmd, text=True, capture_output=True, env=env, **kwargs)


class InstallTest(unittest.TestCase):
    def setUp(self) -> None:
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.config = Path(self.tmp.name) / "config.json"
        self.config.write_text(json.dumps({"mcp": {"servers": {"keep": {"x": 1}}},
                                           "other": "untouched"}), encoding="utf-8")

    def _install(self, *extra: str) -> subprocess.CompletedProcess[str]:
        return run([sys.executable, str(INSTALL), "--client", "zcode",
                    "--config", str(self.config), "--url", "https://jms.example.com",
                    "--token-env", TOKEN_ENV, "--binary", sys.executable, *extra])

    def test_dry_run_does_not_write(self) -> None:
        before = self.config.read_bytes()
        proc = self._install()
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertEqual(before, self.config.read_bytes())
        self.assertIn("dry-run", proc.stdout)
        self.assertNotIn("test-token", proc.stdout)

    def test_merge_preserves_and_backs_up(self) -> None:
        proc = self._install("--write")
        self.assertEqual(proc.returncode, 0, proc.stderr)
        doc = json.loads(self.config.read_text(encoding="utf-8"))
        self.assertEqual(doc["mcp"]["servers"]["keep"], {"x": 1})
        self.assertEqual(doc["other"], "untouched")
        entry = doc["mcp"]["servers"][MANIFEST["server_name"]]
        self.assertEqual(entry["command"], str(Path(sys.executable).resolve()))
        self.assertEqual(entry["env"]["JUMPSERVER_URL"], "https://jms.example.com")
        self.assertEqual(entry["env"][MANIFEST["token_key"]], "test-token")
        backups = list(self.config.parent.glob("config.json.bak-*"))
        self.assertEqual(len(backups), 1)
        self.assertEqual(backups[0].stat().st_mode & 0o777, 0o600)
    def test_idempotent(self) -> None:
        self.assertEqual(self._install("--write").returncode, 0)
        backups_before = len(list(self.config.parent.glob("config.json.bak-*")))
        proc = self._install("--write")
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertIn("无变化", proc.stdout)
        self.assertEqual(backups_before, len(list(self.config.parent.glob("config.json.bak-*"))))

    def test_refuses_invalid_json(self) -> None:
        self.config.write_text("{not json", encoding="utf-8")
        before = self.config.read_bytes()
        proc = self._install("--write")
        self.assertNotEqual(proc.returncode, 0)
        self.assertIn("不是合法 JSON", proc.stderr)
        self.assertEqual(before, self.config.read_bytes())


class ShapeTest(unittest.TestCase):
    def test_snippets_parse(self) -> None:
        for path in sorted(HERE.rglob("*.json")):
            if "dist" in path.parts:
                continue
            json.loads(path.read_text(encoding="utf-8"))

    def test_plugin_manifests(self) -> None:
        zcode = json.loads((HERE / "zcode/plugin/.zcode-plugin/plugin.json").read_text())
        claude = json.loads((HERE / "zcode/plugin/.claude-plugin/plugin.json").read_text())
        self.assertEqual(zcode, claude)
        self.assertTrue(zcode["name"].endswith("-ops"))
        self.assertIn("userConfig", zcode)
        self.assertEqual(zcode["userConfig"]["jumpserver_url"]["default"], "")
        self.assertEqual(zcode["userConfig"]["token"]["default"], "")
        cb = json.loads((HERE / "codebuddy/plugin/.codebuddy-plugin/plugin.json").read_text())
        self.assertEqual(cb["name"], zcode["name"])
        self.assertEqual(set(cb["userConfig"]), {"jumpserver_url", "token"})
        for field in cb["userConfig"].values():
            self.assertLessEqual(set(field), {"type", "title", "description", "sensitive"})
        mcp = json.loads((HERE / "codebuddy/plugin/mcp.json").read_text())
        self.assertEqual(list(mcp["mcpServers"]), [MANIFEST["server_name"]])
        mimo = json.loads((HERE / "mimo/plugin/mimo-plugin.json").read_text())
        self.assertEqual(mimo["id"], MANIFEST["mimo"]["plugin_id"])
        self.assertEqual(MANIFEST["mimo"]["mcp_id"], "mcp")
        self.assertEqual([c["id"] for c in mimo["components"]["mcp"]], ["mcp"])

class BuildTest(unittest.TestCase):
    def test_build_outputs(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            proc = run([sys.executable, str(BUILD), "--binary", sys.executable, "--out", tmp])
            self.assertEqual(proc.returncode, 0, proc.stderr)
            out = Path(tmp)
            plugin = out / "zcode" / "marketplace" / "plugins" / f"{MANIFEST['server_name']}-ops"
            text = (plugin / ".mcp.json").read_text(encoding="utf-8")
            self.assertNotIn("__BINARY__", text)
            mcp = json.loads(text)
            self.assertEqual(mcp["mcpServers"][MANIFEST["server_name"]]["command"], str(Path(sys.executable).resolve()))
            market = out / "codebuddy" / "marketplace"
            cb = json.loads((market / "plugins" / f"{MANIFEST['server_name']}-ops" / "mcp.json").read_text())
            self.assertEqual(cb["mcpServers"][MANIFEST["server_name"]]["command"], str(Path(sys.executable).resolve()))
            entry = json.loads((market / ".codebuddy-plugin" / "marketplace.json").read_text())
            self.assertEqual(entry["plugins"][0]["name"], f"{MANIFEST['server_name']}-ops")
            zmarket = out / "zcode" / "marketplace"
            for rel in ("marketplace.json", ".claude-plugin/marketplace.json"):
                zentry = json.loads((zmarket / rel).read_text())
                self.assertEqual(zentry["plugins"][0]["name"], f"{MANIFEST['server_name']}-ops")
            for skill in MANIFEST["skills"]:
                self.assertTrue((plugin / "skills" / skill / "SKILL.md").is_file(), skill)
                self.assertTrue((out / "minimax" / "skills" / skill / "SKILL.md").is_file(), skill)
                for client in ("workbuddy", "doubao-work"):
                    with zipfile.ZipFile(out / client / f"{skill}.zip") as archive:
                        self.assertIn(f"{skill}/SKILL.md", archive.namelist())
            manifest = json.loads((out / "manifest.json").read_text())
            self.assertEqual(manifest["server"], MANIFEST["server_name"])
            self.assertTrue(manifest["artifacts"])
            for artifact in manifest["artifacts"]:
                digest = hashlib.sha256((out / artifact["path"]).read_bytes()).hexdigest()
                self.assertEqual(artifact["sha256"], digest, artifact["path"])



class TransportTest(unittest.TestCase):
    def test_http_entry_and_redaction(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            config = Path(tmp) / "settings.json"
            config.write_text("{}\n", encoding="utf-8")
            env = dict(os.environ)
            env["JMS_HTTP_TOKEN"] = "secret-bearer"
            proc = subprocess.run([sys.executable, str(INSTALL), "--client", "qoder",
                                   "--config", str(config), "--transport", "http",
                                   "--http-token-env", "JMS_HTTP_TOKEN", "--write"],
                                  text=True, capture_output=True, env=env)
            self.assertEqual(proc.returncode, 0, proc.stderr)
            self.assertNotIn("secret-bearer", proc.stdout)
            entry = json.loads(config.read_text())["mcpServers"][MANIFEST["server_name"]]
            self.assertEqual(entry["type"], "http")
            self.assertEqual(entry["headers"]["Authorization"], "Bearer secret-bearer")

    def test_missing_token_fails(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            env = dict(os.environ)
            env.pop(TOKEN_ENV, None)
            proc = subprocess.run([sys.executable, str(INSTALL), "--client", "minimax",
                                   "--config", str(Path(tmp) / "mcp.json"),
                                   "--url", "https://jms.example.com", "--token-env", TOKEN_ENV,
                                   "--binary", sys.executable],
                                  text=True, capture_output=True, env=env)
            self.assertNotEqual(proc.returncode, 0)
            self.assertIn("为空", proc.stderr)


class ReviewFixTest(unittest.TestCase):
    def _run(self, args, env=None, drop=(), cwd=None):
        e = dict(os.environ)
        for key in drop:
            e.pop(key, None)
        e.setdefault(TOKEN_ENV, "test-token")
        e.update(env or {})
        return subprocess.run([sys.executable, *args], text=True, capture_output=True, env=e, cwd=cwd)

    def _install(self, client, config, *extra, env=None, drop=(), cwd=None):
        return self._run([str(INSTALL), "--client", client, "--config", str(config),
                          "--url", "https://jms.example.com", "--token-env", TOKEN_ENV,
                          "--binary", sys.executable, *extra], env=env, drop=drop, cwd=cwd)

    def test_merge_preserves_extra_env(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            config = Path(tmp) / "mcp.json"
            config.write_text(json.dumps({"mcpServers": {MANIFEST["server_name"]: {
                "type": "stdio", "command": "/old", "args": [],
                "env": {"EXTRA": "1", MANIFEST["token_key"]: "old"}, "cwd": "/tmp",
                "enabled": False}}}))
            proc = self._install("minimax", config, "--write")
            self.assertEqual(proc.returncode, 0, proc.stderr)
            entry = json.loads(config.read_text())["mcpServers"][MANIFEST["server_name"]]
            self.assertEqual(entry["env"]["EXTRA"], "1")
            self.assertEqual(entry["cwd"], "/tmp")
            self.assertEqual(entry["command"], str(Path(sys.executable).resolve()))
            self.assertEqual(entry["env"][MANIFEST["token_key"]], "test-token")
            self.assertFalse(entry["builtin"])
            self.assertFalse(entry["enabled"])
            self.assertEqual(config.stat().st_mode & 0o777, 0o600)

    def test_symlink_is_preserved(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            target = Path(tmp) / "real.json"
            target.write_text("{}\n")
            link = Path(tmp) / "link.json"
            link.symlink_to(target)
            proc = self._install("zcode", link, "--write")
            self.assertEqual(proc.returncode, 0, proc.stderr)
            self.assertTrue(link.is_symlink())
            doc = json.loads(target.read_text())
            self.assertIn(MANIFEST["server_name"], doc["mcp"]["servers"])

    def test_null_container_is_refused(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            config = Path(tmp) / "config.json"
            config.write_text(json.dumps({"mcp": {"servers": None}}))
            proc = self._install("zcode", config, "--write")
            self.assertNotEqual(proc.returncode, 0)
            self.assertIn("不是对象", proc.stderr)
            self.assertEqual(json.loads(config.read_text()), {"mcp": {"servers": None}})

    def test_http_rejects_env(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            proc = self._install("qoder", Path(tmp) / "settings.json", "--transport", "http",
                                 "--env", "A=B", env={"JMS_HTTP_TOKEN": "x"})
            self.assertNotEqual(proc.returncode, 0)
            self.assertIn("--env 只用于 stdio", proc.stderr)


    def test_env_can_supply_token(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            config = Path(tmp) / "mcp.json"
            proc = self._install("minimax", config, "--write", "--env", f"{TOKEN_ENV}=from-flag",
                                 drop=(TOKEN_ENV,))
            self.assertEqual(proc.returncode, 0, proc.stderr)
            entry = json.loads(config.read_text())["mcpServers"][MANIFEST["server_name"]]
            self.assertEqual(entry["env"][MANIFEST["token_key"]], "from-flag")
            self.assertNotIn("from-flag", proc.stdout)

    def test_missing_binary_fails(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            proc = self._run([str(INSTALL), "--client", "zcode", "--config", str(Path(tmp) / "c.json"),
                              "--url", "https://jms.example.com", "--token-env", TOKEN_ENV,
                              "--binary", "/nonexistent/jumpserver"])
            self.assertNotEqual(proc.returncode, 0)
            self.assertIn("找不到二进制", proc.stderr)

    def test_codebuddy_user_scope_shape(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            home = Path(tmp) / "home"
            project = Path(tmp) / "project"
            home.mkdir()
            project.mkdir()
            proc = self._run([str(INSTALL), "--client", "codebuddy", "--scope", "user",
                              "--url", "https://jms.example.com", "--token-env", TOKEN_ENV,
                              "--binary", sys.executable, "--write"],
                             env={"HOME": str(home)}, drop=("CODEBUDDY_CONFIG_DIR",), cwd=project)
            self.assertEqual(proc.returncode, 0, proc.stderr)
            doc = json.loads((home / ".codebuddy.json").read_text())
            entry = doc["mcpServers"][MANIFEST["server_name"]]
            self.assertEqual(entry["command"], str(Path(sys.executable).resolve()))

    def test_codebuddy_local_scope_shape(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            home = Path(tmp) / "home"
            project = Path(tmp) / "project"
            home.mkdir()
            project.mkdir()
            proc = self._run([str(INSTALL), "--client", "codebuddy", "--scope", "local",
                              "--url", "https://jms.example.com", "--token-env", TOKEN_ENV,
                              "--binary", sys.executable, "--write"],
                             env={"HOME": str(home)}, drop=("CODEBUDDY_CONFIG_DIR",), cwd=project)
            self.assertEqual(proc.returncode, 0, proc.stderr)
            doc = json.loads((home / ".codebuddy.json").read_text())
            entry = doc["projects"][str(project.resolve())]["mcpServers"][MANIFEST["server_name"]]
            self.assertEqual(entry["command"], str(Path(sys.executable).resolve()))

    def test_codebuddy_http_type(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            config = Path(tmp) / ".mcp.json"
            proc = self._install("codebuddy", config, "--transport", "http", "--write",
                                 "--http-token-env", "JMS_HTTP_TOKEN",
                                 env={"JMS_HTTP_TOKEN": "hb"})
            self.assertEqual(proc.returncode, 0, proc.stderr)
            entry = json.loads(config.read_text())["mcpServers"][MANIFEST["server_name"]]
            self.assertEqual(entry["type"], "streamable-http")
            self.assertEqual(entry["headers"]["Authorization"], "Bearer hb")

    def test_build_guard_refuses_foreign_dir(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            out = Path(tmp) / "out"
            out.mkdir()
            (out / "keep.txt").write_text("keep")
            (out / "manifest.json").write_text(json.dumps({"server": "other"}))
            proc = self._run([str(BUILD), "--binary", sys.executable, "--out", str(out)])
            self.assertNotEqual(proc.returncode, 0)
            self.assertTrue((out / "keep.txt").exists())


    def test_config_with_multiple_clients_rejected(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            proc = self._run([str(INSTALL), "--client", "zcode", "--client", "minimax",
                              "--config", str(Path(tmp) / "c.json"),
                              "--url", "https://jms.example.com", "--token-env", TOKEN_ENV,
                              "--binary", sys.executable])
            self.assertNotEqual(proc.returncode, 0)
            self.assertIn("只能配一个", proc.stderr)


    def test_codebuddy_config_dir_wins(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            home = Path(tmp) / "home"
            conf = Path(tmp) / "cbconf"
            project = Path(tmp) / "project"
            for path in (home, conf, project):
                path.mkdir()
            proc = self._run([str(INSTALL), "--client", "codebuddy", "--scope", "user",
                              "--url", "https://jms.example.com", "--token-env", TOKEN_ENV,
                              "--binary", sys.executable, "--write"],
                             env={"HOME": str(home), "CODEBUDDY_CONFIG_DIR": str(conf)},
                             drop=("CODEBUDDY_CONFIG_DIR",), cwd=project)
            self.assertEqual(proc.returncode, 0, proc.stderr)
            self.assertTrue((conf / ".codebuddy.json").is_file())
            self.assertFalse((home / ".codebuddy.json").exists())

    def test_transport_alias_merge(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            config = Path(tmp) / ".mcp.json"
            config.write_text(json.dumps({"mcpServers": {MANIFEST["server_name"]: {
                "type": "http", "url": "http://old/mcp",
                "headers": {"X-Extra": "1", "Authorization": "Bearer old"}}}}))
            proc = self._install("codebuddy", config, "--transport", "http", "--write",
                                 "--http-token-env", "JMS_HTTP_TOKEN",
                                 env={"JMS_HTTP_TOKEN": "new-token"})
            self.assertEqual(proc.returncode, 0, proc.stderr)
            entry = json.loads(config.read_text())["mcpServers"][MANIFEST["server_name"]]
            self.assertEqual(entry["type"], "streamable-http")
            self.assertEqual(entry["headers"]["X-Extra"], "1")
            self.assertEqual(entry["headers"]["Authorization"], "Bearer new-token")

    def test_env_extra_secrets_are_redacted(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            proc = self._install("zcode", Path(tmp) / "config.json",
                                 "--env", "API_KEY=sk-live-123")
            self.assertEqual(proc.returncode, 0, proc.stderr)
            self.assertNotIn("sk-live-123", proc.stdout)

    def test_mimo_install_uses_mcp_key_and_split_runtime(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            base = Path(tmp)
            fake_bin = base / MANIFEST["binary_name"]
            fake_bin.write_text("#!/bin/sh\necho 0.0.0-test\n", encoding="utf-8")
            fake_bin.chmod(0o755)
            config = base / "mimocode.jsonc"
            config.write_text("{}", encoding="utf-8")
            ext = base / "extensions.json"
            ext.write_text(json.dumps({"schema": 1, "generation": 1, "extensions": []}), encoding="utf-8")
            proc = run([
                sys.executable, str(INSTALL), "--client", "mimo",
                "--url", "https://jms.example.com", "--binary", str(fake_bin),
                "--config", str(config),
                "--mimo-skills-root", str(base / "skills"),
                "--mimo-extensions", str(ext),
                "--mimo-runtime-root", str(base / "runtime"),
                "--write",
            ])
            self.assertEqual(proc.returncode, 0, proc.stderr)
            plugin = MANIFEST["mimo"]["plugin_id"]
            expected_key = f"{plugin}:mcp"
            doc = json.loads(config.read_text(encoding="utf-8"))
            self.assertIn(expected_key, doc["mcp"])
            self.assertNotIn(f"{plugin}:exec", doc["mcp"])
            self.assertNotIn(f"{plugin}:mgmt", doc["mcp"])
            reg = json.loads(ext.read_text(encoding="utf-8"))
            entry = next(e for e in reg["extensions"] if e["id"] == plugin)
            self.assertEqual(entry["placements"]["mcpKeys"], [expected_key])
            installed = base / "runtime" / MANIFEST["binary_name"] / "0.0.0-test" / MANIFEST["binary_name"]
            self.assertTrue(installed.is_file())


if __name__ == "__main__":
    unittest.main()
