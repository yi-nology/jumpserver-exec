# JumpServer 执行面 MCP 服务使用指南（按 JumpServer 版本）

> 适用版本：`jumpserver-exec` **v0.28.2**（底座 `jumpserver-kit` v0.24.3）。
> MCP 服务器名 `jms-exec`（多套堡垒机可加站点后缀，如 `jms-exec-1060`），工具前缀 `jmsx_*`，
> 共 **19 个工具**（**没有 REST 凭据时 18 个**：`jmsx_inventory` 不注册）。
> 接线 / 环境变量 / 故障对照见 [`CONFIGURATION.md`](CONFIGURATION.md)；
> 操作手册见 [`../skills/jms-exec-ops/SKILL.md`](../skills/jms-exec-ops/SKILL.md)。

**先看结论**：支持 JumpServer **v4.10.x、v5.0 – v5.2.x、v5.3.0+**。

- **19 个工具（无 REST 凭据 18 个）在三个版本上都能用** —— 执行面没有 5.3 专属工具；
- **连接令牌路径**（`JMS_BACKEND=token`）在 v4 / v5 上都有，但要有 REST 凭据；
- **Chat AI 委派**只在 **v5** 可用（配了 `JMS_DELEGATION_SECRET` 时，连接令牌以被委派用户身份签发）；
  v4 没有 `chat_ai` 应用 ⇒ 会话以 API 凭据身份跑（= 管理员面）；
- **PrivateToken**：两版都**认**（`Authorization: Token <key>`），但两版都**没有创建 / 读取它的 API**
  ⇒ 从堡垒机主机（Django shell）签发，或者改用**账号密码登录换 Bearer**（见 §2.1）；
  连 REST 凭据都没有时，执行面仍可**只走 koko 终端**（18 个工具）。

---

## 1. 按 JumpServer 版本看：能力与差异

| 能力 / 行为 | v4.10.x | v5.0 – v5.2.x | v5.3.0+ |
|---|---|---|---|
| 执行面 19 个工具（无 REST 凭据 18 个） | ✅ | ✅ | ✅ |
| 连接令牌会话路径（快，需 REST 凭据） | ✅ | ✅ | ✅ |
| koko 全屏终端兜底路径（`tui`） | ✅ | ✅ | ✅ |
| Chat AI 委派（连接令牌以被委派用户身份签发） | ❌ | ✅（需 `JMS_DELEGATION_SECRET`） | ✅ |
| `--doctor` 的 `capabilities` 行 | ✅（报部署实际能力） | ✅ | ✅ |
| 5.3 专属能力（Agent/MCP 审计等） | 不适用 | 不适用 | 由管理面工具消费；执行面只是如实报出三态 |

v4 上值得知道的几点（真机实测）：

- v4 没有委派 ⇒ **不能**把会话收窄到被委派用户，连接令牌以 API 凭据所有者身份签发。
- `perm_account_invalid` 在 v4 上**同时**表示「账号字段不对」与「账号存在但没人被授权用这个资产」
  （后者更常见）。
- koko 公钥：两版都登记在 **SSHKey 表**（v4.10.19 / v5.2.1 的 `check_public_key` 都读 `ssh_keys`；
  用管理面的 `jms_user_sshkey_add` 或 UI「个人设置 → SSH 公钥」），**不是** `User.public_key` 字段。
- koko 只接受 **`ssh-rsa`** 私钥（两版都一样；ed25519 会被静默拒绝，看起来像权限问题）。

---

## 2. 凭据：需要什么、PrivateToken 能不能拿到

执行面需要两类凭据，**缺一不可的是 koko 登录；REST 凭据是可选的**：

| 凭据 | 环境变量 | 作用 | 缺了会怎样 |
|---|---|---|---|
| koko 登录 | `JMS_BASTION_HOST`（留空时取 `JUMPSERVER_URL` 的主机名）、`JMS_KOKO_USER`、`JMS_KOKO_KEY`（RSA 私钥）、`JMS_KOKO_PORT`（默认 2222） | 登录堡垒机 koko 2222，开终端/会话 | `tui` 后端不可用；执行面基本不可用 |
| REST 凭据 | `JUMPSERVER_URL` + 下面「凭据形态」之一 | 换连接令牌、列资产（`jmsx_inventory`） | **仍可工作**：只走 koko 终端，工具数 **18** |

### 2.1 REST 凭据的两种形态（v4 / v5 都支持）

**形态 A：PrivateToken** —— `JUMPSERVER_EXEC_TOKEN`（执行面专用，推荐）或 `JUMPSERVER_TOKEN`

- 头是 `Authorization: Token <key>`；**v4 与 v5 都认**（v4 注册的 `PrivateTokenAuthentication`
  就是 DRF 的 `TokenAuthentication`）。
- **但两版都没有「创建 / 读取 PrivateToken」的 API**：核对过 v4.10.20-lts、v5.2.1、v5.3.0 的
  `apps/authentication/urls/api_urls.py`，都没有 `private-token` 路由
  （只有 access-keys / temp-tokens / connection-token / ssh-key / access-tokens 等）。
  官方拿法是在堡垒机主机上走 Django shell：

  ```bash
  docker exec -it jms_core /bin/bash
  cd /opt/jumpserver/apps
  python manage.py shell
  from users.models import User
  u = User.objects.get(username='ai')
  u.create_private_token()      # 已存在时是 get_or_create
  u.private_token.key           # 这就是 JUMPSERVER_EXEC_TOKEN / JUMPSERVER_TOKEN 的值
  ```

  v5.3 的「审计 → 用户凭据」页只显示私有令牌**是否存在、创建时间、最近使用**，不显示明文 key。
- ⚠️ **别把 API Key 当 PrivateToken**：v5 UI 的「API Key / API 授权」页建的是 AccessKey
  （AK/SK，HTTP Signature 签名），v4 的「API 密钥」同名；它们都**不是**本服务消费的
  `Authorization: Token`。

**形态 B：账号密码登录换 Bearer token**（拿不到 PrivateToken 时，v4 最常用）

| 环境变量 | 说明 |
|---|---|
| `JUMPSERVER_USERNAME` + `JUMPSERVER_PASSWORD` | `POST /api/v1/authentication/auth/` 换 `Authorization: Bearer <token>`；密码优先读 `~/.config/jumpserver-mgmt/password`（0600） |
| `JUMPSERVER_OTP` | 部署要求 MFA 时的 base32 TOTP 密钥 |

- 两版都有这个端点；Bearer **会过期**，进程会续期，**401 只对读请求换一次重发**，写请求 401 直接报错。
- 选了哪枚凭据的优先级：`JUMPSERVER_EXEC_TOKEN` → `JUMPSERVER_TOKEN` → 登录凭据
  （登录凭据只在**没有任何 token** 时才用）。

### 2.2 执行面的最小权限（凭据分离）

`JUMPSERVER_TOKEN` 是管理面与执行面同名的变量，复制粘贴的自然结果就是两边共用同一枚管理员
PrivateToken ⇒ 执行面的权限面与管理面完全相同（`JMS_READ_ONLY` 只挡工具层，挡不住 token 本身是管理员）。

- 给执行面**单独建一个账户**（权限收敛到：资产只读 + 允许开连接令牌/会话），给它签 PrivateToken，
  填进 **`JUMPSERVER_EXEC_TOKEN`**；管理面的 `JUMPSERVER_TOKEN` 不动。
- `--doctor` 的 `credential` 行会报告执行面现在用的是专用凭据还是共享变量（共享变量时 WARN）。
- 不设 `JUMPSERVER_EXEC_TOKEN` 也能跑，但保持共享权限面（WARN 不强制）。

### 2.3 Chat AI 委派（只有 v5 有）

| 环境变量 | 说明 |
|---|---|
| `JMS_DELEGATION_SECRET` | 堡垒机的 `CHAT_AI_DELEGATION_SECRET`（64 字节）；推荐放 `~/.config/jumpserver-mgmt/delegation.key`（0600） |
| `JMS_DELEGATION_USER_ID` | 委派身份；执行面不设则自动查 `JMS_KOKO_USER`（默认 `ai`） |
| `JMS_DELEGATION_ORG_ID` | 组织 id；不设则自动查 `DEFAULT` |

- 查找顺序：`JMS_DELEGATION_SECRET` → `~/.config/jumpserver-mgmt/delegation.key` →
  `~/.local/etc/jumpserver-mgmt/delegation.key`。
- v5 且配了 secret 时：**连接令牌**以被委派用户身份签发（会话在堡垒机侧是那个用户的权限）；
  委派收窄的是**会话授权**，不是 REST 调用（清单 / 令牌端点仍以 token 所有者身份跑）。
- v4 没有委派 ⇒ `--doctor` 的 `identity` 一行会 WARN，会话以 API 凭据身份跑（预期状态）。

### 2.4 SSH 公钥接入（koko 登录）与其他认证方式边界

执行面登录 koko(2222) 用的就是 **SSH 公钥**：私钥给 `JMS_KOKO_KEY`、用户名给 `JMS_KOKO_USER`。
它不是 REST 凭据 —— JumpServer 的 DRF 认证类（v4.10.20-lts / v5.2.1 的
`apps/jumpserver/settings/libs.py`）里只有 Service/Signature（AK/SK）/PrivateToken/AccessToken/
OAuth2/Session（v5 另有 ChatAI 委派），**没有 SSH 公钥认证**。

| JumpServer 的认证方式 | 本服务是否支持 | 说明 |
|---|---|---|
| **SSH 公钥**（koko 2222 登录） | ✅ 执行面 | `JMS_KOKO_USER` + `JMS_KOKO_KEY`（**只接 ssh-rsa**）；见下面 4 步 |
| **PrivateToken**（`Authorization: Token <key>`） | ✅ REST 凭据 | `JUMPSERVER_EXEC_TOKEN` / `JUMPSERVER_TOKEN`；两版都没有签发 API（见 §2.1） |
| **账号密码登录 → Bearer** | ✅ REST 凭据 | `JUMPSERVER_USERNAME` + `JUMPSERVER_PASSWORD`（+ `JUMPSERVER_OTP`） |
| **AccessKey / API Key**（AK/SK，HTTP Signature） | ❌ 不支持 | 别把它填进 `JUMPSERVER_EXEC_TOKEN`；它不是 PrivateToken |
| **OAuth2 / AccessToken / Session** | ❌ 不支持 | — |

**SSH 公钥接入步骤**：

1. **生成 RSA 密钥**（koko 只接受 `ssh-rsa`；ed25519 会被静默拒绝，看起来像权限问题）：

   ```bash
   ssh-keygen -t rsa -b 4096 -f ~/.ssh/id_rsa
   cat ~/.ssh/id_rsa.pub
   ```

2. **把公钥登记到堡垒机用户**（koko 登录用的那个，比如 `ai`）：
   - 走管理面工具：`jms_user_sshkey_add {"user":"ai","public_key":"ssh-rsa AAAA... comment","confirm":true}`
     —— 写 `POST /api/v1/authentication/ssh-key/`（**SSHKey 表**），v4 / v5 同一路径。
     ⚠️ 该 API **只能给调用凭据属主**登记（两版都没有跨用户端点）；别人的公钥走堡垒机 UI 或 v5 委派。
   - 走堡垒机 UI：个人设置 → SSH 公钥 → 粘贴（v4 / v5 都有）。
   - ⚠️ **不要** PATCH `User.public_key`：返回 200、`can_public_key_auth=true`，但 koko 不认。
   - 两版的 `check_public_key` 都读 SSHKey 表（v4.10.19 / v5.2.1 都是 `self.ssh_keys.filter(is_active=True)`）。

3. **执行面接线**：`JMS_BASTION_HOST`、`JMS_KOKO_USER=ai`、`JMS_KOKO_KEY=~/.ssh/id_rsa`（私钥权限 600）。

4. **验证**：`jumpserver-exec --doctor` 的 `key_type` 行应为 `ssh-rsa, which is the only type koko accepts`、
   `koko_login` 行 OK；或 `jmsx_reachable {"asset":"<资产名>"}` → `reachable: true`。
   注意：SSH 公钥只让你登进 koko；要走**连接令牌**快路径与 `jmsx_inventory`，仍需要 REST 凭据。

---

## 3. 两条会话路径（v4 / v5 都一样）

| | `token`（连接令牌，默认先试） | `tui`（koko 全屏终端，兜底） |
|---|---|---|
| 开会话 | 实测 **0.7–0.9 秒** | 实测 **7.25–9.12 秒** |
| 单条命令 | 实测 0.15–0.25 秒 | 实测约 1.5 秒 |
| 退出码 | **原生** | 解析屏幕标记（命令杀 shell 时是 `-1`） |
| 大输出 | 完整（实测 134KB / 4000 行不截断） | 受约 40 行窗格限制，`truncated: true` |
| 文件传输 | 一次往返读回整段 | base64 分块塞进窗格 |

- `JMS_BACKEND=auto`（默认）先试令牌；**只有令牌机制本身不可用时**（端点不存在、部署不提供、
  没有 REST 凭据）才回退终端 —— 资产本身的问题（没账号、没权限）不回退。
- 答复里的 `via` / `stats.backend` 写明这次实际走了哪条。
- 没有 REST 凭据 ⇒ 直接走 `tui`（第一次之后后端记忆会记住）。

---

## 4. 版本判定与自检

`JUMPSERVER_VERSION`（默认 `auto`）与能力模型和管理面共用（`jumpserver-kit/pkg/jmsapi`）：

- `auto`：先免认证 `GET /api/v1/settings/public/open/` 读 `INTERFACE.version`；失败回退代次双探测
  （只知代次时 5.3 能力是 `unknown`）。
- `v4` / `v5`（只给代次）或精确 release（如 `v5.3.0`、`v5.2.1-ce`、`v4.10.19-ce`）。
- 三态 present / absent / unknown；委派判断用 `MayPresent`（未知按有）。

```bash
jumpserver-exec doctor     # 等价于 --doctor；退出码 0 正常 / 1 有问题 / 2 用法错误
```

| doctor 行 | 看什么 |
|---|---|
| `key_file` / `key_type` | 私钥存在且是 `ssh-rsa`（只接 RSA） |
| `bastion` / `koko_port` | `JMS_BASTION_HOST:2222` 可连、登录用户正确 |
| `rest_client` | REST 凭据是否配置；缺了 WARN（`jmsx_inventory` 停用、连接令牌路停用） |
| `credential` | 用专用 `JUMPSERVER_EXEC_TOKEN` 还是共享 `JUMPSERVER_TOKEN`（共享时 WARN） |
| `version` | 精确 release（`v5.2.1-ce (detected)`）；与配置值不一致时 WARN |
| `capabilities` | 六个能力的三态（与 `jms_status.capabilities` 同一份清单，informational，不影响退出码） |
| `identity` | 没有委派 secret 时 WARN（会话以 API 凭据身份跑） |
| `koko_login` | 真实 koko 登录验证结果（没有可测资产时 WARN） |
| `audit_trail` | 本机留痕目录与哈希链状态 |

会话内：`jmsx_audit_query` 查本机门禁留痕（被门禁拒掉的命令根本没到堡垒机）。

### 常见症状

| 症状 | 多半是什么 |
|---|---|
| `jmsx_inventory` 不见了、工具数 18 | 没配 REST 凭据（`JUMPSERVER_URL` + token/login）；其余 18 个照常能用 |
| 启动/koko 登录报 `Permission denied (password,publickey)` | 私钥不是 `ssh-rsa`，或公钥没登记到 koko 用户的 SSHKey 表（两版一致；`User.public_key` 字段 koko 不认） |
| `rest_client` WARN | 没配 REST 凭据 —— 执行仍可用（只走 koko 终端），只是慢且没有 `jmsx_inventory` |
| `identity` WARN | 没配 `JMS_DELEGATION_SECRET`：v5 上会话会以 API 凭据身份跑；v4 上这是预期（没有委派） |
| `credential` WARN | 执行面在用管理面的 `JUMPSERVER_TOKEN` —— 按 §2.2 换成 `JUMPSERVER_EXEC_TOKEN` |
| 走终端时输出被截断 | 约 40 行窗格限制；`jmsx_exec` 加 `full=true`，或先收窄输出；令牌路径不受此限 |

---

## 5. 常用工具速查（详细配方在 skill）

| 场景 | 工具 |
|---|---|
| 一条命令 | `jmsx_exec` |
| 同机多条命令（一次会话） | `jmsx_run` |
| 多台同一条命令 / 采同一组事实 | `jmsx_exec_multi` / `jmsx_collect_multi` |
| 长任务后台化 | `jmsx_bg_start` → `jmsx_bg_check`（`jmsx_bg_cancel` 中止） |
| 传文件 / 整目录 | `jmsx_put_file` / `jmsx_put_dir` / `jmsx_get_file` / `jmsx_get_dir` |
| 机到机直传 | `jmsx_relay` / `jmsx_relay_dir` |
| 连通性 / 成本 / 连接池 / 留痕 | `jmsx_reachable` / `jmsx_session_cost` / `jmsx_pool_status` / `jmsx_audit_query` |

危险命令（`rm -rf`、重启、提权等）要 `confirm=true`；`dry_run=true` 可先预演不执行。
完整操作手册见 [`../skills/jms-exec-ops/SKILL.md`](../skills/jms-exec-ops/SKILL.md)。

---

## 6. 相关文档

| 文档 | 内容 |
|---|---|
| [`CONFIGURATION.md`](CONFIGURATION.md) | 环境变量完整表、接线、自检、故障对照表 |
| [`../skills/jms-exec-ops/SKILL.md`](../skills/jms-exec-ops/SKILL.md) | 给 AI agent 的执行面操作手册（选工具、配方、大输出、koko 协议） |
| [`../skills/jms-exec-ops/references/koko-tui.md`](../skills/jms-exec-ops/references/koko-tui.md) | koko TUI 协议（改握手前先看） |
| [jumpserver-mgmt 的 USAGE.md](https://github.com/yi-nology/jumpserver-mgmt/blob/main/docs/USAGE.md) | 管理面按版本使用指南（能力全表、私有令牌与登录凭据的详细说明） |
| [jumpserver-mgmt 的 version-compat.md](https://github.com/yi-nology/jumpserver-mgmt/blob/main/skills/jumpserver-ops/references/version-compat.md) | v4 / v5 / 5.3 差异全表（源码级 + 实测） |
| [`llms.txt`](../llms.txt) | 给 LLM 的仓库速览 |
