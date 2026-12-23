# hs2-pilot

仅支持 macOS 上 Hammerspoon 2（HS2，`hs2`）的本地窗口工具桥：一个 Go 常驻服务（Streamable HTTP MCP + 短时 CLI）加一个内嵌的单行 TypeScript 运行层。普通用户**不需要 Node.js、npm 或 TypeScript**；不兼容旧版 `hs` 或 Lua，不提供任意 eval、shell、键盘注入或任意文件写入。

## 普通用户

### 前置条件

- macOS + 已安装 Hammerspoon 2（本机实测 `2.0.0-rc.1 (build 1488)`），二进制 `hs2` 已安装（如 `/opt/homebrew/bin/hs2`）。
- `~/.config/Hammerspoon2/init.js`（或当前配置目录的 `init.js`）中包含 `hs.ipc.start()` 并 Reload Config。`hs2-pilot` 只按 `hs2` 查找和验证二进制，绝不回退到 `hs`。
- 系统设置 → 隐私与安全性 → 辅助功能：允许 **Hammerspoon 2**。
- 支持范围：同一显示器、当前 Space、普通可调整的标准窗口。分屏目标限两个不同窗口。

### 安装与接入（Agent 可直接读 `--help`）

把单个可执行文件 `hs2-pilot` 放到固定路径（如 `/usr/local/bin/hs2-pilot`），然后按帮助首屏执行：

```bash
hs2-pilot --help
hs2-pilot doctor --json
hs2-pilot config init
hs2-pilot service install
hs2-pilot service status
hs2-pilot window list --json
hs2-pilot mcp config --json
hs2-pilot skill show
```

`config init` 在 `~/Library/Application Support/hs2-pilot/` 创建目录（0700）与配置/凭据（0600）：
- 默认 `layoutEnabled=false`、`devEnabled=false`、`notifyEnabled=false`、`previewEnabled=false`。
- 默认生成三份本地凭据文件（不打印令牌）：`inspect.token`（只读）、`layout.token`（inspect+layout）、`titles.token`（inspect+titles）。

#### 开启分屏

```bash
hs2-pilot config set --layout-enabled=true
hs2-pilot service restart
```

分屏默认使用 `layout.token` 连接同一服务的 `/mcp`。CLI 业务命令与 MCP 工具使用相同权限、串行队列和业务错误码。跨 CLI 和 MCP 恢复同一快照时，使用同一授权身份（CLI 传 `--token-file <同一 token 文件>` 或设置 `HS2_PILOT_TOKEN_FILE`）。

### MCP 客户端配置

`hs2-pilot mcp config --json` 离线输出 URL、环境变量名、令牌文件路径和配置片段，绝不输出真实令牌：

- 通用 `mcpServers` JSON（客户端支持 headers 环境变量展开时）：
  ```json
  {"mcpServers":{"hs2-pilot":{"type":"http","url":"http://127.0.0.1:17321/mcp","headers":{"Authorization":"Bearer ${HS2_PILOT_TOKEN}"}}}}
  ```
  先在启动客户端的环境中执行输出的 `shellInit`（`export HS2_PILOT_TOKEN="$(cat '.../inspect.token')"`)，合并片段后重新加载客户端。
- Codex CLI（TOML 根级配置）：
  ```toml
  [mcp_servers.hs2-pilot]
  url = "http://127.0.0.1:17321/mcp"
  bearer_token_env_var = "HS2_PILOT_TOKEN"
  ```
- 实测客户端：Codex CLI `0.180.0`（真实调用 `hs2_health` 成功）与 `modelcontextprotocol/go-sdk` `v1.9.1` 客户端。

`tools/list` 按凭据 scope 过滤，执行入口也会再次校验 scope 和配置开关。读窗口标题需 `titles` 或 `layout` scope 并显式 `includeTitle=true`/`--include-title`。服务端只监听 IPv4 `127.0.0.1`，校验 `Host` 与 `Origin`，MCP 请求全部要求 `Authorization: Bearer`。

### 常用命令与典型分屏/预览恢复

```bash
hs2-pilot health --json
hs2-pilot window list --json
hs2-pilot window focused --json
hs2-pilot screen list --json

# 先存终端（缓存候选浏览器位置与焦点），再追加浏览器，保留原焦点：
hs2-pilot layout save --window-ids <TERM_ID> --json
hs2-pilot layout save --window-ids <BROWSER_ID> --snapshot-id <SNAPSHOT_ID> --json

hs2-pilot layout split --left <TERM_ID> --right <BROWSER_ID> --ratio 0.55 --snapshot-id <SNAPSHOT_ID> --json
hs2-pilot layout restore --snapshot-id <SNAPSHOT_ID> --dry-run --json
hs2-pilot layout restore --snapshot-id <SNAPSHOT_ID> --json
```

- 快照在 `~/Library/Application Support/hs2-pilot/snapshots/<身份>/` 原子写入（0600），默认 24 小时过期，重启服务后可恢复，重复恢复幂等。
- 快照后若用户手动移动窗口、改变显示拓扑、目标跨屏/最小化/全屏/关闭，返回 `CONFLICT` 或对应原因，保留现场绝不覆盖。分屏第二步失败会回滚已改动窗口并报告 `applied/restored/failed`。
- 写入结果未知（如超时且 `outcomeUnknown=true`）时先用 `window list` 或 `restore --dry-run` 读回，不要盲重试或换入口重复写。
- 若开启 `previewEnabled=true` 且 HS2 已加载本机 `preview.js`（提供 `globalThis.__chromePreview`），可用 `hs2-pilot layout preview --action status|open|exit` 调用白名单桥接（`layout preview --action open --uri file:///... --source-tty /dev/ttysNNN`；`open` 必填 `--uri` 与来源终端本地 PTY `--source-tty`，`status`/`exit` 不接受这两项）。

### 升级与卸载

- 升级：用新二进制替换旧路径文件后执行 `hs2-pilot service restart`（`service install` 在 plist 变化时也会重新 bootstrap）。配置与快照保留。
- 卸载：`hs2-pilot service uninstall` 卸载并停止当前用户 LaunchAgent；保留 `~/Library/Application Support/hs2-pilot/` 下的配置、凭据和快照。确认不再需要后可手工删除该目录和导出的 Skill。

## 开发者

### 构建与依赖

- 仅构建/开发需要 Go（本机升级到最新稳定版 `go1.27.5 darwin/arm64`）、Node.js、npm（锁文件安装 `typescript@5.9.3`、`esbuild@0.28.2`）。运行层本身在 HS2 JavaScriptCore 中执行，不依赖 Node。
- 构建输入：随安装版 HS2 附带的 `hammerspoon.d.ts`（仓库内固定在 `runtime/types/hammerspoon.d.ts` 供可复现构建；哈希记录于 manifest）。
- `make runtime`：按锁文件安装依赖，执行 `tsc --noEmit`（禁用 Node 类型、strict），用 esbuild 打包为自包含单行 IIFE，输出 `internal/assets/pilot.js`、`manifest.json`（`bundleId` = 最终 JS 的 SHA-256）以及 `SKILL.md`、常驻通知模块 `notify-module.js`。
- `make check`：重新生成并校验内嵌产物与源码一致、运行 TS/Node 共享协议样例与单元测试、`go vet ./...`、`go test ./...`。
- `make build`：生成并检查产物后通过 `go:embed` 和 `go build` 输出单个 `./hs2-pilot`。

### 阶段验收命令

- `make test-mac`：P0 原生 IPC 与运行层、P1 窗口查询/权限/并发。
- `make test-workflow`：P2、P2-preview（`tests/preview_e2e.py`）、P3、P4、P5 工作流脚本。汇总只有 `pass`/`fail`，全部退出 0 时整体退出 0；P5 用零挂载 client 的隔离 tmux server 加常驻模块 `invokeCallbackForTest` 走真实 HTTP 回调并读回窗口焦点（无人工点击门槛），预览测试直接调 `layout preview` 并读回窗口几何（不依赖 Neovim 按键或横幅点击）。各脚本也接受自定义输出目录参数单独运行。
- `make test-memory`：默认跑完整 5 分钟纯空闲 RSS（目标中位数 ≤30 MiB）、1/5/10 客户端各 60 秒共享采样（草稿的 5 分钟每档可用 `SHARE_SEC=300` 覆盖）、10 客户端 1000 次×3 轮持续查询并记录 RSS 趋势、延迟、子进程并发峰值。可用 `IDLE_SEC`/`SHARE_SEC`/`ROUND_IDLE_SEC` 覆盖时长。报告同时记录工具、采样周期与排除项。
- `make test-release`：仅用最终二进制，在伪 HOME、无源码、PATH 无 Node 的干净环境中执行 T18/T21/T25 等发布验收（测试期间会临时切换本机 LaunchAgent 并在 finally 恢复原服务）。

### P3 API 索引与 Schema 候选

```bash
hs2-pilot api index --tools-dir ./tools   # 默认读取 /Applications/Hammerspoon 2.app/.../hammerspoon.d.ts，也可 --dts 指定
hs2-pilot api search "hs.window.forID" --json
hs2-pilot api inspect HSWindow.moveAndResize --json
```

只有 `api index` 调用本地 Node/TypeScript Compiler API（也可用 `--out` 指定索引路径，默认 `api-index.json`）。Go 只读生成的索引，搜索离线进行，声明哈希变化时返回 `stale:true` 提示重建。Schema 只对人工白名单内简单原始类型生成候选；对象句柄、回调、重载、可选参数和不明确类型一律标 `needsReview`。索引更新绝不修改公开工具的 Go 类型或权限。

### P4 隔离测试配置开发与回滚

`buildId` 是用户测试配置版本，与内嵌运行层 `bundleId` 分开管理：

```bash
hs2-pilot dev setup --test-dir /tmp/hs2p-dev --json   # 写独立 bootstrap init.js（先 hs.ipc.start()，再加载 bundle.js）、复制 src/*.ts 与单测、构建首个包并创建 dev.token
hs2-pilot config set --dev-enabled=true
hs2-pilot service restart
# 以下业务命令均经常驻服务 MCP + 串行队列执行，默认读 credentials/dev.token（dev scope + devEnabled=true）：
hs2-pilot dev capabilities --json                     # inspect scope 即可，查看构建工具/声明索引 stale/诊断边界
hs2-pilot dev build --json                            # MCP hs2_dev_build：服务端生成 buildId、固定候选路径、结构化 tsc 诊断，deployed:false 不隐式部署
hs2-pilot dev build --entry src/bundle.ts --json      # entry 必须是 devProjectDir 内相对 .ts（拒绝绝对路径、..、符号链接；--build-id/--out 已移除）
# 从 dev build 输出取 buildId：
hs2-pilot dev reload --expected-build-id <buildId> --json
hs2-pilot dev status --json
hs2-pilot dev diagnostics --after <cursor> --limit 50 --level error --stage callback --json
hs2-pilot dev events --limit 50 --type hotkey --json  # hs2_event_tail：source 区分 physical（物理按键）与 direct（直接测试触发）
hs2-pilot dev inventory --json                        # hs2_runtime_inventory：仅 SDK 登记的热键/watcher/timer 计数
hs2-pilot dev diagnose --include-state --json         # hs2_dev_diagnose：只读证据化故障定位（confirmed/hypothesis/inconclusive）
hs2-pilot dev debug export --run-id <runId> --json    # 导出脱敏、带 SHA-256 manifest 的证据包到私有 diagnostics/<runId>/
hs2-pilot dev versions --json                         # 只列出经完整重载验证的版本（capacity 5）
hs2-pilot dev rollback --build-id <已验证ID> --json    # 事务式回滚并读回验证，失败恢复回滚前版本
hs2-pilot dev templates --json                        # 另可通过 MCP Resources hs2://templates/<name> 读取
hs2-pilot dev template timer --json
hs2-pilot dev scaffold --template timer --target src/timer2.ts --json
hs2-pilot dev test --suite unit --json                # 纯 Node node:test（固定 <project>/test 目录，不访问真实 HS2）
hs2-pilot dev test --list --json
hs2-pilot dev test --suite integration --scenario hotkey-single-fire --repeat 10 --json
python3 tests/script_dev_e2e.py artifacts/script-dev/run-001  # 真实 HS2 集成、故障注入、50/20/10 soak 与恢复验收
```

说明：`dev build` 失败返回 `CONFIG_BUILD_FAILED`（`details.diagnostics[]` 含 `file/line/column/code/message/stage`）与旧候选不变，路径/参数错误为 `INVALID_ARGUMENT`（退出码 2），超时为 `BUILD_TIMEOUT`。`dev test` 仅整体 `verdict=pass`（或 `--list` 成功）退出 0，`fail/blocked/inconclusive` 退出 1 且保留原始 `verdict`，参数错误退出 2。配置项 `devBuildCommand` 不再执行（`dev setup` 会清空），服务端只运行固定 `tools/build-config.mjs`。

启用测试配置：把 macOS `defaults write net.tenshu.Hammerspoon-2 configLocation -string /tmp/hs2p-dev/init.js` 后重启 HS2（实测运行中 `hs.reload()` 不会重读外部 defaults 改动，需重启进程；测试脚本 `tests/p4_e2e.py` 会自动切换并恢复原配置路径、重启校验且校验日常 init.js 哈希不变）。

重载后按新 `runtimeId`、期望 `buildId`、`ready=true` 同时满足轮询（15 秒上限），再做一次真实 `window.list` 验证。失败阶段区分 `SYNTAX_CHECK_FAILED`、`RUNTIME_INIT_FAILED`、`BUILD_ID_MISMATCH`、`IPC_UNREACHABLE`、`RELOAD_TIMEOUT`，回滚先从进程外磁盘文件恢复上一包，IPC 不可达时给出人工恢复路径而不依赖损坏配置自救。诊断只读取引导层/SDK 埋点的事件缓冲（每运行上限 200 条、约 256 KiB 软上限、溢出如实报 `dropped`、消息脱敏、游标 `<runtimeId>:<seq>` 增量读取，跨重载旧游标返回 `reset:true`），不声称抓取系统控制台；全局未处理 Promise rejection 无可靠全局钩子，明确报告 `unhandledAsyncErrors:"unavailable"`，SDK 包装回调可捕获同步异常与可观察的 Promise rejection 并生成 source map 映射 TS 位置。版本库存于 `<devTestConfigDir>/versions/`（目录 0700、文件 0600，保留 5 个已验证版本并保护当前与上一版），回滚前校验磁盘 SHA-256 与语法。

### P5 本地 Agent 通知与常驻回调

```bash
hs2-pilot notify module export --dir /tmp/hs2p-notify --json
# 当前运行期显式加载（跨重载持久启用则把输出的 initLine 加入专用配置 init.js）：
hs2-pilot notify module load --path /tmp/hs2p-notify/notify-module.js --json
hs2-pilot token create --name notify --scopes inspect,notify
hs2-pilot config set --notify-enabled=true
hs2-pilot service restart
```

- Codex 原生 `notify` 完成 Hook 示例见 `examples/agent-hook/codex-notify.py`（配置片段在该文件 docstring，本机已实测真实回合完成触发 `POST /v1/events` 并成功投递通知）。
- `/v1/events` 仅接受固定字段和本机 `allowedTmuxServers` 白名单内的 server，禁止命令执行，持久去重（默认 7 天窗口/4096 上限）；重复事件只产生一次提醒。通知权限被拒绝时仍写入本地历史，可用 `notify history` 或 MCP `hs2_notify_history` 查询。
- 通知回调由常驻模块闭包持有，MCP 客户端退出后仍在；`notify module unload` 解除绑定并撤回通知。点击后回调通过本地 HTTP 回传 `eventId` 到服务端（专用 0600 click secret 鉴权），服务端重新核对窗口 ID+PID、tmux session/window/pane 与 client 映射后才切焦点；多 client 歧义、pane 消失、窗口关闭或映射不符时明确失败不乱跳。系统控制台/公网服务均不涉及。
- 注意：`hs.permissions.checkNotifications()` 的首次读取可能返回缓存值（文档说明缓存异步刷新），本机实测首次 false 后发送时刷新为 true。通知权限仅影响系统横幅展示；自动验收在模块内触发真实通知回调完成 HTTP 回传与窗口聚焦读回，不依赖人工点击横幅。

## 目录结构

- `cmd/hs2-pilot`：二进制入口
- `internal/{cli,daemon,queue,server,bridge,layout,policy,config,service,apiindex,devcfg,notify,doctor,protocol,assets}`：服务与业务实现
- `runtime/src`：TypeScript 运行层（协议校验、窗口/屏幕转换、批量几何执行、预览桥接、常驻通知模块）
- `skills/hs2-pilot/SKILL.md`：内嵌并由 `skill show` / `skill install` 导出
- `tools/`：构建、声明索引与测试配置构建脚本
- `tests/`：单元、集成、实机 E2E 与独立 AX 探针源码
- `examples/`：隔离测试配置业务包与 Codex 通知 Hook 示例
- `docs/probes.md`：实测 API、协议通道、版本与不支持/受限项
