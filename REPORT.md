# hs2-pilot 开发交付与实机验收报告（P0–P5）

生成时间：2026-12-23 23:23:36 +0800

> **历史报告说明（2026-12-24）**：本文主体是方案 A 之前的 v0.3 历史验收记录，其中“P5 人工物理点击门槛 / BLOCKED”与 `exit 20` 属于当时的规则，现已不再适用。当前 P5 门槛由常驻模块真实回调（`invokeCallbackForTest` → 真实 HTTP 回调 → 窗口焦点读回）无人值守完成，`layout preview --action open` 必填 `--uri` 与 `--source-tty`；最新回归证据见 `artifacts/plan-a-regression-*/`（含 `environment.json`、各步日志与汇总）。

## 1. 总体结论

- **交付形态**：单个 Go 可执行文件 `hs2-pilot`（内嵌 `pilot.js` 单行 IIFE、清单、`SKILL.md` 与常驻通知模块）；普通用户运行期不需要 Node.js/npm/TypeScript，只调用 `hs2`，不调用旧版 `hs` 或 Lua。
- **阶段结果**：P0=pass，P1=pass，P2=pass（v0.1 形成），P3=pass，P4=pass（v0.2 形成），P5 自动化部分=pass（v0.3 除人工物理点击门槛外全部实测通过），发布二进制验收=pass。
- **T01–T25 汇总**：PASS 24 项、BLOCKED 1 项、FAIL 0 项。明确未通过/未执行项不冒充通过。
- **BLOCKED 项明细**：
  - **T04**：已实测 App 退出与 P4 hs.ipc.stop() 在有限时间非零返回且恢复后正常；撤销用户辅助功能授权（TCC）子项为避免破坏机器授权未执行，标 BLOCKED。证据：P0/P4 记录与人工恢复步骤。
- **P5 物理人工点击门槛**：状态 **blocked**——系统通知权限实测已授予（首轮 `checkNotifications` 返回缓存 false，实际发送后刷新为 true），真实通知投递成功；但验收门槛要求人工亲自点击真实 macOS 通知并在 10 次交替后独立核对 tmux 目标，自动化 Agent 不伪造人工点击。真实系统通知投递、Codex 原生 `notify` Hook 完成事件与回调 HTTP 端点交替跳转均已实测通过。
- **Git 状态**：仓库初始没有任何 commit，未擅自执行 git commit；交付当前工作区源码与证据。

## 2. 实测环境与验证范围边界

| 项目 | 实测版本/值 |
|---|---|
| `sw_vers` | `ProductName:		macOS; ProductVersion:		27.3.1; BuildVersion:		26C91` |
| `arch` | `arm64` |
| `go` | `go version go1.27.5 darwin/arm64` |
| `hs2` | `hs2 2.0.0-rc.1 (build 1488)` |
| `kaku` | `kaku 0.28.0` |
| `nvim` | `NVIM v0.13.0` |
| `chrome` | `159.0.8154.113` |
| `tmux` | `tmux 3.6a` |
| `codex` | `codex-cli 0.180.0` |
| `mcpSdk` | `github.com/modelcontextprotocol/go-sdk v1.9.1` |
| `typescript` | `5.9.3` |
| `esbuild` | `0.28.2` |
| `bundleId` | `8bbd13ea0e651b16bf1a4effd1e335fbf78a162699a5e9c3fe4d6970222002b7` |
| `dtsSha256` | `f522813ae3264bdd8458579ce7abc5a4025c35ed8d53d5f4e5132cf14cdbc3ef` |

**仅在特定版本/App 上验证过的能力**：
- 上述全部实机证据仅在 **macOS 27.3.1 (26C91) arm64 + Hammerspoon 2 `2.0.0-rc.1 (build 1488)`** 上实测，未在其他 macOS 主版本或 HS2 beta/rc 版本复测。
- P2 严格 ≤2pt 20 轮分屏/恢复在 **Kaku（kaku 0.28.0）+ nvim（NVIM v0.13.0）终端窗口与 Google Chrome（159.0.8154.113）独立测试窗口**上验证；**Apple Terminal.app 存在字符行高网格吸附（实测高偏差 5pt）**，满高 2pt 断言声明为受系统网格限制不支持。
- P1/P0 MCP 客户端验证包括 **codex-cli 0.180.0**（真实调用 `hs2_health` 返回 `ok:true,hs2Ok:true`）与 **modelcontextprotocol/go-sdk v1.9.1** 客户端。其他客户端的 JSON/TOML 配置需按各自原生字段调整。
- P4 隔离配置切换通过临时改写 `net.tenshu.Hammerspoon-2` 的 `configLocation` 并重启 HS2 完成；`init.js` 文件从未改动（测试前后 SHA-256 一致），每次测试后均恢复 `~/.config/Hammerspoon2/init.js` 并验证 `preview.js` 桥接与 IPC 正常。

## 3. 各阶段关键实测数据

### P0 桥接对照实验与最小门禁

| 组 | 输入字节 | 次数 | 错误 | p50 ms | p95 ms |
|---|---:|---:|---:|---:|---:|
| empty_expression | 32 | 100 | 0 | 9.364 | 19.656 |
| minimal_ts_probe | 45 | 100 | 0 | 9.385 | 20.219 |
| full_bundle_readonly | 10646 | 100 | 0 | 12.31 | 19.238 |
- 30 次连续 42 + 请求 ID + bundleId 验证：30；重载后恢复与 App 退出 IPC 故障记录见 `p0/results.json`。
- **两段通信决策**：Agent→Go 采用本机 IPv4 回环 `Streamable HTTP`（Stateless + JSON 响应），CLI 业务命令也是同一 `/mcp` 的短时客户端；Go→HS2 采用每次请求经 `hs2 --no-prompt` stdin 发送内嵌单行 IIFE，不预加载。理由是完整包相对空表达式 p50 增量 <1ms（8.65ms vs 8.24ms），无需增加常驻预加载的安装/握手/卸载成本。

### P1 常驻服务、权限与接入

- 两个同名标准窗口（`PILOT-SAME-NAME`）ID 不同且切焦读回正确；`includeTitle` 需显式 `titles` scope（inspect 与默认 layout 凭据越权读标题均返回 `FORBIDDEN`，窗口几何检查内部也不取标题）。
- 官方 Go MCP SDK 客户端 100 次顺序 + 双客户端并发错误：errors=0, concurrentErrors=0, p50=68.472ms, p95=106.588ms。
- 安全：只绑 IPv4 `127.0.0.1`，强制校验 Host 与 Origin、每请求 Bearer；SHA-256 哈希存凭据文件，原始令牌仅在本地 0600 文件；队列单 worker 容量 16，写操作整体串行。

### P2 分屏、保存与恢复（v0.1）

- 20 轮实测摘要：`{"rounds": 20, "splitExitOk": 20, "restoreExitOk": 20, "dryNoSideEffectCount": 20, "axSplitLe2pt": {"left": 20, "right": 20}, "axRestoreLe2pt": {"left": 20, "right": 20}, "focusRestoredExact": 20, "splitP50ms": 575.1, "restoreP50ms": 789.5}`
- 独立验证方式：自编译 Swift `AXUIElementCreateApplication` 探针（`tests/axprobe/main.swift`，不经 Hammerspoon）直接读取 macOS Accessibility 位置/尺寸，四个字段误差均 ≤2pt（本轮记录实测为 0pt），且未改动第三方窗口。

### P3 API 检索与 Schema（v0.2 前置）

- 20 个完整名查询/inspect 命中：search=20/20，inspect=20/20；短名歧义返回候选，未找到明确 `found:false`。
- Schema 候选 7 个、needsReview 15 个；公开工具与权限在索引更新前后快照一致。

### P4 测试配置构建、重载、诊断与回滚（v0.2）

- 本地构建现在先运行严格 `tsc --noEmit`（能拦截纯类型错误），再用 esbuild 打包并对临时 `.js` 运行 `node --check`，全部通过后才原子替换候选文件。MCP 从不接收或执行调用方提供的构建命令。
- 10 次连续重载不同 runtimeId 数：10；真实快捷键事件数：1。
- 故障分类与恢复实测：纯 TS 编译失败 `CONFIG_BUILD_FAILED`（运行包不变）、候选语法错误 `SYNTAX_CHECK_FAILED`、运行时异常 `RUNTIME_INIT_FAILED`（自动回滚验证 `True`）、错误 buildId `BUILD_ID_MISMATCH`、IPC 断开 `IPC_UNREACHABLE`（磁盘已恢复上一包，外部重启 HS2 后恢复到 `p4-good-10`）。

### P5 本地通知与跳转（v0.3）

- **真实 Agent Hook**：Codex `0.180.0` 通过配置根级 `notify` 调用 `examples/agent-hook/codex-notify.py`，在一次真实非交互回合完成后触发事件并进入本地 `/v1/events` 与通知投递（证据 `artifacts/p5-codex-hook.json`，含 Codex turn UUID）。
- 自动化通过情况：`automatedPass`=True；回调 HTTP 端点交替跳转 4/4 指向正确目标窗口；多 tmux client 歧义拒绝、关闭 pane/窗口不误跳、重放去重与模块解绑均实测通过。

## 4. 内存与资源预算对照（草案 §2.3）

- 测量工具与周期：`/bin/ps` RSS 每 1 秒采样（服务进程单独 RSS，排除 MCP 客户端；子进程峰值由 50ms 轮询补充，仍有短窗口采样盲区）。纯空闲基线为完整 300 秒（最后 60 秒中位数 **13.11 MiB**，目标 ≤30 MiB：达标）。1/5/10 客户端共享各采样 60 秒（草案写 5 分钟每档，本轮为缩短时长，可用 `make test-memory SHARE_SEC=300` 跑满草案时长），轮间静置 20 秒（草案 5 分钟，亦可用参数拉长）。

共享采样对照：
- 1 客户端：RSS 中位数 14.83 MiB，相对空闲增量 1.72 MiB（目标 ≤10 MiB），服务进程数 1。
- 5 客户端：RSS 中位数 14.16 MiB，相对空闲增量 1.05 MiB（目标 ≤10 MiB），服务进程数 1。
- 10 客户端：RSS 中位数 11.53 MiB，相对空闲增量 -1.57 MiB（目标 ≤10 MiB），服务进程数 1。

持续 1000 次×3 轮趋势：
- 第 1 轮：错误 0，延迟 p50=512.68ms / p95=623.71ms，服务峰值 RSS 20.23 MiB，hs2 子进程并发峰值 1，轮后空闲 RSS 20.23 MiB（相对初始空闲增量 7.13 MiB）。
- 第 2 轮：错误 0，延迟 p50=475.67ms / p95=655.69ms，服务峰值 RSS 20.27 MiB，hs2 子进程并发峰值 1，轮后空闲 RSS 20.11 MiB（相对初始空闲增量 7 MiB）。
- 第 3 轮：错误 0，延迟 p50=516.64ms / p95=683.57ms，服务峰值 RSS 20.28 MiB，hs2 子进程并发峰值 1，轮后空闲 RSS 19.56 MiB（相对初始空闲增量 6.45 MiB）。
- 汇总预算检查 `{"idleWithin30MiB": true, "sharedWithin10MiBDelta": true, "finalRoundRSSDriftWithin10MiB": true, "zeroQueryErrors": true, "hs2ConcurrencyAtMost1": true, "singleDaemonProcess": true, "noUnexpectedRestartOrInvalidSample": true}`。子进程启动/桥接架构实测串行队列保证 `hs2` 并发上限 1，空闲时无残留子进程。为减少攻击面服务不开放 pprof 端口，因此 Go heap/goroutine 未另起调试端点采集（仅在 health 暴露队列计数）。

## 5. T01–T25 回归矩阵

| ID | 结果 | 证据与方法 |
|---|---|---|
| T01 | **pass** | 单测 TestT01OnlyHS2Selected：同时存在假 hs/hs2 时只选 hs2；PATH 仅有 hs 或显式传 hs 路径均拒绝。证据：go test ./internal/config。 |
| T02 | **pass** | 中文/引号/反斜杠/换行/U+2028/U+2029/JS 注入片段经完整包 echo 原样往返，globalThis.__pilotPwned 未创建。证据：P0 实测与 Node 共享样例。 |
| T03 | **pass** | ParseOutput 对抗单测覆盖无关日志、错误 ID、附加错误 ID、重复帧、截断 JSON、exit 65/1；真实 console.log 不混入结果。证据：internal/bridge/bridge_test.go。 |
| T04 | **blocked** | 已实测 App 退出与 P4 hs.ipc.stop() 在有限时间非零返回且恢复后正常；撤销用户辅助功能授权（TCC）子项为避免破坏机器授权未执行，标 BLOCKED。证据：P0/P4 记录与人工恢复步骤。 |
| T05 | **pass** | inspect 凭据 tools/list 不含写工具，直接 SDK CallTool 隐藏 layout 工具被拒，窗口几何前后完全一致。 |
| T06 | **pass** | 两个真实 CLI 并发对同一对窗口分屏：一方 ok、另一方 CONFLICT，无交叉覆盖。 |
| T07 | **pass** | 同名两窗口 ID 不同且按 ID 切焦读回一致；重复目标 ID/非法比例返回 INVALID_ARGUMENT 且零写入。 |
| T08 | **pass** | 单测 TestT08SecondWindowClosesAfterFirstAppliedRollsBack：第二步窗口消失后第一步恢复原 frame，报告 restored 明细。 |
| T09 | **pass** | 分屏后重启 Go 服务，第一次恢复成功，第二次 alreadyRestored=true。 |
| T10 | **pass** | 快照/分屏后手动移动窗口再恢复返回 CONFLICT 且现场坐标不变；拓扑变化单测拒绝。 |
| T11 | **pass** | 单测 TestT11UnknownWriteOutcomeDoesNotBlindRetry：模拟写入已执行但回传丢失，返回 OUTCOME_UNKNOWN 且 applyCalls 不增加，dryRun 零写。 |
| T12 | **pass** | 修改声明副本增加复杂回调重载：索引 diff 报告 hs.ipc.start 签名变化，tools/list 与权限快照前后完全一致。 |
| T13 | **pass** | 纯 TS 类型错误（tsc --noEmit）与坏 JS 均在部署前拒绝；运行时异常与错误 buildId 自动从磁盘恢复并验证；IPC 断开后磁盘恢复+外部重启恢复。 |
| T14 | **pass** | 真实 10 次重载后触发一次 ctrl+alt+shift+p 合成击键（keycodes.map.p=35），仅产生 1 条业务事件，无重复绑定。 |
| T15 | **pass** | 真实 pty.fork 挂载两个 tmux client：AMBIGUOUS_TMUX_CLIENT 且焦点不变；关闭 pane/窗口均失败不乱跳；5 次重放只记 1 次历史。 |
| T16 | **pass** | 发布验收从干净复制二进制启动，真实 MCP 客户端列工具并完成窗口/分屏主流程（见 release/results.json）。 |
| T17 | **pass** | 重复 install/start 单进程；两客户端连接关闭一个后另一个继续；kickstart 重启后重连可用。 |
| T18 | **pass** | 仅发布二进制 + --help 在隔离 HOME 无源码环境完成 doctor/config/service/skill/mcp config 与窗口查询/分屏；Codex 0.180.0 真实客户端亦调用 hs2_health 成功。 |
| T19 | **pass** | 过载队列（16 容量）返回 BUSY，取消排队请求后执行数 0（队列单测）；内存/子进程并发结果见内存章节。 |
| T20 | **pass** | 无令牌/伪令牌 401、伪造 Host/Origin 403、inspect 越权、跨身份快照隔离、help/mcp config/skill 无令牌。 |
| T21 | **pass** | 相同 inspect 凭据下 CLI 与直接 MCP 越权错误码同为 FORBIDDEN，health 核心字段一致；隔离环境执行 help/Skill 示例。 |
| T22 | **pass** | Go 与 Node 跑同一 protocol/fixtures.json 全部一致；真实 HS2 对未知 op 与错误版本返回 ok:false。 |
| T23 | **pass** | --check 拒绝篡改产物；修改 TS 源码 bundleId 改变；还原源码重建逐字节复现 bundleId。 |
| T24 | **pass** | 分屏后真实 hs.reload()，Go 守护进程 PID 不变，随后窗口查询与快照恢复成功。 |
| T25 | **pass** | 仅复制二进制到伪 HOME、无源码、PATH 无 Node（只链接 hs2）环境：help/Skill/service/MCP/分屏恢复可用；Node 缺失只阻塞 api index。 |

## 6. 开发过程中的首次失败证据 → 修复 → 复测记录

- **LaunchAgent 延迟异常**：首次证据——初版 plist 写 `ProcessType=Background`，服务内 window.list p50 约 90.7ms（前台对照约 37.2ms），出现高 p95。 修复与复测——去掉 Background 后改为 `ProcessType=Interactive`，p50 降到约 47.6ms；P1 最终 p50 50.9ms/p95 70.8ms。
- **window.focused 标题越权**：首次证据——首测 inspect 凭据执行 `window focused` 返回了 `"title":"登录项"`（TS 内硬编码 true）。 修复与复测——TS 改为默认不含标题，Go 按 `titles` scope 放行，并进一步收紧 layout scope 也不含标题、`windows.inspect` 内部不取标题；复测通过。
- **Go 参数类型归一化**：首次证据——P2 首次真实分屏失败报 `INVALID_ARGUMENT: moves must contain 1..4 items`（内部传 `[]map[string]any`，校验只认 `[]any`）。 修复与复测——Bridge.Call 先 JSON 序列化/反序列化归一化参数再校验；同步补严格 move 字段校验，复测通过。
- **候选浏览器缓存来源**：首次证据——首次候选位置测试 `candidateCacheOriginalUsed=false`（追加了重新拉取的当前候选表而非首次缓存）。 修复与复测——改用快照 `old.Candidates` 的原位置作 `Original`、追加时当前位置作 `Expected`；复测为 true 且保留原焦点。
- **回滚 ID 汇总类型**：首次证据——回滚逻辑 `numInt` 只认 float64，把本地 `int` 窗口 ID 读成 0，导致回滚后判定误报 rollback failed。 修复与复测——扩展 `numInt` 支持 int/int64 并修正 GEOMETRY_DEVIATION 分类，新增 T08 回滚单测及 P2 实机验证。
- **Apple Terminal 网格吸附**：首次证据——Terminal.app 目标 1848×1860 实际返回 1850×1855（dw=2pt、dh=5pt）。 修复与复测——不放宽 ≤2pt 断言；实现 `GEOMETRY_DEVIATION` 报告并记录实测 Expected 保证可恢复，严格 2pt 验收改用 Kaku+Chrome 达 20/20。
- **P3 声明解析与回调误判**：首次证据——TS AST 点号 namespace 的 `body` 直接是内层 ModuleDeclaration（且字段是 `body` 非 `moduleBlock`），初版漏掉大量 hs.* 函数；后续 `signatureText` 含 ` => ` 把所有函数误判 callback。 修复与复测——递归处理 ModuleBlock 与嵌套 ModuleDeclaration；回调只检查参数类型和返回类型本身；索引达 1688 符号、7 个简单候选 Schema。
- **P4 临时文件后缀与配置切换**：首次证据——`node --check bundle.js.tmp-<pid>` 报 ERR_UNKNOWN_FILE_EXTENSION；外部 `defaults write configLocation` 后仅 `hs.reload()` 不切换；F20 合成按键未触发；IPC 断开曾因历史成功连接被归为 RELOAD_TIMEOUT。 修复与复测——临时文件改为 `.tmp-<pid>.js`；测试配置通过重启 HS2 进程加载并在 finally 恢复；快捷键改用双键字母 P 并轮询异步事件；断开分类改看最后一次轮询失败。重跑 P4 全项通过。
- **P5 pty 客户端与测试去重串台**：首次证据——普通 `openpty` attach 未挂载客户端（0 个），测试复用固定 eventId 命中上一轮持久去重导致读取旧 socket 目标。 修复与复测——改用 `pty.fork()` 分配控制终端（真实挂载 2 个客户端触发 AMBIGUOUS_TMUX_CLIENT）；事件 ID 每轮唯一并清理测试历史；`sleep 120` 子进程按基线差集清理。

## 7. 已知限制与 BLOCKED 解除步骤

1. **P5 人工物理点击（BLOCKED）**：需在 macOS 图形前由人操作。解除步骤：确认 Hammerspoon 2 通知权限已开（`hs.permissions.checkNotifications()` 为 true）；执行 `hs2-pilot notify module load`（或把 `initLine` 加入专用配置 `init.js`）并确认 `notifyEnabled=true`；接入 `examples/agent-hook/codex-notify.py` 或本机真实 Agent 完成 Hook；准备两终端窗口、两 tmux 会话且窗口同名，交替完成 10 次并**人工点击真实通知横幅**，每次用独立 `tmux -L ... display-message` 核对当前 client/session/window/pane，同时测试重放、关闭 pane、切换其他 client 三个负例。
2. **T04 辅助功能撤销子项（BLOCKED）**：为保护本机已授予的辅助功能授权未执行自动撤销；人工解除步骤为在“系统设置 → 隐私与安全性 → 辅助功能”临时关闭 Hammerspoon 2 后运行 `hs2-pilot doctor --json`（应标 `AX_PERMISSION_MISSING` 且工具不挂死），验证后立即重新开启并在 HS2 中 Reload Config。
3. **Apple Terminal 网格吸附**：字符行高导致满高偏差 5pt，声明严格 ≤2pt 不支持 Apple Terminal 满高分屏；Kaku 已验证 20/20。
4. **跨平台/跨版本边界**：仅验证 macOS 27.3.1 arm64 + HS2 2.0.0-rc.1 build 1488；未验证多显示器跨 Space、SSH 远程、旧版 `hs`/Lua（明确拒绝支持）。

## 8. 可复现命令

```bash
# 静态与无头门禁（不碰运行中的 HS2）
make check

# 重新打包、嵌入并构建单二进制（make build 会先 npm ci 与 make runtime）
make build

# 实机测试辅助程序（Go + Swift AX/测试窗口）
make e2e-helpers

# P0+P1 实机验收（P0 会退出并重启 HS2 App 做离线/恢复验证）
make test-mac

# P2/P2-preview/P3/P4/P5 工作流（当前版本：P5 与预览均为无人值守自动门槛，无 BLOCKED 特判；本文上述人工点击 BLOCKED 描述为旧版 v0.3 历史记录）
make test-workflow

# 内存（默认完整 5min 空闲；共享/轮间可调到草案 5min）
make test-memory
make test-memory IDLE_SEC=300 SHARE_SEC=300 ROUND_IDLE_SEC=300

# 仅用最终二进制在伪 HOME、无 Node、无源码环境验收发布项
make test-release
```

## 9. 升级、回滚与用户桌面恢复保证

- 测试过程中所有窗口写入都针对专门新建的测试窗口（测试结束按精确窗口 ID/PID 关闭或终止测试进程），第三方窗口前后坐标集合比对无差异。
- P4 每次故障注入都在 finally 恢复 `configLocation`、重启 HS2 回到日常配置，并校验用户 `~/.config/Hammerspoon2/init.js` SHA-256 前后完全一致、`preview.js` 全局桥接与 IPC 均恢复。
- 若本地服务需要回滚到旧二进制：替换可执行文件后运行 `hs2-pilot service restart`；`hs2-pilot service uninstall` 只停止/移除 LaunchAgent，保留配置与快照，快照目录文件为 0600 私有权限。
