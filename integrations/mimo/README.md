# 接入小米 MiMo Desktop

把本服务做成 **Xiaomi MiMo Desktop 的插件**（连接器 + 操作手册技能），并给出
本地安装与发布到官方货架两条路径。

## 0. MiMo 插件是什么

MiMo Desktop 的插件 = **清单（`mimo-plugin.json`）+ 技能目录 + MCP 组件**：

| 组件 | 本插件装什么 |
|---|---|
| 清单 | `integrations/mimo/plugin/mimo-plugin.json`（id / 名称 / 凭据声明 / 权限说明） |
| 技能 | `skills/jms-exec-ops/`（选工具、确认语义、证据链的操作手册） |
| MCP | `jumpserver-exec` 本体（stdio），或 `serve http` 的 streamable HTTP |

安装后落点（与官方内置插件同布局）：

```
~/.config/mimocode/mimocode.jsonc        ← mcp.<插件id>:<mcpid> 条目
~/.config/mimocode/skills/<插件id>/<技能id>/  ← 技能（MiMoCode 全局技能根）
~/Library/Application Support/Xiaomi MiMo/extensions.json  ← 插件登记（macOS）
~/.local/jumpserver-exec-mimo-runtime/<二进制>/<版本>/  ← 二进制的版本化运行目录

工具命名：MiMo 的 MCP 键是 `<插件id>:<mcpid>`（本插件为 `jumpserver-exec:mcp`），
工具前缀为 `jumpserver-exec_mcp_jmsx_*`。`mcp_id` 固定用 `mcp`，不再用 `exec`——
后者会拼出 `jumpserver-exec_exec_jmsx_exec` 这种重复段。
```

## 1. 本地安装（本机用）

```bash
./script/build.sh
./bin/jumpserver-exec integrations build --binary ~/.local/jumpserver-exec-runtime/current/jumpserver-exec   # 可选：产插件包
./bin/jumpserver-exec integrations install --client mimo \
  --url http://10.10.30.41 \
  --write
# token 在环境变量 JUMPSERVER_EXEC_TOKEN（见 server.json 的 token_env），或
#   --env JUMPSERVER_EXEC_TOKEN=... 直接给
```

- 默认 **dry-run**，`--write` 才落盘；写前备份（`*.bak-<UTC>`，0600）。
- 额外的 stdio 变量用 `--env KEY=VALUE` 传（如 `JMS_BASTION_HOST` / `JMS_KOKO_USER`
  / `JMS_KOKO_KEY` / `JMS_READ_ONLY`）。
- 二进制按**版本目录**落位（`~/.local/jumpserver-exec-mimo-runtime/jumpserver-exec/<版本>/`）：
  同版本同内容幂等跳过；同版本不同内容会拒装（防止原地覆盖运行中的二进制被
  SIGKILL —— 见 docs/DEVELOPMENT.md 的坑）。
- `mimocode.jsonc` 若含注释，脚本只打印条目、拒绝写回（保注释），按提示手工合并。
- MCP 配置变更**只对新会话生效**；MiMo 里开个新对话即可用。
- 自检：`jumpserver-exec --doctor`（对运行目录里的二进制跑也行）。

## 2. 插件包（`integrations build` 产物）

```bash
./bin/jumpserver-exec integrations build --binary ~/.local/jumpserver-exec-runtime/current/jumpserver-exec
```

| 产物 | 用途 |
|---|---|
| `dist/mimo/jumpserver-exec/` | 本地安装包（清单里 `command` 已是二进制绝对路径） |
| `dist/mimo-shelf/plugins/jumpserver-exec/manifest.json` | **官方货架提交**用的清单（`command` 为 `__BINARY__` 占位 + `${secret.*}` 环境） |
| `dist/mimo-shelf/plugins/jumpserver-exec/jumpserver-exec-<版本>.zip` | 同布局的包（清单 + skills/，清单不注入本机路径） |

## 3. 发布到小米 MiMo 官方

官方发布**不是自助的** —— 2026-12 实测的货架契约（`mimocode-cdn.xiaomimimo.com/
mimocode/plugin-shelf/domestic`，货架索引 `plugins/index.json`）：

1. 货架条目 = `{id, name, icon, version, kind, summary, manifest, package, sha256,
   manifestSha256, manifestSig, keyid}`，其中 `manifestSig` 是**小米私钥**对清单字节的
   Ed25519 签名（现网 keyid `prod-2026-12`）；客户端只认内置公钥，第三方签不过验签。
2. 客户端下载清单 → 验签 → 比 sha256 → 拉 `plugins/<id>/<id>-<版本>.zip` → 装。
3. 内置插件（blender-mcp / 豆包搜索等 15 个）走 app 捆绑（`plugins-src/` +
   app 内目录），连命令行都能自定义；**货架条目**更严：`auth` 不得声明凭据，
   `local` 命令必须以已登记运行时 `${runtime.<id>}` 开头且参数在该运行时白名单内。

⇒ **把本插件上到官方，就是把下面的材料交给 MiMo 团队**（等他们签入货架或随包内置）：

- [x] `dist/mimo-shelf/plugins/jumpserver-exec/manifest.json`（待签清单）
- [x] `dist/mimo-shelf/plugins/jumpserver-exec/jumpserver-exec-<版本>.zip`（包）
- [ ] 清单 sha256（打包时现算）+ 你期望的展示名 / 分类（建议「效率」或「运维」）
- [ ] 若走货架（非内置）：把 `command` 换成登记过的运行时
  （参考 app 内 `github-mcp-server` 运行时：按平台给 archive url/size/sha256，
  `mcp.allowedArgs` 白名单）；我们提供 5 平台 release 二进制作为运行时素材
- [ ] 若走内置（随 app 分发）：命令可自定义，`auth` 的 `${secret.*}` 提示词照清单走

拿不到官方签名前，本地用 §1 的安装即可，功能完全一致（只是插件不带官方市场条目）。

## 4. 验证

```bash
python3 integrations/verify.py          # MCP 握手 + 只读探针（默认非严格）
```

MiMo 侧：新对话里让它列一下 `jmsx_*` 工具；技能面板应出现 `jms-exec-ops`。
