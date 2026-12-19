# 豆包工作（字节）

豆包工作用**连接器**接 MCP：填服务地址 + 鉴权，属于远程 HTTP 形态；Skill 用标准
Agent Skills 包。

## 1. 起 HTTP 面

```bash
export JMS_HTTP_TOKEN=$(openssl rand -hex 32)
JMS_HTTP_ADDR=127.0.0.1:8732 JMS_HTTP_TOKEN=$JMS_HTTP_TOKEN jumpserver-exec serve http
```

⚠️ 只绑 `127.0.0.1`。跨机器访问要自己加反向代理 + TLS。

## 2. 建连接器

豆包工作 → 连接器 → 自定义/新建：

- 服务地址：`http://<host>:8732/mcp`
- 鉴权：`Bearer <JMS_HTTP_TOKEN>`

保存后在任务里启用。字段名以当前 UI 为准。

## 3. 技能

```bash
./bin/jumpserver-exec integrations build --binary ./bin/jumpserver-exec
```

上传 `integrations/dist/doubao-work/jms-exec-ops.zip`。

## 验证

```bash
curl -H "Authorization: Bearer $JMS_HTTP_TOKEN" http://127.0.0.1:8732/api/v1/health
python3 integrations/verify.py --http-only
```

⚠️ 本机未装豆包工作，**未真机验证**。