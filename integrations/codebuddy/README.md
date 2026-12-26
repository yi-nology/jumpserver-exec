# CodeBuddy（腾讯云代码助手）

## A. 项目级 `.mcp.json`（推荐）

在项目根运行：

```bash
./bin/jumpserver-exec integrations install --client codebuddy --url https://jumpserver.example.com --write
```

落点：`<项目>/.mcp.json` 的 `mcpServers`。CodeBuddy 的加载顺序是 plugin 根
`mcp.json` → `.mcp.json` → 项目 `.mcp.json`；项目级最直观。

## B. 用户级 / 本地级 `~/.codebuddy.json`

CLI 把 `~/.codebuddy.json` 分成两个 scope（源码 `getMcpFilePath` 已核）：

- **USER**：文件**顶层** `mcpServers` —— 对所有项目生效
- **LOCAL**：`projects.<项目绝对路径>.mcpServers` —— 只对当前项目生效

```bash
./bin/jumpserver-exec integrations install --client codebuddy --scope user \
  --url https://jumpserver.example.com --write    # 顶层 mcpServers
./bin/jumpserver-exec integrations install --client codebuddy --scope local \
  --url https://jumpserver.example.com --write    # projects.<cwd>.mcpServers
```

⚠️ `--scope user/local` 都写 `~/.codebuddy.json`；**未真机验证**（形状按 CLI 源码与
`getLocations()` 的 `projects[projectPath]` 实现，但没跑过用户级加载）。

## C. 插件

```bash
./bin/jumpserver-exec integrations build --binary ~/.local/jumpserver-exec-runtime/current/jumpserver-exec
```

⚠️ `--binary` 传稳定指针 `…-runtime/current/jumpserver-exec`，别传时间戳目录或 `./bin/`：
插件把路径钉在缓存里，路径失效后下一次启动就是 `spawn … ENOENT`（见 [`../README.md`](../README.md)）。

产物是**本地市场** `integrations/dist/codebuddy/marketplace/`：

```
marketplace/.codebuddy-plugin/marketplace.json
└── plugins/jms-exec-ops/{.codebuddy-plugin/plugin.json, mcp.json, skills/}
```

```bash
codebuddy plugin marketplace add integrations/dist/codebuddy/marketplace
codebuddy plugin install jms-exec-ops@jms-exec-local
```

清单在 `.codebuddy-plugin/plugin.json`（根 `plugin.json` 不读）；URL 与 Token 由
`userConfig` 询问，`${user_config.*}` 在 `mcp.json` 的 env 里展开；装好后在 `/plugin` 里填
（非敏感项进 `settings.json` 的 `pluginConfigs.<id>.options`，敏感项进 `credentials.json`，0600）。插件内 MCP 会注册成
`plugin:<插件名>:<服务名>`，工具名带 `mcp__plugin_...` 前缀。

✅ 本机已用隔离的 `CODEBUDDY_CONFIG_DIR` + 临时 `HOME` 实测 `marketplace add` 与
`plugin install`（两仓插件都装上）——隔离环境已清理；**未在真实会话调用工具**。

## 传输

项目级 `.mcp.json` 的 HTTP 条目用 **`"type": "streamable-http"`**（不是 `http`；CLI 会把
`streamable-http`/`streamablehttp`/`streamable_http` 归一为 `http`）。
插件 `mcp.json` 目前只注册 stdio；要 HTTP 用项目级配置或 `integrations install --transport http`。

## 验证

```bash
python3 integrations/verify.py --stdio-only
```

## 回滚

删 `.mcp.json` / `~/.codebuddy.json` 里的目标条目（或恢复备份）；插件在管理里禁用。