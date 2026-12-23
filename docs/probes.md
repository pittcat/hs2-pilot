# P0 与运行层实测记录（`hs2` / Hammerspoon 2）

测试日期：2026-12-23 · 机器：macOS 27.3.1 (Build 26C91) · arm64 · 交互式图形会话

## 1. 版本、路径与声明

- App 版本：`2.0.0-rc.1 (build 1488)`，Bundle ID `net.tenshu.Hammerspoon-2`，路径 `/Applications/Hammerspoon 2.app`。
- `hs2`：`/opt/homebrew/bin/hs2`（符号链接到 `Contents/MacOS/hs2`），`hs2 --version` 输出 `hs2 2.0.0-rc.1 (build 1488)`。
- `hs2 --help` 确认支持 `--no-prompt`、`-l/--log-level`（`none` 为默认非交互级别）和 `--version`；没有任意脚本文件参数需求，stdin 逐行求值。文档中的退出码：正常 0，IPC/App 不可达 1，JS 抛异常 65。
- HS2 配置位置：`defaults read net.tenshu.Hammerspoon-2 configLocation` 实测为 `~/.config/Hammerspoon2/init.js`（不是 `~/Library/Application Support/Hammerspoon2`，也不是默认 `~/.hammerspoon`）。用户日常 `init.js` 原本已包含 `hs.ipc.start()` 及 Space-Vim `preview.js` 桥接，测试全程未覆盖该文件（P4 前后 SHA-256 一致：`605c0ac9...d89fd769`）。
- 类型声明：`/Applications/Hammerspoon 2.app/Contents/Resources/hammerspoon.d.ts`，SHA-256 `f522813ae3264bdd8458579ce7abc5a4025c35ed8d53d5f4e5132cf14cdbc3ef`，已复制到 `runtime/types/hammerspoon.d.ts` 用于锁版本构建。应用包内还有 `api.json`、`hs.*.js` 与 `engine.js`。
- 权限实测：辅助功能 `true`、屏幕录制 `true`、事件投递 `checkEventPosting()` `true`；通知权限 `checkNotifications()` 首次调用返回缓存 `false`（与声明注释“缓存异步刷新”一致），实际投递时刷新为 `true`。

## 2. IPC 返回通道探测

裸表达式探测 `printf '%s\n' EXPR | hs2 --no-prompt`：

| 输入 | stdout | stderr | exit |
|---|---|---|---|
| `JSON.stringify({ok:true,n:6*7})` | `{"ok":true,"n":42}` | 空 | 0 |
| `console.log("PILOT_LOG", ...); JSON.stringify({n:2})` | `{"n":2}`（无日志混入） | 空 | 0 |
| `throw new Error("boom-probe")` | `\x1b[91mError: boom-probe\x1b[0m` | 空 | 65 |
| Unicode/引号/反斜杠/换行 `JSON.stringify(...)` | 原样 JSON 字符串内容 | 空 | 0 |
| App 退出后调用 | 空 | 空（stdout 也无结果） | 1（实测约 13 ms 返回） |

**选型结论**：
- 表达式返回值本身直接作为 stdout 单行内容输出，因此运行层入口 `run(req, bundleId)` 返回 `JSON.stringify(envelope)`，stdout 即精确协议信封 JSON，不需要文件回传或额外 stdout 前缀。
- 协议信封固定为 `{protocolVersion,requestId,bundleId,ok,data|error}`。Go 检查 exit==0、逐行解析 JSON：忽略非 JSON 普通日志行；任何以 `{` 开头但无法解析的行判 `PROTOCOL_ERROR`；凡含 `protocolVersion`/`requestId` 的信封若 ID 不符、重复、版本或 bundleId 不符均判失败，只接受恰好一条匹配响应。
- 请求数据以两次 JSON 编码嵌入 `JSON.parse(<JS 字符串字面量>)`，`encoding/json` 自动转义引号、反斜杠、换行、控制字符、`<>&` 和 U+2028/U+2029，实测中文、引号、反斜杠、换行及 `"); globalThis.__pilotPwned=1; //` 均原样往返，注入标记保持 `undefined`。
- 使用 `hs.timer.doAfter(0.1, function(){ hs.reload() })` 延迟 100ms 发起重载，使本次 IPC 请求先正常返回 `{scheduled:true}`，避免把重载断开误当成功或失败证据；结果确认靠后续新 `runtimeId`/`buildId`/`ready` 轮询。
- 按请求执行 IIFE 在函数作用域内声明局部 `var __hs2Pilot`，每次结束释放，实测重载前后 `globalThis` 上 `__hs2Pilot*` 残留全局变量为 `[]`。

### 100 次 × 3 对照实验（完整产物内嵌前 10.1 KB，单行 IIFE）

| 实验组 | 输入字节 | 次数 | 错误数 | p50 ms | p95 ms | min/max ms |
|---|---:|---:|---:|---:|---:|---:|
| 空表达式 `JSON.stringify({n:42...})` | 32 | 100 | 0 | 8.243 | 12.279 | 7.273 / 16.537 |
| 最小 TS 探针 | 45 | 100 | 0 | 8.262 | 9.288 | 7.469 / 17.166 |
| 完整只读包（probe op） | 10,448 | 100 | 0 | 8.649 | 10.536 | 7.814 / 23.662 |

- 完整包相对空表达式 p50 增量仅约 **0.4 ms**，包体仅 ~10 KB，远低于 1 MiB 输出和 3 秒超时预算。**决策：保留按请求执行，不做预加载常驻运行层**（预加载不能减少 `hs2` 进程启动，反而增加安装/重载/卸载与版本握手复杂度）。
- 30 次连续独立 `requestId` 探测读到 42 且版本、bundleId、requestId 匹配：**30/30 通过**。
- `hs.reload()` 后第 1 次调用即恢复成功；退出 App 导致 IPC 不可用退出码 1，重新打开 App 后约第 4 次轮询（<1 秒）恢复 `hs.ipc.isListening=true`。

## 3. 经声明核对并实测的 HS2 API

| 用途 | 实测 API / 字段 | 备注 |
|---|---|---|
| IPC | `hs.ipc.start()`, `hs.ipc.stop()`, `hs.ipc.isListening` | `hs.ipc.stop()` 断开后新 `hs2` 进程返回 exit 1（P4 IPC 故障注入实测）；同 Team ID 签名校验 |
| 权限 | `hs.permissions.checkAccessibility/checkScreenRecording/checkEventPosting/checkNotifications` | 通知权限首读为缓存值；不要在工具里自动弹权限请求框 |
| 窗口枚举 | `hs.window.allWindows()` | 包含非标准窗口，运行层按 `w.isStandard` 过滤普通窗口；不枚举 `hs` 的 `Object.keys`（实测返回 `[]`，属性不可枚举） |
| 按 ID 找回 | `hs.window.forID(id)` | 窗口关闭返回 `null`；`id` 为数字 |
| 焦点 | `hs.window.focusedWindow()`, `w.focus()`, `w.isFocused` | 声明注明 `focus()` 后台恢复主窗口最长约 0.3s；Go 轮询 `window.focused` 读回确认而非只看布尔返回 |
| 移动尺寸 | `w.moveAndResize(new HSRect(x,y,w,h), 0)` 返回 boolean | 全局 `HSRect` 构造器已在 `hammerspoon.d.ts:433` 核实；`duration=0` 立即移动 |
| 窗口属性 | `w.id`, `w.pid`, `w.application.name`, `w.application.bundleID`, `w.title`, `w.frame`, `w.screen`, `w.isMinimized`, `w.isFullscreen`, `w.isVisible`, `w.isStandard`, `w.isFocused`, `w.subrole`, `w.spaces` | 注意字段名是 **`isFullscreen`** 不是 `isFullScreen`；`toJSON()` 已存在但我们显式逐字段映射以精确控制标题授权 |
| 窗口 Space | `w.spaces` 数组元素 `s.id`；`hs.screen.focusedSpace().id` | 用于排除跨 Space 目标；本机 `isCurrent` Space id 为 3 |
| 屏幕 | `hs.screen.all()`；`s.id`, `s.uuid`, `s.name`, `s.frame`, `s.fullFrame` | `s.frame` 为可用区域（如 `{x:0,y:30,w:3360,h:1860}`），`fullFrame` 含菜单栏（`{x:0,y:0,w:3360,h:1890}`），坐标单位 pt，原点主屏左上角向下 y 增 |
| 重载 | `hs.reload()` | 销毁当前 JS 运行时并按启动时配置路径重建；`buildId`/`bundleId` 不依赖旧句柄 |
| 快捷键 | `hs.hotkey.bind(mods, key, cb)` -> `.disable()/.enable()/.destroy()/.isEnabled()`，`hs.keycodes.map`（如 `.p == 35`），`hs.eventtap.keyStroke(mods, key)` | 合成按键事件异步派发，实测延迟约 0.5–1 秒，测试需轮询；字母键 `'p'` 触发稳定，键名 `'f20'` 绑定对象非空但合成 `'f20'` 未触发，故测试快捷键用 `ctrl+alt+shift+p` |
| 通知 | `hs.notify.create(options)` -> `HSNotification.send()/withdraw()`，`options.callback`；`hs.http.post(url, body, headers)` Promise | `hs.notify.new` / `HSNotify` 不存在；`hs.notify.create` 有效。回调参数 `response.actionIdentifier === "DEFAULT"` 表示点击正文，`response.userInfo.eventId` 回传自定义 ID |
| 模块加载 | `require(absPath)` 在 `init.js` 和 IPC 求值中均可调用 | CommonJS `module.exports` 产物直接 `require(path).start()`；重复 `start()` 先调用旧实例 `stop()` |

## 4. 不支持或受限项（实测记录，不放宽断言）

1. **Terminal.app（Apple 终端）字符网格吸附**：对目标 `w=1848,h=1860` 执行 `moveAndResize` 后实测外框为 `w=1850,h=1855`（宽偏差 2pt、高偏差 **5pt**），恢复断言若要求严格 ≤2pt 则 Apple Terminal 超出容差。`layout` 管理器对该情况返回 `GEOMETRY_DEVIATION`，更新快照 `Expected` 为实测位置以确保后续仍可恢复，并在报告中保留实测偏差。**严格 ≤2pt 分屏验收在 Kaku（用户实际终端）+ Chrome 上完成（20/20）**；Apple Terminal 的满高 ≤2pt 声明为受系统字符行高约束不支持。
2. `hs.version` 属性在运行时为 `undefined`，版本信息由本地已验证 `hs2 --version` 提供；`hs.configDir` 在 IPC 表达式中未返回非空值，未将其作为配置路径判断依据（配置路径以 `defaults` 实测值为准）。
3. 运行中执行 `defaults write ... configLocation` 后仅 `hs.reload()` 不会切换到新配置路径（实测 19 次轮询均未加载测试引导层）；切换隔离测试配置需重启 HS2 进程读取新 `configLocation`（`tests/p4_e2e.py` 自动备份、重启、finally 恢复日常配置并重启验证）。
4. `window list` 仅含当前可见/已知标准窗口，跨 Space 窗口可见性受 HS2 声明限制；分屏前通过 `spaceIds` 与当前焦点 Space 校验，跨 Space 直接拒绝。
5. 窗口预览桥 `globalThis.__chromePreview` 为异步状态机（`open` 立即返回 `{accepted:true}` 后自行布局 Chrome 与终端），运行层提供固定动作 `status|open|exit` 的受限封装（需 `previewEnabled`），不把它冒充同步原子分屏；P2 的原子分屏/恢复由本项目 Go 几何与快照管理完成。
