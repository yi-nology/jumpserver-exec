# 接入 Octop（腾讯开源的自托管 AI 助手）

> Octop 是腾讯开源的**自托管多用户 AI 助手**（[TencentCloud/Octop](https://github.com/TencentCloud/Octop)），
> 跑在自己的机器或服务器上，对话与凭据留在 `~/.octop/`。
> 本文只讲**执行面**（`jumpserver-exec`）；管理面见
> [jumpserver-mgmt 的对应文档](https://github.com/yi-nology/jumpserver-mgmt/blob/main/docs/OCTOP.md)。

## 0. 先认准接入点：连接器，不是插件市场

Octop 有三个容易混淆的扩展入口：

| 入口 | 实际是什么 | 对本服务 |
|---|---|---|
| **连接器 → 自定义 MCP** | Octop 原生 MCP 客户端，支持 `stdio` 与 `streamable_http` | ✅ **就是这里** |
| 插件市场（/plugins） | Python 进程内插件（`plugin.yaml` + `setup(ctx)`），`kind` 只有 tool/skill/hook/channel | ❌ 不是 MCP 宿主；本仓只提供一个 `kind: skill` 的操作手册插件 |
| 专家市场（/experts） | 人格包（`manifest.json` + `SOUL.md`/`IDENTITY.md` + `skills/`） | ⚠️ 只做人格与技能；**连接器不随专家包走** |

所以「适配 Octop」= **把本服务注册成一个自定义 MCP 连接器**。
插件与专家只是让 agent 更会用这些工具，不提供工具本身。

## 1. 前置

- Octop 能在这台机器上跑 `octop run`（stdio 连接器由 Octop 拉起本机程序）。
- `jumpserver-exec` 已安装/构建好，`--doctor` 自检通过：

  ```bash
  jumpserver-exec --doctor
  ```

- 堡垒机凭据可用：`JUMPSERVER_URL` + `JUMPSERVER_TOKEN`（或
  `JUMPSERVER_USERNAME` / `JUMPSERVER_PASSWORD` / `JUMPSERVER_OTP`）。
  ⚠️ 执行面建议用**单独建的窄权限账户**的 PrivateToken（`JUMPSERVER_EXEC_TOKEN`
  优先于 `JUMPSERVER_TOKEN`），不要与管理员 token 共用 —— 详见
  `docs/CONFIGURATION.md` §3.2.1。

## 2. 方式 A：stdio（单机、最省事）

Octop 在每次工具调用时拉起 `jumpserver-exec`，通过 stdin/stdout 说 MCP。
把下面这段粘到 **Octop → 连接器 → 自定义连接器 → JSON**（把占位符换掉）：

```json
{
  "jms-exec": {
    "display_name": "JumpServer 执行面",
    "transport": "stdio",
    "command": "/absolute/path/to/jumpserver-exec",
    "args": [],
    "env": {
      "JUMPSERVER_URL": "https://jumpserver.example.com",
      "JUMPSERVER_EXEC_TOKEN": "replace-me",
      "JMS_READ_ONLY": "0"
    },
    "default_open": true
  }
}
```

同款可直接改的文件：`integrations/octop/connectors.stdio.json`。
⚠️ 模板用的是执行面专用槽 `JUMPSERVER_EXEC_TOKEN`（设了就赢过 `JUMPSERVER_TOKEN`）；
没有这枚凭据就改回 `JUMPSERVER_TOKEN` —— 但别与管理面共用同一枚。

⚠️ **`env` 必须显式写全**：Octop 的 stdio 连接器只给 SDK 默认子集 + 你写的
`env`，不会把 Octop 进程的完整环境传下去。`JUMPSERVER_*` 不写，工具会因缺凭据
而失败。
⚠️ `command` 必须是**绝对路径**，不会做 shell 展开。
⚠️ 每次工具调用都是一次**新进程**：连接池与后端记忆不跨调用保留，冷开成本每调
一次都要付。需要复用连接就改用方式 B。

## 3. 方式 B：streamable_http（多用户/远程，推荐）

先把 HTTP 面跑起来（`/mcp` 是 MCP over Streamable HTTP；REST 是同一端口）：

```bash
export JMS_HTTP_ADDR=127.0.0.1:8732
export JMS_HTTP_TOKEN="$(openssl rand -hex 32)"
export JUMPSERVER_URL=... JUMPSERVER_EXEC_TOKEN=...
jumpserver-exec serve http
```

连接器配置（同款文件：`integrations/octop/connectors.http.json`）：

```json
{
  "jms-exec": {
    "display_name": "JumpServer 执行面",
    "transport": "streamable_http",
    "url": "http://127.0.0.1:8732/mcp",
    "headers": {
      "Authorization": "Bearer YOUR_TOKEN"
    },
    "default_open": true
  }
}
```

为什么推荐 HTTP：

- 连接池、后端记忆、审批记忆都在**同一个进程**里，跨调用复用；
- 一个 Octop 实例的多个用户/专家共享这个服务 —— 但他们都以服务进程配置的那枚
  堡垒机凭据行动；**需要按人区分权限时，别共享同一个 HTTP 连接器**（各人配各自的
  stdio 连接器，或各自跑一个服务）；
- 不需要把二进制装到每个跑 `octop run` 的机器上。

⚠️ 安全：`JMS_HTTP_TOKEN` 就是整个访问策略（常量时间比较，没有别的 auth）。
默认只绑 `127.0.0.1`；要跨机访问，前面必须有自己的 TLS/反向代理与网络 ACL。

## 4. 在 Octop 里把它用起来

1. **连接器 → 自定义连接器**，粘贴上面的 JSON（或逐字段填表单）。
2. 点**探测**：能看到工具列表只证明进程起得来、协议通；它**不验证凭据** ——
   没有 `JUMPSERVER_*` 时 exec 仍会列出 18 个工具。凭据要用一次真会打堡垒机的只读
   调用验证（例如 `jmsx_inventory`，它需要 REST 凭据；或 `jmsx_reachable`）。
3. 需要每轮对话自动带上，打开该实例的**对话默认选中**（只对自己的新对话生效）。
4. 在对话输入框的「连接器」里勾选实例，然后正常说话即可。

工具名会被 Octop 加前缀：`{连接器名}_{工具名}`。本仓的 server 名建议用
`jms-exec` ⇒ 实际工具名是 `jms-exec_jmsx_exec`、`jms-exec_jmsx_exec_multi`、
`jms-exec_jmsx_bg_start` … 技能与文档里用裸名指代，模型按实际带前缀的名字调用。

⚠️ **不要一次挂两个 server**：执行面 19 个 + 管理面 102 个 = 121 个工具，部分模型
会静默截断长工具列表。按任务分开挂（跑命令挂执行面，改配置挂管理面），或分两个
专家。Octop 的自定义 MCP **不支持工具白名单**（源码里的归一化只保留
transport/url/headers/command/args/env 等字段，`allowed_tools` 会被丢掉），只能
整台服务器启停。

## 5. 安全与运维要点

- **危险命令仍需 `confirm=true`**：门禁在工具内部，Octop 的审批是另一层，两层不冲突。
- **只读模式**：`JMS_READ_ONLY=1` 只留七个读工具（inventory / reachable / get_file /
  get_dir / session_cost / pool_status / audit_query）；`collect*` 也会被拒（它们执行
  调用方的命令）。
- **审批记忆**：同一资产同一条命令的 `confirm=true` 在 `JMS_APPROVAL_MEMORY_TTL` 内
  可复用，但只免确认、不免留痕。
- **投递状态**：`maybe_sent` 的命令**永不重放**；失败先看答案里的 `delivery`。
- **连接池 TTL**：`JMS_POOL_TTL` 也是「被撤销的权限多久才真正失效」。
- **长任务**：模型单步可能超时，超过约 10 分钟的任务用 `jmsx_bg_start` +
  `jmsx_bg_check`（+ `jmsx_bg_cancel`），别让一次工具调用一直挂着。
- **身份**：`jumpserver-exec --doctor` 的 `identity` 行写明令牌是委派凭据还是 API
  token（后者是管理员权限面）；接 Octop 前先确认这一行。

## 6. 验证

```bash
# 需要 Python MCP SDK（与 Octop 同款：mcp>=2.0,<3）
python3 -m venv /tmp/octop-venv
/tmp/octop-venv/bin/pip install 'mcp>=2.0,<3'
/tmp/octop-venv/bin/python integrations/octop/verify.py
```

脚本做两件事：stdio 起进程、`initialize` + `tools/list` + 调一次
`jmsx_pool_status`；HTTP 起 `serve http`、带 Bearer 连 `/mcp`，同样列工具并调一次。
两者都通，才说明 Octop 的连接器能接。

## 7. 可选：装一个技能插件（/plugins）

`integrations/octop/plugin/` 是一个 **`kind: skill`** 的 Octop 插件：它不注册工具，
只把本仓的 `skills/jms-exec-ops`（含 references）同步进 agent 工作区，让模型知道
什么时候用哪个 `jmsx_*`、长输出怎么取、后台任务怎么管。

```bash
./bin/jumpserver-exec integrations octop          # 产物在 ./bin/octop-market/
# CLI 收「目录」，不收本地 zip 路径：
octop plugin install ./bin/octop-market/stage/jms-exec-ops
octop plugin reload
```

控制台也可以装 ZIP：**插件管理 → 从本地 ZIP 安装** →
`./bin/octop-market/octop/market/plugins/jms-exec-ops/1.0.0/jms-exec-ops-1.0.0.zip`。
要放进私有市场，构建时加 `--download-origin "$OCTOP_MARKET_REMOTE_ORIGIN"`。

⚠️ 插件只带「操作手册」，**不提供工具**；仍然要先按第 2/3 节配好连接器。

专家包（人格 + 技能，同时覆盖执行面）在管理面仓：
`jumpserver-mgmt/integrations/octop/expert/`，构建与私有市场见那边的
[`docs/OCTOP.md`](https://github.com/yi-nology/jumpserver-mgmt/blob/main/docs/OCTOP.md)。

## 8. 故障对照

| 现象 | 原因 | 修法 |
|---|---|---|
| 探测失败 / 工具列表为空 | 二进制路径不对、进程启动即退出（**缺凭据通常不会让探测失败**：exec 没有 REST 凭据仍列 18 个工具） | 先在终端手动跑一次二进制看 stderr；stdio 的 `command` 用绝对路径；再用 `jmsx_inventory`/`jmsx_reachable` 验凭据 |
| 工具调用报缺 `JUMPSERVER_URL` | Octop 没把宿主环境传下去 | 把凭据写进连接器的 `env` |
| HTTP 连接 401 | `Authorization: Bearer` 与 `JMS_HTTP_TOKEN` 不一致 | 重抄 token；注意 Bearer 前缀与空格 |
| HTTP 连接被拒 | 只绑了 `127.0.0.1`，Octop 在另一台机器 | 改绑私网地址并加 TLS/代理与 ACL |
| 工具名对不上 | Octop 加了 `{server}_` 前缀 | 用 `jms-exec_jmsx_*`；或把连接器名改成你想要的短名 |
| 模型说没有某个工具 | 没勾选连接器 / 该连接器没启用 | 检查「对话默认选中」与每轮勾选 |
| `Permission denied (password,publickey)` | koko 只认 `ssh-rsa`，ed25519 会被拒 | `--doctor` 看 `key_type`，换 RSA 密钥 |

## 9. 公开市场上架

本文交付的是**可安装的包与私有市场素材**（`integrations octop` 会生成
`octop/market/...` 与 `api/market/*`，无扩展名 —— Octop 请求的就是这个路径）。
可以用 `OCTOP_PORTAL_ORIGIN` / `OCTOP_MARKET_REMOTE_ORIGIN` 指向内网静态站。

⚠️ 构建时**必须**把安装包源站传给 `--download-origin`（默认 `127.0.0.1:9000` 只适合
本机测试）：`./bin/jumpserver-exec integrations octop --download-origin "$OCTOP_MARKET_REMOTE_ORIGIN"`。
两个仓 `--out` 到同一个市场根目录时，`api/market/plugins` 会按 id 合并，不会互相覆盖。
上架 octop.cloud 公共市场是另一套审核/提交流程，不在本仓范围内。
