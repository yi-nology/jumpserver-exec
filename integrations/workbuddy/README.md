# WorkBuddy（腾讯）

WorkBuddy 用**自定义连接器**接 MCP：填服务地址 + 鉴权，属于远程 HTTP 形态。
连接器提供工具；Skill 只教 agent 怎么用这些工具。

## 1. 起 HTTP 面

```bash
export JMS_HTTP_TOKEN=$(openssl rand -hex 32)
JMS_HTTP_ADDR=127.0.0.1:8732 JMS_HTTP_TOKEN=$JMS_HTTP_TOKEN jumpserver-exec serve http
```

⚠️ 只绑 `127.0.0.1`。跨机器访问要自己加反向代理 + TLS，并清楚这个进程带着部署自己的
堡垒机凭据（见 `docs/CONFIGURATION.md` §3）。

## 2. 建自定义连接器

WorkBuddy → 连接器 → 自定义连接器：

- 服务地址：`http://<host>:8732/mcp`
- 鉴权：`Bearer <JMS_HTTP_TOKEN>`

保存后在任务/工作流里启用。字段名以当前 UI 为准（服务地址、鉴权方式）。

## 3. 技能

```bash
./bin/jumpserver-exec integrations build --binary ./bin/jumpserver-exec
```

上传 `integrations/dist/workbuddy/jms-exec-ops.zip`。它是 Agent Skills 标准包
（`SKILL.md` + `references/`），只含操作手册，不含可执行文件。

## 验证

```bash
curl -H "Authorization: Bearer $JMS_HTTP_TOKEN" http://127.0.0.1:8732/api/v1/health
python3 integrations/verify.py --http-only
```

⚠️ 本机未装 WorkBuddy，**未真机验证**。