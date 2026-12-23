---
name: hs2-pilot
description: Control macOS Hammerspoon 2 windows safely from an Agent through hs2-pilot (Streamable HTTP MCP or CLI). Use when listing/focusing windows, saving a layout, splitting a terminal and browser side by side, or restoring after a Markdown/HTML preview. Only supports `hs2` and HS2 TypeScript/JavaScript, never legacy `hs` or Lua.
---

# hs2-pilot 操作指南

仅适用于 macOS + Hammerspoon 2（`hs2`）。不支持旧版 `hs`、Lua、SSH 远程桌面、多屏跨 Space 布局。普通使用不需要 Node.js/npm/TypeScript。

## 1. 首次接入与自检

1. 安装并启动 Hammerspoon 2，在 `init.js` 中确保有 `hs.ipc.start()` 后 Reload Config；安装 CLI：`hs2` 内执行 `hs.ipc.installBinary()`（本机通常装到 `/opt/homebrew/bin/hs2`）。窗口操作需要“系统设置 → 隐私与安全性 → 辅助功能”允许 Hammerspoon 2。
2. 按顺序执行：
   - `hs2-pilot doctor --json`
   - `hs2-pilot config init`（保留已有配置，目录 0700、文件 0600；默认只启用 inspect/layout/titles 凭据文件，不开启窗口移动）
   - 若需要分屏：`hs2-pilot config set --layout-enabled=true`，然后 `hs2-pilot service restart`（未执行 install 时用 `service install`）。layout 还需要带 `layout` scope 的凭据（默认文件 `layout.token`）。
   - `hs2-pilot service install` / `hs2-pilot service status`
   - `hs2-pilot mcp config --json`：读取 URL 和 `HS2_PILOT_TOKEN` 环境变量名，**命令输出不含令牌**。在启动客户端的环境里执行 `export HS2_PILOT_TOKEN="$(cat '<输出的 tokenFile 路径>')"`，把 `mcpServers` JSON 片段合入对应客户端配置后重新加载。不要覆盖整个客户端配置文件，也不要把令牌写进 URL。
   - 如果只运行命令行：`hs2-pilot skill show` 可直接查看本文件。

权限 scope：
- `inspect`：默认只读工具（health、窗口/屏幕查询、API 检索、配置状态）。
- `titles`：读取窗口标题（layout 凭据也可读标题）。默认窗口查询不含标题。
- `layout`：保存/分屏/恢复，且配置 `layoutEnabled=true` 才生效。
- `dev`：测试配置重载与诊断（需 `devEnabled=true`，独立测试配置）。
- `notify`：本地通知历史/事件（需 `notifyEnabled=true`）。
令牌不能通过工具参数或 CLI 参数提权。不同令牌的快照互相隔离；CLI 与 MCP 要互相恢复时，给 CLI 传 `--token-file <同一 token 文件>`（或 `HS2_PILOT_TOKEN_FILE`）。

## 2. 入口选择

- 已连接 MCP：先 `tools/list` 看实际可用工具，再调用 `hs2_health`。即使返回里 `hs2Ok:false` 或 `capabilityOk:false`，也说明服务在线并给出了 `error.code` 与修复步骤。
- 未连接 MCP：所有业务工具都有对应 CLI，带 `--json` 使用：
  - `hs2_health` → `hs2-pilot health --json`
  - `hs2_window_list` → `hs2-pilot window list --json`（加 `--include-title` 需 titles scope）
  - `hs2_window_focused` → `hs2-pilot window focused --json`
  - `hs2_screen_list` → `hs2-pilot screen list --json`
  - `hs2_layout_save` → `hs2-pilot layout save ... --json`
  - `hs2_layout_split` → `hs2-pilot layout split ... --json`
  - `hs2_layout_restore` → `hs2-pilot layout restore ... --json`
- CLI 和 MCP 走同一个常驻服务、同一个串行队列和同一套业务错误码。成功退出码 0，参数错误 2，其他失败 1；MCP 业务失败 `isError=true`，`structuredContent.code` 给出原因。

## 3. 按 ID 选窗、保存、分屏、恢复

窗口 ID 是数字，窗口标题可能重复或变化。**永远不要按标题自动替换目标窗口**。所有窗口操作限同一显示器、当前 Space 的普通可调整窗口（非最小化、非全屏、标准窗口）。

```bash
# 1. 查询窗口，从输出 JSON 的 windows[].id 记录终端与浏览器窗口 ID（确认 pid/bundleId/frame）
hs2-pilot window list --json

# 2. 先只保存终端，建立 pending 快照并缓存当时浏览器候选窗口的位置
hs2-pilot layout save --window-ids <TERM_ID> --json
# 得到 snapshotId，例如 snp_0123456789abcdef

# 若终端已有浏览器窗口（未走预览），也可一次保存两个：
# hs2-pilot layout save --window-ids <TERM_ID>,<BROWSER_ID> --json

# 追加浏览器窗口，保留最初原焦点和缓存的旧位置（若复用了缓存的浏览器窗口）：
hs2-pilot layout save --window-ids <BROWSER_ID> --snapshot-id <SNAPSHOT_ID> --json

# 3. 分屏：默认比例 0.55（允许 0.3–0.7），固定用左窗口屏幕可用区域
hs2-pilot layout split --left <TERM_ID> --right <BROWSER_ID> --ratio 0.55 --snapshot-id <SNAPSHOT_ID> --json

# 4. 恢复前先预演（只读，不移动任何窗口，不重新分配焦点）
hs2-pilot layout restore --snapshot-id <SNAPSHOT_ID> --dry-run --json

# 5. 执行恢复（幂等：已经回到原位的窗口会跳过，第二次恢复不重复移动）
hs2-pilot layout restore --snapshot-id <SNAPSHOT_ID> --json
```

快照保存于 `~/Library/Application Support/hs2-pilot/snapshots/<身份>/`（0600 原子写入），默认 24 小时过期，重启服务后仍可恢复；未恢复完成的快照保留供诊断，恢复前不删除。

### 与已有 Space-Vim Chrome Preview 桥接配合（可选）

本机若已在 HS2 `init.js` 中加载 `preview.js`（提供 `globalThis.__chromePreview`），可在配置中开启 `previewEnabled` 后使用：

```bash
hs2-pilot layout save --window-ids <TERM_ID> --json   # 先缓存候选浏览器位置与焦点
hs2-pilot layout preview --action open --uri file:///absolute/path/to/page.html --source-tty /dev/ttysNNN --json
# open 必填 --uri 与 --source-tty（发起预览的本地终端 PTY，可用终端内 `tty` 命令取得）；exit/status 均不接受 uri 或 sourceTty
hs2-pilot window list --pid <CHROME_PID> --json       # 轮询直到预览窗口出现；不唯一时明确选其 ID
hs2-pilot layout save --window-ids <PREVIEW_OR_BROWSER_ID> --snapshot-id <SNAPSHOT_ID> --json
hs2-pilot layout split --left <TERM_ID> --right <BROWSER_ID> --ratio 0.55 --snapshot-id <SNAPSHOT_ID> --json
hs2-pilot layout restore --snapshot-id <SNAPSHOT_ID> --dry-run --json
hs2-pilot layout restore --snapshot-id <SNAPSHOT_ID> --json
```

参数与错误约定：`open` 缺 `--uri` 或 `--source-tty`、`sourceTty` 不是本地 PTY 设备名、URI 非本地 `file://`，或 `status`/`exit` 携带 `uri`/`sourceTty`，均返回 `INVALID_ARGUMENT`（CLI 退出码 2），不会触发预览；未开启 `previewEnabled` 返回 `PREVIEW_DISABLED`；桥接返回 `accepted:false` 映射为 `PREVIEW_REJECTED`。遇到拒绝或结果未知先用 `layout preview --action status` 读回状态，不要盲目重发 `open`。

不要擅自关闭用户的预览标签页或普通窗口；新建窗口默认保留。

## 4. 冲突、未知结果与故障恢复（重要）

- `CONFLICT`：快照后窗口被手动移动、拓扑/屏幕变化或目标跨屏。不会静默覆盖用户新布局。先 `layout restore --snapshot-id <ID> --dry-run` 查看差异，确认后再决定是否恢复，或重新 `layout save` 新快照。
- `SNAPSHOT_MISMATCH` / `SNAPSHOT_INCOMPLETE`：分屏目标与快照两个窗口不一致或只存了一个窗口。先补存窗口。
- `SPLIT_ROLLED_BACK`：第二步失败时已尝试恢复第一步，返回 `applied/restored/failed/conflicts` 明细。检查桌面状态后再操作。
- `TIMEOUT` 且带 `outcomeUnknown`（或任何写入结果未知）：**不要立刻重试写操作，也不要换 MCP/CLI 另一入口重复写入**。先用 `window list` / `layout restore --dry-run` 读回现场，再决定下一步。
- `BUSY`：队列已满（最多 16 个排队请求），稍后重试查询。取消的请求不会随后执行。
- `LAYOUT_DISABLED`：用户未开启 layout。执行 `hs2-pilot config set --layout-enabled=true` 并重启服务，同时确认使用 `layout.token`。
- `FORBIDDEN`：凭据 scope 不够或功能未开启；向用户说明需要的 scope，不要试图用参数绕过。
- IPC 故障（`IPC_UNAVAILABLE`、`APP_NOT_RUNNING`、`IPC_DISABLED`）：运行 `hs2-pilot doctor --json`。按 `next` 步骤启动 Hammerspoon 2、确认 `hs.ipc.start()` 并 Reload Config，或检查登录项里 HammerspoonIPCBroker 是否被禁用。HS2 重载后服务无需重启即可再次调用。
- 快照过期（24h）：重新 `layout save`。

## 5. 本地 Agent 通知（P5，可选）

先导出并加载常驻模块（回调由常驻模块持有，客户端退出后仍在）：

```bash
hs2-pilot notify module export --dir ~/.config/hs2-pilot-notify
hs2-pilot notify module load --path ~/.config/hs2-pilot-notify/notify-module.js
# 跨 HS2 重载持久启用：把 init.js 中加入
# require('/Users/<you>/.config/hs2-pilot-notify/notify-module.js').start()
# 解除绑定：hs2-pilot notify module unload --path ~/.config/hs2-pilot-notify/notify-module.js （或移除该行后 Reload Config）
```

通知需要 `notifyEnabled=true`（`config set --notify-enabled=true` 后重启服务）和 `notify` scope 凭据（`token create --name notify --scopes inspect,notify`）。系统通知权限拒绝时，事件仍写入本地历史，可 `hs2-pilot notify history --json` 查询。点击回调由服务端重新核对窗口 PID、tmux session/window/pane 与 client 映射后才切焦点；多个 client 有歧义或 pane 已关闭时明确失败，不乱跳窗口。

## 6. P3 API 检索与 P4 测试配置（开发者）

- `hs2-pilot api index --dts <hammerspoon.d.ts 路径>`（仅建索引需要本机 Node；查询离线运行）：之后 `hs2-pilot api search "<query>" --json` 或 MCP `hs2_api_search` / `hs2_api_inspect`。短名歧义时返回 `candidates`，改用完整名。声明摘要变化会返回 `stale:true`，重新 `api index` 即可；索引更新绝不改变工具权限。
- P4/D1 只在显式配置的隔离测试目录运行：`dev setup`（离线初始化项目 `src/bundle.ts`、bootstrap 与首个包）/ `dev build [--entry <相对.ts>]` / `dev reload --expected-build-id` / `dev status` / `dev diagnostics`。
- MCP `hs2_dev_build`（scope `dev` + `devEnabled=true`）与 `hs2-pilot dev build --json` 走同一常驻服务与串行队列：只调用服务端固定 `tools/build-config.mjs`，`buildId` 由服务端生成（不接受调用方 `--build-id`/`--out` 或任意命令，配置项 `devBuildCommand` 已废弃清空），`entry` 必须是 `devProjectDir` 内相对 `.ts` 路径（拒绝绝对路径、`..`、符号链接）。返回 `deployed:false` 表示构建不隐式部署；用 `hs2_config_reload(expectedBuildId)` / `dev reload --expected-build-id <buildId>` 部署。类型/语法失败返回 `CONFIG_BUILD_FAILED` 与 `details.diagnostics[]`（`file/line/column/code/message/stage`），旧候选包与运行包均保持不变。
- `buildId` 是测试配置版本，与内嵌运行层 `bundleId` 分开。重载失败自动从进程外磁盘文件恢复上一包，不要依赖损坏的配置自救。
- 增量诊断 `hs2_diagnostics_tail` / `hs2-pilot dev diagnostics [--after <cursor>] [--limit 50] [--level error] [--stage callback] [--build-id <ID>]`（`dev` scope + `devEnabled=true`）：游标 `<runtimeId>:<seq>` 是 opaque 字符串，客户端只用返回的 `nextCursor` 续读；跨重载旧游标返回 `reset:true`（当前缓冲区快照，需重建基线）；环形缓冲区（200 条 / 256 KiB 软上限）溢出看 `dropped`（`dropped > 0` 时“没看到错误”不等于从未发生）。栈在 source map 可用时映射为 TS 位置并设 `sourceMapped:true`，原始栈在 `rawStack`。
- 只读故障定位 `hs2_dev_diagnose` / `hs2-pilot dev diagnose [--trace-id <ID>] [--build-id <ID>] [--compare-to <ID>] [--include-state]`（`dev` scope + `devEnabled=true`）：返回 `verdict`（`healthy|failed|degraded|inconclusive`）、`failureStage`、`findings`（`status` 区分 `confirmed`/`hypothesis`，每条带 `evidence` 游标/字段引用和 `recovery`）、`timeline`、`stateReadback`（不含窗口标题）与 `missingEvidence`。诊断过程只读，绝不重放热键、移动窗口或重载。`--compare-to` 在缺少基线观察证据时输出 `comparison.comparable=false` 并列入 `missingEvidence`，不把差异直接归因于代码改动。
- 证据包 `hs2_dev_debug_export` / `hs2-pilot dev debug export [--trace-id <ID> | --run-id <ID>]`（`dev` scope + `devEnabled=true`）：写入服务端私有状态目录固定 `diagnostics/<runId>/`（不能传目录路径），含 `manifest.json`（6 个数据文件的 SHA-256、`complete`、`truncated`、`missingFiles`、`missingEvidence`、`redactionCount`）与 6 个数据文件。默认不含令牌、哈希、窗口标题、环境变量或源码快照；单包上限 1 MiB，保留 20 包 / 7 天；截断或证据缺失时 `complete:false`。
- 异常捕获边界：SDK/`wrapCallback` 包装的回调可捕获同步异常及可观察 Promise rejection（`stage:'callback'`）；HS2 引擎无全局异步 rejection 钩子，工具输出与 `unhandledAsyncErrors` 如实标为 `unavailable`。console 捕获为 bootstrap opt-in（`enableConsoleCapture()`），保留原 console 输出并防递归。

- 受控资源与业务事件（D3，均 `dev` scope + `devEnabled=true`）：`hs2_runtime_inventory` ↔ `hs2-pilot dev inventory --json` 返回 SDK 登记资源的数量与 `triggerCount`/`active`；`hs2_event_tail` ↔ `hs2-pilot dev events [--after <c>] [--limit N] [--type hotkey]` 返回游标分页的语义事件（`type/name/data/source`），其中 `source` 区分 `physical`（真实物理热键回调）、`direct`（测试直接触发）与 `script`（脚本 `emit`），不要把 `direct` 冒充成物理按键证据。
  - 覆盖边界：两者都只统计测试项目 SDK（`register(kind,id,description,handle)` / `markTriggered(id,data)` / `emit(type,name,data)` / `stop()`）显式登记或发送的对象（工具 `coverage` 字段为 `"instrumented resources only"`），不宣称能发现业务脚本直接用 HS2 API 创建而未登记的监听器。`counts` 只统计 `active=true` 资源；重复 `id` 登记会明确报错且不会叠加监听器；`stop()` 幂等清理当前运行仍存活的受控句柄。单次热键应只产生一条 `markTriggered` 语义事件，连续重载后 `inventory` 同类 `counts` 不应增长。

- 已验证版本与手动回滚（D4，均 `dev` scope + `devEnabled=true`）：`hs2_dev_versions` ↔ `hs2-pilot dev versions --json` 只列出经过完整重载验证（新 `runtimeId`、匹配 `buildId`、`ready`、真实窗口查询）的版本（最多 5 个，当前 `active` 与 `previous` 保护版本不被清理）；只构建未加载或验证失败的版本不会进入列表。`hs2_dev_rollback` ↔ `hs2-pilot dev rollback --build-id <ID> --json` 回滚到版本库中的已验证版本，回滚前备份当前运行包并校验版本文件 SHA-256 与语法，失败自动恢复回滚前版本并验证。`VERSION_STORE_CORRUPT` / `VERSION_METADATA_CORRUPT` 表示磁盘元数据损坏，不会覆盖运行包；带 `outcomeUnknown` 的超时必须先 `dev status` 读回，禁止盲目重试。

- 能力发现、模板与脚手架（D5）：
  - `hs2_capabilities` ↔ `hs2-pilot dev capabilities --json`（`inspect` scope 即可，无需 `devEnabled`）：查 HS2 版本、运行层 `bundleId`、声明版本与 API 索引 `stale`、dev 配置与固定构建工具可用性、功能开关、已验证模板列表、`unhandledAsyncErrors:"unavailable"` 等诊断边界。
  - 模板以 MCP Resources 提供（`hs2://templates/hotkey-focus`、`split-layout`、`application-watcher`、`window-watcher`、`timer`，MIME `application/json`），CLI 对应 `hs2-pilot dev templates --json` 与 `hs2-pilot dev template <name> --json`（只读本地命令，输出与 Resource 文本字段一致，含 `code`、`apis`、`registration`、`cleanup`、`verify`、`dtsVersion`、`stale`）。模板全部经本机 `hammerspoon.d.ts` 的 tsc 严格类型检查；`stale:true` 时先 `hs2-pilot api index` 核对本机声明，不要盲目复制代码。
  - 脚手架：`hs2_dev_scaffold` ↔ `hs2-pilot dev scaffold --template <name> --target <src/new.ts> --json`（`dev` scope + `devEnabled=true`），只创建 `devProjectDir` 内的新 `.ts` 文件，拒绝覆盖、路径穿越和符号链接。写入后用 `dev build --entry <target>` 与 `dev reload --expected-build-id` 部署，不会自动重载。

- 统一脚本测试与验收（D6）：`hs2_dev_test` ↔ `hs2-pilot dev test`（均 `dev` scope + `devEnabled=true`；默认凭据 `credentials/dev.token`）。
  - `--suite unit`：在固定 `<devProjectDir>/test` 目录运行 Node 内置 `node:test`（MCP/CLI 不可传测试文件或命令），报告 `layer="unit"`、`accessesRealHS2=false`，不触碰真实 HS2，也不能当作 GUI 验收。
  - `--suite integration --scenario <name> [--repeat 10] [--stop-on-failure=true] [--trigger-source direct|physical]`：只运行固定 allowlist 场景（`--list` 查看）：`build-error-no-deploy`、`init-error-recovery`、`hotkey-single-fire`、`reload-no-duplicate-resources`、`app-focus`、`window-split`、`layout-restore`、`target-window-closed`、`version-rollback`、`unknown-write-readback`。不接受脚本/命令/回调。窗口移动类场景只用测试自建的 `build/testwindows` 窗口并在 `restore` 清理；调用方缺 `layout` scope 时这些场景判 `blocked`（列出缺失 scope），不会执行窗口写入。`--trigger-source` 区分 `direct`（直接调用测试回调）与 `physical`（物理按键），事件 `source` 字段一致标记。
  - 生命周期与断言：每轮经历 `discover → preflight → arrange → act → wait/readback → assert → restore`；断言覆盖 `eventCount/eventOrder/noDiagnostic/inventoryCount/focusedWindow/windowFrame/applicationState/versionLoaded/unchangedState/restoredState`（含容差与有界 `eventually`）。写结果未知只做读回不盲重试。取消或单场景硬超时会用全新有界 context 完成 `restore`，对应 `inconclusive`（确定性断言已失败或恢复失败则为 `fail`）。
  - Verdict 与退出码：`verdict` 为 `pass|fail|blocked|inconclusive`；`repeat` 内任一轮 `fail`（或 `restore.passed=false`）则整体 `fail`，即使其他轮通过也不掩盖。CLI 仅在整体 `pass`（或 `--list` 成功）时退出 0，参数错误退出 2，`fail/blocked/inconclusive` 均退出 1 并保留原始 `verdict`。报告含 `runId/traceId`、每轮断言/恢复/读回，并自动导出 `debugBundle="diagnostics/<runId>"` 供 `dev debug export --run-id` 复查。长 soak 用 Python/CLI 测试驱动器串行分批调用（单次 MCP `repeat` ≤ 10），不开不可控后台任务。

### 脚本开发故障诊断决策树（每条路径均有测试覆盖）

1. **先看构建是否成功**：`dev build` 失败且 `code=CONFIG_BUILD_FAILED` → 读 `details.diagnostics[]`（`file/line/column/stage`）修复 TS 源码；此时 `deployed:false`，旧候选与运行包未变，禁止重载。超时为 `BUILD_TIMEOUT`；路径/未知参数为 `INVALID_ARGUMENT`（退出码 2）。对应测试：`TestBuilderBuildSuccessAndFailurePreserveCandidate`、`TestDiagnoseRulesAndReadOnly`。
2. **构建成功但行为还是旧的**：对比 `dev status` 的 `runtime.buildId` 与候选 `buildId` / `dev diagnose` 的 `CANDIDATE_NOT_DEPLOYED` 或 `BUILD_NOT_LOADED` → 执行 `dev reload --expected-build-id <buildId>`（dev 凭据 + `devEnabled=true`），确认返回新 `runtimeId`、`ready:true` 和 `verifiedWindowQuery:true`。不要盲目重复构建。
3. **重载后初始化失败或回滚**：看 `RUNTIME_INIT_FAILED`（`stage=runtime_init`）及 `dev diagnostics --stage runtime_init --level error` 的 `stack`/`sourceMapped`；再跑 `dev diagnose`，确认 `previousRestoredFromDisk` 与 `rollbackReloadVerified` 是否恢复了上一版。对应测试：`TestDiagnoseRulesAndReadOnly`、`tests/p4_e2e.py` RuntimeFailureRollback。
4. **IPC 不可达**：`dev status` 显示 `ipcReachable:false` 或 `diagnose` 报 `IPC_UNREACHABLE`（confirmed）+ 原因 hypothesis → 先 `hs2-pilot doctor --json`；若 `LastReload` 为 `IPC_UNREACHABLE`（测试包调用 `hs.ipc.stop()`），检查 `previousRestoredFromDisk`，必要时外部重启 Hammerspoon 2 从已恢复的磁盘 `bundle.js` 恢复。对应测试：`TestDiagnoseRulesAndReadOnly`、`tests/p4_e2e.py` IPCDisconnect。
5. **权限不足**：`diagnose` 报 `ACCESSIBILITY_PERMISSION_MISSING` 或 `health.accessibility=false` → 让用户在“系统设置 → 隐私与安全性 → 辅助功能”允许 Hammerspoon 2，再读回 `hs2_health`。对应测试：`TestDiagnoseRulesAndReadOnly`。
6. **回调已注册/已触发但动作或行为不对**：用 `dev diagnose --include-state` 区分：`CALLBACK_THROWN`（看游标事件和 `sourceMapped` TS 位置）→ 修复回调；`CALLBACK_ACTION_FAILED`（事件存在但焦点/窗口断言失败）→ 核对动作参数与目标窗口状态；`EVENT_COUNT_MISMATCH`（次数不符）→ 结合来源字段（直接触发 vs 物理按键）与重载历史排查重复绑定。证据不足时 `verdict=inconclusive`，用 `dev debug export --trace-id <ID>` 保存证据或请求受控复现，不要自动重放写操作。对应测试：`TestDiagnoseRulesAndReadOnly`、`TestDebugExportIntegrityRedactionRetentionAndConcurrency`。
7. **写结果未知（outcomeUnknown / 超时）**：先只读回 `dev status`、`window list`、`dev diagnostics` 核对现场，再决定是否补写；诊断结论使用 `inconclusive`/`WRITE_OUTCOME_UNKNOWN`，绝不盲重试。
