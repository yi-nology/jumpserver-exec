# MiniMax

## MCP 注册

```bash
./bin/jumpserver-exec integrations install --client minimax --url https://jumpserver.example.com --write
```

落点：`~/.minimax/mcp.json` 的 `mcpServers`，沿用面板已有条目的形状
（`type` / `enabled` / `configured` / `description` / `command` / `args` / `env`）。
重启 MiniMax Agent 生效。

## 技能

```bash
./bin/jumpserver-exec integrations build --binary ./bin/jumpserver-exec
mkdir -p ~/.minimax/skills
cp -R integrations/dist/minimax/skills/jms-exec-ops ~/.minimax/skills/
```

技能是 Agent Skills 标准包（`SKILL.md` + `references/`），重启后出现在技能列表。

⚠️ `~/.minimax/skills/` 是全局共享目录；只想给某个 agent 装时改放
`~/.minimax/agents/<agent>/skills/`。**两处不要各留一份不同版本**，升级时一起换
（或只保留一处）。`references/` 要一起拷，否则 K8s/巡检/连通性配方全是死链。

## 传输

面板以 stdio 为主（现有条目都是 `type: stdio`）。远程 HTTP 形态见
[`../common/http.json`](../common/http.json)；MiniMax 是否接受 `type: http` 未真机确认。

## 验证

```bash
python3 integrations/verify.py --stdio-only
```

## 回滚

- 恢复 `~/.minimax/mcp.json.bak-*`，或删 `mcpServers.jms-exec`
- `rm -rf ~/.minimax/skills/jms-exec-ops`