# 接入其它 AI 客户端

> **实现形态（2026-12-20 起）**：安装（`integrations install`）、插件/技能打包（`integrations build`）
> 与 Octop 打包（`integrations octop`）已内置为二进制的 Go 子命令（共用底座 `pkg/integrations`，纯标准库，**无需 Python**），
> 单元测试随 `go test ./...` 运行。仅 `verify.py` 与 `octop/verify.py` 保留 Python——它们专门用官方
> Python `mcp` SDK 做跨语言互操作验证（Octop 等 Python 客户端的真实链路）。

把本服务接到 ZCode / MiniMax / CodeBuddy / Qoder / WorkBuddy / 豆包工作，以及任何认
`mcpServers` 的客户端。`octop/` 是既有先例（连接器 + skill 插件），本目录沿用它。

## 客户端矩阵

| 客户端 | 传输 | 落点 | 产物 | 本机验证 |
|---|---|---|---|---|
| ZCode | stdio / http | `~/.zcode/cli/config.json` → `mcp.servers`；或插件 | `zcode/` + `dist/zcode/marketplace/` | ✅ validate + 本地市场试装（已清理）+ 握手 |
| MiniMax | stdio | `~/.minimax/mcp.json` → `mcpServers` | `minimax/` + `dist/minimax/skills/` | ✅ 握手 |
| CodeBuddy | stdio / streamable-http | 项目 `.mcp.json`；用户级 `~/.codebuddy.json`（未真机） | `codebuddy/` + 插件 | ✅ 隔离环境装链实测；会话未真调 |
| Qoder | stdio / http | `~/.qoder/settings.json`；CN 版 `~/.qoder-cn/settings.json` | `qoder/` | ⚠️ 未装客户端 |
| WorkBuddy | http（自定义连接器） | UI 填服务地址 + 鉴权 | 技能 zip | ⚠️ 未装客户端 |
| 豆包工作 | http（连接器） | UI 填服务地址 + 鉴权 | 技能 zip | ⚠️ 未装客户端 |
| MiMo Desktop | stdio / http | `~/.config/mimocode/mimocode.jsonc` → `mcp`；技能进全局技能根；`extensions.json` 登记 | `mimo/` + `dist/mimo/` + `dist/mimo-shelf/` | ✅ 插件安装 + 握手（见 `mimo/README.md`） |
| 通用 | stdio / http | `common/stdio.json` / `common/http.json` | 模板 | — |

## 三步

```bash
./script/build.sh
./bin/jumpserver-exec integrations install --client zcode --url https://jumpserver.example.com --write
python3 integrations/verify.py
```

- `integrations install` 默认 **dry-run**；`--write` 才落盘，先备份 `<file>.bak-<UTC>`。同名条目内保留额外键、逐项合并 env/headers（换传输类型才整体替换）。
- 凭据从环境变量读（默认 `JUMPSERVER_EXEC_TOKEN`，也可 `--env KEY=VALUE` 给 stdio），写进客户端配置（0600）。
  ⚠️ 配置里因此有明文 token：不要提交、不要贴进 issue。
- `verify.py` 用官方 Python MCP SDK 握手 stdio 与 streamable-http，并调一次只读探针。

## 插件 / 技能包

```bash
./bin/jumpserver-exec runtime publish                     # 先发布：二进制落在运行时目录，current 指向它
./bin/jumpserver-exec integrations build --binary ~/.local/jumpserver-exec-runtime/current/jumpserver-exec
```

产物在 `integrations/dist/`（**不入库**，带 `manifest.json` 与 sha256）：

| 客户端 | 安装 |
|---|---|
| ZCode | `zcode plugins marketplace add integrations/dist/zcode/marketplace` → `zcode plugins install <plugin>@<server>-local`（再 enable + 重启） |
| CodeBuddy | `codebuddy plugin marketplace add integrations/dist/codebuddy/marketplace` → `codebuddy plugin install <plugin>@<server>-local`（隔离环境实测；会话未真调） |
| MiniMax | 把 `dist/minimax/skills/*` 拷到 `~/.minimax/skills/` |
| WorkBuddy / 豆包工作 | 上传 `dist/<client>/<skill>.zip` |

插件里的 `command` 是 build 时替换成的绝对路径；URL/token 走 `${user_config.*}`，由客户端在启用时询问。

⚠️ **`--binary` 传稳定指针 `~/.local/jumpserver-exec-runtime/current/jumpserver-exec`**（先 `./bin/jumpserver-exec runtime publish` 发布）。
别传 `./bin/jumpserver-exec`（每次构建都被覆盖）或某个时间戳目录（三次发版后会被清理）——
插件把这个路径**钉**在缓存里，路径一失效，下一次启动就是 `spawn … ENOENT`、工具凭空消失。
`./bin/jumpserver-exec runtime status` 能查出哪份插件缓存指着已经不存在的目录。
每种连接文件该指向什么，见 [`docs/CONFIGURATION.md`](../docs/CONFIGURATION.md) §7.1。

## 验证边界

- **本机真验**：ZCode 市场/插件 `validate` 与试装；两仓二进制的 stdio/http 握手与
  工具列表（探针在假凭据下可能 `is_error`，握手与工具枚举本身成功）。
- 有真凭据时用 `python3 integrations/verify.py --strict`：探针 `isError` 会非零退出；
  默认只打 WARNING（假凭据下仍能证明握手）。
- **未真机**（本机未装客户端，只做格式静态校验）：CodeBuddy 用户级、Qoder、
  WorkBuddy、豆包工作。等有客户端再补真调，结论写回各自 README。