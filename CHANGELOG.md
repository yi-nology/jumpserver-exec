# 变更记录

本文件遵循 [Keep a Changelog](https://keepachangelog.com/zh-CN/1.1.0/)，
本项目遵循[语义化版本](https://semver.org/lang/zh-CN/)。

## [Unreleased]

### 变更

### 新增

### 修复
- **`JMS_BASTION_HOST` 留空时从 `JUMPSERVER_URL` 的主机名派生**（显式设置优先）：
  以前留空会让 `Koko.Host` 保持空字符串，连接令牌路径的 `dialKoko` 于是拨 `:2222`
  （Go 读作本机）——只配 `JUMPSERVER_URL` + token 的客户端（ZCode `jms-exec-ops` 插件
  正是这种接线）所有 exec 工具都报 `dial tcp :2222: connection refused`。令牌路径本来
  也要连 koko，不是「只走 REST」。文档承诺的「`auto` 后端下可不填」现在才真正成立。

### 已知缺口

## [0.28.2] - 2026-12-29
### 修复
- `jmsx_run`/`jmsx_collect` 批次风险汇总按严重度取最严（`READ < MODIFY < UNKNOWN < DANGEROUS`），含 MODIFY 命令的批次不再在 `dry_run`/风险字段被报成 READ（#77）。
## [0.28.1] - 2026-12-28
### 变更
- `RelayResult.bytes` 由 int32 拓宽为 int64（`idl/transfer.thrift`、模型与 openapi 重生成）——`>=2GiB` 文件不再溢出为负数（#64）。
- SSH 连接 koko 端口不再无条件 `InsecureIgnoreHostKey`：新增 `JMS_KOKO_HOST_KEY`（SHA256 指纹）/ `JMS_KOKO_KNOWN_HOSTS`，并保留显式 opt-in `JMS_KOKO_INSECURE_HOST_KEY=1`；**默认拒绝**未配置主机密钥的连接（升级后需配置其一）（#66）。

### 修复
- 后台任务路径限制为受管 `/tmp/jmsx-bg-*` 前缀，拒绝空路径、控制字符、`..` 与任意路径（`cleanup=true` 不再可删目标机任意文件）（#53）。
- `jmsx_bg_cancel` 的 pid 守卫拒绝空值/非数字/`0*`/`1`，防 `kill -TERM -0/-1` 误杀当前会话进程组（#54）。
- 只读模式下 `jmsx_get_file` / `jmsx_get_dir` 的 `local_path` 落盘一律拒绝；覆写本机路径需 `confirm=true`（#55）。
- 工具层与 koko TUI 选择器统一拒绝空 asset/account 与控制字符（终端输入注入 / TUI-only 模式误连首台）（#56）。
- `PutDir` / `GetDir` 远端目录路径走 `safeRemotePath`；manifest 校验改用 `baseName`，相对路径不再必然失败（#57）。
- TUI 后端命令捕获改用随机不可预测临时路径 `/tmp/.jmsx-out-<32hex>` 并以 `umask 077` 创建（#58）。
- `runBinary` 改用并发安全缓冲、`timeout<=0` 不再立即超时、重连与 openTUI fallback 透传调用方 ctx（#59）。
- `effectiveTimeout`（exec_multi / collect_multi）加 600s 上限钳制，超大 timeout 不再使 duration 溢出（#60）。
- `jmsx_put_file` 的参数校验（asset/account、mode、本地文件、base64）全部前移到建立会话与覆写之前（#61）。
- `jmsx_inventory` 改走网关 `ListCounted` 全量分页；服务端 count 大于实读条数时置 `truncated=true` 并说明缺失窗口（#62）。
- 显式 account 分支拒绝 `!Active` 停用账号（#63）。
- `jmsx_exec` 的 fallback / truncated / exit_code 警告合并保留不再互相覆盖；`SizeOf` / `SHA256Prefix` 校验退出码与输出格式，缺 `sha256sum` 时报「未校验」而非「文件损坏」（#64 #65）。
- `runSweep` 响应 ctx 取消；`jmsx_collect_multi` 跳过空资产名；`Pool.Close()` 停掉 reaper 协程；doctor 复用已构造 API 客户端并透传 ctx（#67）。
- `recordCommand` 按实际后端起标签（`MeasuredCost("tui")` 不再恒空）；`tokenBackend.Reused()` 在重连/降级后返回 false（#68）。
- `release.yml`：test job 注入 `JMS_RELEASE_TAG`，构建前断言 `main.go` 的 `Version` 常量与推送 tag 一致（#69）。
## [0.28.0] - 2026-12-26
### 变更
- **发布不再是 Python 脚本**：`script/publish-mcp.py` 与它的测试（`script/test_publish_mcp.py`）移除，
  改为二进制自己的子命令 `jumpserver-exec runtime publish|status|point`（无需 Python）。实现只有一份，在底座
  `pkg/integrations`，随 `go test ./...` 一起跑。命令对照：`python3 script/publish-mcp.py` →
  `./bin/jumpserver-exec runtime publish`；`--status` → `runtime status`；`--point <时间戳>` → `runtime point <时间戳>`。
  ⚠️ 底座抬到 kit v0.24.0。

### 新增
- `runtime publish --json`：发布结论以 JSON 交给 stdout（`ok` / `binary` / `connection_path` / `launch` /
  `provenance` / `pruned` / `repoint`），人的进度行走 stderr —— 发版链据此走下一步。
- `runtime publish --repoint <连接文件> --server <条目>`：发布顺手把连接文件里跟随本服务的条目
  （正主、已指着 `current` 的、与正主指着同一目录的，如 `jms-exec-1060`）迁到新版本；钉版的不动；
  `current` 没真的指到新目录就不迁（这条核实在实现里）。
- `runtime publish --from / --env KEY=VALUE / --keep N / --launch-timeout`；`runtime point <时间戳>`
  时间戳写在旗标前后都认。
- `integrations install / build --binary <时间戳路径>` 时提示「这是钉版、稳定指针在哪」，但**不改写**
  传入的路径（钉一版是正当需求）。

### 修复
- 启动自检的收尾不再可能被拖住，也不再留孤儿（被检进程留下的子进程整组收掉，`Wait` 另有兜底上限）；
  应答判据收紧为「stdout 出现一行 id 对得上的 JSON-RPC 应答」。
- 出处读取不再依赖 PATH 上的 `go`（直接读二进制的构建信息）。
- `runtime publish --repoint` 在**发布成功、只是连接文件没迁成**时（例如连接文件带注释）：退出码仍是 1，但
  stdout 上有完整结论（`ok=true` + `repoint_error` 说原因），stderr 说清「新版已发布、current 已换靶」；
  发版链据此**继续走**，不再把它说成「别指向一个起不来的二进制」。
- 旗标写错是**用法错误**（退出码 2，不再把 flag 包的话打第二遍）；`--keep < 1` 与 `--launch-timeout <= 0`
  报用法错误（此前静默回落成默认值）；`--` 之后全是位置参数；`runtime point --json` 也交回机读结论。
- 「按设计拒绝服务」收紧：启动即退、又**没点名缺哪个配置项**的二进制不再被当成「起得来」（此前任何
  非 panic 的 stderr 输出都算，真 bug 也会被换到 `current` 上）；失败原因取 `FATAL` 那一行（真二进制在
  它前面还有第三方库的 WARNING）。
- 连接文件迁移认 argv 数组形态与 `~` 开头的 `command`（与清理同一个判据）；迁移结论的 JSON **不带**条目的
  env（里面是凭据）；连接文件不存在不再被说成「不是合法 JSON」；env 里不是字符串的值会点名报出。
## [0.27.3] - 2026-12-26
### 变更
- 发布脚本维护稳定指针：`script/publish-mcp.py` 发布成功后把 `~/.local/jumpserver-exec-runtime/current` 原子换靶到新目录。
  连接文件（MCP 配置、插件缓存）指向 `current/jumpserver-exec` 即可，发版后不用逐份改，重启会话就是新版；
  指向时间戳目录 = 钉死那一版。清理旧目录改为保护**任何已知连接文件仍指向的目录**与 `current` 的靶子
  （此前只保护 `~/.minimax/mcp.json` 指着的那一份：插件缓存里钉着旧目录的连接三次发版后被连根清掉，
  下一次启动就是 `spawn … ENOENT`、工具凭空消失），且 `current` 不再被当成一个版本参与「最近几份」计数；
  MCP 配置读不到 / 不是 JSON、或任一已知连接文件读不了时整轮不清理（判不出来就往安全的一边）。
- 文档：`docs/CONFIGURATION.md` §7.1 新增「连接文件钉什么：按版本的使用策略」
  （跟随 `current` / 钉住某一版 / MiMo 版本目录 / PATH / HTTP 面）；`AGENTS.md` 铁律 2、
  `docs/DEVELOPMENT.md`、`integrations/README.md` 与各客户端 README 的「改源码 ≠ 生效」与 `--binary` 用法随之更新。
- 文档修正：`llms.txt` 的 v4 行改为「koko 公钥登记在 SSHKey 表」（与 `docs/USAGE.md` §2.4 一致）；
  `CONFIGURATION.md` §3.4「降级后账号未知」改为「账号随令牌路径带过去」（代码早已如此）；
  接线示例改用约定名 `jms-exec` 与执行面专用凭据槽 `JUMPSERVER_EXEC_TOKEN`；Go 版本要求 1.26+ → 1.27+（`go.mod` 为 1.27.0）。

### 新增
- `python3 script/publish-mcp.py --status`：列出 `current` 指向哪、每份已知连接文件钉的版本、指向的二进制还在不在
  （有 MISSING ⇒ 退出码 1）；`--point <时间戳>`：把 `current` 指到已有目录（回滚 / 首次采用，不重新发布）。
- 独立审阅后的加固：`--status` 认得 argv 数组形的 `command`（MiMo）与经别名软链指进来的条目（标 `via alias`）；
  相对路径的 `command` 报「?」而不是假 MISSING；`JMS_RUNTIME_ROOT` 带尾斜杠不再跨服务误认；
  新二进制起不来时不再打印「把配置指向它」；换靶中途失败旧靶仍在、残留的临时软链顺手清掉；
  清理只碰时间戳形状的目录（原版没有这层保护）；同一秒内发两次不再落进同一个目录（原先第二份会原地覆盖第一份）。
- `script/test_publish_mcp.py`：发布脚本的回归测试（26 例，13 条变异全杀）——「有人指着的目录不删（含经别名软链、
  argv 数组形 command、转义斜杠）」「`current` 与非时间戳形状的目录不参与计数、不被删」「任一连接文件读不了就整轮不清理」
  「换靶中途失败旧靶仍在」「新二进制起不来不教人接线」「同名目录已存在就等新名字」等。

### 已知缺口
- 清理与 `--status` 只认**已知位置**的连接文件（`~/.minimax/mcp.json`、ZCode 配置与插件缓存、Qoder、CodeBuddy、MiMo）；
  别的位置要自己用 `JMS_RUNTIME_READERS` 追加，否则保护不到。
- `integrations build / install --binary` 仍原样写入所传路径：传了时间戳目录照样会被钉进插件。本轮靠文档与 `--status` 兜，
  「自动改写成 `current`」要动底座 `pkg/integrations`（需先发 kit tag），记为后续。
- 平台不允许建软链（如无特权的 Windows）时 `publish-mcp.py` 不换靶、不算失败，只打印原因 ⇒ 连接文件只能指向时间戳路径。
## [0.27.2] - 2026-12-24
### 变更
- 底座抬到 jumpserver-kit v0.23.2（恢复 genproto facade 间接依赖，修工作区模式构建）。
## [0.27.1] - 2026-12-24
### 变更
- 文档：`docs/USAGE.md` 新增「SSH 公钥接入（koko 登录）与其他认证方式边界」（生成 ssh-rsa、登记 SSHKey 表、接线、验证）；
  修正「v4 公钥登记在 `User.public_key`」的过时说法（两版 `check_public_key` 都读 SSHKey 表）。
- 依赖地板追平（oekit BOM v0.16.14）；底座抬到 jumpserver-kit v0.23.1。
## [0.27.0] - 2026-12-24
### 变更
- **doctor 增加 `capabilities` 行**：列出各 release-gated 能力的三态（present/absent/unknown），
  与 `jms_status.capabilities` 同一份能力清单；informational，不影响退出码。
- **底座抬到 jumpserver-kit v0.23.0**（含 `Profile.Capabilities()`、`Since` 预解析、`Release.IsZero`）。
## [0.26.0] - 2026-12-23
### 变更
- **底座抬到 kit v0.21.0**：doctor 的 `version` 行现在显示精确 release（如
  `v5.2.1-ce (detected)`，取自免认证 `settings/public/open/` 探测，失败回退双探测），
  配置与探测不一致时建议精确的 `JUMPSERVER_VERSION`；`JUMPSERVER_VERSION` 接受
  `v5.3.0` / `v5.2.1-ce` 等精确版本并在启动时校验；
- 5.3 才有的能力（Agent / MCP 审计、日志分类过滤）在 5.2.1 上是 absent、只知代次时是
  unknown，委派凭据的 `MayPresent` 语义不变（未知仍按可用，保窄）。
## [0.25.3] - 2026-12-20
### 变更
- **koko settle 扫描去正则化（性能）**：`internal/repository/koko/screen.go` 的
  `scanNumbered` / `resultSignature` / `stripANSI` /
  `cleanFrameColumns` 从 regexp 改为手写扫描、草稿切片复用，且空格标记（`
`）
  延迟到最终采纳的行才还原（每轮轮询 ~1200 次 ReplaceAll → ~40 次）：
  - `BenchmarkScanNumbered`：3.56 ms → 0.26 ms（约 13.6×），分配 16923 → 74 次、
    620 KB → 10 KB；
  - `BenchmarkResultSignature`：3.96 ms → 0.29 ms（约 13.8×）；
  - `BenchmarkCleanFrameColumns`：1651 ns → 234 ns；
  - 新增 `screen_opt_test.go` 差分测试钉住手写实现与原正则 / hash/fnv 等价；
  - `transfer.go` 的 base64 回读 `enc +=` 改 `strings.Builder`（消除 O(n²)），
    分列复用同一手写切列。
## [0.25.2] - 2026-12-20
### 变更
- `internal/repository/koko/transfer.go` 的 base64 分块上传命令改走 `shellx.Quote`
  （与其它路径一致的 shell 引号单源），不再手写单引号包裹。
- `pool_test.go` 的恒真假断言修复（`poolKey(x) != poolKey(x)` 恒为 false）：
  改为对两次调用的结果变量断言稳定性；`tui_v5_walk_test.go` 删除未使用的
  `newKokoFeed` / `newKokoFeedKeepEmpty`。
## [0.25.1] - 2026-12-20
### 变更
- `google.golang.org/grpc` `v1.85.0` → `v1.86.0`（随底座 `v0.20.1`：修 `ServeHTTP` 无界缓冲安全问题与 `v1.85.0` `ClientConn.Close()` 挂死回归，gzip 解压提速约 30%）。
## [0.25.0] - 2026-12-20
### 变更
- **全量升级依赖地板**（随底座 `v0.20.0`）：`guardx v0.34.0`（permgate 派发器解包单源化）、`tools v0.21.0`、`mvdan.cc/sh/v3 v3.15.0`、`jsonschema-go v0.4.4`、`golang.org/x/crypto v0.62.0`、`x/net v0.65.0`、`x/sys v0.51.0` 等，同步 `script/restore-go-modcache.sh`。
## [0.24.1] - 2026-12-20
### 变更
- **依赖地板追平**：`oekit/pkg` `v0.82.0` → `v0.84.0`、`oekit/kitex` → `v0.12.0`，同步 `script/restore-go-modcache.sh`；无业务行为变化。
## [0.24.0] - 2026-12-20
### 变更
- **集成安装与打包切换为 Go 子命令**：`install.py` / `build.py` / `octop/build.py` / `test_integrations.py`
  收编进底座 `pkg/integrations`，由 `jumpserver-exec integrations install|build|octop` 直接提供（零 Python 依赖，
  测试随 `go test ./...` 运行）；与 Python 版差分对拍确认安装结果与产物集合一致。
  `verify.py` / `octop/verify.py` 保留 Python 作跨 SDK 互操作验证。
## [0.23.0] - 2026-12-19
### 变更
- **MCP Go SDK `v1.8.0` → `v1.9.1`**（底座抬 `v0.18.0`，同步 `script/restore-go-modcache.sh`）。

### 修复
- **接入验证脚本兼容 Python `mcp` SDK 2.x**：版本钉从 `'mcp>=1.9,<2'` 升为 `'mcp>=2.0,<3'`；
  适配 2.x 的 `protocol_version` / `is_error` 蛇形属性（旧脚本读驼峰 `isError` 在 2.x 下恒得
  `None`，会把探针失败静默读成 `False`）以及 `streamable_http_client` +
  `create_mcp_http_client` 新签名与二元组返回值（保留 1.x 回退）。已用 `mcp 2.4.0`
  实测 `integrations/verify.py` 与 `integrations/octop/verify.py` 的 stdio + HTTP 双面握手。
## [0.22.2] - 2026-12-19
### 修复
- **MiMo 插件命名去重**：`mcp_id` 从 `exec` 改为 `mcp`，工具前缀由
  `jumpserver-exec_exec_jmsx_*` 改为 `jumpserver-exec_mcp_jmsx_*`；MiMo 二进制
  运行目录从归档仓的 `~/.local/jms-runtime` 改为独立的
  `~/.local/jumpserver-exec-mimo-runtime`（避免被 `publish-mcp.py` 的保留策略误删）。
- `integrations/test_integrations.py` 补 MiMo 清单与安装用例，并接入 `script/build.sh`
  与 CI `tooldocs` job。
- `README.md` 补回漏写的 `jmsx_pool_status` 行；§2.2 MCP 服务名示例从
  `jumpserver-exec` 统一为全仓约定 `jms-exec`（与二进制名区分），并补多实例命名说明。
- `AGENTS.md` 去掉未闭合的 `<!-- tools:exec -->` 标记；CI 的 `check_tool_docs.py`
  `--count` 从过期的 18 改为 19（配合底座守卫修复，带注释标记块不再被静默跳过）。
- `skills/jms-exec-ops` 注明 `jmsx_relay_dir` 回执字段是 `dest_asset` / `dest_path`。
## [0.22.1] - 2026-12-13
### 变更
- **依赖地板 `golang.org/x/net` 抬到 v0.64.0**（GO-2026-7051 的修复版 —— net/http 的
  IDNA 处理过量 CPU 消耗；govulncheck 归到本仓依赖面：Found in
  `golang.org/x/net@v0.62.0` → Fixed in `v0.64.0`）。
- **CI 的 Govulncheck 工具链抬到 go1.27.5**（GO-2026-7051 / 7052 / 7049 / 6859 是
  **标准库**那一批，修复版在 go1.27.5）。⚠️ go.mod 的 `go 1.27.0` 不动 ——
  不抬消费方的 Go 地板。

### 新增

### 修复


## [0.22.0] - 2026-12-11
### 新增
- **接入小米 MiMo Desktop**：`integrations/mimo/` —— 插件清单（`mimo-plugin.json`：
  凭据声明 + 权限说明）、本地安装（`install.py --client mimo`：写
  `~/.config/mimocode/mimocode.jsonc` 的 MCP 条目、装技能到全局技能根、登记
  `extensions.json`、二进制按版本目录落位）、`build.py` 产出本地插件包与
  **官方货架提交材料**（`dist/mimo-shelf/`：待签 manifest + 包 zip，货架契约与
  上交流程见 `integrations/mimo/README.md`）。
- `install.py --client mimo` 支持 `--mimo-skills-root` / `--mimo-extensions` /
  `--mimo-runtime-root` 覆盖落点；`mimocode.jsonc` 含注释时只打印条目、拒绝写回。

### 修复
- `install.py` 打印条目时对 `environment` 键同样脱敏：此前 MiMo 形态的条目会把
  token 原样打到终端（`env` / `headers` 之外漏了这层）。

## [0.21.0] - 2026-12-10
### 变更
- **地板全量跟 latest**：`jumpserver-kit` v0.17.0（脱敏规则表改为 kit 侧组合：
  上游 kv 家族退场、值形状面保留——留痕不再被上游吃行尾，`key_id`/`public_key`
  这类事实字段不再被过掩）、`oagentkit/guardx` v0.31.0、`oagentkit/tools`
  v0.19.0、`oekit/concurrency` v0.45.0、`oekit/pkg` v0.76.0。命令风险分类
  随 bashguard v0.19 的不可逆档扩表（git 强推/删引用、写设备、`eval` 内核、
  包装器内层命令等更多形态判 DANGEROUS）。

### 修复
- **`jmsx_bg_start` 拒绝在同一路径上覆盖仍在跑的任务**：marker 名由 path 派生，
  复用同一路径启动第二个任务时，前一个任务（仍在跑）的 exit-code 会迟到写回
  并落到新任务头上——`jmsx_bg_check` 把旧任务的结局读成新任务的。现在第二次
  `bg_start` 在旧任务未结束前直接报错（要重启先 `bg_cancel`）。
## [0.20.0] - 2026-12-09
### 变更
- **oekit 地板抬到当前 latest**：`pkg` v0.71.0→v0.74.1、`concurrency`
  v0.43.2→v0.44.1、`network` v0.14.2→v0.15.0；间接依赖随底座抬到 `core` v0.23.0 /
  `kitex` v0.11.2 / `registry` v0.11.4。`script/restore-go-modcache.sh` 同步
  （`TestTheDependenciesArePinned` 双向核对）。
  ⚠️ `oagentkit/guardx` v0.23.4 / `tools` v0.13.4 **保持钉住**：tools 自 v0.14.0 起
  `require guardx v0.24.0+`，两者绑死；而 guardx v0.24–v0.30 的 logredact 收编裸
  `keys?`，会掩掉 `public_key` / `key_id` 这类本仓故意不掩的键名 —— 0.19.0 刚把
  三仓地板对齐过一次，单仓抬会再引入一次分叉。
- **底座抬到 kit v0.16.0**，吃到两个安全修复：
  - `risk` 的**判定缺席不再免确认**：解析器拒绝（`rm -rf /x; (` / `if then fi` /
    未闭合引号）、裸重定向写设备（`> /dev/sda`）此前都归 `UNKNOWN` 而确认门只认
    `DANGEROUS` ⇒ 不带 confirm 就跑；现在全部 fail closed。**动态载荷**
    （`eval "$X"`、`bash -c "$(cat …)"`）也因递归解析失败落进同一条分支，由
    MODIFY 变 DANGEROUS。⚠️ 递归预算那条分支实际只被**不带引号的 `eval` 串接**吃到
    （7 层起，`eval … eval ls` 这类良性命令也会要确认）；剥壳链不吃预算，带引号的
    `bash -c` 嵌套在第 2 层就退化成 MODIFY（内层文本带着引号被当成一个词）。
    仍免确认的旁路家族（动态命令名 / `cp`·`mv`·`install` 写设备 / 动态重定向目标 /
    `printf … | sh` / `perl -e 'system(…)'`）见 kit CHANGELOG 的「已知缺口登记」。
  - **凭据参数守卫改问脱敏器本身**（不再问自持词表）：上游一旦扩词表，留痕静默停止
    记录参数这件事会被守卫当场抓到。
- 调试残留：`internal/repository/koko/debug_probe.go.txt` 移到 `docs/`（空占位
  `debug_probe.go` 删除，全仓无符号引用），`skills/jms-exec-ops/references/koko-tui.md`
  里那条**入库**的路径引用同步跟着改。`debug_spaces.*` 按 AGENTS.md §2.7 的授权原样保留。

### 新增
- **skills 两页按自己写的「分类器升级后回查本页」做了回查**（kit v0.16.0，2026-12-09）：
  `health-check.md` 10 条 + `connectivity.md` 8 条 + `k8s-kubectl.md` 4 条逐条重判，
  **新增需要 confirm 的命令数 = 0**；`kubectl delete pod` / `apply --prune` 仍判
  DANGEROUS，与 `k8s-kubectl.md` 一致。两页已补上回查结论。

### 已知缺口
- **并发启动不是原子的**（best-effort 的边界，实测）：BUSY 判据与真正启动之间隔着
  fork/exec，所以**同一瞬间**打同一 path 的两次 `jmsx_bg_start` 会**都回 started**
  （本机 30/30 次试验全放行，窗口 15–25ms），两个任务的退出码仍会互相覆盖。
  真原子化要么把任务身份写进 marker 名（nonce，动协议），要么加文件锁（`flock`，
  目标机不一定有）。⇒ 现在的语义是「上一个任务**可观测地**还活着时拒绝」，不是
  「保证不会有两个任务」。
- **cancel 与 start 并发**：`jmsx_bg_cancel` 的收尾（TERM → 轮询 5s → 再写 143 +
  `.cancelled`）与新的 start 之间也有窗口 —— 旧任务被打死而 `.rc` 尚未落盘的那一瞬，
  新启动会放行，随后旧的写回把结局栽给新任务（实测可复现）。根因同上：marker 无身份。
- **pid 被回收时的误拒**：判据只能证明「那个 pid 活着」，不能证明它是这条路径上的任务。
  误拒时**请换 path**；不要反射式地 `jmsx_bg_cancel` —— 实测在回收场景里它会把 TERM
  发给一个无关进程组（受害进程组当场死亡并留下 `.rc=143` + `.cancelled`），而那个 pid
  只是普通组员时它只能回 `still_running`、路径永久 BUSY。

### 变更
- **`jmsx_bg_start` 拒绝在同一路径上覆盖一个仍在跑的任务**（新增 BUSY 拒绝态）：
  marker 名由 `path` 派生（`<path>.rc` / `.pid` / `.started` / `.cancelled`），复用同一
  路径启动第二个任务时，前一个任务（仍在跑）的 `echo $? > <path>.rc` 会**迟到写回**
  并落到新任务头上 —— `jmsx_bg_check` 于是把旧任务的结局读成新任务的。
  现在启动行先判「该 path 上有活着的 `.pid` 且**没有** `.rc`」：命中就**一个字节都不
  启动**（不清 marker —— 清了旧任务的检查会变成 `missing`），答复走拒绝口径
  （`blocked` 非空 ⇒ 留痕记 `allowed=false`，不会被记成一次成功启动）。
  - **不改 marker 名字**，所以 `jmsx_bg_check` / `jmsx_bg_cancel` 的参数与五态语义
    完全不变；新东西只有 `bg_start` 多了一种「没启动」的结局。
  - 判据里带上「`.rc` 不存在」是为了不留后遗症：`.rc` 在 ⇒ 那个任务早已结束，
    残留的 `.pid` 只是历史 ⇒ 照旧清掉重开。默认路径（`/tmp/jmsx-bg-<纳秒>.log`）
    从不复用，所以**不传 `path` 时这条分支永远不命中**。
  - 判据的细节：pid 必须是十进制（`-1` / `0` / `00` 都是 `kill -0` 会「成功」的值 ——
    信号分别发给全体进程 / 本进程组，不挡住就会永久 BUSY 且 cancel 也救不了）；存活判定是
    `kill -0` **或** `ps -p`（前者对「属于别的用户的活进程」返回 EPERM，与「不存在」在
    shell 里分不开 —— 只看它会把这个方向判反）。
  - 拒绝是**一次真实执行**之后才下的结论：判定要跑一行只读 shell 在资产上（开了一次会话），
    所以拒绝答复带一句 note 说明「有一行 shell 跑过、没有启动任务、没有动 marker」，
    免得读留痕的人把 `allowed=false` 读成「这台机器上什么都没发生」。
  - ⚠️ 代价明说：pid 被系统回收给无关进程时，会**误拒**一次启动（一次摩擦，
    换个 path 即可）；反方向是两个任务的退出码互相覆盖（错答，且无法事后分辨）。

### 修复
- **收窄** 0.20.0 登记的 `jmsx_bg_start` marker 身份缺口（原条目建议的第二种修法：
  「Start 时发现同一路径的 `.pid` 仍存活就拒绝启动」）。⚠️ 是**收窄**不是关闭 ——
  剩余窗口（并发启动 / cancel 与 start 并发）如实写在上面的「已知缺口」里。
  红绿已验：同一组测试放到 0.20.0 的 `bg.go` 上跑，结构断言编译不过
  （`parseBgStartOutput` 不存在），行为探针的答复是 `started`（在飞任务的路径被直接覆盖）。
## [0.19.0] - 2026-12-07
### 变更
- **oekit 依赖矩阵升级到当前 BOM**：pkg v0.71.0 / concurrency v0.43.2 /
  logx v0.15.0 / network v0.14.2；共用底座抬到 kit v0.15.1。随车吃掉的
  修复包括 sshx 重连退避与 `retry.SaturatedBackoff` 单源、`DelayHint` 不再
  叠加客户端抖动、tarx/shellx/pathx/timex 的近期修复。
- 依赖图随 kit 抬到 bootstrap v0.9.1 / core v0.22.0 / kitex v0.11.1 /
  metrics v0.4.3（均为间接依赖）。
- **guardx/tools 回落到 kit/mgmt 的同一地板**（v0.23.4 / v0.13.4）：此前
  exec 单独用 v0.30.0 / v0.17.0，导致两个面的风险分类表与脱敏词表分叉
  （exec 会把 `public_key` 这类键误掩，且 READ/MODIFY 判定与 mgmt 不一致）。
  现在三仓用同一套分类器与脱敏。

### 新增
- **留痕文件带 append-only 哈希链**（来自 kit v0.15.x）：每行新增
  `prev_hash`/`hash`，`--doctor` 的 `audit_trail` 检查会验链，断链报
  `fail` / `broken-chain` 并给出文件与行号。旧的无链文件不报假警。

### 修复
- **哈希链修复批**（独立审阅发现，随 kit v0.15.1）：非法 UTF-8 先归一再
  算哈希；末行半写只在文件新鲜时豁免；轮转失败写 `.stopped` 标记让
  doctor 报 `stopped`；读预算跳过文件报 `warn` 而不是 `ok`；首次打开/
  轮转重开失败后的恢复不再 panic。
- 无工具行为变更；工具数仍是 19（无 REST 凭据时 18）。
## [0.18.2] - 2026-12-05
### 新增
- **`jmsx_inventory` 支持 `connectivity` 过滤**：按堡垒机上次连通性检查的状态筛
  （`ok` / `err` / `-`），与 `platform` / `search` 同一套语义。`connectivity=ok`
  是 sweep 前最实用的短名单；⚠️ 状态只反映**上次检查**，要现场结论用
  `jmsx_reachable`。

### 修复
- **演练的 `pooled_hosts` 不再恒为 0**：`Pool.Holds` 现在与会话用同一个账号
  解析来拼池 key —— 此前用调用方原样传入的 `account`，不传时是空串，与池里的
  `资产ID|登录名` 永不匹配，于是刚跑完一轮 sweep、演练仍说「0 台已连接」。
  池里根本没有该资产时直接答 false，不会为了这个答案逐台拉账号清单。
- **资产连不上不再报 `exit 0` 假成功**：koko 连不上资产时把错误写进会话并以
  exit 0 收尾（它没有调用 `sess.Exit`），过去会被记成成功、命令根本没在那台
  机器上跑过。实测有两种文案：代理资产的 `new ssh client failed: …` 与直连资产
  裸的 `dial tcp …: connect: connection refused`（koko 直连分支不包前缀）。
  令牌后端现在按 koko 错误的**行首**特征识别（`grep` 里引用同词不会误判），再发
  `echo JMSX_ASSET_ALIVE` 探针消歧（命令自身输出恰好长得像错误、或探针无法确认时
  也不会把结果说成成功）。投递状态是 `maybe_sent` 而不是 `not_sent`：命令已到
  koko，且那个 exit 0 是 koko 的、无法证明命令没跑 —— 有副作用的命令不要盲目
  重放，先核实。`jmsx_reachable` 因此不再对这类资产给假绿灯；`jmsx_put_file` /
  `jmsx_get_file` / `jmsx_relay` 的写入路径同样识别。
## [0.18.1] - 2026-12-04
### 新增
- **Octop 接入**：新增 `docs/OCTOP.md` 与 `integrations/octop/` —— 自定义 MCP
  连接器（stdio / streamable_http）、`kind: skill` 插件、私有市场素材，以及用
  Octop 同款 Python MCP SDK 做的 stdio/HTTP 互操作验证脚本。

- **AI 客户端接入**：新增 `integrations/` 客户端矩阵与 `install.py` / `verify.py` /
  `build.py` / `test_integrations.py` —— ZCode、MiniMax、CodeBuddy、Qoder 的 MCP
  配置与插件/技能包，WorkBuddy / 豆包工作的 HTTP 连接器与技能包，以及通用
  stdio/http 模板。ZCode 本地市场已在本机试装并清理；CodeBuddy 本地市场在隔离的
  `CODEBUDDY_CONFIG_DIR` + 临时 HOME 下 `add`/`install` 实测通过（环境已清理）。
  两仓插件与市场均通过 `zcode plugins validate`。
## [0.18.0] - 2026-12-04
### 变更
- **TUI 不再静默以第一个账号（可能是 root）运行**：新版 koko 在资产有多个具体
  账号且调用方未指定时拒绝自动选并列出账号；动态账号（`@INPUT`/`@USER`/`@ANON`）
  不再自动选中；TUI 从连接横幅写回实际账号；旧面板点名账号只做核对。
- **审批记忆的 key 加入账号**：一次为 `ops` 授予的确认不再能复用给 `root`。
- **降级到 TUI 时携带令牌路径解析出的账号**（此前会丢失）。

### 新增
- **新版 koko（`Opt>` 落地页）支持**：握手自动识别新版界面 —— 资产与账号都按
  表格行号选择，连接后按连接行的 `@地址` 核对身份；搜索带重试、同名资产/账号
  歧义与动态账号直接拒绝，旧资产面板继续支持。真实抓屏固件
  `testdata/tui-v5-selection.txt`（账号显示名已脱敏）+ 假 koko 走查测试覆盖。
- **账号选择**：所有开会话的工具新增可选 `account`（用户名/显示名；令牌路径也收
  UUID）；`jmsx_relay` / `jmsx_relay_dir` 用 `source_account` /
  `destination_account`。`jmsx_run` 的 `BatchResult` 新增 `account`（实际登录名）。

### 修复
- **`jmsx_relay` / `jmsx_relay_dir` 在没有 REST 凭据时不再 panic**：先按
  「relaying needs the connection-token backend」拒绝（`ErrTokenUnavailable`，
  什么都没发出去），不再空指针崩溃；`resolveAsset` 本身也补了 nil-API 门，
  未来调用方不会踩同一颗雷。
- **`jmsx_bg_check` 对不存在的 path 不再报 `running`**：新增 `missing` 态 ——
  该路径上既没有输出文件也没有任何标记（从未启动，或已被 cleanup 清掉）。
  此前调用方会永远轮询一个不存在的任务。
- **窗口读 `jmsx_get_file` 不再报假警**：`offset/length` 读只回答
  `truncated=true`（这是窗口，不是损坏），不再取整文件校验和，也不再输出
  `checksum_match=false` 和「只读回 N 字节」的误导性 warning；整文件读的
  校验语义不变。
- 新版 koko 的 shell 就绪判定不再被资产备注里的 prompt 样文本误触发；连接行解析
  跳过表格行、支持带空格的显示名与 `地址:端口` / `地址:~` 的右边界。
## [0.17.0] - 2026-12-01
### 新增
- **后台命令可取消**（借鉴 kael）：新工具 `jmsx_bg_cancel` —— 按 `.pid` 标记
  `kill -TERM` 整个进程组（setsid 后该 pid 即进程组组长），5 秒未退报
  `still_running`（不假设已死）；早已结束不动它的 `.rc`（`already_finished`），
  老任务无 `.pid` 报 `no_marker`。它是机器上的写（杀活进程）⇒ **无条件
  `confirm=true`**，与 `jmsx_put_file` 同档。`jmsx_bg_start` 相应落三个标记：
  `.pid` / `.started` / `.cancelled`（随重跑清理），答复新增 `pid_marker` 字段。
- **bg 五态对齐 kael**：`jmsx_bg_check` 的 `state` 是 `running` / `success` /
  `error` / `cancelled` / `timeout` —— `.cancelled` 最优先判定，协议层的
  `FINISHED` 由解析层按退出码映射成 success/error，`timeout` 支只在
  `JMS_BG_TTL>0` 时存在。`RUNNING` 分支永不删文件的纪律不变。
- **审批记忆**（借鉴 kael Approval）：同一台资产上**同一条命令**的
  `confirm=true` 在 `JMS_APPROVAL_MEMORY_TTL`（默认 10m）窗口内可复用 ——
  六个条件确认门接入 `policy.Memory`；命中与授予都写进答复的 `note`
  （免确认**不免留痕**）。⚠️ `dry_run=true` 的排练**不授予**记忆（零副作用）。
- **超时回执带部分输出**（借鉴 kael 回执超时）：命令撞上工具超时时，
  答复是 `execution_state_unknown` + 已产出输出的 4KiB 尾部 —— 不猜、不装成功；
  `maybe_sent` 分类不变（可能还在机器上跑着的仍绝不重放）。
  ⚠️ **连接令牌后端专属**：TUI 兜底路径仍是旧形状（`maybe_sent` + 400 字节屏幕尾）。
- 新环境变量 `JMS_APPROVAL_MEMORY_TTL`（默认 10m，`0` 关闭）与 `JMS_BG_TTL`
  （默认 `0` 不启用；需 `>=1s` 才有效，亚秒值截断为 0 会立即 timeout）。

### 变更
- **依赖全面升级**（oekit / oagentkit 11 项）：`oekit/pkg v0.44.0 → v0.52.0`、
  `oekit/network v0.10.1 → v0.11.2`、`oekit/concurrency v0.33.0 → v0.38.1`、
  `oekit/logx v0.9.2 → v0.11.0`、`oekit/bootstrap v0.7.6 → v0.7.13`、
  `oekit/core v0.14.2 → v0.15.4`、`oekit/kitex v0.7.18 → v0.8.3`、
  `oekit/logx/kitexlog v0.1.11 → v0.1.12`、`oekit/metrics v0.3.0 → v0.4.1`、
  `oagentkit/guardx v0.23.4 → v0.28.0`、`oagentkit/tools v0.13.4 → v0.15.0`。
  **红利**：`oagentkit/tools` 的 bashguard 分类收紧随升级自动流入 kit 的风险
  分类器（少量以前漏判的命令现在会判成 DANGEROUS 要 `confirm=true`）——
  方向是更安全，属预期行为变化；`restore-go-modcache.sh` 清单已同步。
- **依赖再升级一轮**（oekit / oagentkit 10 项）：`oekit/pkg v0.61.5 → v0.65.0`、
  `oekit/network v0.11.2 → v0.14.0`、`oekit/concurrency v0.38.1 → v0.42.0`、
  `oekit/logx v0.11.0 → v0.14.0`、`oekit/bootstrap v0.7.13 → v0.8.0`、
  `oekit/core v0.15.4 → v0.21.0`、`oekit/kitex v0.8.3 → v0.10.4`、
  `oekit/metrics v0.4.1 → v0.4.3`、`oagentkit/guardx v0.28.0 → v0.30.0`、
  `oagentkit/tools v0.15.0 → v0.17.0`。本仓 BREAKING 面为零（未用
  `pkg/config`〔v0.65 已删〕、`container.Queue`、ratelimit、wsutil、mq v1）；
  `restore-go-modcache.sh` 清单逐版本同步。
- **框架能力收编**：屏幕尾截断收编 `stringx.LastN`（手写 rune 循环删除）、
  传输诊断截断直用 `stringx.FirstN`（删别名 `truncStr`）、账号匹配与
  「no account」报错抽 `findAccount` / `accountListError` 单源（TUI 预检与
  令牌选号两份拷贝合一，措辞逐字不变）—— 此三项生产行为零变化；serve 入口
  两处裸 `Fprintf` 收编 `logx.Error/Warn`，**stderr 从纯文本改为结构化 JSON**
  （仓内零消费方；`faces.Run` 失败路径仍走原 stderr 参数）。
- **三处时间源收编 `timex.Clock`**（pkg v0.64 新原语）：审批记忆、后端记忆、
  连接池（lastUse 写入 / reaper 空闲判定 / sweep ticker / 状态上报走同一个
  时钟）——生产缺省 `SystemClock`，行为零变化；测试换 `clocktest.FakeClock`，
  过期用例不再真 Sleep（CI 卡顿不再是 flake 来源）。
- **底座升到 kit v0.14.0**（与管理面同步）：接入只读模式安全修复 #38 ——
  `JMS_READ_ONLY=1` 下条件写工具在 registry gate 直接被拒（此前 guardx
  白名单短路可直达 handler）；`TestApprovalMemoryDoesNotBypassReadOnlyMode`
  改钉新拒绝位置。⚠️ **行为翻转**：`jmsx_collect` / `jmsx_collect_multi`
  此前在只读模式下经白名单短路**实际可用**（文档曾承诺「只留采集与清单」），
  现在与其余写工具一样被拒 —— collect 承载调用方命令，是命令执行器不是
  读取器（policy 表与 kit 只读矩阵本就这么判）；`docs/CONFIGURATION.md`
  与 `AGENTS.md` 已同步为实际保留集合（读类七个）。
- **工具数 18 → 19**（无 REST 凭据时 17 → 18）：新增 `jmsx_bg_cancel`；
  `jmsx_inventory` 仍只在有 REST 凭据时注册。文档（README / AGENTS.md /
  CONFIGURATION.md / KOKO-NOTES.md）与 skills 工具表同步。
## [0.16.1] - 2026-11-12

> 说明：本段内容随 v0.16.1 首次发布。v0.16.0 tag 仅为依赖地板标记（无 release
> commit、无 GitHub release），其内容即本段，未单独发布。
### 新增

- **K8s 配方：跳板机 kubectl 路径**（#30）：`skills/jms-exec-ops/references/
  k8s-kubectl.md`——K8s 平台资产开不出 shell，跳板机 kubectl 是接入路径
  （链路 2026-11-11 经 home-k8s-2 全链路实测全绿：exit 0、全输出、留痕在案；
  首调慢是链路抖不是坏，冷开实测 17.7s）。配方带巡检/排障的命令表与分类器
  对照（kit#28/#29/#31 落地后的档位，2026-11-12 对分类器实测）、多集群/多机
  跑法、SA token + view 级 RBAC 的凭据链配置法；SKILL.md 工具表与描述同步，
  `jmsx_reachable` 的 description 写明 K8s 资产答 reachable=false 不是绿灯
  （swagger 已随 `gen-openapi.sh` 再生成）。

### 修复

- **多机工具与 jmsx_run 的 dry-run 现在也说「为什么」**：`jmsx_exec` 的演练
  早已带审批记忆的 note（命中/授予说明），其余四个工具（run / exec_multi /
  collect / collect_multi）的演练却只填干巴巴的 "dry run" —— 同样一次记忆
  命中，exec 解释原因、它们不说。现在统一：note 有了就用 note。
- **拨号重拨收编 `sshx.DialWithPolicy`**（network#125）：删掉手写的重试循环
  与失败分类函数；`JMS_KOKO_DIAL_RETRIES=0` 的「关掉重拨」语义显式旁路裸
  Dial（上游把 ≤0 提升为默认 1 次，0 会被吃掉——verifier 收编审阅抓出）。
  预算跨尝试共享，重拨不再把超时放大 2 倍。
- **超时回执的 4KiB 截断落在字符边界**：字节下刀可能切碎多字节 UTF-8，
  现在剥掉续字节，诊断输出从完整字符开始。
- **审批记忆的过期条目在授予时顺手清扫**：map 不再随授予次数单调增长。
- **K8s 平台资产的会话在开出之前拒绝**（#29）：对 `platform=Kubernetes`
  的资产，连接令牌签得出、koko 也认令牌登录，但 koko 拒 exec 通道——命令
  类工具（exec / run / collect / exec_multi / collect_multi）拿到的是
  「exit 0 + 空输出」的假成功，agent 会误读成「机器上没有这个输出」。现在
  resolveAsset 的三个会话入口（自有连接、池连接、TUI 前检）都在签令牌与
  拨号之前按平台拒绝：错误带类型（`ErrK8sAssetNoShell`）与跳板机 kubectl
  的指引，`delivery=not_sent`（重试安全）。⚠️ 平台拒绝**不是**
  `ErrTokenUnavailable`——PTY 兜底对同一台资产只会漂移得更难读（同实测：
  有时打印集群报错，有时静默断），兜底不得接管；传输/后台工具走同一会话
  层，一并诚实拒绝。平台名大小写不敏感认 Kubernetes / k8s 缩写；空平台名
  （没解析出来）不拒——门在证据上拒绝，不在证据缺席上。
- **jmsx_reachable 对 K8s 资产报诚实不可达**（#31）：前置检查工具此前对
  K8s 资产报 `reachable=true` 的假绿灯（探测命令「跑成功」，输出其实是
  koko 的拒绝文案），agent 看到 true 就投整批任务、整批假成功。现在答复
  是 `reachable=false` + `error` 指引跳板机 kubectl + `delivery=not_sent`
  ——仍是工具的一次正常返回（前置检查的职责是报告，不是拒绝调用）。不另
  加 `shell_capable` 字段：reason 在 error 里说得清，契约不必为它长一格。

### 依赖地板

- **jumpserver-kit v0.12.5 → v0.13.0**（risk 门八个漏判缺口的分类器随新底座生效；
  k8s-kubectl 配方的分类器对照表按 v0.13.0 口径）。配套地板：`oekit/concurrency v0.33.0`、
  `oekit/network v0.10.1`、`oekit/pkg v0.44.0`、`oekit/bootstrap v0.7.6`、`oekit/core v0.14.2`、
  `golang.org/x/crypto v0.59.0`（go get -u 全量追平，2026-11-12）。
- **钉回**：`oagentkit/guardx 钉在 v0.23.4`（与 jumpserver-kit 同一口径——v0.24.x 带掩码/脱敏回归）。
- `script/restore-go-modcache.sh` 的 MODULES 清单按新 go.mod 全量重生成（102 条，
  `TestTheDependenciesArePinned` 门禁逐版本一致）。

## [0.15.5] - 2026-11-11
### 变更

- **地板提升**：go 指令 1.26.0 → 1.27.0；`go get -u ./...` 全量升级
  （含底座 jumpserver-kit v0.12.4 → v0.12.5——带上 risk 门四个漏判修复），
  restore-go-modcache.sh 清单与 go.mod 逐版本同步（三方一致守卫盯着）。
  无破坏性升级：guardx/tools 随底座钉住的 v0.23.4 / v0.13.4 走（indirect）。

### 修复

- **commandTimeout 在乘法之前钳位**（#27）：`want` 是 64 位 int，
  `time.Duration(want) * time.Second` 回绕——9223372037 变负值击穿
  「max 600」钳位（负数不满足 `>`），轮询循环首次判断即超时，留痕却写
  「命令可能仍在机器上运行」；18446744074 回绕成 290ms 正值，钳位看着
  生效实际四分之一秒掐断。上限收进 commandTimeout 单点（乘法之前），
  run / collect / file 六处无自带钳位的调用点一并受益；exec.go 的旧钳位
  删除（已死代码）。jsonschema tag 无法承载 `maximum`（SDK 只读 description，
  `WORD=` 前缀直接报错），入参校验期拦截不可行，靠单点钳位兜底——守卫
  测试钉住溢出点两侧。
- **base64 传输路兑现三条自述保证**（#26）：照抄 channel 路已经做对的
  两步——`readlink -f` 先解析符号链接（写到链接的真身，`current ->
  release/v1.conf` 的发布布局不再被换成普通文件）；base64 解到目标的
  同级临时名后 `mv -f` 改名就位（同级=同文件系统=原子）；开场的 `rm -f`
  只清 /tmp 中转原料，**绝不预删目标**——传输中途失败留下的是完整的旧
  文件而不是空缺。守卫测试读假后端录下的命令序列：不含对目标的删除、
  含一次 sibling→target 的 mv、块失败/解码失败/改名失败都清理中转物。
## [0.15.0] - 2026-11-09
### 新增
- **issue 批收编第三轮**（ee67ddf + 增量修复）：`jmsx_bg_check` 加 `cleanup=true`
  （FINISHED 后就地清掉输出与退出标记，还在跑拒清，机器侧自证 REMOVED 才报
  cleaned）；`jmsx_put_dir` 加 `dry_run=true`（本地预扫 files/bytes/skipped，
  零会话成本）；`jmsx_relay_dir` note 补 bytes 语义；get_dir 流超时按远端树
  规模放大（`du -sk` 探测）；get_dir 失败回滚半棵树；执行面专用凭据槽
  `JUMPSERVER_EXEC_TOKEN` + doctor credential 行（#14）。
- **`jmsx_bg_check` 的 cleanup 要 `confirm=true`**（增量）：删机器上的文件是
  写——只读模式整个停用该工具（能删东西的工具不进只读目录），没带 confirm
  拒这次调用（拒在开会话之前，risk/blocked 随 BgCheckResult 走）。

### 变更
- **`jmsx_put_dir` 的流截止时间放大第一次真正生效**（增量）：上一版在 tar
  协程起跑后读流中计数——写端在无缓冲管道上阻塞在第一个条目上，计数恒
  ≈0。底数改用先行的 `PrescanDir` 预扫（与 dry_run 演练同源）。
- **get_dir 失败报告不再吞根因**（增量）：本地解包与远端流两侧都坏时
  `errors.Join` 两个都带上——超时（maybe_sent）与断链不再被
  unexpected EOF 拍平掉。

### 修复
- **`jmsx_bg_check` 恒报 RUNNING 的 P0**：探测命令把 `.rc` 后缀拼了两次，
  机器上探测的是永远不存在的 `p.rc.rc` ——后台任务的状态检查从上线起就没
  工作过（本仓与并行会话各自独立发现，ee67ddf 已修）。
- **PutDir 流失败泄漏 tar 协程**（增量）：RunInput 失败时关读端放写端出来，
  不再每次失败上传漏一个协程。
## [0.12.0] - 2026-11-06

### 新增

- **`jmsx_put_dir`：整目录上传**（工具数 15→16）。本地目录打成 tar 流、走执行
  通道的 stdin 一次传完（远端 `tar -xf - -C 目标目录`），不再是一个文件一次
  调用。语义是**合并**：同名覆盖、远端已有条目保留；要整树镜像先清目录再传。
  需要令牌路径与远端有 tar——TUI 屏幕路径如实报错，不降格成慢的假方案。

### 变更

- 底座抬 v0.8.1（网关 `ListSubQuery` 等）。

## [0.11.0] - 2026-11-05

### 变更

- **IDL 摊平**：`idl/jmsexec/` → `idl/`（单词汇仓不再多一层目录）。包名由全目录
  一致的 `namespace go jmsexec` 命名，入口仍是 `jmsexec.thrift`；生成物
  `biz/model/jmsexec/` 零变化，工具的契约形状与对外行为不变。
- `script/gen-idl.sh` 的入口推导改问文件一致声明的 `namespace go`，不再取目录名
  （平铺的 `idl/` 目录名不命名任何包）。

### 新增

- 契约命名守卫（底座 v0.8.0）认**两种布局**：平铺 `idl/`（单词汇仓）与嵌套
  `idl/<pkg>/`（多词汇仓），并首次有了仓内夹具测试（7 场景）与变异脚本
  `mutate-naming-guard.py`（6/6 变异被杀，边界登记在案）。

## [0.10.0] - 2026-11-05

### 变更

- **屏幕解析深度优化**（TUI 热路径，实测）：scanNumbered 每候选的三遍正则收为单遍
  子匹配索引、每行的三次 fmt.Sscanf 换 strconv.Atoi、行切分 Split→SplitSeq；
  每次全量扫描的分配 35940 → 16862（-53%），耗时约 3 倍速。新增
  screen_bench_test.go 基准钉住 per-scan 成本。
- 危险命令分类随底座 v0.7.0 变严：`sudo -n rm -rf /x`、管道后半、`$(...)` 里的
  rm 现在判 DANGEROUS 并要求确认——此前这些是 MODIFY，门禁无声。日常命令探针零误伤。
- 资产解析随底座改翻页：分页部署上窗口外的资产不再被报成"不存在"。

### 修复

- 翻页中途失败随底座改报错（曾是静默截断的"全量"）。

## [0.9.0] - 2026-11-05

### 修复

- **连接池 TTL 报告失真**：`jmsx_pool_status` 与 `--doctor` 此前报编译期常量 2m，
  实际生效值来自 `JMS_POOL_TTL`（新增 `Pool.TTL()`）；操作员改配置后不再读到旧数字。
- **无连接池部署丢失 TUI 回退**：`openOwnConnection` 对 koko 拒签令牌登录的错误
  现在与 `dialPooled` 一样包上 `ErrTokenUnavailable`——同一拒绝，有无连接池行为一致。
- `jmsx_pool_status` 恒假的 `Backend == nil` 判断移除；TUI 握手失败文案
  "after 5 confirms" 更正为 6。

### 变更

- **判定词汇收编为单一写法**：六个工具的演练/被拒答复改用底座的
  `render.FillRehearsal`/`FillRefusal`（见 kit v0.6.0），字段拼法不再各写各份。
- **worker 池统一为 `runSweep`**：`jmsx_exec_multi` 内联的 jobs/GoSafe/WaitGroup 池与
  `runAcrossAssets` 合并为一个带显式选项（stop_on_error / feed 预算 / 空资产跳过）的
  `runSweep`；顺带移除只写不读的 `firstErr` 死标志。
- **配置装载走底座 `confload`**：三段式读档、HTTP/RPC 拒绝文案、密码/OTP 回退收编。
- **audit limit 复述走底座 `audit.EffectiveLimit`**，本地副本删除。
- **大文件拆分（行为不变）**：koko.go（1467→883 行）拆出 screen.go（屏幕解析纯函数）；
  token.go（1284→839）拆出 mint.go（铸 token 与错误分类）；biz/handler/transfer.go
  （1100 行）按域拆为 run/file/bg/collect/sweep/pool 六个文件 + 调度器。
- 死代码清理约 120 行（不可达分支、零调用函数与字段、纯转发包装）。

## [0.8.0] - 2026-11-05

### 新增

- **kitex RPC 面（第三张脸）**：其他服务可经 thrift 同步调用本面的工具——
  `JMS_RPC_ADDR`（kitex 监听地址）+ `JMS_RPC_TOKEN`（逐调用凭据；ADDR 配了
  TOKEN 缺 ⇒ 启动即拒，与 HTTP 面同一纪律：没有「不开认证」模式）。调用语义与
  stdio/REST 逐字同构：同一道门禁、同一套确认、同一份留痕（caller=`rpc`），
  拒绝与失败是 is_error **答案**不是传输错误。契约在底座（kit 的
  `idl/jmsrpc` + `kitex_gen/jmsrpc`），生命周期在底座 `pkg/faces`。
- **启动模型**（`serve` 子命令）：`serve`（无参）= stdio MCP + 配置了地址的面
  ride-along；`serve http` = 只 HTTP；**`serve rpc` = 只 kitex**（新）；
  **`serve all` = HTTP+RPC 常驻**（新；两者都没配拒绝启动；不含 stdio——常驻
  进程的管道那头没人）。常驻模式组合在 `oekit/bootstrap` 上（信号、逐资源
  关闭预算）。

## [0.7.0] - 2026-11-04

### 变更

- **列表样板收编到底座 `render.ListSpec`**（`jmsx_inventory` 的资产信封）：列表信封的
  形状只有一份（filter → map → sort → truncate → count，`total` = 匹配数，截断才报
  `truncated`）。
- **演练收编**：「这命令会不会跑、缺什么」的判定与措辞收编到 `risk.Rehearsal`（两个面
  唯一源）—— `blockedCommand` / `rehearsal` 不再各自拼那句话；本面措辞逐字不变。
- **入口层收编**：`cmd/serve/http.go` 删除，serve 生命周期（listen / 后台 serve / 信号 /
  5s 优雅关闭）交给底座 `httpapi.Run`；`cmd/tools` 的表格循环交给 `reg.CatalogueTable`；
  `openapi_test.go` 缩为一次 `testsupport.CheckOpenAPI`（守卫身两仓一份）。
- **日志措辞统一到共用生命周期**（行为变化）：stdio 失败行
  `jumpserver-exec: server failed: …` → `jumpserver-exec: serve: …`；`serve http` 缺地址
  的提示改为 `serve http needs an address to listen on — JMS_HTTP_ADDR, …`；HTTP 面
  后台失败行不再带服务前缀（`http: …`）。
- **底座升 `jumpserver-kit` v0.4.0**。

### 修复

- **`jmsx_inventory` 的计数口径**（收编时暴露）：`total` 原先报**未过滤**的行数（现在 =
  匹配数）；`truncated` 原先「被过滤掉」即为真 —— 这个列表从不截断，现在恒 `false`。

## [0.6.0] - 2026-11-04

### 变更

### 新增

- **HTTP API 面（REST + MCP over streamable HTTP）**：同一份工具目录的第二个面，
  与 stdio **共用同一个注册表** ⇒ 同一道风险门禁、同一套确认语义、同一份留痕
  （HTTP 面不是后门：stdio 拒的，这里一样拒）：
  - 路由：`GET /api/v1/health`（**唯一**免认证，只报名字 / 版本 / 只读与否 / 工具数）、
    `GET /api/v1/tools`（目录：风险、确认要求、入参 / 出参形状）、
    `POST /api/v1/tools/{name}/invoke`、`/mcp`（MCP over streamable HTTP）。
  - 认证：Bearer 令牌（`JMS_HTTP_TOKEN`，常量时间比较）；**没有「不开认证」模式**
    （`JMS_HTTP_ADDR` 有、`JMS_HTTP_TOKEN` 无 ⇒ 启动即拒）。
  - **结果的读法与 stdio 逐字相同**：拒绝、失败、入参不合形状一律 HTTP 200 +
    `is_error=true`；请求本身坏才 400，没有这个工具才 404。
  - 两种跑法：`serve`（默认，stdio）配了 `JMS_HTTP_ADDR` **顺带**开 HTTP；
    `serve http` 只开 HTTP，长跑到信号（当服务部署用这个）。
  - 留痕的 `client` 列记 **`rest`**（HTTP 面认证的是令牌不是人，不记「alice」）。
- **OpenAPI 契约**：`swagger/openapi.json` 由 `tools openapi` 生成
  （`./script/gen-openapi.sh`，产物入库，生成不需要任何秘密），与 MCP 工具目录**同源**
  （入参 = Go 类型派生，出参 = `idl/` 契约生成物）。⚠️ 契约文档**恒渲染完整 15 个工具**
  （`router.NewContract` 桩 client）—— `jmsx_inventory` 注册与否看 REST 凭据，
  而签入的契约不能随生成机器的环境变（`tools` 列表的行为不变，仍按实际注册数）。
  守卫 `openapi_test.go` 拿签入的文档与再生成的**逐字节**比对（含版本号）；
  「这道守卫会红」由 `script/mutate-swagger-guard.py` 机械证明（对照 + canary + 4 条变异全红）。
- 新环境变量 `JMS_HTTP_ADDR` / `JMS_HTTP_TOKEN`（见 docs/CONFIGURATION.md §3.9）。
- **底座升 `jumpserver-kit` v0.3.0**：`pkg/httpapi`（REST + MCP over HTTP，两面共用
  同一注册表）、`pkg/reg` 的 schema 捕获与 `CallTool` / `StreamableHTTPHandler`。

### 修复

## [0.5.0] - 2026-11-04

### ⚠️ 更名（breaking）

- 项目名去掉 `mcp`（本服务不止 MCP——接下来同时提供 HTTP API）：
  - **`jumpserver-mcp-exec` → `jumpserver-exec`**（本仓）
  - `jumpserver-mcp` → `jumpserver-mgmt`
  - 底座 `jumpserver-mcp-kit` → `jumpserver-kit`（**v0.2.0**，模块路径
    `github.com/yi-nology/jumpserver-kit`）
- 接线影响：`go install` 路径变为 `github.com/yi-nology/jumpserver-exec@latest`，
  二进制名 `jumpserver-exec`；本机 MCP 配置里的 `command` 指向的运行时目录变为
  `~/.local/jumpserver-exec-runtime/<时间戳>/`（发布脚本同一套规矩）。
- GitHub 仓名同步更名（旧 URL 自动跳转）；历史条目里的旧名已统一改写为新名，
  旧 → 新映射以本条为准。
- 本次只动名字，工具面（15 个工具）与行为不变。

## [0.4.4] - 2026-11-04

### 修复

- **`--version` 报的版本号抬到 0.4.4**：v0.4.3 发版时 `main.go` 的 `Version`
  常量忘了跟着抬（仍报 0.4.2）⇒ 被 `TestTheVersionMatchesTheTagItWasBuiltFrom`
  逮住。⚠️ v0.4.3 的 tag 已推送、不可移动 ⇒ 这一版补发；装了 v0.4.3 的用户
  `--version` 会看到 0.4.2，以本版为准。

## [0.4.3] - 2026-11-04

### 变更

- **底座抬到 v0.1.9**：凭据守卫第二轮补齐（独立审阅的 3 条跟进项 + 漏报）：
  - **豁免标记改锚定识别**：散文里**提到**标记的行不再豁免下一行（文档不再
    自造盲区）；裸标记行（无注释前缀）也不是标记。整行标记豁免下一行、
    行尾注释标记豁免当行。
  - **补漏报形态**：Go 短声明 `:=`、URL 内嵌凭据、URL 查询串参数（JWT 形态）、
    空白分隔（`.netrc`）、无后缀文件的 PEM 嗅探（`id_rsa`）、已知名字变体
    （`Dockerfile.prod`）。缩写键名改分隔符边界后缀（`MY_TOK`/`api-tok` 命中）。
  - **URL 值判定收紧**（URL 凭据字母表）⇒ 守卫扫自己仓零误报。
  - 变异 12→24 条，自证 24/24 全被测试杀掉。

### 新增

### 修复

## [0.4.2] - 2026-11-04

### 变更

- **底座抬到 v0.1.8**：上一版（v0.1.6）的凭据守卫**抓不住它要防的那件事**
  —— 独立审阅把归档仓历史里**真实带令牌的那几个文件**原样喂给守卫，结果是
  **0 命中**。⇒ v0.1.8 补齐了判据：缩写键名（`TOK`）、位置参数
  （`env.setdefault("K", "…")`）、shell 默认值（${K:-…}`）、JSON
  成员，以及**非十六进制**的凭据（base64 形态的密钥 / GitHub PAT / AWS secret）。
  ⚠️ 缩写键名用的是守卫自己的**窄名单**，刻意**没有**进 `pkg/redact` 的词表 ——
  那张表决定留痕记什么、答复掩什么，加词会改变另外两条路径的行为。

### 新增

### 修复

## [0.4.1] - 2026-11-04

### 变更

- **底座抬到 v0.1.6**（多了明文凭据那条守卫的机械）。

### 新增

- ⚠️ **明文凭据不许进仓**（守卫体在底座 `pkg/arch/credential.go`，本仓的入口是
  `internal/arch/execution_test.go` 里那条
  `TestThePlaintextCredentialsAreNotInTheRepository`）：
  - **动机**：本机一个未推送远端的归档仓，其 git 历史里明文躺着一枚堡垒机
    **admin 用户的 PrivateToken**。三个公开仓全历史 **0 命中**（公网没有它），
    但它是被人**手工翻历史**才发现的 —— 构建抓不到它，因为脚本里的凭据是
    一个完全合法的程序。
  - **判据是「形状 + 语境」两半**（形状说「这可能是秘密」，语境说「它本来
    就是一个凭据」）⇒ `.github/workflows/` 里每个 commit SHA pin 不会被误伤。
  - **行级显式豁免**：`jms:allow-credential` ⇒ 豁免当行，且**每一处豁免
    都被守卫列出来**。
  - ⚠️ 执行面自己**不接**任何凭据参数 ⇒ 这里守的不是「参数要脱敏」，而是
    「仓里不许躺着一个能用的凭据」。

### 修复

## [0.4.0] - 2026-11-04

### 变更

- ⚠️ **目录按 CloudWeGo hz 的标准骨架重排**：
  - **入口层搬到仓根**：`main.go` / `init.go` / `server.go` /
    `workers.go` / `shutdown.go` 是仓根那个 `package main`；
  - **`cmd/` 改成放子命令**：`cmd/serve`、`cmd/doctor`、`cmd/tools`
    是入口层 import 的**普通包**（不是各自的二进制）；
  - **`biz/` 去掉服务名前缀**：`biz/exec/` → `biz/`；
  - **数据访问层统一叫 `internal/repository/`**：
    `internal/exec/koko/` → `internal/repository/koko/`；
  - **配置挪到 `internal/config/`**（原 `conf/exec/`），
    包名 `conf` → `config`；
  - **风险表挪到 `internal/service/policy/`**（原 `biz/exec/policy/`）；
  - 补齐模板里的其余层（`pkg/`、`etc/`、`swagger/`、`deploy/`、
    `monitoring/`、`internal/middleware/`、`internal/rpchandler/`、
    `rpcx/`、`kitex_gen/`），**每一层都有自己的 README**，写着它为什么
    空、什么时候不再是空的。

- ⚠️ **`go install` 的路径变了**：
  `go install github.com/yi-nology/jumpserver-exec/cmd/jumpserver-exec@latest`
  ⇒ `go install github.com/yi-nology/jumpserver-exec@latest`。
  ⚠️ **旧路径不再存在** ⇒ 用旧命令装的人要改一次。
  release 页的二进制下载**不受影响**。

- ⚠️ **底座要求抬到 `jumpserver-kit v0.1.4`**：入口层的新布局要底座
  的守卫认（新判据 + 新增的「一个仓一个二进制」守卫）。
- 版本号 0.3.3 → 0.4.0（目录重排是**破坏性**改动 ⇒ 抬 minor；
  旧 tag 不可移动，所以只能往前发）。
- 内部包名跟着改：`conf` → `config`（`config.Config`）；
  koko 那层包名不变（`koko`），只是搬到了 `internal/repository/koko/`。

## [0.3.3] - 2026-11-04

### 修复

- ⚠️ **`checksums.txt` 里的路径带目录前缀 ⇒ 校验形同虚设**：
  实测 `v0.3.2` 的 checksums 里写的是
  `./jumpserver-exec-linux-amd64/jumpserver-exec-linux-amd64`，
  而**下载页上的资产是扁平的** ⇒ 用户在下载目录跑
  `sha256sum -c checksums.txt` 会报「文件不存在」。
  ⇒ 算哈希时读源文件，只把输出里的路径换成 basename。

### 变更

- 版本号 0.3.2 → 0.3.3。

## [0.3.2] - 2026-11-04

### 修复

- ⚠️ **`v0.3.1` 装出来的二进制 `--version` 说「0.3.0」**：
  版本常量忘了跟着 tag 抬，而**它不在任何测试里、也不在任何守卫里** ⇒
  没人拦。`go install ...@v0.3.1` 装到的是功能正常、但版本号说错的二进制。
  ⇒ 版本常量抬到 `0.3.2`，并加一道守卫（见下）。

- **新增版本守卫**：二进制说的版本必须等于**它是从哪个 tag 构建出来的**
  （`version_test.go`）。
  ⇒ 在 **tag 触发**的 CI 里它有牙齿：忘了抬版本常量 ⇒ 发版构建当场红。
  ⇒ 在 main 上它**跳过**并说明原因 —— 否则「版本号先抬、tag 后打」这条正常
  流程会把自己的 CI 弄红，守卫就会被第一个被它烦到的人关掉。

### 变更

- ⚠️ **为什么是 `v0.3.2` 而不是重打 `v0.3.1`**：`v0.3.1` 已经被 Go 的模块代理
  （`proxy.golang.org`）与校验和库（`sum.golang.org`）**收录** ⇒
  **移动或删除那个 tag 会让已经记录了哈希的版本对不上** ⇒ 用户装不上。
  ⇒ 只能往前发一个新的。

- **新增 GitHub Release**（`.github/workflows/release.yml`）：tag 触发 ⇒
  六个平台（linux/darwin/windows × amd64/arm64）交叉编译 + `checksums.txt`。
  ⚠️ README 一直写着「方式二：release 二进制（见 Releases 页）」，
  但**从来没有发过 Release** ⇒ 照着做的人下到的��� 404。

## [0.3.1] - 2026-11-04

### 修复

- **发布自检不再把「缺配置」误判成「二进制坏了」**
  （`script/publish-mcp.py`）：以前「进程退出」一律判 FAIL ⇒ 每次发布都报一个
  假红，而真坏的时候反而没人看了。
  ⇒ 现在：它**自己说了原因**地退出 ⇒ 判 OK（并把原因带出来）；
  没说话就退出（被系统杀掉 / 段错误）⇒ 才是真的起不来；
  panic 仍判 FAIL（它的话里有 `panic:` 与 goroutine 栈 ⇒ 那是崩了）。

### 变更

- **底座版本抬到 `jumpserver-kit v0.1.1`**：那一版修掉了
  「三条底座守卫其实从未执行过」的问题（`protocolLayerFile` 拿带 `.go` 的
  文件名去比导入路径 ⇒ 永不相等 ⇒ 状态词汇 / 能力监视名单 / 发行版词汇
  三条检查一条都没跑过，而守卫仍报绿）。
  ⚠️ 本仓的守卫住在底座里 ⇒ 底座发了新 tag，本仓**必须**跟着抬 require。

## [0.3.0] - 2026-11-04

首个发布。

### 新增

- **15 个工具**（没有 REST 凭据时是 **14** —— `jmsx_inventory` 只在有 API client 时注册）：
  单命令执行（`jmsx_exec`）、一次会话多条命令（`jmsx_run`）、
  采集事实（`jmsx_collect`）、多机执行与多机采集（`jmsx_exec_multi` /
  `jmsx_collect_multi`）、连通性（`jmsx_reachable`）、
  后台长任务（`jmsx_bg_start` / `jmsx_bg_check`）、
  文件传输与中转（`jmsx_put_file` / `jmsx_get_file` / `jmsx_relay`）、
  会话成本与连接池（`jmsx_session_cost` / `jmsx_pool_status`）、
  资产清单（`jmsx_inventory`）、留痕查询（`jmsx_audit_query`）。
- **确认门禁**：危险命令（真 shell AST 判定）要 `confirm=true`，
  与管理面同一标准、**同一个分类器**；写远端文件一律要确认。
- **投递状态**：每次动作都带 `not_sent` / `maybe_sent` ⇒
  **失败之后能回答「它还在那台机器上跑着吗」** ⇒ `maybe_sent` 的命令**永不重试**。
- **后台任务**：`jmsx_bg_start` 用 `setsid` 脱离会话，退出码写在 `.rc` 标记文件里
  —— 靠它区分「还在跑」和「跑完了」。
- **文件传输**：走 exec 通道的 stdin/stdout（不落本地磁盘），远端取段（`offset`/`length`）。
- **留痕查询**（`jmsx_audit_query`）：可按服务、工具、客户端、放行与否、
  **失败**、**投递状态**、时间筛。
- **共用底座**：协议层、门禁、输出契约、留痕、脱敏、风险分类、失败分类、共用词汇 ——
  在 [jumpserver-kit](https://github.com/yi-nology/jumpserver-kit) 仓。

### 变更

- ⚠️ **改名**：本项目从单体仓 `jms-mcp` 拆成独立仓 `jumpserver-exec`。
  - 二进制：`jumpserver-exec`（原来是 `jms-exec-mcp`）。
  - MCP 服务名：客户端配置里的 key 默认为 `jumpserver-exec`（部署时可改）；
    运行时目录默认为 `~/.local/jumpserver-exec-runtime/<时间戳>/`。
  - ⚠️ **留痕里 `service` 字段的值变了**：老留痕里写的是 `jms-exec-mcp`，
    现在写的是 `jumpserver-exec` ⇒ **按服务过滤时，老留痕默认匹配不上**
    （`jmsx_audit_query` 的 `service` 过滤按**新名字**筛）。
    ⇒ 查历史记录时，要么把过滤条件改成 `jms-exec-mcp`，
    要么先按时间范围捞出来再看。留痕文件本身在同一个目录里
    （目录名从 `~/.local/state/jms-mcp/audit` 改为 `~/.local/state/jumpserver-mgmt/audit`，
    见 kit 仓的 CHANGELOG）。
