---
title: HS2 Notification and Preview Workflows - Plan (Plan A)
type: fix
date: 2026-12-23
origin: hammerspoon2-mcp-development-plan.md
artifact_contract: ce-unified-plan/v1
product_contract_source: ce-plan-bootstrap
execution: code
---

# HS2 Notification and Preview Workflows - Plan（方案 A）

## Goal Capsule

- **目标** 无人值守确认 hs2-pilot 的核心职责：查询与控制窗口（frame、焦点、布局保存/分屏/恢复），通知从事件投递经真实常驻模块回调走到目标窗口聚焦，预览桥接 `status/open/exit` 能打开分屏并恢复基线。
- **方法（方案 A）** PASS/FAIL 只由 hs2-pilot 可控接口、HTTP/协议结果和 HS2 窗口读回（`window list`、`window focused`、`layout restore`）判定。**不点击 macOS 系统横幅，不发送 Neovim `<leader>fm` 按键，不在 E2E 主门槛挂载 PTY tmux client 或断言 `switch-client`。**
- **tmux 边界** `internal/notify/manager.go` 的 tmux jump 逻辑本期不改。tmux client 选择、显式 client、多 client 歧义与写入前拒绝顺序由 Go 单测保障；E2E 主门槛只用零挂载 client 的隔离 tmux server。实时 tmux 状态查询/切换属于独立的 tmux-mcp 职责，不纳入本计划验收。
- **交付** 单个 PR 规模。按 `AGENTS.md` 完成生成资源、`make check`、`make build`、本机二进制/服务/Skill 替换及 `CLAUDE.md`/`AGENTS.md` 同步。默认不推送、不发布。
- **停止条件** 无法唯一确认目标测试窗口时停止该窗口写入；写结果未知先读回。保留脱敏失败证据并恢复测试现场。

---

## Product Contract

### Summary

用“模块内真实回调函数 + 真实 HTTP 回调 + 窗口焦点读回”替代系统横幅点击；用 `hs2_layout_preview` 直接调用加窗口几何读回替代 Neovim 快捷键验收；汇总脚本只对自动化检查失败返回非零。

### Problem Frame

| 原稿问题 | 证据 | 方案 A 处理 |
|---|---|---|
| 无人点击就必然非零退出 | `tests/p5_e2e.py:247-256` 固定写 `physicalHumanTapGate=BLOCKED` 并退出 20；`tests/run_workflow.py:24,32` 把 blocked 转为整体失败 | 删除固定人工门槛与 exit 20，自动项全过即 exit 0 |
| 把 macOS 横幅 UI 点击当成产品门槛（原稿 R1/KTD1 改为 `agent-desktop` 点 10 次） | 横幅受系统分组、自动消失、专注模式、锁屏影响 | 在常驻模块内触发真实通知 `callback`，完整走 `hs.http.post` → `/v1/notify/clicked` → 窗口聚焦；横幅点击不做门槛，也不实施 `notification_ui.py` |
| tmux 挂载客户端与 pane 断言耦合在 E2E 主门槛 | `tests/p5_e2e.py:165-203` `pty.fork` 挂两个 client；`manager.go` `jump()` 强制 `item.Tmux != nil` | 保留 `manager.go` 不动；主门槛用零 client 隔离 tmux server（跳过 `switch-client`，仍完成窗口聚焦读回）；多 client 逻辑由现有单测覆盖 |
| 预览验收依赖 Neovim `<leader>fm` 和 Space-Vim 内部会话字段 | 原稿 U4/KTD4 | 只测 `hs2_layout_preview` 的 `status/open/exit` 与窗口 frame/焦点读回；Neovim 入口归 Space-Vim 自测 |
| `preview open` 缺 `source` 会被 `preview.js` 拒绝 | `internal/server/app.go`、`runtime/src/windows.ts` | 完成并保留工作区已有的 `sourceTty` 与 `PREVIEW_REJECTED` 改动，补齐单测与 `SKILL.md` 示例 |

### Key Decisions

- **方案 A（user-directed）** 不采用方案 B（不把 `Tmux == nil` 免 tmux 直接聚焦纳入本期，不改 `manager.go`）。
- **系统 UI 点击与 Neovim 快捷键移出本服务门槛** 保留真实模块回调到窗口聚焦、以及预览桥接到窗口几何恢复的端到端验证。

### Requirements

- **R1 窗口控制基线** 现有 P1/P2/P3 自动窗口查询、聚焦与布局几何测试标准不降低（`tests/p2_e2e.py` 的 20 轮几何与焦点读回原样保留）。
- **R2 通知自动验收**
  - `tests/p5_e2e.py` 只按 `auto_ok` 返回 `0`（通过）或 `1`（失败/异常），不再产生 exit 20 或 `physicalHumanTapGate`。
  - 保留现有确定性检查：安全鉴权（401/403）、输入加固、事件去重与历史、MCP 历史工具、模块跨客户端存活、关闭 pane 拒绝（`TMUX_PANE_GONE`/`TMUX_MAPPING_CHANGED`）、关闭目标窗口拒绝且焦点不变（`TERMINAL_WINDOW_GONE`）、模块 unload 解绑。通过 HTTP `/v1/notify/clicked` 直调的检查单列为 `endpointDirect`，不与模块回调计数混淆。
  - 新增真实模块回调链路验收 `moduleCallbackFocus`：至少 4 轮在两个目标终端窗口 A/B 间交替。每轮使用新 `eventId` 经 `POST /v1/events` 入队 → 将另一窗口前置并读回确认场景 → 调用模块 `invokeCallbackForTest(eventId, 'DEFAULT')` → 轮询 `diagnostics().callbacks` 直到该 `eventId` 的 `responseStatus` 为数字且等于 200 → `window focused` 读回 `id` 等于目标窗口 ID。
  - 负例：非 DEFAULT 动作（如 `SNOOZE`）经 `invokeCallbackForTest` 触发后记录 `ignored_non_default`、不发送 HTTP、焦点不变、`pending` 未清除；随后由 unload 清理。
- **R3 tmux 范围**
  - 主门槛事件携带隔离测试 tmux server 的合法坐标（`server` 已加入测试期 `allowedTmuxServers`），但不 attach 任何 client。按 `manager.go` 零 client 分支，断言 `jumped=true` 或服务结果成功且 `window focused` 为目标窗口；不要求 `switch-client` 证据。
  - 多 client 自动选择、显式 client、多 client 歧义、已离开 client、查询失败写入前拒绝等继续由 `internal/notify/manager_test.go` 单测覆盖，并随 `make check` 必跑。
  - 如需观察挂载 client 的真实 tmux 切换，只写进 `results.json` 的 `observations`（记录 `status: pass|fail|not_run`），不影响 `auto_ok` 和进程退出码；外部 tmux 状态查询可用独立 tmux-mcp 完成。
- **R4 预览自动验收**
  - `hs2_layout_preview` 的 `open` 必须传 `uri` 和 `sourceTty`，`sourceTty` 仅允许本地 PTY 设备名；`status`/`exit` 拒绝 `uri`/`sourceTty`；`previewEnabled=false` 拒绝；`accepted:false` 映射为 `PREVIEW_REJECTED`。
  - 新增 `tests/preview_e2e.py`：不开 Neovim、不发按键，直接用 CLI/MCP 调 `layout preview` 完成 `status → open → status 稳定 → exit → status 稳定 → layout restore → 几何读回`。测试进程退出码仅由 `autoPass` 决定（0 或 1）。
  - 前置环境检查：运行中的 HS2 必须已提供 `globalThis.__chromePreview`。缺失时报明确错误并恢复现场、exit 1（真实前置能力缺失，不标通过也不伪装成点击问题）。
- **R5 汇总与文档诚实** `tests/run_workflow.py` 仅汇总 `pass`/`fail`，无 blocked 特判；未运行的可选集成项与人工观察在报告中如实标注 `not_run` 或 `manual_observation`，禁止写成已执行 PASS。

### Scope Boundaries

- 仅当前 Space、单屏、HS2、本机隔离测试 tmux server。测试只操作带本运行 marker 的自有终端窗口与自有 tmux server，不关闭用户其他窗口或标签。
- 不修改日常 `init.js`、Space-Vim 源码或 TCC 权限；测试改动 `config.json` 后必须在 `finally` 恢复原文件并重启服务。
- 不新增通用桌面点击 MCP 工具，不新增任意 eval 通道。`invokeCallbackForTest` 只挂在 HS2 内 `globalThis.__hs2PilotNotify` 上供本地测试脚本调用，**不**加入协议 op 表、MCP 工具或 HTTP 路由。
- 不实施 `tests/notification_ui.py`、`agent-desktop` 点击、10 轮横幅连点、Neovim `<leader>fm` 验收和异主退出测试。

#### Deferred to Follow-Up Work

- T04 撤销辅助功能授权与重授权（保持日常账户 TCC 状态）。
- Claude Code、Kimi Code 直连 MCP 矩阵。
- 若未来希望无 tmux 事件也能回调跳转，再单独立项评估方案 B（`item.Tmux == nil` 时仅校验窗口并聚焦）及 `jump()` 写入前顺序加固。
- P4 `devBuildCommand` 消费与单命令切换配置（维持原计划声明限制）。
- Terminal.app 几何恢复高差 5pt 的既有声明限制继续保留。

---

## Planning Contract

### Key Technical Decisions

- **KTD1 常驻模块本地测试触发器** 在 `runtime/src/notify-module.ts` 的 `PendingNotify` 中保存 `callback` 函数引用；`enqueue` 把命名的 `onResponse` 传给 `hs.notify.create` 并一并存入 `pending[eventId]`。controller 返回对象增加：
  - `invokeCallbackForTest(eventId: string, actionIdentifier?: string)`：`stopped` 或 `pending[eventId]` 不存在时返回 `{ invoked: false, reason: 'module stopped' | 'not pending' }`；否则调用保存的 `callback({ actionIdentifier: actionIdentifier || 'DEFAULT', userInfo: { eventId } })`（按 `HSNotificationResponse` 类型断言）并返回 `{ invoked: true }`。这样走的是与系统点击完全相同的生产回调代码（action 过滤、`inFlight` 去重、`hs.http.post` 带 Bearer token、`clear()` 撤回并删除 pending）。
  - `diagnostics()` 返回 `{ stopped, pendingCount, pendingEventIds: Object.keys(pending), callbacks: callbacks.slice() }`（`callbacks` 仍限最近 16 条，`responseStatus` 记录 HTTP status 数字、`network_error` 或忽略原因）。
  - 因只改独立 CommonJS 模块，由 `make runtime` 生成 `internal/assets/notify-module.js`；不触发 `pilot.js` op 变更，不改 Go/TS 协议 op 表与 fixtures。测试通过 `tests/p5_e2e.py` 已有的 `hs2_eval` 发送固定字符串表达式调用（非外部传入任意代码）。
  - 回调里的 `hs.http.post` 是异步的：测试必须在有界期限（5 s）内轮询 `diagnostics().callbacks` 拿到数值型 `responseStatus` 再断言，禁止固定 sleep 后直判。注意成功回调 `clear()` 后会从 `pending` 删除该 `eventId`，所以下一轮交替必须生成新 `eventId` 重新走 `/v1/events`，不能对同一 `eventId` 重复触发 `invokeCallbackForTest` 期待成功。

- **KTD2 零 client tmux 主门槛** 依据 `internal/notify/manager.go:573-683`：当 `list-clients` 返回空列表时 `chosen == nil`，跳过 `switch-client`，执行 `select-pane -t` 并读回 `list-panes` 验证目标 pane active，随后两次 `verifyTerminal`（窗口存在且 PID 未变）并 `window.focus`，最后轮询 `window.focused` 确认 `gotID == item.WindowID`，返回 `jumped:true`、`zeroClientCompatibility:true`。因此主门槛不需要 `pty.fork` 或真实终端里 attach tmux，只要隔离 server 的 session/window/pane 存在即可；`T15_closedPaneRejected` 和 `T15_closedWindowNoWrongJump` 的前置检查也都在 client 分支之前或聚焦之前拒绝，零 client 下行为不变。

- **KTD3 预览来源 TTY 与两层恢复记录**
  - 保留工作区已有的 `sourceTty` 链路（`app.go` 构造 `source: {tty}`、Go `previewPTYRe` 与 TS `PTY_RE` 均为 `^/dev/(ttys[0-9]{3,4}|pts/[0-9]{1,6})$` 对应实现、`accepted:false` 抛 `PREVIEW_REJECTED`、MCP schema 与 CLI `--source-tty`）。
  - E2E 的 `sourceTty` 从专用测试终端窗口内执行 `tty > /tmp/<nonce>.tty` 获得，且 `open` 前用 `hs2_eval('hs.window.forID(T).focus()')` 聚焦并读回 `window focused` 确认前台。
  - 测试开始先用固定 frame（例如屏幕可用区域的 80% 宽，避免初始恰为半屏导致分屏前后宽度无差异）设置测试终端 frame，记录 `frame0` 并 `layout save` 得到 `snapId`。
  - `open` 后被接受、有界轮询 `status` 无错误并连续两次读回终端 frame 稳定，且终端 frame 相对 `frame0` 发生分屏宽度变化 → 判定打开成功。
  - `exit` 返回成功且有界轮询 `status` 连续两次稳定后，记录 `exitSettled` 与 Space-Vim 自动恢复后的终端 frame 到 `autoRestoreFrameAfterExit`（若终端窗口本身消失则判 FAIL）。随后调用本服务 `layout restore --snapshot-id <snapId>`，断言恢复成功且 `window list` 读回的 `T` frame 与 `frame0` 四字段差值均 ≤5pt（与 Terminal.app 既有容差一致）。报告必须把 `autoRestoreFrameAfterExit` 与 `layout restore` 后的几何分开列示，禁止把后者冒充前者。

- **KTD4 汇总与文档同步**
  - `tests/run_workflow.py` 的 steps 为 P2、P2-preview（新增）、P3、P4、P5；状态仅 `pass`（returncode==0）或 `fail`；退出码 `0 if counts['fail'] == 0 else 1`。更新文件顶部 docstring。
  - `internal/cli/help.go:154` 删除“通知权限未授予时点击验收标 BLOCKED”，改为说明自动回调验收不依赖横幅点击、通知权限仅影响系统横幅展示并单独记录。
  - `skills/hs2-pilot/SKILL.md` 的 `layout preview --action open` 示例补上 `--source-tty /dev/ttysNNN` 及必填说明；改后运行 `make runtime` 同步 `internal/assets/SKILL.md`。
  - `AGENTS.md` 中关于 `run_workflow.py` 与 “P5 exit 20 人工点击 BLOCKED” 的描述同步改为新行为，并立即将同一内容复制到 `CLAUDE.md`（两文件逐字节一致）。

### High-Level Flow

| 链路 | 触发方式 | 通过判据（全部为 hs2-pilot 可读回状态） |
|---|---|---|
| 通知主链路 | `/v1/events` → 模块 `invokeCallbackForTest(DEFAULT)` | 回调 HTTP status 200；`window focused` ID == 目标窗口 ID |
| 通知负例 | 非 DEFAULT 调用、坏 token/Origin/scope、关闭 pane/窗口、unload | 对应错误码或 `ignored_non_default`；焦点与桌面保持预期 |
| 预览打开 | `layout preview open`（真实终端 tty） | 非 `PREVIEW_REJECTED`；status 稳定；终端 frame 分屏变化 |
| 预览退出与恢复 | `layout preview exit` → `layout restore` | exit 被接受且 status 稳定；终端窗口仍存在；restore 后 frame 差值 ≤5pt |

---

## Implementation Units

### U1. 通知模块测试触发器与 P5 自动验收改造

**目标与依赖** R2、R3。无前置。同时覆盖 `manager_test.go` 现有单测的确认。

**文件**
- `runtime/src/notify-module.ts`
- `tests/p5_e2e.py`
- `internal/cli/help.go`
- `internal/assets/notify-module.js`、`internal/assets/manifest.json`（由 `make runtime` 生成，禁止手改）

**做法**
1. 按 KTD1 修改 `notify-module.ts`（把现有匿名 `callback` 提为命名函数 `onResponse`，在 `hs.notify.create` 后存入 `pending[item.eventId].callback`；注意在 `hs.notify.create` 返回 null 的分支不要写入 `pending`）。`internal/cli/biz.go` 的 `notify module load/unload` 无需改动。
2. 改 `tests/p5_e2e.py`：
   - 保留第 68–163 行中的 config 备份与恢复、`allowedTmuxServers` 加入 `sock`、模块 export/load、隔离 tmux server 两个 session（同名 window）与 pane、两个带 marker 的测试终端创建及 `kaku_ids` 发现、security/inputHardening/dedup/mcpHistoryTool/callbackSurvivesClientExit。不需要为测试 server 建立 `pty.fork` client。
   - 删除第 165–203 行的双 PTY client attach 段与 `T15_multipleClientsAmbiguous` 在 `auto_ok` 中的条件（多 client 逻辑由 `go test ./internal/notify` 覆盖）；在 `results` 中记录 `tmuxClientCoverage: {'goUnitTests': [...], 'attachedClientE2E': 'not_run'}`。
   - 保留第 204–240 行 `T15_closedPaneRejected` 与 `T15_closedWindowNoWrongJump`（零 client 下同样先读检查拒绝，验证关闭窗口时前置焦点不被改变）。
   - 在 `unload`（原 242 行）之前插入 `moduleCallbackFocus`：4 轮 A/B 交替 + 1 轮非 DEFAULT 负例，严格按 R2 与 KTD1 的判据执行；把 `/v1/notify/clicked` 直调的 4 轮结果保留在 `endpointDirect` 字段（可复用现有 `callbackEndpointAlternatingJumps` 数据重命名，并在 `results` 注明其为接口直调）。非 DEFAULT 负例留下的 pending 通知由后续 unload 撤回。
   - 删除 `physicalHumanTapGate` 段；`auto_ok` 汇总上述全部确定性检查（含 `len(moduleCallbackFocus)==4` 且每轮 `match` 与非 DEFAULT 负例通过）；末尾改为 `sys.exit(0 if auto_ok else 1)`。
   - `finally` 清理：去掉 `pty_pids` 处理（已无该项），保留 unload、关闭本运行 marker 的测试终端、清理自有 history/dedup 前缀项、杀隔离 tmux server、恢复 `config.json` 并重启服务（恢复后可用 `health --json` 复核服务在线）。
3. 更新 `internal/cli/help.go` notify 帮助末行。
4. 运行 `make runtime` 更新嵌入资源。

**场景与验收**
- `go test ./internal/notify -v` 全过（确认零 client、单 client、多 client 显式选择与歧义拒绝单测仍绿）。
- 无人在屏幕前操作时运行 `python3 tests/p5_e2e.py artifacts/<run-id>/p5` 退出码为 0，`results.json` 中 `automatedPass` 为 true、`moduleCallbackFocus` 4 轮 `match` 全 true、非 DEFAULT 负例断言字段（如 `nonDefaultIgnored`）为 true，且不含 `physicalHumanTapGate`。
- `finally` 后 `config.json` 与原内容一致、`hs2-pilot service status --json` 正常、测试 Terminal 窗口与测试 tmux server 已清理。

### U2. 预览参数校验单测与无 Neovim 的窗口级 E2E

**目标与依赖** R4、R5。与 U1 串行执行（都要占用桌面与重启服务），可独立编码。

**文件**
- `internal/server/http_test.go`（或新增 `internal/server/preview_test.go`）
- 新增 `tests/preview_e2e.py`
- `tests/run_workflow.py`
- `skills/hs2-pilot/SKILL.md` 及 `make runtime` 生成的 `internal/assets/SKILL.md`
- 复核工作区已有的 `internal/server/app.go`、`internal/server/http.go`、`internal/cli/cli.go`、`internal/cli/help.go`、`internal/protocol/protocol.go`、`runtime/src/protocol.ts`、`runtime/src/windows.ts`、`protocol/fixtures.json`、`runtime/test/protocol.test.mjs`（保留，不重复改写）

**做法**
1. 先跑 `make check` 验证工作区已有的 `sourceTty` 与协议 fixture 改动；按 KTD3 确认 Go/TS 正则与 `preview.bridge` 字段约束一致。
2. 补 `hs2_layout_preview` 服务层参数/开关校验单测（参照 `http_test.go` 现有 `NewApp(dir, cfg, bridge.New(...))` + 注入 `b.Runner = stub` 的方式，stub 内记录 `stdin`）：`open` 缺 `uri` 或缺 `sourceTty`、非法 `sourceTty`（如 `/tmp/x`、`/dev/../etc/passwd`）、`status`/`exit` 携带 `sourceTty` 或 `uri` 均返回 `INVALID_ARGUMENT` 且 stub 调用次数不增加；`previewEnabled=false` 返回 `PREVIEW_DISABLED`；合法 `open`（`sourceTty: "/dev/ttys003"`）发出的 `preview.bridge` 请求 JSON 含 `"source":{"tty":"/dev/ttys003"}`，`exit` 只含 `action`（stub 返回 `data` 为任意 JSON 对象即可，或直接用现有 `bridgeStubRunner` 返回结构断言不报错）。并核对 `tools/list` schema 含 `sourceTty` 且工具列表权限行为不变。
3. `SKILL.md` 第 78 行示例改为带 `--source-tty /dev/ttysNNN`，并加一句 `open` 必填来源终端 PTY。
4. 编写 `tests/preview_e2e.py`（参数 `sys.argv[1]` 为输出目录，产出 `results.json` 与 `trace.jsonl`）：
   - 备份 `config.json`，设 `layoutEnabled=true`、`previewEnabled=true` 并重启服务；用 `hs2_eval` 检查 `typeof globalThis.__chromePreview === 'function'`，不满足则记录 `fatalError='PREVIEW_BRIDGE_NOT_LOADED'` 进入 `finally` 并最终 exit 1。
   - 写含唯一 `<title>{nonce}</title>` 的 `/tmp/{nonce}-preview.html`；用 `osascript` 在 Terminal 打开新窗口执行 `tty > /tmp/{nonce}.tty; exec -a {marker} sleep 180`，轮询 `window list` 找出新出现的窗口 `T` 并读取 tty 文件内容（断言匹配 `^/dev/ttys[0-9]+$`）。
   - 用 `hs2_eval` 将 `T` 的 frame 设为屏幕可用区域约 80% 宽的初始值并聚焦，读回确认后记录 `frame0`，`layout save` 得 `snapId`。
   - 按 KTD3 执行 `open → status/几何稳定读回 → exit → status 稳定 → layout restore → frame 容差读回`，并跑负例（`open` 缺 `--source-tty`、`--source-tty /tmp/notty`、`exit --source-tty /dev/ttys001`、非本地 `https://` URI 均非零退出且 `code == 'INVALID_ARGUMENT'`，且负例前后 `T` 的 frame 未变）。
   - `finally` 精确关闭带 `{marker}` 的本测试 Terminal 窗口（沿用 `p5_e2e.py` 的 osascript marker 匹配 + `w.close()` 兜底）、清理临时 tty/HTML 文件、恢复原 `config.json` 并重启服务确认 health。
   - `results['autoPass']` 仅由上述断言计算，`sys.exit(0 if autoPass else 1)`。
5. 更新 `tests/run_workflow.py` 与 `SKILL.md` 后运行 `make runtime`。

**场景与验收**
- `make check`（Go 单测、`go vet`、TS `tsc`、Node fixtures、嵌入资源 drift 检查）通过。
- 在不开 Neovim、无人工操作的情况下运行 `python3 tests/preview_e2e.py artifacts/<run-id>/preview` 退出 0，`results.json` 同时记录 `autoRestoreFrameAfterExit` 与 restore 后的零容差（≤5pt）证据。
- 缺 `sourceTty` 等负例被拒绝且窗口 frame 未变。

### U3. 汇总、指引同步、本机部署与回归

**目标与依赖** R1、R5。依赖 U1、U2。

**文件**
- `tests/run_workflow.py`（若 U2 未覆盖完汇总细节则在此收尾）
- `AGENTS.md` 与 `CLAUDE.md`（内容逐字节一致）
- `README.md`、`REPORT.md`（仅在仍引用 P5 人工点击 BLOCKED / exit 20 或 `layout preview` 旧参数处更新；历史运行目录 `artifacts/` 不改）
- `skills/hs2-pilot/SKILL.md`（如 U2 外还有 P5 人工门槛描述）

**做法**
1. 全局搜索 `physicalHumanTapGate`、`exit 20`、`人工.*点击`、`layout preview --action open`，清理过时说明。`AGENTS.md` 改完立即复制为 `CLAUDE.md` 并 `cmp` 确认一致。
2. 依次执行：
   - `make runtime && make check && make build`
   - 读取 `~/Library/LaunchAgents/local.hs2-pilot.daemon.plist` 的 `ProgramArguments[0]`；若非 `./hs2-pilot` 则 `install -m 0755 ./hs2-pilot <路径>`，执行 `hs2-pilot service restart --json`（plist 缺失则 `service install`），核对 `service status --json` 与 `health --json`。
   - 覆盖安装 Skill 到 `~/.agents/skills/hs2-pilot/SKILL.md` 与 `~/.claude/skills/hs2-pilot/SKILL.md`（注意后者常为符号链接，先移除旧 `hs2-pilot` skill 文件再用新二进制 `skill install --dir ~/.agents/skills` 或写入 `skill show` 输出，保持符号链接关系或按 `AGENTS.md` 约定处理，勿动其他 skill）。
3. 串行运行并如实记录退出码与 artifacts：`make test-mac`、`make test-workflow`、`make test-memory`、`make test-release`（产物归档到 `artifacts/<run-id>/`，含 `environment.json`、各步 `results.json`、trace 和汇总 `REPORT.md`）。若 P3/P4 等历史脚本出现与本次改动无关的环境前置失败，保留原始输出并在报告中单独归因，不得改判 PASS 或隐瞒。

**场景与验收**
- `AGENTS.md` 与 `CLAUDE.md` 完全一致，`make check` 不含 stale asset。
- 新跑出的 `make test-workflow` 汇总只有 `pass`/`fail`，P5 与 P2-preview 均为 `pass` 且整体退出 0（或对其他历史阶段失败给出原始证据）。
- 运行中的 daemon 使用新二进制（PID/启动时间更新），两个 Skill 路径内容与 `skill show` 一致，日常 `config.json` 未被永久改动。

---

## Verification Contract

- 静态与构建门槛：`make runtime`、`make check`、`make build` 全过；`CLAUDE.md` 与 `AGENTS.md` 同步。
- 无人值守硬门槛：`python3 tests/p5_e2e.py <dir>` 和 `python3 tests/preview_e2e.py <dir>` 在无人工点击、无横幅点击、无 Neovim 按键、无挂载 tmux PTY client 的条件下退出 0。这两条是本次功能正确性的判据。
- 阶段回归门槛：`make test-workflow`（P2、P2-preview、P3、P4、P5）整体退出 0 且无 blocked 类退出码；`make test-mac`、`make test-memory`、`make test-release` 执行并如实记录结果。
- 现场恢复门槛：所有 E2E 的 `finally` 路径都恢复原 `config.json`、重启并确认服务 health、卸载或复原测试模块绑定、关闭自有测试窗口、杀掉自有 tmux server 并清理自有持久化 history/dedup 前缀。恢复失败本身记为测试失败，不能忽略。

## Definition of Done

- U1、U2 的自动测试在无点击条件下可重复通过（P5 至少连续跑 2 次无抖动通过，预览至少 1 次完整通过），负例确实拒绝且窗口不变。
- `run_workflow.py` 不再有任何固定 BLOCKED/exit 20 路径；报告中人工/系统横幅点击、挂载 client tmux 集成均明确标为未纳入自动门槛，未冒充已验通过。
- 已移除试验性或本计划弃用的代码路径（不新建 `tests/notification_ui.py`，`p5_e2e.py` 无 `pty.fork` 主门槛残留）。
- 按 `AGENTS.md` 完成本机二进制、LaunchAgent 服务、用户 Skill 的以旧换新，`service status` 与 `health` 正常，日常配置与 `init.js` 未被改动。
