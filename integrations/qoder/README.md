# Qoder

## 配置

```bash
./bin/jumpserver-exec integrations install --client qoder --url https://jumpserver.example.com --write
```

落点：`~/.qoder/settings.json` 的 `mcpServers.<server>`。国内版客户端用：

```bash
./bin/jumpserver-exec integrations install --client qoder --config ~/.qoder-cn/settings.json \
  --url https://jumpserver.example.com --write
```

写入后在 Qoder 会话里执行 `/mcp reload`（或重启）。

## 条目形状

`mcpServers.<name>`；`type` 不写默认 stdio，显式写更稳。HTTP 用 `type: http` +
`headers`（见 [`settings.snippet.json`](settings.snippet.json) 的注释）。Qoder 还支持
`trust`、`includeTools` / `excludeTools`，以及用户级 / 项目级 / 本地级作用域与工具懒加载。

## 验证

```bash
python3 integrations/verify.py --stdio-only
```

⚠️ 本机未装 Qoder，**未真机验证**；格式来自官方契约与社区目录（多条实测条目一致）。

## 回滚

恢复 `settings.json.bak-*`，或删 `mcpServers.jms-exec`。