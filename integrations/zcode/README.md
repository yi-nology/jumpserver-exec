# ZCode

两种接法选一种（同时用 config 与插件会重复注册同名服务）。

## A. 直接写 config.json（最快）

```bash
./bin/jumpserver-exec integrations install --client zcode --url https://jumpserver.example.com --write
```

落点：`~/.zcode/cli/config.json` 的 `mcp.servers.<server>`。也可手动把
[`mcp.snippet.json`](mcp.snippet.json) 并进去。重启 zcode 或开新会话生效。

## B. 插件（带技能 + MCP 注册）

```bash
./bin/jumpserver-exec integrations build --binary ~/.local/jumpserver-exec-runtime/current/jumpserver-exec
zcode plugins validate integrations/dist/zcode/marketplace
zcode plugins marketplace add integrations/dist/zcode/marketplace
zcode plugins install jms-exec-ops@jms-exec-local
zcode plugins list          # 确认名字后 enable
```

插件用 `userConfig` 询问堡垒机 URL 与 Exec Token（sensitive），`.mcp.json` 里
`command` 在 build 时钉成绝对路径 —— 所以 `--binary` 传**稳定指针**
`~/.local/jumpserver-exec-runtime/current/jumpserver-exec`（`jumpserver-exec runtime publish` 维护，发版后不用重装）。
别传时间戳目录：它会被清理，插件缓存就指着空气了（`spawn … ENOENT`、工具凭空消失）。
换机器要重新 build。

## 远程 HTTP

```bash
JMS_HTTP_ADDR=127.0.0.1:8732 JMS_HTTP_TOKEN=... jumpserver-exec serve http
./bin/jumpserver-exec integrations install --client zcode --transport http \
  --http-url http://127.0.0.1:8732/mcp --write
```

⚠️ config.json 的 http 条目未真机；插件 `.mcp.json` 的 http 形状来自官方样例。

插件里也有一条默认 disabled 的 `jms-exec-http`，填 `http_url`/`http_token` 后启用。

## 验证

```bash
python3 integrations/verify.py --stdio-only
python3 integrations/verify.py --zcode-plugin integrations/dist/zcode/marketplace
```

本机实测过完整链路：`marketplace add` → `install` → 技能出现在列表 → `uninstall`
（之后已清理市场与缓存，未改变现有配置）。

## 回滚

- config：恢复 `~/.zcode/cli/config.json.bak-*`，或删 `mcp.servers.jms-exec`
- 插件：`zcode plugins uninstall jms-exec-ops`

⚠️ `integrations install` 会把 config.json 整体规范化写出（其它键保留），写入前先看备份。