package cli

const mainHelp = `hs2-pilot  |  仅适用于 macOS + Hammerspoon 2
准备    安装 hs2，启动 HS2 并启用 IPC。窗口操作需检查辅助功能权限。
检查    hs2-pilot doctor --json
配置    hs2-pilot config init          # 生成只读配置，保留已有文件
常驻    hs2-pilot service install      # 注册并启动当前用户的服务
验证    hs2-pilot service status
        hs2-pilot window list --json
接入    hs2-pilot mcp config --json    # 获取 Streamable HTTP URL 和令牌环境变量名
        hs2-pilot mcp config --help    # 按客户端示例配置，重新加载后调用 hs2_health
        hs2-pilot skill show           # 直接读取内嵌操作指南
        hs2-pilot skill install --help # 查看目标目录和安装示例
排错    hs2-pilot doctor --json
管理    hs2-pilot service --help       # install/start/status/stop/uninstall
附加    本地权限令牌：hs2-pilot token --help   只读 API 检索：hs2-pilot api --help
        开启分屏：hs2-pilot config set --layout-enabled=true 后重启服务（并用 layout 凭据）
退出码  成功 0；参数错误 2；其他失败 1（按 --json 输出的 code 区分原因）
`

const configHelp = `hs2-pilot config — 本地配置管理（不通过 MCP，无需服务运行）
用法:
  hs2-pilot config init [--json]    生成只读默认配置，保留已有 config.json 和 token 文件
  hs2-pilot config show [--json]    显示配置与各凭据名称/scope（不显示哈希或令牌）
  hs2-pilot config set [--layout-enabled=true|false] [--dev-enabled=...] [--notify-enabled=...] [--preview-enabled=...] [--hs2-path=/abs/hs2]
配置位置:
  默认 ~/Library/Application Support/hs2-pilot/（目录 0700，config.json/credentials.json 0600）。
  可用全局 --config-dir <目录> 或环境变量 HS2_PILOT_CONFIG_DIR 指定其他目录。
字段与默认值:
  listenAddr: "127.0.0.1:17321"（强制 IPv4 回环）  hs2Path: 已验证的 hs2 绝对路径（只识别名为 hs2 的二进制）
  layoutEnabled: false（开启移动与恢复）  devEnabled: false  notifyEnabled: false  previewEnabled: false
  快照目录: snapshots/<身份>/，默认 24 小时过期。令牌文件: credentials/<name>.token（0600）。
启用 layout 的生效步骤:
  1) hs2-pilot config set --layout-enabled=true
  2) hs2-pilot service install（未安装）或 hs2-pilot service restart（已安装）
  3) 使用带 layout scope 的凭据：CLI 默认 layout 命令读 credentials/layout.token，或传 --token-file / 设置 HS2_PILOT_TOKEN_FILE。
退出码: 0 成功，2 参数错误，1 其他失败。
`

const serviceHelp = `hs2-pilot service — 当前用户 LaunchAgent 与前台调试（共享用户级排他锁，单实例）
用法:
  hs2-pilot service install [--json]     写入 ~/Library/LaunchAgents/local.hs2-pilot.daemon.plist 并启动
  hs2-pilot service start [--json]       启动已注册的服务
  hs2-pilot service status [--json]      查询状态（离线退出码 1，code=SERVICE_OFFLINE）
  hs2-pilot service stop [--json]        停止服务（保留配置、凭据和快照）
  hs2-pilot service restart [--json]     重启并等待 /healthz 就绪
  hs2-pilot service uninstall [--json]   卸载 LaunchAgent 并停止；保留配置、凭据与快照
  hs2-pilot service run                  前台调试运行（与 LaunchAgent 使用同一把 flock 排他锁；重复启动报 ALREADY_RUNNING）
权限: 本地用户操作。端口冲突或锁冲突时退出 1 并说明原因。服务只监听 127.0.0.1。
示例: hs2-pilot service install && hs2-pilot service status --json
`

const mcpConfigHelp = `hs2-pilot mcp config — 离线输出本机 Streamable HTTP 接入说明（不连接服务、绝不输出真实令牌）
输出与用法:
  hs2-pilot mcp config --json
  JSON 含 transport="streamable-http"、url（默认 http://127.0.0.1:17321/mcp）、认证环境变量名 HS2_PILOT_TOKEN、
  本地只读令牌文件路径 tokenFile、shellInit 命令和通用 mcpServers JSON 片段。
  先在启动 MCP 客户端的 shell 中执行输出的 shellInit（例如 export HS2_PILOT_TOKEN="$(cat '.../credentials/inspect.token')"），
  再把 mcpServers 片段合并进客户端配置（不要整体覆盖客户端已有配置）。重新加载客户端后调用 hs2_health 验证。
  切换 layout 凭据时把 tokenFile 换成 credentials/layout.token，并在服务配置开启 layoutEnabled。

  重要：mcpServers JSON 是“通用 MCP 配置片段”，不等于所有客户端配置文件的原样格式；部分客户端使用 TOML 或不同字段名。
  对支持 HTTP headers 环境变量展开的客户端（mcpServers JSON）：
  {"mcpServers":{"hs2-pilot":{"type":"http","url":"http://127.0.0.1:17321/mcp","headers":{"Authorization":"Bearer ${HS2_PILOT_TOKEN}"}}}}
  Codex CLI（TOML，bearer_token_env_var 是 Codex 原生字段；加入客户端配置目录的 config.toml，不要覆盖已有段落）：
  [mcp_servers.hs2-pilot]
  url = "http://127.0.0.1:17321/mcp"
  bearer_token_env_var = "HS2_PILOT_TOKEN"
  实测客户端：OpenAI Codex CLI（Streamable HTTP + bearer_token_env_var）与 modelcontextprotocol/go-sdk v1.9.1 客户端。
  重载与验证：保存片段后重启/重新加载 MCP 客户端，确认 tools/list 有 hs2_health，调用 hs2_health；失败时运行 hs2-pilot doctor --json。
安全: 令牌只能来自本地 0600 文件或环境变量，绝不放在 URL、命令行参数或帮助文本中。
`

const skillInstallHelp = `hs2-pilot skill install — 导出内嵌 SKILL.md
用法: hs2-pilot skill install --dir <目标父目录>
结果: 写入 <目标父目录>/hs2-pilot/SKILL.md。
常见目标目录:
  Claude Code / Kimi 等用户级技能目录示例：~/.agents/skills 或客户端文档指定的 skills 目录（导出后为 <dir>/hs2-pilot/SKILL.md）。
安全规则: 若目标文件已存在且内容与内嵌版本不同，打印差异摘要并以退出码 1 停止，绝不覆盖用户修改。相同则幂等成功。
示例: hs2-pilot skill install --dir "$HOME/.agents/skills"
`

func subHelp(group string) string {
	switch group {
	case "config":
		return configHelp
	case "service":
		return serviceHelp
	case "mcp":
		return mcpConfigHelp
	case "token":
		return `hs2-pilot token — 本地凭据管理（仅本地命令，永不通过 MCP 提权）
  hs2-pilot token create --name <name> --scopes inspect,layout[,titles,dev,notify] [--force]
      生成 32 字节随机令牌，明文只写入 0600 的 credentials/<name>.token，服务端保存 SHA-256 哈希。输出不含令牌。
  hs2-pilot token list
      列出凭据名称、scope 和 token 文件路径。
  scope: inspect(只读默认) / titles(窗口标题) / layout(分屏恢复，还需 layoutEnabled=true) / dev(测试重载诊断) / notify(通知)。
`
	case "window":
		return `hs2-pilot window — 窗口只读查询（需要 inspect scope；默认经 MCP 连接服务）
  hs2-pilot window list [--pid <PID>] [--include-title] [--json]   # include-title 另需 titles scope
  hs2-pilot window focused [--json]
退出码: 0 成功，2 参数错误，1 其他失败（如 LAYOUT_DISABLED 不影响只读命令）。
`
	case "screen":
		return `hs2-pilot screen list [--json] — 列出屏幕完整/可用区域与坐标单位 pt（inspect scope）
`
	case "health":
		return `hs2-pilot health [--json] — 调用服务端 hs2_health（inspect scope）。hs2 缺失/IPC 关闭时也返回诊断数据。
`
	case "layout":
		return `hs2-pilot layout — 保存、分屏、预演恢复与恢复（需 layout scope + config layoutEnabled=true）
  hs2-pilot layout save --window-ids <ID>[,<ID2>] [--snapshot-id <ID>] [--json]
  hs2-pilot layout split --left <ID> --right <ID> [--ratio 0.55] --snapshot-id <ID> [--json]
  hs2-pilot layout restore --snapshot-id <ID> [--dry-run] [--json]
  hs2-pilot layout preview --action status|open|exit [--uri file:///path] [--source-tty /dev/ttysNNN] [--json]
      open 必须提供 --uri 与 --source-tty（发起预览的本地终端 PTY）；exit/status 不接受这两项。另需 previewEnabled=true。
示例:
  hs2-pilot layout save --window-ids 101,205 --json
  hs2-pilot layout split --left 101 --right 205 --ratio 0.55 --snapshot-id snp_0123456789abcdef --json
  hs2-pilot layout restore --snapshot-id snp_0123456789abcdef --dry-run --json
错误码: CONFLICT（用户已手动移动，不覆盖）、SNAPSHOT_MISMATCH、LAYOUT_DISABLED、FORBIDDEN、BUSY、OUTCOME_UNKNOWN。
退出码: 0 成功，2 参数错误（INVALID_ARGUMENT），1 其他失败。
`
	case "api":
		return `hs2-pilot api — 本地 hammerspoon.d.ts 索引与离线搜索（搜索仅需 inspect scope）
  hs2-pilot api index [--dts <hammerspoon.d.ts>] [--out <api-index.json>] [--tools-dir <仓库 tools 目录>]
      本地建索引，仅建索引需要 Node.js；不影响窗口工具。输出 index 哈希与 Schema 候选/needsReview 摘要。
  hs2-pilot api search <query> [--limit 10] [--json]
  hs2-pilot api inspect <完整符号名> [--json]    # 短名歧义时返回 candidates
`
	case "doctor":
		return `hs2-pilot doctor [--json] — 区分配置缺失、hs2 路径错误、App 未启动、IPC 未启用、辅助功能权限不足、服务离线、认证失败。未安装也可运行；离线不自动安装。
`
	case "skill":
		return skillInstallHelp
	case "dev":
		return `hs2-pilot dev — 隔离测试配置脚本开发闭环（dev scope + devEnabled=true，除非特别注明；默认读 credentials/dev.token）
  hs2-pilot dev setup --test-dir <隔离目录> [--project-dir <项目目录>]
      离线初始化：写入先 hs.ipc.start() 再 require bundle.js 的 bootstrap init.js，复制初始 TypeScript 项目源码到 <project>/src，
      用共享 Builder 构建并部署首个包、记录默认入口 src/bundle.ts 与 tools 目录；创建 dev.token（inspect,dev）。
      配置中的 devBuildCommand 不再执行（清空），MCP/CLI 只调用服务端配置的固定 tools/build-config.mjs。
  hs2-pilot dev build [--entry src/bundle.ts] [--json]
      通过常驻服务串行队列调用 hs2_dev_build（60 秒上限，固定 Node 与 build-config.mjs）。--entry 必须是 devProjectDir 内相对 .ts 路径，
      拒绝绝对路径、..、符号链接与未知字段；--build-id 与 --out 已移除（buildId 由服务端生成，输出固定为候选路径）。
      输出 {built:true, buildId, entry, candidatePath, bytes, diagnostics:[], deployed:false}；deployed:false 表示不隐式重载，下一步用 dev reload --expected-build-id <buildId>。
      失败码：CONFIG_BUILD_FAILED（details.diagnostics[] 含 file/line/column/code/message/stage，旧候选与运行包不变）、INVALID_ARGUMENT（退出码 2）、DEV_DISABLED、BUILD_TIMEOUT。
  hs2-pilot dev status [--json]                              # hs2_config_status（inspect scope，无需 devEnabled）
  hs2-pilot dev reload --expected-build-id <ID> [--json]     # hs2_config_reload（dev scope + devEnabled=true）
  hs2-pilot dev diagnostics [--after <cursor>] [--limit 50] [--level error] [--stage callback] [--build-id <ID>] [--json]
      hs2_diagnostics_tail（dev scope + devEnabled=true）。--level 与 --stage 可重复或用逗号分隔；limit 范围 1–100 默认 20。
      游标为 <runtimeId>:<seq> 的不透明字符串；同 runtime 重复传 nextCursor 不重复返回已消费事件；跨重载旧游标返回 reset:true；
      环形缓冲区（200 条 / 约 256 KiB 软上限）溢出通过 dropped 如实报告。dropped 事件以 cursor 去重、message 脱敏，栈在可用时经 source map 映射为 TS 位置（sourceMapped:true）。
  hs2-pilot dev diagnose [--trace-id <ID>] [--build-id <ID>] [--compare-to <ID>] [--include-state] [--json]
      hs2_dev_diagnose（dev scope + devEnabled=true；只读，不重放写、不重载、不移动窗口）。
      输出 verdict(healthy|failed|degraded|inconclusive)、failureStage、context、findings(status 区分 confirmed/hypothesis，每条带 evidence 与 recovery)、timeline、stateReadback（不含窗口标题）、missingEvidence。
      参数可选，默认诊断最近一次开发操作/测试运行；证据不足返回 inconclusive 与 missingEvidence；--compare-to 仅在存在可比证据时比较，不直接归因代码差异。
      限制：全局未处理 Promise rejection 在 HS2 无可靠全局钩子，unhandledAsyncErrors 固定报告 unavailable，仅 SDK 包装回调范围可保证捕获。
  hs2-pilot dev debug export [--trace-id <ID> | --run-id <ID>] [--json]
      hs2_dev_debug_export（dev scope + devEnabled=true；写诊断包）。写入私有状态目录固定 diagnostics/<runId>/（不可传目录路径），
      含 manifest.json（含 SHA-256 与 complete/missing 声明）、diagnostics.json、events.jsonl、inventory.json、test-result.json、state-readback.json、reproduction.json。
      默认不含令牌、哈希、窗口标题、环境变量或源码快照；单包上限 1 MiB，保留最近 20 包或 7 天；截断或缺项时 complete:false。
  hs2-pilot dev inventory [--json]   # hs2_runtime_inventory（dev scope + devEnabled=true，只读）
      输出 {available, runtimeId, buildId, ready, resources:[{id,kind,description,registeredAt,triggerCount,lastTriggeredAt,active}], counts:{hotkey,watcher,timer}, coverage:"instrumented resources only"}。
      coverage 明确只覆盖测试项目 SDK（register/markTriggered/emit/stop）显式登记的资源，不宣称自动发现业务脚本直接创建的所有 HS2 对象；counts 统计 active=true 的资源。重复 id 登记会明确报错而非静默叠加。
  hs2-pilot dev events [--after <cursor>] [--limit 20] [--type hotkey] [--json]   # hs2_event_tail（dev scope + devEnabled=true，只读）
      读取增量语义业务事件：每项含 cursor、ts、runtimeId、buildId、type、name、data、source（physical=物理热键回调，direct=测试直接触发，script=脚本主动 emit）。
      --type 可重复或逗号分隔；limit 1–100。游标语义同 dev diagnostics：同 runtime 续读不重复、跨重载 reset:true、biz 环形缓冲溢出看 dropped（及 droppedSinceAfter）。
  hs2-pilot dev versions [--json]   # hs2_dev_versions（dev scope + devEnabled=true，只读）
      仅列出通过完整重载验证（新 runtimeId、buildId 一致、ready、真实窗口查询）的版本；构建成功未加载、加载失败或验证失败的不列出。
      输出 {items:[{buildId, verifiedAt, active, previous, bytes}], capacity:5}。容量 5，当前 active 与回滚保护 previous 版本不被清理。
      versions/index.json 或 metadata.json 损坏时返回 VERSION_STORE_CORRUPT（不覆盖原文件、不动当前运行包）。
  hs2-pilot dev rollback --build-id <已验证ID> [--json]   # hs2_dev_rollback（dev scope + devEnabled=true，写操作）
      只能回滚到版本库中的已验证 buildId（拒绝路径或任意文件）。回滚前备份当前运行包；仅当目标版本磁盘 sha256 与 metadata 匹配、node --check 通过后才部署，
      并重新验证新 runtimeId、目标 buildId、ready 和真实窗口查询。失败时恢复回滚前版本并读回验证（details.previousRestoredFromDisk / rollbackReloadVerified）。
      输出 {rolledBack:true, fromBuildId, buildId, previousBuildId, runtimeId, verifiedWindowQuery:true}。
      未收录版本 VERSION_NOT_FOUND；包缺失 VERSION_PACKAGE_MISSING；内容被篡改 VERSION_PACKAGE_CORRUPT；超时/IPC 断开且恢复不可信时报告 outcomeUnknown —— 先查 dev status 读回，禁止盲目重试。
  hs2-pilot dev capabilities [--json]   # hs2_capabilities（inspect scope 即可，无需 devEnabled=true）
      返回 hs2Version、bundleId（内嵌运行层哈希）、dtsVersion/dtsSha256、apiIndex（present/stale/symbolCount）、dev 配置布尔项、
      buildTool 可用性（node/build-config.mjs/typescript/esbuild 静态检查）、features 各开关、templates 及声明过期 stale、diagnostics 能力边界（unhandledAsyncErrors=unavailable 等）与 SDK 覆盖说明。不含令牌或凭据哈希。
  hs2-pilot dev templates [--json]      # 只读本地列出 5 个嵌入模板摘要与 MCP Resource URI（hs2://templates/<name>），无需服务运行
  hs2-pilot dev template <name> [--json] # 只读输出单个模板完整内容：purpose、apis、code、registration、cleanup、verify、dtsVersion/dtsSha256、stale
      MCP 对应入口为 Resources：hs2://templates/hotkey-focus、hs2://templates/split-layout、hs2://templates/application-watcher、hs2://templates/window-watcher、hs2://templates/timer（application/json 文本与 dev template 输出字段一致）。
      模板均在构建时通过本机 hammerspoon.d.ts 的 tsc 严格类型检查与 API 符号核对；stale:true 表示模板声明哈希与本机 HS2 hammerspoon.d.ts 不一致。
  hs2-pilot dev scaffold --template <name> --target <相对.ts> [--json]   # hs2_dev_scaffold（dev scope + devEnabled=true）
      只允许在 devProjectDir 内创建新的 .ts 文件（可用子目录如 src/focus.ts，不存在子目录自动以 0700 创建）；拒绝覆盖已有文件（SCAFFOLD_TARGET_EXISTS）、
      路径穿越（..、绝对路径，INVALID_ARGUMENT）与任何路径组件符号链接。不自动构建或重载；输出 next 步骤命令。
  hs2-pilot dev test --list [--json]   # 列出固定场景、四层测试说明、生命周期阶段；来自 dev scope + devEnabled=true
  hs2-pilot dev test --suite unit [--json]
      运行固定目录 <devProjectDir>/test 内的纯逻辑 Node 内置 node:test（node --test，固定目录发现，MCP/CLI 不能指定测试文件或命令）。
      不访问真实 HS2（报告 layer="unit"、accessesRealHS2=false），不计入 GUI 验收。目录缺失/无测试文件为 blocked。
  hs2-pilot dev test --suite integration --scenario <name> [--repeat 10] [--stop-on-failure=true] [--trigger-source direct|physical] [--trace-id <ID>] [--json]
      只运行测试包 allowlist 中的固定场景（默认 repeat=1，1–10，stopOnFailure=true）。不接受调用方脚本、命令或回调。
      固定场景：build-error-no-deploy（构建错误不部署）、init-error-recovery（初始化异常恢复）、hotkey-single-fire（热键单次触发）、
      reload-no-duplicate-resources（连续重载无重复资源）、app-focus（应用/窗口聚焦）、window-split（双窗口分屏）、layout-restore（布局恢复）、
      target-window-closed（目标窗口关闭）、version-rollback（手动版本回滚）、unknown-write-readback（未知写结果读回）。
      窗口类场景只操作测试自建的 build/testwindows 窗口并在 restore 清理，不碰用户窗口；移动窗口场景额外要求调用方具备 layout scope（缺 scope 判 blocked 而非执行）。
      生命周期：discover → preflight → arrange → act → wait/readback → assert → restore（stages 记录实际执行阶段）。
      标准断言：eventCount、eventOrder、noDiagnostic、inventoryCount、focusedWindow、windowFrame（含容差与屏幕 UUID）、applicationState、versionLoaded、unchangedState、restoredState；支持有界 eventually 轮询。
      --trigger-source direct 为直接调用测试热键回调（事件 source=direct），physical 发送真实物理按键事件（source=physical），证据绝不混淆两者。
      verdict：pass（所有业务断言与恢复通过）、fail（确定性断言或恢复失败；任一轮 fail 整体即 fail）、blocked（前置能力/权限缺失未执行，列缺失条件）、
      inconclusive（写结果未知、取消、单场景硬超时或证据不完整）。取消/超时仍用全新有界后台 context 执行 restore，不遗留后台写动作。
      报告含 runId、traceId（各轮 evidence 另有 attemptTraceId）、buildId、layer、每轮 verdict/assertions/restore/stateReadback，以及 debugBundle="diagnostics/<runId>"（结束自动导出脱敏证据包）。
      退出码：仅整体 verdict=="pass" 或 --list 成功时退出 0；参数错误（INVALID_ARGUMENT）退出 2；fail/blocked/inconclusive 均退出 1 且 JSON 保留原始 verdict。
`
	case "notify":
		return `hs2-pilot notify — P5 本地 Agent 通知与常驻回调模块
  hs2-pilot notify module export [--dir <目录>]     从内嵌资源导出常驻 CommonJS 模块 notify-module.js
  hs2-pilot notify module load [--path <文件>]      在运行中的 HS2 显式加载模块（重载后需重新 load 或写入 init.js）
  hs2-pilot notify module unload [--path <文件>]    解除常驻回调绑定并撤回其通知
  hs2-pilot notify event --event-id <ID> --project <别名> --window-id <ID> --session <s> --window <w> --pane %1 [--server default] [--client <c>]
  hs2-pilot notify history [--limit 20] [--json]    本地历史（通知权限拒绝时也可查；notify scope）
  hs2-pilot notify test --title <标题> [--json]     测试通知（notify scope + notifyEnabled=true）
常驻跨重载启用：把 module export 输出的 initLine 加入测试/专用 init.js 并 Reload Config。自动验收通过模块内真实回调（invokeCallbackForTest）走 HTTP 回调并读回窗口焦点，不依赖系统横幅点击；通知权限仅影响系统横幅展示并单独记录。
`
	}
	return mainHelp
}
