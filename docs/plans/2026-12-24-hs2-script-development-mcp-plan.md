---
title: HS2 脚本开发 MCP 闭环计划
type: feature
status: completed
date: 2026-12-24
baseline: hammerspoon2-mcp-development-plan.md (P0–P5)
target: v0.4
execution: completed
---

# HS2 脚本开发 MCP 闭环计划

## 1. 目标与现状

### 1.1 目标

在现有窗口控制、API 检索和隔离配置重载之上，形成可供 Agent 反复执行的脚本开发闭环：

```text
查 API → 编辑脚本 → 构建候选包 → 隔离重载 → 触发行为
     → 读取事件与错误 → 核对运行状态 → 继续修改或回滚
```

本计划各单元（U1–U6）均已实现并完成验收；真实 HS2 硬门槛证据见 `artifacts/script-dev-v04-full3/script-dev/results.json`（36/36 pass），回归退出码见 `artifacts/u6-regression/exit-codes.json`。

### 1.2 当前基线

- `hs2_api_search` / `hs2_api_inspect` 已能查询本机 `hammerspoon.d.ts` 索引。
- `hs2_config_reload` 已能部署预构建候选包，验证 `runtimeId`、`buildId`、`ready` 和真实窗口查询，并在失败时恢复上一包。
- `hs2_config_status` 和 `hs2_diagnostics_tail` 已能提供基础状态与有界诊断。
- `dev build` 当前仅在 CLI 本地执行；MCP 没有构建入口。CLI 与 MCP 尚未共享同一个构建服务。
- 构建错误主要是截断文本，诊断事件没有稳定的增量游标和结构化级别。
- 当前运行状态只报告监听器总数，不能列出热键、watcher、timer 等资源的归属和触发情况。
- 自动失败恢复依赖 `bundle.prev.js`，尚不支持在多个已验证版本之间手动回滚。

### 1.3 交付优先级

1. **D1：共享构建服务与 MCP 构建工具**。
2. **D2：结构化、增量诊断、故障定位与证据包**。
3. **D3：运行资源清单与业务事件流**。
4. **D4：已验证版本历史与手动回滚**。
5. **D5：能力发现、验证模板与受控脚手架**。
6. **D6：统一的脚本测试、断言、回归与验收协议**。

D1–D4 与 D6 是 v0.4 核心交付。D6 的测试协议和证据格式从 D1 开始同步建设，每个阶段必须同时交付正例、负例、故障注入和恢复测试，不能等功能完成后再补验收。D5 可以拆成后续版本。

## 2. 范围与安全边界

### 2.1 本期范围

- 仅支持 macOS、Hammerspoon 2、TypeScript/JavaScript。
- 所有构建、重载、诊断和回滚仅针对 `dev setup` 配置的隔离测试项目与测试配置目录。
- MCP 只调用服务端预先配置的固定构建工具，不接收调用方提供的 shell、构建命令或任意代码。
- CLI 与 MCP 共用参数校验、业务错误码和构建实现；公开 CLI 构建与重载通过同一个常驻服务和串行队列执行。
- `dev setup` 继续负责离线初始化和首个测试包创建，避免形成“服务尚未配置，却必须先调用服务才能初始化”的循环依赖。

### 2.2 明确排除

- 不开放通用 `eval`、`execute_javascript`、`run_shell` 或任意文件写入工具。
- 不修改日常 `init.js`，不把测试配置自动提升到日常配置。
- 不抓取未经实测的 macOS 系统控制台，不把 HS2 全局对象自动枚举能力作为前提。
- 不在本计划中扩展通用窗口操作、跨屏、跨 Space、旧版 `hs` 或 Lua 支持。
- 不允许 MCP 参数改变 Node、构建工具、输出目录或测试配置根目录。

### 2.3 统一权限

| 能力 | Scope | 额外开关 |
|---|---|---|
| API 检索、能力发现 | `inspect` | 无 |
| 配置状态 | `inspect` | 无 |
| 构建、诊断、事件、资源清单 | `dev` | `devEnabled=true` |
| 重载、手动回滚、脚手架写入 | `dev` | `devEnabled=true` |
| 场景测试 | `dev` | `devEnabled=true`，场景仍受具体窗口权限约束 |

所有新工具同时加入 `policy.toolScope`、`server.toolSpecs()` 与 `App.runToolInner`，保持工具列表与执行入口双重鉴权。

### 2.4 诊断与测试的核心地位

本项目后续控制的界面行为最终都应能沉淀为脚本，因此诊断和测试必须回答的不只是“MCP 调用是否成功”，还包括：

- 用户脚本是否真的被构建、部署并加载了预期版本。
- 热键、watcher、timer 是否注册，是否重复，是否确实触发。
- 回调已触发后，目标动作为什么没有生效。
- 故障位于源码、构建、部署、HS2 初始化、IPC、权限、业务回调还是桌面状态。
- 一次修改是否引入重复事件、焦点错误、布局偏差、资源泄漏或间歇性失败。
- 测试失败后能否恢复现场，并用保存的证据独立复盘。

每个写入型脚本能力都必须具备“前置状态 → 动作 → 有界等待 → 状态读回 → 断言 → 清理恢复”的验收路径。只有进程退出码为 0、IPC 调用成功或回调被触发，均不能单独作为业务通过证据。

### 2.5 统一关联标识

从 D1 开始，所有诊断与测试输出携带以下标识，并在 CLI、MCP、Go 服务和测试配置中使用相同名称：

| 标识 | 含义 |
|---|---|
| `requestId` | 单次 MCP/CLI 请求及对应 HS2 bridge 调用 |
| `traceId` | 一次脚本场景、测试动作或故障定位过程 |
| `runId` | 一次测试运行或诊断证据导出 |
| `buildId` | 候选或已加载业务包版本 |
| `runtimeId` | HS2 测试配置的一次实际加载 |
| `scenarioId` / `attempt` | 固定测试场景及第几次重复执行 |
| `eventCursor` | 诊断或业务事件在对应运行内的位置 |

物理热键等没有原始 `requestId` 的事件，使用 `runtimeId + eventCursor + timestamp` 关联；不得编造请求关联。跨进程时间只用于辅助排序，同一会话内的确定顺序以事件序号为准。

## 3. 目标工具与输出契约

### 3.1 D1：`hs2_dev_build`

**输入**

```json
{
  "entry": "src/bundle.ts"
}
```

- `entry` 可选；缺省使用 `dev setup` 记录的固定入口。
- 若提供，必须是 `devProjectDir` 内的相对 `.ts` 路径；拒绝绝对路径、`..`、符号链接和未知字段。
- `buildId` 由服务端生成，调用方不能指定输出路径或命令。

**成功输出**

```json
{
  "built": true,
  "buildId": "b-<server-generated>",
  "entry": "src/bundle.ts",
  "candidatePath": "<configured-candidate-path>",
  "bytes": 12345,
  "diagnostics": [],
  "deployed": false
}
```

`deployed:false` 表示构建不会隐式重载。下一步仍调用现有 `hs2_config_reload(expectedBuildId)`。

**失败输出**

- 使用 `CONFIG_BUILD_FAILED`、`INVALID_ARGUMENT`、`DEV_DISABLED`、`BUILD_TIMEOUT` 等稳定错误码。
- `details.diagnostics[]` 至少包含 `file`、`line`、`column`、`code`、`message`、`stage`。
- `details.deployed=false`，并明确旧候选包与运行包是否保持不变。

**CLI 对照**

```bash
hs2-pilot dev build [--entry src/bundle.ts] --json
```

CLI 与 MCP 返回同一 `buildId`、诊断结构和业务错误码。`dev setup` 内部仍可离线调用共享 Builder。

### 3.2 D2：增强 `hs2_diagnostics_tail`

**输入**

```json
{
  "after": "<opaque-cursor>",
  "limit": 50,
  "levels": ["error", "warn"],
  "stages": ["runtime_init", "callback"],
  "buildId": "b-..."
}
```

所有过滤字段可选；`limit` 默认 20，范围 1–100。

**输出**

```json
{
  "available": true,
  "source": "bootstrap and instrumented business events only",
  "runtimeId": "rt-...",
  "reset": false,
  "items": [
    {
      "cursor": "rt-...:42",
      "seq": 42,
      "ts": 1780000000000,
      "runtimeId": "rt-...",
      "buildId": "b-...",
      "level": "error",
      "stage": "runtime_init",
      "message": "sanitized message",
      "data": {},
      "stack": [],
      "sourceMapped": false
    }
  ],
  "nextCursor": "rt-...:42",
  "dropped": 0
}
```

- 游标由 `runtimeId` 与运行内单调递增 `seq` 组成；客户端只把它当作不透明字符串。
- 同一运行内重复请求不得重复返回已消费事件。
- 重载导致游标属于旧 `runtimeId` 时，返回当前缓冲区并设置 `reset:true`，由 Agent 重新建立基线。
- 缓冲区溢出时返回 `dropped` 数量；不得把旧事件冒充为完整日志。
- 默认保持现有脱敏规则，并限制 `data`、消息和堆栈大小。

**CLI 对照**

```bash
hs2-pilot dev diagnostics [--after <cursor>] [--limit 50] \
  [--level error] [--stage callback] [--build-id <ID>] --json
```

### 3.3 D2：`hs2_dev_diagnose`

这是面向 Agent 的只读故障定位入口。它汇总现有状态、诊断、事件、资源清单、版本和必要的窗口读回，用确定性规则生成证据化结论，避免 Agent 在多个工具之间无目的地轮询。

**输入**

```json
{
  "traceId": "trace-...",
  "buildId": "b-...",
  "compareToBuildId": "b-known-good",
  "includeEvents": true,
  "includeState": true
}
```

所有参数可选；默认诊断最近一次开发操作或测试运行。`includeState` 只允许调用现有受控读接口，默认不包含窗口标题。

**输出**

```json
{
  "verdict": "failed",
  "failureStage": "business_callback",
  "context": {
    "requestId": "req-...",
    "traceId": "trace-...",
    "buildId": "b-...",
    "runtimeId": "rt-..."
  },
  "findings": [
    {
      "code": "CALLBACK_THROWN",
      "status": "confirmed",
      "message": "The registered callback ran and threw an exception",
      "evidence": [
        { "kind": "event", "cursor": "rt-...:18" },
        { "kind": "diagnostic", "cursor": "rt-...:19" }
      ],
      "recovery": ["Inspect the mapped TypeScript location", "Fix and rebuild the candidate"]
    }
  ],
  "timeline": [],
  "stateReadback": {},
  "missingEvidence": []
}
```

- `verdict` 使用 `healthy | failed | degraded | inconclusive`；证据不足时必须返回 `inconclusive` 和 `missingEvidence`。
- `findings[].status` 区分 `confirmed` 与 `hypothesis`。推测不能写成确定根因。
- 每条结论必须引用可复核的事件游标、状态字段、构建诊断或窗口读回。
- `compareToBuildId` 用于与一个已验证版本比较资源数量、事件序列和相同场景断言，输出新增、消失及行为变化项；没有可同条件比较的证据时不得直接归因于代码差异。
- 诊断动作本身只读，不能为了复现故障而重放热键、移动窗口或重新加载配置。

**CLI 对照**：`hs2-pilot dev diagnose [--trace-id <ID>] [--build-id <ID>] [--compare-to <ID>] [--include-state] --json`。

### 3.4 D2：`hs2_dev_debug_export`

把一次故障或测试的证据保存为可独立检查的诊断包。输出目录固定在 hs2-pilot 私有状态目录下的 `diagnostics/<runId>/`，调用方不能指定任意路径。

诊断包至少包含：

```text
manifest.json          环境、工具版本、关联 ID、脱敏说明与完整性哈希
diagnostics.json       结构化错误、日志和游标信息
events.jsonl           有界业务事件时间线
inventory.json         受控热键、watcher、timer 清单
test-result.json       场景、断言、尝试次数和 verdict（如来自测试）
state-readback.json    必要的窗口、焦点、屏幕和配置状态读回
reproduction.json      固定场景名、输入、构建版本和可重复步骤
```

- 默认不包含令牌、凭据哈希、窗口标题、剪贴板、完整环境变量或无关文件。
- 源码位置可以保留项目相对路径；只有明确配置时才复制源码快照。
- 单包默认上限 1 MiB，最多保留 20 包或 7 天；清理不得影响当前版本库。
- 导出结果记录 `complete`、缺失文件和脱敏计数，不能把不完整证据包标为完整。

**CLI 对照**：`hs2-pilot dev debug export [--trace-id <ID> | --run-id <ID>] --json`。

### 3.5 D3：`hs2_runtime_inventory`

**输入**：无参数。

**输出**

```json
{
  "available": true,
  "runtimeId": "rt-...",
  "buildId": "b-...",
  "ready": true,
  "resources": [
    {
      "id": "focus-terminal",
      "kind": "hotkey",
      "description": "ctrl-alt-shift-p",
      "registeredAt": 1780000000000,
      "triggerCount": 1,
      "lastTriggeredAt": 1780000001000,
      "active": true
    }
  ],
  "counts": { "hotkey": 1, "watcher": 0, "timer": 0 },
  "coverage": "instrumented resources only"
}
```

资源通过测试配置 SDK 显式登记。首版只保证统计受控资源，不宣称能自动发现业务脚本直接创建的所有 HS2 对象。

**CLI 对照**：`hs2-pilot dev inventory --json`。

### 3.6 D3：`hs2_event_tail`

**输入**

```json
{
  "after": "<opaque-cursor>",
  "limit": 50,
  "types": ["hotkey", "application", "window"]
}
```

**输出**

- 使用与诊断一致的游标、重载重置和缓冲区溢出语义。
- 事件至少包含 `cursor`、`ts`、`runtimeId`、`buildId`、`type`、`name`、`data`。
- 业务事件与错误日志逻辑分层；底层可以复用同一个有界环形缓冲区。
- 单次测试热键必须只产生一条语义事件；直接触发与物理按键分别标记来源。

**CLI 对照**：`hs2-pilot dev events [--after <cursor>] [--limit 50] [--type hotkey] --json`。

### 3.7 D4：`hs2_dev_versions`

**输入**：无参数。

**输出**

```json
{
  "items": [
    {
      "buildId": "b-...",
      "verifiedAt": "2026-12-24T10:00:00+08:00",
      "active": true,
      "previous": false,
      "bytes": 12345
    }
  ],
  "capacity": 5
}
```

只列出通过重载验证的版本。构建成功但从未加载、加载失败或验证失败的候选包不得标为已知可用版本。

**CLI 对照**：`hs2-pilot dev versions --json`。

### 3.8 D4：`hs2_dev_rollback`

**输入**

```json
{ "buildId": "b-..." }
```

**输出**

```json
{
  "rolledBack": true,
  "fromBuildId": "b-current",
  "buildId": "b-target",
  "previousBuildId": "b-current",
  "runtimeId": "rt-new",
  "verifiedWindowQuery": true
}
```

- 只允许回滚到版本库中的已验证 `buildId`，不接受调用方路径。
- 回滚前保留当前已验证版本，失败时恢复回滚前版本并读回验证。
- 回滚也是写操作；超时或响应不可信时报告 `outcomeUnknown`，先查状态，禁止盲重试。

**CLI 对照**：`hs2-pilot dev rollback --build-id <ID> --json`。

### 3.9 D5：`hs2_capabilities`

返回 HS2 版本、内嵌 `bundleId`、声明索引版本与 `stale`、开发功能是否配置、构建工具是否可用、各能力开关状态，以及已实测的模板和诊断能力。不得包含令牌、凭据哈希或完整敏感配置。

**CLI 对照**：`hs2-pilot dev capabilities --json`。

### 3.10 D5：模板与受控脚手架

模板以 MCP Resources 和只读 CLI 输出提供：

```text
hs2://templates/hotkey-focus
hs2://templates/split-layout
hs2://templates/application-watcher
hs2://templates/window-watcher
hs2://templates/timer
```

```bash
hs2-pilot dev templates --json
hs2-pilot dev template hotkey-focus --json
```

每个模板必须包含用途、所需 API、最小完整代码、资源登记、清理方式、验证步骤和本机声明版本。模板中的 API 必须经本地 `hammerspoon.d.ts` 检查和真实 HS2 验证。

后续增加 `hs2_dev_scaffold(template, target)` 时，只允许写入 `devProjectDir` 内的新 `.ts` 文件，拒绝覆盖、路径穿越和符号链接。对应 CLI 为 `hs2-pilot dev scaffold --template <name> --target <relative-path> --json`。

### 3.11 D6：`hs2_dev_test` 与统一验收协议

`hs2_dev_test` 是脚本行为的业务验收入口。集成场景只运行测试包预先导出并在 allowlist 中登记的场景，不接受调用方脚本、命令或回调函数。

测试分为四层，报告中必须明确层级：

1. **静态检查**：D1 的 TypeScript 类型、语法和声明版本检查，回答“能否构建”。
2. **纯逻辑单元测试**：对几何计算、配置解析、状态归约等无 HS2 依赖代码使用 Node 内置 `node:test`；测试入口只能来自预先配置的测试目录，不能由 MCP 临时指定文件或命令。
3. **真实 HS2 集成场景**：验证资源注册、事件、应用与窗口行为，回答“脚本在 HS2 中是否正确工作”。
4. **重复回归与发布验收**：连续运行、故障注入、取消恢复和既有 P0–P5 回归，回答“修改是否稳定且没有破坏旧能力”。

单元测试可以使用纯逻辑 fake，但不能据此声称真实 HS2 或 GUI 行为通过；集成和发布结论必须来自真实运行与状态读回。

**输入**

```json
{
  "suite": "integration",
  "scenario": "hotkey-single-fire",
  "repeat": 10,
  "stopOnFailure": true,
  "traceId": "trace-optional"
}
```

- `suite` 为 `unit | integration`，默认 `integration`。
- `unit` 使用固定测试发现目录和 Node 内置 runner，返回逐测试断言与错误；不访问真实 HS2，不把它计入 GUI 验收。
- `integration` 的 `scenario` 必须来自 `dev.capabilities` 或测试包返回的固定场景清单。
- `repeat` 默认 1，单次 MCP 调用最多 10；每个场景必须有独立硬超时，整个调用也必须有总超时。
- `stopOnFailure` 默认 true；继续执行时也必须先恢复该轮现场，不能让失败状态污染后续尝试。
- 客户端取消或超时后不得遗留后台写入动作；长轮次 soak 由固定 CLI/Python 测试驱动器串行调用，不建立不可控后台任务。

**场景生命周期**

每个场景必须显式实现并记录以下阶段：

```text
discover → preflight → arrange → act → wait/readback → assert → restore
```

1. `discover`：返回场景需要的权限、应用、窗口、测试资源和断言能力。
2. `preflight`：检查 HS2、IPC、辅助功能、目标窗口身份、测试配置版本及初始状态；缺前置条件时判为 `blocked`。
3. `arrange`：只创建带本运行标记的测试资源，保存必须恢复的原始状态。
4. `act`：执行一个明确动作，例如直接触发受控热键回调、聚焦窗口或分屏；记录 `requestId/traceId`。
5. `wait/readback`：使用有界轮询读取事件和真实状态，禁止固定 sleep 后直接判通过。
6. `assert`：验证业务结果、副作用和不变量，而不是只验证 API 没有报错。
7. `restore`：恢复窗口、焦点、配置和测试资源；恢复失败会使整轮失败并保留证据。

**标准断言类型**

| 断言 | 业务含义 |
|---|---|
| `eventCount` | 一次动作恰好产生预期数量的事件，能发现重复绑定 |
| `eventOrder` | 初始化、回调、状态变化按预期顺序发生 |
| `noDiagnostic` | 指定阶段没有未预期 error/warn |
| `inventoryCount` | 重载或重复启动后资源数量不增长 |
| `focusedWindow` | 前台窗口 ID 与目标一致，不靠标题判断 |
| `windowFrame` | 窗口四字段在容差内，且目标屏幕/Space 未变化 |
| `applicationState` | 目标应用或受控对象状态符合预期 |
| `versionLoaded` | `runtimeId/buildId/ready` 与候选版本一致 |
| `unchangedState` | 负例或失败路径没有改变窗口、焦点和运行版本 |
| `restoredState` | 清理后现场回到基线或明确记录无法恢复项 |

断言支持固定参数的 `eventually` 有界等待；写操作结果未知时只能读回并判为 `inconclusive`，不能自动重放写动作。

**输出**

```json
{
  "runId": "run-...",
  "traceId": "trace-...",
  "scenario": "hotkey-single-fire",
  "verdict": "fail",
  "attempts": 3,
  "passed": 2,
  "failed": 1,
  "blocked": 0,
  "inconclusive": 0,
  "results": [
    {
      "attempt": 3,
      "verdict": "fail",
      "buildId": "b-...",
      "runtimeId": "rt-...",
      "durationMs": 1250,
      "assertions": [
        {
          "type": "eventCount",
          "passed": false,
          "expected": 1,
          "actual": 2,
          "evidence": ["rt-...:18", "rt-...:19"]
        }
      ],
      "stateReadback": {},
      "restore": { "passed": true, "details": [] }
    }
  ],
  "debugBundle": "diagnostics/run-..."
}
```

**Verdict 规则**

- `pass`：所有业务断言、无副作用断言和现场恢复全部通过。
- `fail`：任何确定性业务断言失败，或恢复失败。
- `blocked`：真实前置能力缺失，场景未执行；必须列出缺失条件。
- `inconclusive`：写入结果未知、证据不完整或环境变化导致无法确定业务结果。
- CLI 仅在整体 `pass` 时退出 0；参数错误退出 2；`fail/blocked/inconclusive` 均为非零且保留原始 verdict。汇总脚本不能把 blocked 或 inconclusive 算成通过。
- 重复执行时分别报告每轮结果，整体通过率不能掩盖中间失败；至少出现一次 `fail` 即整体失败。

首批固定场景：构建错误不部署、初始化异常恢复、热键单次触发、连续重载无重复资源、应用聚焦、双窗口分屏、布局恢复、目标窗口关闭、手动版本回滚、未知写结果读回。

**CLI 对照**

```bash
hs2-pilot dev test --suite unit --json
hs2-pilot dev test --suite integration --scenario <name> [--repeat 10] [--stop-on-failure=true] --json
hs2-pilot dev test --list --json
```

测试结束自动关联 `hs2_dev_debug_export` 所需的 `runId`。失败、阻塞和不确定结果必须保留证据；通过结果也保留简要断言与状态读回，防止“没有报错”被误记为业务成功。

## 4. 技术实现拆分

### U1：提取共享 Builder 并接入服务

**主要文件**

- `internal/cli/biz.go`：把现有构建编排提取为共享调用，保留 `dev setup` 初始化路径。
- `internal/devcfg/`：新增构建服务，负责路径校验、固定工具调用、超时、输出上限和结构化诊断。
- `tools/build-config.mjs`：输出稳定 JSON 诊断；构建成功后原子替换候选包。
- `internal/server/app.go`、`internal/server/http.go`、`internal/policy/policy.go`：注册 `hs2_dev_build`。
- `internal/cli/cli.go`、`internal/cli/help.go`：公开 CLI 改走共享服务，更新帮助。

**关键约束**

- 使用 `exec.CommandContext` 直接启动已配置 Node 和固定 `build-config.mjs`，不经过 shell。
- 构建进入现有串行队列，设置 60 秒上限；stdout/stderr 分别限长并脱敏。
- 所有输出必须位于固定候选路径；编译或语法检查失败时保留旧候选包和运行包。
- `devBuildCommand` 不在本阶段启用为任意命令入口；如需移除或改作严格白名单配置，另列迁移说明。

### U2：扩展诊断模型

**主要文件**

- `internal/devcfg/bootstrap.go`：为事件增加 `seq`、游标、级别、阶段、`buildId` 和有界结构。
- `internal/devcfg/manager.go`：实现增量过滤、重置和丢弃计数。
- `internal/devcfg/diagnose.go`：实现只读证据聚合、故障阶段判断、confirmed/hypothesis 区分和缺失证据报告。
- `internal/devcfg/evidence.go`：实现固定目录诊断包导出、脱敏、大小限制、保留期与完整性清单。
- `examples/test-config/src/bundle.ts`：用受控事件 API 上报加载、热键和回调异常。
- `internal/server/`、`internal/cli/`：扩展诊断参数与输出。
- `protocol/fixtures.json`、Go/TS 协议测试：仅在新增底层协议 op 时同步；纯工具参数变化不得误改协议 op 表。

**缓冲区预算**

- 每个运行最多保留 200 条组合事件。
- 单条消息最多 300 个 Unicode 字符，结构化 `data` 序列化最多 2 KiB，堆栈最多 20 帧。
- 总诊断数据设置约 256 KiB 软上限，超限时丢弃最旧项并累计 `dropped`。
- 不持久化原始日志；重载后以新 `runtimeId` 建立新缓冲区。

**脚本日志与异步异常接入**

1. 用真实 HS2 探针确认 `console.log/info/warn/error`、全局错误和 Promise rejection 的可拦截能力。
2. 在隔离测试 bootstrap 中提供 opt-in 日志适配，保留原始 console 行为，防止日志序列化递归、敏感数据泄露和无限增长。
3. SDK 包装的 hotkey/watcher/timer 回调统一捕获同步异常及可观察的 Promise rejection，记录 `callback` 阶段、`traceId`、资源 ID 和堆栈。
4. 全局异步错误若无法可靠捕获，`hs2_capabilities` 和诊断结果必须显示 `unhandledAsyncErrors:"unavailable"`；只能保证 SDK 包装范围，不能宣称捕获所有异常。
5. 为一次业务动作提供 `traceStart/traceStep/traceEnd`，记录阶段耗时与结果，使“事件已触发但界面未变化”能定位到具体动作步骤。

**源码定位**

1. 先用真实 HS2 探针确认初始化异常和回调异常是否提供稳定堆栈与生成 JS 位置。
2. 若存在，构建时同时生成并版本化 source map，诊断返回原始终端与映射后的 TS 位置。
3. source map 与对应 bundle 必须作为同一版本原子部署、回滚和清理。
4. 若 HS2 不提供可用位置，保留 `sourceMapped:false` 与原始错误，不伪造 TS 行列；该限制写入帮助和 Skill。

**最低故障定位规则**

| 现象 | 必查证据 | 可确认结论与下一步 |
|---|---|---|
| 类型检查失败 | 构建诊断、候选包时间、当前 `buildId` | 源码构建失败；未进入部署，修复对应 TS 位置 |
| 重载后仍运行旧行为 | 候选 `buildId`、状态 `buildId/runtimeId`、重载结果 | 构建未部署、版本不匹配或重载未完成；禁止盲目重复构建 |
| 新运行初始化失败 | `runtime_error`、source map、自动回滚验证 | 定位业务包初始化异常，并确认上一版是否恢复 |
| IPC 不可达 | doctor、IPC 状态、bootstrap 阶段、重载前状态 | 区分 App 未运行、IPC 未启动和测试包破坏 IPC |
| 热键已登记但无事件 | inventory、事件游标、直接测试触发结果 | 区分注册存在但未触发与回调注册失效；证据不足时标不确定 |
| 热键事件存在但界面无变化 | 回调诊断、目标窗口读回、动作错误码 | 回调已运行，继续定位动作参数、目标状态或权限 |
| 一次动作产生多次事件 | 事件序号、inventory、连续重载历史 | 判断重复绑定或重复动作，不把两次回调都当成成功 |
| 写调用超时 | `outcomeUnknown`、事件与窗口读回 | 只报告结果未知并读回，不自动重放 |
| 测试失败且恢复也失败 | 断言、restore 明细、最终现场 | 整体失败并优先给出现场恢复步骤 |
| 日志被环形缓冲区覆盖 | `dropped`、当前游标范围 | 证据不完整，导出更早或缩小复现范围，不能断言未发生 |

这些规则由固定代码实现和单元测试覆盖。`hs2_dev_diagnose` 不为了验证假设主动重放故障；需要复现时只能由用户或固定测试场景另行发起。

### U3：受控开发 SDK、资源清单与事件

**主要文件**

- 隔离测试 bootstrap 与开发 SDK 源码。
- `examples/test-config/src/bundle.ts`：改用 SDK 注册热键和发送语义事件。
- `runtime/types/`：只增加真实使用且经确认的声明。
- `internal/devcfg/`、`internal/server/`、`internal/cli/`：提供 inventory 与 event 查询。

**SDK 最小接口**

- `register(kind, id, description, handle)`：登记资源并返回原句柄。
- `markTriggered(id, data)`：增加触发计数并产生语义事件。
- `emit(type, name, data)`：发送有界结构化业务事件。
- `stop()`：清理同一运行内仍存活的受控资源，供测试和显式停止场景使用。

重复 `id` 必须返回明确错误或替换并记录，不能静默增加监听器。资源清单明确标注只覆盖 SDK 登记对象。

### U4：版本库与事务式回滚

**存储布局**

```text
<devTestConfigDir>/
  init.js
  bundle.js
  bundle.prev.js
  versions/
    index.json
    <buildId>/
      bundle.js
      bundle.js.map
      metadata.json
```

- 目录 0700、文件 0600，使用 `config.AtomicWrite`。
- 保留最近 5 个已验证版本；当前版本和回滚保护版本不能被清理。
- 只有重载后的 `buildId`、`ready`、新 `runtimeId` 和真实窗口查询全部通过，才提交版本元数据。
- 回滚复用现有部署与验证流程，并保留失败恢复证据。
- 磁盘不足、元数据损坏或版本包缺失时明确失败，不覆盖当前运行包。

### U5：能力、模板与脚手架

- 模板源文件放在独立的 `examples/` 或模板资源目录，由构建工具生成嵌入资源；禁止手改生成物。
- `tools/build-runtime.mjs` 负责模板嵌入与 drift 检查；如增加运行时 TS 源文件，同步 `tsconfig.json` 的显式 `files[]`。
- 每个模板对应真实 E2E 或明确的静态验证场景，不能只验证文本存在。
- 模板、SDK 和 API 索引声明版本不匹配时返回 `stale` 或明确诊断。

### U6：固定场景运行器、断言引擎与验收证据

**主要文件**

- `internal/devcfg/test.go`：固定场景注册、串行编排、超时、重试边界、verdict 汇总与取消处理。
- `internal/devcfg/assert.go`：标准断言、容差、有界等待、证据引用和恢复结果。
- `examples/test-config/src/scenarios.ts`：HS2 侧固定 arrange/act/trigger 适配，不接收外部代码。
- `internal/server/`、`internal/cli/`：统一的 MCP/CLI 测试入口和 JSON 输出。
- `tests/script_dev_e2e.py`：真实 HS2 集成、故障注入、soak 和回归汇总。

**职责划分**

- Go 负责场景生命周期、权限、目标身份、状态读回、断言与最终 verdict；HS2 只执行固定动作和返回结构化事实。
- 所有场景经现有串行队列运行，不能并发移动同一批测试窗口。
- 每轮场景使用独立 `attempt`、`traceId` 和测试资源标记；运行记录至少保存最近 50 次摘要，详细证据按需导出。
- 断言失败继续执行安全的 `restore`；取消和超时同样进入有界清理，不能因测试提前返回而遗留 watcher、timer 或窗口状态。
- 负例必须先保存现场并验证 `unchangedState`，不能仅检查错误码。
- 所有场景声明允许的动作与读回能力；缺少真实前置条件时返回 `blocked`，不以 mock 结果替代。
- 直接调用测试热键回调与真实物理按键必须在证据中标记为不同触发来源，不能用前者冒充后者。

## 5. CLI–Skill 同步门槛

每个增加或修改 CLI 行为的阶段必须同时完成以下事项：

1. 更新 `internal/cli/help.go`，确保参数、默认值、输出、权限和恢复步骤与实现一致。
2. 更新 `skills/hs2-pilot/SKILL.md`，包括 MCP 与 CLI 两套入口的对应关系。
3. 核对所有受影响的命令示例、JSON 字段、退出码、错误码、token/scope 和故障恢复流程。
4. 用真实更新后的 CLI 执行文档中的核心示例，禁止保留旧参数或旧输出示例。
5. 运行 `make runtime`，由源文件生成 `internal/assets/SKILL.md`，禁止手改生成文件。
6. 按项目部署规则替换本机二进制、服务和用户 Skill，并核对 `skill show` 与安装结果。
7. 若某次 CLI 内部调整确实没有 Agent 可见变化，在交付说明中记录该结论。

Skill 还必须提供可执行的故障诊断决策树：先区分构建、部署、初始化、IPC、权限、注册、触发、业务动作和桌面状态，再选择只读诊断或固定测试场景；写结果未知时先读回，证据不足时明确请求复现或补充信息。决策树中的每条路径都要有对应的真实测试用例。

这一门槛与 `AGENTS.md` / `CLAUDE.md` 的 **CLI–Skill adaptation** 规则一致，是各阶段 Definition of Done 的组成部分。

## 6. 测试与验收

### 6.1 静态与单元测试

每个阶段至少执行：

```bash
make runtime
make check
make build
```

并补充以下针对性测试：

- Builder：合法入口、默认入口、路径穿越、符号链接、编译失败、语法失败、超时、输出限长、旧候选保留。
- MCP/CLI：scope 拒绝、功能开关拒绝、未知字段拒绝、输出与错误码一致。
- 诊断：游标去重、过滤、重载 reset、环形缓冲区 dropped、脱敏、限长。
- 故障定位：每种故障规则分别覆盖 confirmed、hypothesis、inconclusive，验证 findings 的证据引用及诊断过程零写入。
- 证据包：文件完整性、哈希、大小与保留期、脱敏、缺失证据声明、并发导出隔离。
- 断言引擎：每类标准断言、有界等待、容差、未知写结果、恢复失败、取消和超时。
- 场景汇总：pass/fail/blocked/inconclusive 计算、重复运行任一轮失败即整体失败、CLI 退出码。
- Inventory：重复登记、触发计数、停止清理、重载后基线。
- 版本库：最多 5 版、原子写入、损坏元数据、当前版本保护、回滚失败恢复。
- 模板：类型检查、路径限制、拒绝覆盖、声明版本提示。

### 6.2 真实 HS2 E2E

新增 `tests/script_dev_e2e.py`，输出到 `artifacts/<run-id>/script-dev/`，至少覆盖：

1. 从 `hs2_capabilities` 和 API 检索确认开发前置条件。
2. 通过 MCP 构建一个热键测试包，记录 `buildId` 和 `deployed:false`。
3. 用相同 `buildId` 重载，验证 `runtimeId` 改变、`ready=true` 和真实窗口查询。
4. 触发一次测试热键，使用 `hs2_event_tail` 游标读取到且只读取到一条事件。
5. 连续重载 10 次，每次触发一次热键；每次只有一条事件，inventory 中同类资源不累积。
6. 分别注入 TS 类型错误、初始化异常和回调异常；确认错误阶段、诊断结构和旧版本恢复。
7. 构建并加载第二个正常版本，再手动回滚到第一个版本；读回 `buildId` 并验证热键行为。
8. 验证旧游标跨重载返回 `reset:true`，缓冲区溢出如实报告 `dropped`。
9. 验证 inspect token 无法调用构建、事件、inventory、回滚和测试工具。
10. 对构建失败、初始化失败、回调异常、目标窗口关闭分别调用 `hs2_dev_diagnose`，检查 `failureStage`、证据引用和恢复建议；诊断前后的配置、窗口、焦点及事件游标保持不变。
11. 导出失败场景的诊断包，独立读取 manifest、事件、断言和状态读回；检查关联 ID 完整、脱敏有效、缺失证据明确。
12. 注入 IPC 停止、权限缺失、候选包损坏、版本元数据损坏、事件缓冲区溢出、动作超时和目标窗口中途关闭，逐项验证错误分类、无副作用或恢复结果。
13. 对 `hotkey-single-fire` 连续执行 50 轮、分屏/恢复连续执行 20 轮、构建→重载→回滚连续执行 10 轮；任何一轮业务断言或恢复失败都使总体验收失败，并保存该轮证据。
14. 在 arrange、act、wait 三个阶段分别取消或终止测试，验证不会遗留后台动作、重复资源、测试窗口或未恢复配置。
15. 对每个公开 MCP 工具和对应 CLI 建立验收矩阵，至少包含正例、参数负例、权限负例、前置条件缺失、状态读回和 Skill 示例；新增控制能力没有场景记录时不得交付。
16. 在 `finally` 中恢复原配置、测试包、服务状态与测试窗口；恢复失败本身判为测试失败。

**E2E 硬门槛**

- 核心场景完整连续运行两轮，第二轮不能依赖第一轮遗留状态。
- 50 轮热键、20 轮分屏/恢复和 10 轮构建/重载/回滚全部达到各自断言；不得用最终总成功率掩盖中间失败。
- `results.json` 同时保存每轮 verdict、断言、关联 ID、恢复结果和证据路径；汇总明确区分 pass/fail/blocked/inconclusive。
- 任何 `blocked` 或 `inconclusive` 核心项都使本次发布验收不通过，但保留其独立业务含义和原因。
- 测试报告中区分直接测试回调与真实物理热键、mock 单测与真实 HS2、自动断言与人工观察。

GUI 结果必须由真实 HS2、真实事件与状态读回支持，不能用 mock 结果替代。

### 6.3 CLI 与 Skill 实测

- 从更新后的 `--help` 和 Skill 复制命令，依次完成 build、reload、diagnostics、diagnose、debug export、inventory、events、versions、rollback、test。
- 按 Skill 的故障决策树分别走通“构建失败”“已加载但未触发”“事件已触发但动作失败”“重复事件”“写结果未知”五条路径，确认建议命令和真实错误码一致。
- 比较 CLI 与 MCP 的核心 JSON 字段、verdict、断言证据和业务错误码。
- 无 `dev` scope 时两种入口均被拒绝；无认证或错误认证不能泄露诊断内容。
- `hs2-pilot skill show`、源 `skills/hs2-pilot/SKILL.md` 和已安装 Skill 内容一致。

### 6.4 回归

按改动范围执行并保存退出码与 artifacts：

```bash
make test-mac
make test-workflow
make test-memory
make test-release
```

重点确认现有 P2 分屏恢复、P3 API 检索、P4 自动失败恢复和 P5 通知跳转没有回归。环境阻塞或既有失败单独记录，不改判通过。

## 7. 阶段完成定义

### D1 完成

- Agent 仅通过 MCP 即可构建固定隔离项目，并获得结构化 TS 错误和 `buildId`。
- 构建不会隐式部署；失败不改变旧候选与运行包。
- CLI/MCP 共用实现、队列、权限和错误码，帮助与 Skill 已同步。

### D2 完成

- Agent 能用游标连续读取诊断，不重复、不混淆不同 `runtimeId`。
- 初始化与回调错误可按级别、阶段和构建版本过滤。
- `hs2_dev_diagnose` 能按最低故障定位规则给出证据化结论；证据不足时明确返回 `inconclusive`，且诊断过程不改变现场。
- `hs2_dev_debug_export` 能导出可独立复盘、已脱敏、带完整性说明的故障与测试证据包。
- 缓冲区溢出、脱敏与 source map 能力均有真实结果或明确限制说明。

### D3 完成

- 受控热键、watcher、timer 的数量、归属与触发次数可查询。
- 单次热键对应一条语义事件，连续重载不出现重复注册。
- SDK 覆盖范围在工具输出、CLI 帮助和 Skill 中一致标明。

### D4 完成

- 至少两个真实验证过的版本可以互相回滚。
- 回滚成功经过新 `runtimeId`、目标 `buildId`、`ready` 和窗口查询验证。
- 回滚失败能恢复到回滚前版本，磁盘与元数据异常不会破坏当前包。

### D5 完成

- 每个公开模板通过本机声明检查及对应真实场景。
- 脚手架无法越出测试项目或覆盖现有文件。

### D6 完成

- 固定场景测试提供完整的生命周期、标准断言、事件、状态读回、恢复结果和失败诊断。
- 每个公开脚本控制能力都有可重复的正例、负例和权限测试，verdict 不由进程退出码或回调成功单独决定。
- 50 轮热键、20 轮分屏/恢复、10 轮构建/重载/回滚达到硬门槛，中间失败均保留证据并使整体失败。
- 取消、超时、前置缺失、结果未知和恢复失败分别得到正确 verdict，不留后台动作或测试污染。
- CLI、MCP、Skill、测试报告和诊断包对同一运行使用一致的关联 ID 与结论。

## 8. 推荐交付批次

| 批次 | 内容 | 用户可见结果 |
|---|---|---|
| v0.4.0 | D1 + D6 测试协议骨架 | MCP 构建、结构化错误；构建正负例、证据格式和 verdict 同步落地 |
| v0.4.1 | D2 + D6 故障注入 | 增量诊断、证据化故障定位、诊断包及各类故障场景 |
| v0.4.2 | D3 + D4 + D6 回归矩阵 | 资源清单、业务事件、手动回滚及连续多轮业务验收 |
| v0.5.0 | D5，复用 D6 验收 | 能力发现、可靠模板、受控脚手架，每个模板自带真实场景 |

D6 贯穿 v0.4 全部批次，不允许把统一测试和验收推迟到核心功能之后。每个批次独立通过 `make check`、真实 HS2 场景、故障注入、现场恢复、CLI–Skill 同步和本机部署门槛后再进入下一批。优先把 D1–D4 及其诊断、测试证据做稳定，再扩大模板数量和场景覆盖面。
