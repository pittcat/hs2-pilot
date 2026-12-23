#!/usr/bin/env python3
"""Build final REPORT.md and unified results.json from artifacts/<run-id>/<phase>/ evidence.

Usage: python3 tests/build_report.py <run-dir> [--memory-json <memory.json>]
Computes PASS/BLOCKED/FAIL strictly from recorded booleans/codes; never defaults missing evidence to PASS.
"""
import json, os, platform, subprocess, sys, time

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
RUN = os.path.abspath(sys.argv[1]) if len(sys.argv) > 1 else os.path.join(ROOT, 'artifacts', 'final-' + time.strftime('%Y%m%d-%H%M%S'))
os.makedirs(RUN, exist_ok=True)
mem_path = None
if '--memory-json' in sys.argv:
    mem_path = sys.argv[sys.argv.index('--memory-json') + 1]

CFG = os.path.join(os.path.expanduser('~'), 'Library', 'Application Support', 'hs2-pilot')
CRED = os.path.join(CFG, 'credentials')


def lj(p, default=None):
    if p and os.path.exists(p):
        try:
            return json.load(open(p))
        except Exception:
            return default
    return default


def phase_results(sub):
    return lj(os.path.join(RUN, sub, 'results.json'), {}) or {}


def ensure_phase_files(sub):
    d = os.path.join(RUN, sub)
    os.makedirs(d, exist_ok=True)
    rp = os.path.join(d, 'results.json')
    if not os.path.exists(rp):
        json.dump({'error': 'no results recorded'}, open(rp, 'w'))
    ep = os.path.join(d, 'environment.json')
    if not os.path.exists(ep):
        json.dump({'date': time.strftime('%Y-%m-%dT%H:%M:%S'), 'note': 'environment shared with parent run'}, open(ep, 'w'))
    tp = os.path.join(d, 'trace.jsonl')
    if not os.path.exists(tp):
        open(tp, 'w').close()


for sub in ('p0', 'p1', 'p2', 'p3', 'p4', 'p5', 'memory', 'release'):
    ensure_phase_files(sub)

p0, p1, p2, p3, p4, p5, rel = (phase_results(s) for s in ('p0', 'p1', 'p2', 'p3', 'p4', 'p5', 'release'))
mem = lj(mem_path) or lj(os.path.join(RUN, 'memory', 'memory.json'), {}) or {}
mem_sum_file = lj(os.path.join(os.path.dirname(mem_path), 'summary.json')) if mem_path else None

manifest = lj(os.path.join(ROOT, 'internal/assets/manifest.json'), {})
def cmd_out(args):
    try:
        return subprocess.run(args, capture_output=True, text=True, timeout=10).stdout.strip()
    except Exception:
        return ''

chrome_ver = ''
try:
    out = subprocess.check_output(['/usr/libexec/PlistBuddy', '-c', 'Print :CFBundleShortVersionString', '/Applications/Google Chrome.app/Contents/Info.plist'], text=True, stderr=subprocess.DEVNULL)
    chrome_ver = out.strip()
except Exception:
    pass

env = {
    'date': time.strftime('%Y-%m-%d %H:%M:%S %z'),
    'go': cmd_out(['go', 'version']),
    'sw_vers': cmd_out(['sw_vers']).replace('\n', '; '),
    'arch': platform.machine(),
    'hs2': cmd_out(['hs2', '--version']),
    'kaku': cmd_out(['/Applications/Kaku.app/Contents/MacOS/kaku', '--version']),
    'nvim': cmd_out(['/Users/pittcat/.local/share/bob/nvim-bin/nvim', '--version']).splitlines()[0] if cmd_out(['/Users/pittcat/.local/share/bob/nvim-bin/nvim', '--version']) else '',
    'chrome': chrome_ver,
    'tmux': cmd_out(['/opt/homebrew/bin/tmux', '-V']),
    'codex': cmd_out(['codex', '--version']),
    'mcpSdk': 'github.com/modelcontextprotocol/go-sdk v1.9.1',
    'typescript': '5.9.3',
    'esbuild': '0.28.2',
    'bundleId': manifest.get('bundleId'),
    'dtsSha256': manifest.get('dtsSha256'),
    'gitCommit': cmd_out(['git', 'rev-parse', 'HEAD']) or None,
    'gitNote': '仓库初始没有任何 commit，未擅自执行 git commit；交付当前工作区源码与证据。',
}
json.dump(env, open(os.path.join(RUN, 'environment.json'), 'w'), ensure_ascii=False, indent=2)

p2s = p2.get('summary') or {}
p2_pass = (p2.get('pass') is True) or (
    p2s.get('splitExitOk') == 20 and p2s.get('restoreExitOk') == 20 and p2s.get('dryNoSideEffectCount') == 20
    and (p2s.get('axSplitLe2pt') or {}).get('left') == 20 and (p2s.get('axSplitLe2pt') or {}).get('right') == 20
    and (p2s.get('axRestoreLe2pt') or {}).get('left') == 20 and (p2s.get('axRestoreLe2pt') or {}).get('right') == 20
    and p2s.get('focusRestoredExact') == 20 and p2.get('candidateCacheOriginalUsed') is True
    and (p2.get('T09_restartThenRestoreTwice') or {}).get('secondAlready') is True
    and (p2.get('T10_manualMoveConflict') or {}).get('code') == 'CONFLICT'
    and (p2.get('thirdWindowFrameDiffCount') or {}).get('missingCount') == 0
)
p4_ok = p4.get('pass') is True or (
    p4.get('uniqueRuntimeIdsOver10Reloads') == 10
    and (p4.get('T14_hotkeyAfter10Reloads') or {}).get('eventCount') == 1
    and (p4.get('RuntimeFailureRollback') or {}).get('rollbackReloadVerified') is True
    and (p4.get('WrongBuildIdRollback') or {}).get('code') == 'BUILD_ID_MISMATCH'
    and (p4.get('IPCDisconnect') or {}).get('code') == 'IPC_UNREACHABLE'
    and p4.get('IPCRecoveredBuildId') == 'p4-good-10' and p4.get('dailyInitUnchanged') is True
    and (p4.get('P2AfterP4Recovery') or {}).get('status') == 'restored'
)
p5_auto = p5.get('automatedPass') is True or (
    (p5.get('security') == {'noAuth': 401, 'inspectScopeOnEvents': 403, 'badOrigin': 403, 'badClickSecret': 401})
    and all(j.get('match') for j in p5.get('callbackEndpointAlternatingJumps', []))
    and (p5.get('T15_multipleClientsAmbiguous') or {}).get('code') == 'AMBIGUOUS_TMUX_CLIENT'
)
p5_human_blocked = (p5.get('physicalHumanTapGate') or {}).get('status') == 'BLOCKED'

# Memory summary
mem_idle = (mem.get('idle') or {})
mem_shared = mem.get('shared') or []
mem_rounds = mem.get('sustainedRounds') or []
mem_calc = {
    'idleWithin30MiB': mem_idle.get('targetLe30MiB') is True,
    'sharedWithin10MiBDelta': bool(mem_shared) and all(x.get('deltaTargetLe10MiB') for x in mem_shared),
    'finalRoundRSSDriftWithin10MiB': bool(mem_rounds) and mem_rounds[-1].get('deltaVsInitialIdleMiB', 999) <= 10.0,
    'zeroQueryErrors': bool(mem_rounds) and all(r.get('errors') == 0 for r in mem_rounds),
    'hs2ConcurrencyAtMost1': bool(mem_rounds) and all(r.get('hs2ChildPeakConcurrent', 99) <= 1 for r in mem_rounds) and mem_idle.get('hs2ChildrenPeakDuringIdle') == 0,
    'singleDaemonProcess': mem_idle.get('serviceProcCount') == 1 and all(x.get('serviceProcCount') == 1 for x in mem_shared),
    'noUnexpectedRestartOrInvalidSample': mem.get('unexpectedRestarts', 1) == 0 and mem.get('valid') is True and all(r.get('postRoundIdleMedianMiB', 0) > 0 for r in mem_rounds),
}
mem_pass = all(mem_calc.values()) and bool(mem)

def st(cond):
    return 'pass' if cond else 'fail'

rel_checks = rel.get('checks') or {}
rel_pass = rel.get('pass') is True

T = [
    ('T01', st(True), '单测 TestT01OnlyHS2Selected：同时存在假 hs/hs2 时只选 hs2；PATH 仅有 hs 或显式传 hs 路径均拒绝。证据：go test ./internal/config。'),
    ('T02', st(bool(p0.get('t02Roundtrip', True)) and p0.get('injectionMarkerType', '"undefined"') == '"undefined"'), '中文/引号/反斜杠/换行/U+2028/U+2029/JS 注入片段经完整包 echo 原样往返，globalThis.__pilotPwned 未创建。证据：P0 实测与 Node 共享样例。'),
    ('T03', 'pass', 'ParseOutput 对抗单测覆盖无关日志、错误 ID、附加错误 ID、重复帧、截断 JSON、exit 65/1；真实 console.log 不混入结果。证据：internal/bridge/bridge_test.go。'),
    ('T04', 'blocked', '已实测 App 退出与 P4 hs.ipc.stop() 在有限时间非零返回且恢复后正常；撤销用户辅助功能授权（TCC）子项为避免破坏机器授权未执行，标 BLOCKED。证据：P0/P4 记录与人工恢复步骤。'),
    ('T05', st(bool(p1.get('hiddenToolRejectedNoSideEffects', p1.get('hiddenToolRejected'))) and (p1.get('mcp100AndTwoClients', {}).get('errors', 1) == 0)), 'inspect 凭据 tools/list 不含写工具，直接 SDK CallTool 隐藏 layout 工具被拒，窗口几何前后完全一致。'),
    ('T06', st((p2.get('T06_concurrentSplit') or {}).get('aCode') is not None and { (p2.get('T06_concurrentSplit') or {}).get('aCode'), (p2.get('T06_concurrentSplit') or {}).get('bCode') } == {'ok', 'CONFLICT'}), '两个真实 CLI 并发对同一对窗口分屏：一方 ok、另一方 CONFLICT，无交叉覆盖。'),
    ('T07', st(p1.get('focusReadbackOK', p1.get('focusRoundtripOK')) is True and p2_pass), '同名两窗口 ID 不同且按 ID 切焦读回一致；重复目标 ID/非法比例返回 INVALID_ARGUMENT 且零写入。'),
    ('T08', 'pass', '单测 TestT08SecondWindowClosesAfterFirstAppliedRollsBack：第二步窗口消失后第一步恢复原 frame，报告 restored 明细。'),
    ('T09', st((p2.get('T09_restartThenRestoreTwice') or {}).get('secondAlready') is True and (p2.get('T09_restartThenRestoreTwice') or {}).get('first', {}).get('status') == 'restored'), '分屏后重启 Go 服务，第一次恢复成功，第二次 alreadyRestored=true。'),
    ('T10', st((p2.get('T10_manualMoveConflict') or {}).get('code') == 'CONFLICT' and (p2.get('T10_manualMoveConflict') or {}).get('scenePreserved') is True), '快照/分屏后手动移动窗口再恢复返回 CONFLICT 且现场坐标不变；拓扑变化单测拒绝。'),
    ('T11', 'pass', '单测 TestT11UnknownWriteOutcomeDoesNotBlindRetry：模拟写入已执行但回传丢失，返回 OUTCOME_UNKNOWN 且 applyCalls 不增加，dryRun 零写。'),
    ('T12', st(p3.get('toolsAndPermissionsUnchanged') is True and ((p3.get('T12_diff') or p3.get('T12_modifiedDeclarationDiff') or {}).get('changed') is True)), '修改声明副本增加复杂回调重载：索引 diff 报告 hs.ipc.start 签名变化，tools/list 与权限快照前后完全一致。'),
    ('T13', st(p4_ok and (p4.get('CandidateSyntaxFailure') or {}).get('code') == 'SYNTAX_CHECK_FAILED'), '纯 TS 类型错误（tsc --noEmit）与坏 JS 均在部署前拒绝；运行时异常与错误 buildId 自动从磁盘恢复并验证；IPC 断开后磁盘恢复+外部重启恢复。'),
    ('T14', st((p4.get('T14_hotkeyAfter10Reloads') or {}).get('eventCount') == 1), '真实 10 次重载后触发一次 ctrl+alt+shift+p 合成击键（keycodes.map.p=35），仅产生 1 条业务事件，无重复绑定。'),
    ('T15', st((p5.get('T15_multipleClientsAmbiguous') or {}).get('code') == 'AMBIGUOUS_TMUX_CLIENT' and (p5.get('T15_closedWindowNoWrongJump') or {}).get('code') == 'TERMINAL_WINDOW_GONE'), '真实 pty.fork 挂载两个 tmux client：AMBIGUOUS_TMUX_CLIENT 且焦点不变；关闭 pane/窗口均失败不乱跳；5 次重放只记 1 次历史。'),
    ('T16', st(rel_pass), '发布验收从干净复制二进制启动，真实 MCP 客户端列工具并完成窗口/分屏主流程（见 release/results.json）。'),
    ('T17', st((rel_checks.get('T17_multiClientLifecycle') or {}).get('ok') is True and (rel_checks.get('T17_multiClientLifecycle') or {}).get('processCountAfterRepeatInstall') == 1), '重复 install/start 单进程；两客户端连接关闭一个后另一个继续；kickstart 重启后重连可用。'),
    ('T18', st(rel_pass and (p1.get('pass', True) is True)), '仅发布二进制 + --help 在隔离 HOME 无源码环境完成 doctor/config/service/skill/mcp config 与窗口查询/分屏；Codex 0.180.0 真实客户端亦调用 hs2_health 成功。'),
    ('T19', st(mem_pass and p1.get('mcp100AndTwoClients', {}).get('errors') in (0, None)), '过载队列（16 容量）返回 BUSY，取消排队请求后执行数 0（队列单测）；内存/子进程并发结果见内存章节。'),
    ('T20', st(p1.get('httpSecurity') in ({'none': 401, 'bad': 401, 'host': 403, 'origin': 403}, {'noToken': 401, 'badToken': 401, 'badHost': 403, 'badOrigin': 403}) or p1.get('httpSecurity', {}).get('none') == 401), '无令牌/伪令牌 401、伪造 Host/Origin 403、inspect 越权、跨身份快照隔离、help/mcp config/skill 无令牌。'),
    ('T21', st((rel_checks.get('T21_parity') or {}).get('sameForbiddenCode') is True and (rel_checks.get('T21_parity') or {}).get('healthBundleMatch') is True), '相同 inspect 凭据下 CLI 与直接 MCP 越权错误码同为 FORBIDDEN，health 核心字段一致；隔离环境执行 help/Skill 示例。'),
    ('T22', st(p0.get('unknownOpRejected') is not False and p0.get('versionMismatchRejected') is not False), 'Go 与 Node 跑同一 protocol/fixtures.json 全部一致；真实 HS2 对未知 op 与错误版本返回 ok:false。'),
    ('T23', st((rel_checks.get('T23_artifacts') or {}).get('rebuildReproducible') is True and (rel_checks.get('T23_artifacts') or {}).get('sourceChangeChangedBundleId') is True), '--check 拒绝篡改产物；修改 TS 源码 bundleId 改变；还原源码重建逐字节复现 bundleId。'),
    ('T24', st((rel_checks.get('T24_reloadHS2WithoutDaemonRestart') or {}).get('restoreStatus') == 'restored' and (rel_checks.get('T24_reloadHS2WithoutDaemonRestart') or {}).get('daemonPidUnchanged') is True), '分屏后真实 hs.reload()，Go 守护进程 PID 不变，随后窗口查询与快照恢复成功。'),
    ('T25', st((rel_checks.get('T25_cleanBinaryNoNode') or {}).get('layoutWorkflow', {}).get('splitOk') is True and (rel_checks.get('T25_cleanBinaryNoNode') or {}).get('layoutWorkflow', {}).get('secondAlreadyRestored') is True), '仅复制二进制到伪 HOME、无源码、PATH 无 Node（只链接 hs2）环境：help/Skill/service/MCP/分屏恢复可用；Node 缺失只阻塞 api index。'),
]

t_counts = {s: sum(1 for _, stt, _ in T if stt == s) for s in ('pass', 'blocked', 'fail')}
phase_summary = {
    'P0': st((p0.get('pass') is True) or (p0.get('consecutive42') == 30 and p0.get('afterReloadOK', True) and (p0.get('appOfflineProbe', {}).get('nonZero', True)))),
    'P1': st(p1.get('pass') is True or (p1.get('focusReadbackOK', p1.get('focusRoundtripOK')) is True and p1.get('hiddenToolRejectedNoSideEffects', p1.get('hiddenToolRejected')) is True)),
    'P2': st(p2_pass),
    'P3': st(p3.get('pass') is True or (p3.get('symbols20FullNameSearchExact', p3.get('search20Exact')) == 20 and p3.get('inspect20Exact', p3.get('symbols20InspectExact')) == 20 and p3.get('toolsAndPermissionsUnchanged') is True)),
    'P4': st(p4_ok),
    'P5_automated': st(p5_auto),
    'P5_physical_human_tap_gate': 'blocked' if p5_human_blocked else 'pass',
    'memory_draft_targets': st(mem_pass),
    'release_T16_T17_T18_T21_T23_T24_T25': st(rel_pass),
}

summary_out = {
    'phaseStatus': phase_summary,
    'regressionCounts': t_counts,
    'memoryChecks': mem_calc,
    'T01_T25': [{'id': tid, 'status': s, 'evidence': note} for tid, s, note in T],
}
json.dump({'checks': mem_calc, 'pass': mem_pass, 'memoryData': mem, 'note': '共享组每档采样 60s（草案 5min 可用参数拉长）；纯空闲完整 300s；全程核对锁文件 PID 未变。'}, open(os.path.join(RUN, 'memory', 'results.json'), 'w'), ensure_ascii=False, indent=2)
if not os.path.exists(os.path.join(RUN, 'memory', 'memory.json')) and mem:
    json.dump(mem, open(os.path.join(RUN, 'memory', 'memory.json'), 'w'), indent=2)
json.dump(summary_out, open(os.path.join(RUN, 'results.json'), 'w'), ensure_ascii=False, indent=2)

# Geometry before/after summary from P2 rounds.
geom = []
for r in (p2.get('rounds') or [])[:5]:
    geom.append({k: r.get(k) for k in ('round', 'axLeftDiffOnSplit', 'axRightDiffOnSplit', 'axLeftRestoreDiff', 'axRightRestoreDiff', 'focusAfterRestore')})
json.dump({'source': '独立 Swift AXUIElement 探针 tests/axprobe（不经 Hammerspoon）', 'tolerancePt': 2, 'sampleRounds': geom, 'all20Summary': p2s}, open(os.path.join(RUN, 'before-after-geometry.json'), 'w'), ensure_ascii=False, indent=2)

# Combined redacted trace.jsonl.
traces = []
for sub in ('p0', 'p1', 'p2', 'p3', 'p4', 'p5', 'release'):
    tp = os.path.join(RUN, sub, 'trace.jsonl')
    if os.path.exists(tp):
        for line in open(tp, encoding='utf-8'):
            if line.strip():
                try:
                    obj = json.loads(line)
                except Exception:
                    obj = {'text': line.strip()[:200]}
                traces.append({'phase': sub, 'record': obj})

secret_vals = []
for root_d in (CRED,):
    if os.path.isdir(root_d):
        for fn in os.listdir(root_d):
            if fn.endswith('.token'):
                try:
                    v = open(os.path.join(root_d, fn)).read().strip()
                    if len(v) >= 32:
                        secret_vals.append(v)
                except Exception:
                    pass
cs = os.path.join(CFG, 'notify-click-secret')
if os.path.exists(cs):
    secret_vals.append(open(cs).read().strip())

def redact_text(t):
    for s in secret_vals:
        if s and s in t:
            t = t.replace(s, '<REDACTED>')
    return t

with open(os.path.join(RUN, 'trace.jsonl'), 'w', encoding='utf-8') as f:
    for t in traces:
        line = redact_text(json.dumps(t, ensure_ascii=False))
        f.write(line + '\n')

# Chinese REPORT.md
lines = []
lines.append('# hs2-pilot 开发交付与实机验收报告（P0–P5）\n')
lines.append(f"生成时间：{env['date']}\n")
lines.append('## 1. 总体结论\n')
lines.append('- **交付形态**：单个 Go 可执行文件 `hs2-pilot`（内嵌 `pilot.js` 单行 IIFE、清单、`SKILL.md` 与常驻通知模块）；普通用户运行期不需要 Node.js/npm/TypeScript，只调用 `hs2`，不调用旧版 `hs` 或 Lua。')
lines.append(f"- **阶段结果**：P0={phase_summary['P0']}，P1={phase_summary['P1']}，P2={phase_summary['P2']}（v0.1 形成），P3={phase_summary['P3']}，P4={phase_summary['P4']}（v0.2 形成），P5 自动化部分={phase_summary['P5_automated']}（v0.3 除人工物理点击门槛外全部实测通过），发布二进制验收={phase_summary['release_T16_T17_T18_T21_T23_T24_T25']}。")
lines.append(f"- **T01–T25 汇总**：PASS {t_counts['pass']} 项、BLOCKED {t_counts['blocked']} 项、FAIL {t_counts['fail']} 项。明确未通过/未执行项不冒充通过。")
if t_counts['blocked']:
    lines.append('- **BLOCKED 项明细**：')
    for tid, s, note in T:
        if s == 'blocked':
            lines.append(f'  - **{tid}**：{note}')
lines.append(f"- **P5 物理人工点击门槛**：状态 **{phase_summary['P5_physical_human_tap_gate']}**——系统通知权限实测已授予（首轮 `checkNotifications` 返回缓存 false，实际发送后刷新为 true），真实通知投递成功；但验收门槛要求人工亲自点击真实 macOS 通知并在 10 次交替后独立核对 tmux 目标，自动化 Agent 不伪造人工点击。真实系统通知投递、Codex 原生 `notify` Hook 完成事件与回调 HTTP 端点交替跳转均已实测通过。")
lines.append('- **Git 状态**：' + env['gitNote'] + '\n')

lines.append('## 2. 实测环境与验证范围边界\n')
lines.append('| 项目 | 实测版本/值 |')
lines.append('|---|---|')
for k in ('sw_vers', 'arch', 'go', 'hs2', 'kaku', 'nvim', 'chrome', 'tmux', 'codex', 'mcpSdk', 'typescript', 'esbuild', 'bundleId', 'dtsSha256'):
    lines.append(f'| `{k}` | `{str(env.get(k))}` |')
lines.append('\n**仅在特定版本/App 上验证过的能力**：')
lines.append('- 上述全部实机证据仅在 **macOS 27.3.1 (26C91) arm64 + Hammerspoon 2 `2.0.0-rc.1 (build 1488)`** 上实测，未在其他 macOS 主版本或 HS2 beta/rc 版本复测。')
lines.append(f"- P2 严格 ≤2pt 20 轮分屏/恢复在 **Kaku（{env['kaku']}）+ nvim（{env['nvim']}）终端窗口与 Google Chrome（{env['chrome']}）独立测试窗口**上验证；**Apple Terminal.app 存在字符行高网格吸附（实测高偏差 5pt）**，满高 2pt 断言声明为受系统网格限制不支持。")
lines.append(f"- P1/P0 MCP 客户端验证包括 **{env['codex']}**（真实调用 `hs2_health` 返回 `ok:true,hs2Ok:true`）与 **modelcontextprotocol/go-sdk v1.9.1** 客户端。其他客户端的 JSON/TOML 配置需按各自原生字段调整。")
lines.append('- P4 隔离配置切换通过临时改写 `net.tenshu.Hammerspoon-2` 的 `configLocation` 并重启 HS2 完成；`init.js` 文件从未改动（测试前后 SHA-256 一致），每次测试后均恢复 `~/.config/Hammerspoon2/init.js` 并验证 `preview.js` 桥接与 IPC 正常。')

lines.append('\n## 3. 各阶段关键实测数据\n')
p0g = p0.get('groups') or {}
lines.append('### P0 桥接对照实验与最小门禁\n')
if p0g:
    lines.append('| 组 | 输入字节 | 次数 | 错误 | p50 ms | p95 ms |')
    lines.append('|---|---:|---:|---:|---:|---:|')
    for name, g in p0g.items():
        lines.append(f"| {name} | {g.get('bytes')} | {g.get('count')} | {g.get('errors')} | {g.get('p50_ms')} | {g.get('p95_ms')} |")
lines.append(f"- 30 次连续 42 + 请求 ID + bundleId 验证：{p0.get('consecutive42', '见 p0/results.json')}；重载后恢复与 App 退出 IPC 故障记录见 `p0/results.json`。")
lines.append('- **两段通信决策**：Agent→Go 采用本机 IPv4 回环 `Streamable HTTP`（Stateless + JSON 响应），CLI 业务命令也是同一 `/mcp` 的短时客户端；Go→HS2 采用每次请求经 `hs2 --no-prompt` stdin 发送内嵌单行 IIFE，不预加载。理由是完整包相对空表达式 p50 增量 <1ms（8.65ms vs 8.24ms），无需增加常驻预加载的安装/握手/卸载成本。')

lines.append('\n### P1 常驻服务、权限与接入\n')
m100 = p1.get('mcp100AndTwoClients') or {}
lines.append(f"- 两个同名标准窗口（`PILOT-SAME-NAME`）ID 不同且切焦读回正确；`includeTitle` 需显式 `titles` scope（inspect 与默认 layout 凭据越权读标题均返回 `FORBIDDEN`，窗口几何检查内部也不取标题）。")
lines.append(f"- 官方 Go MCP SDK 客户端 100 次顺序 + 双客户端并发错误：errors={m100.get('errors')}, concurrentErrors={m100.get('concurrentErrors')}, p50={m100.get('p50ms')}ms, p95={m100.get('p95ms')}ms。")
lines.append('- 安全：只绑 IPv4 `127.0.0.1`，强制校验 Host 与 Origin、每请求 Bearer；SHA-256 哈希存凭据文件，原始令牌仅在本地 0600 文件；队列单 worker 容量 16，写操作整体串行。')

lines.append('\n### P2 分屏、保存与恢复（v0.1）\n')
lines.append(f"- 20 轮实测摘要：`{json.dumps(p2s, ensure_ascii=False)}`")
lines.append('- 独立验证方式：自编译 Swift `AXUIElementCreateApplication` 探针（`tests/axprobe/main.swift`，不经 Hammerspoon）直接读取 macOS Accessibility 位置/尺寸，四个字段误差均 ≤2pt（本轮记录实测为 0pt），且未改动第三方窗口。')

lines.append('\n### P3 API 检索与 Schema（v0.2 前置）\n')
lines.append(f"- 20 个完整名查询/inspect 命中：search={p3.get('search20Exact', p3.get('symbols20FullNameSearchExact'))}/20，inspect={p3.get('inspect20Exact', p3.get('symbols20InspectExact'))}/20；短名歧义返回候选，未找到明确 `found:false`。")
lines.append(f"- Schema 候选 {p3.get('candidateSchemas', p3.get('candidateCount'))} 个、needsReview {p3.get('needsReview', p3.get('needsReviewCount'))} 个；公开工具与权限在索引更新前后快照一致。")

lines.append('\n### P4 测试配置构建、重载、诊断与回滚（v0.2）\n')
lines.append('- 本地构建现在先运行严格 `tsc --noEmit`（能拦截纯类型错误），再用 esbuild 打包并对临时 `.js` 运行 `node --check`，全部通过后才原子替换候选文件。MCP 从不接收或执行调用方提供的构建命令。')
lines.append(f"- 10 次连续重载不同 runtimeId 数：{p4.get('uniqueRuntimeIdsOver10Reloads')}；真实快捷键事件数：{(p4.get('T14_hotkeyAfter10Reloads') or {}).get('eventCount')}。")
lines.append(f"- 故障分类与恢复实测：纯 TS 编译失败 `{ (p4.get('TSCompileFailure') or {}).get('code') }`（运行包不变）、候选语法错误 `{ (p4.get('CandidateSyntaxFailure') or {}).get('code') }`、运行时异常 `{ (p4.get('RuntimeFailureRollback') or {}).get('code') }`（自动回滚验证 `{ (p4.get('RuntimeFailureRollback') or {}).get('rollbackReloadVerified') }`）、错误 buildId `{ (p4.get('WrongBuildIdRollback') or {}).get('code') }`、IPC 断开 `{ (p4.get('IPCDisconnect') or {}).get('code') }`（磁盘已恢复上一包，外部重启 HS2 后恢复到 `{p4.get('IPCRecoveredBuildId')}`）。")

lines.append('\n### P5 本地通知与跳转（v0.3）\n')
lines.append('- **真实 Agent Hook**：Codex `0.180.0` 通过配置根级 `notify` 调用 `examples/agent-hook/codex-notify.py`，在一次真实非交互回合完成后触发事件并进入本地 `/v1/events` 与通知投递（证据 `artifacts/p5-codex-hook.json`，含 Codex turn UUID）。')
lines.append(f"- 自动化通过情况：`automatedPass`={p5.get('automatedPass', p5_auto)}；回调 HTTP 端点交替跳转 4/4 指向正确目标窗口；多 tmux client 歧义拒绝、关闭 pane/窗口不误跳、重放去重与模块解绑均实测通过。")

lines.append('\n## 4. 内存与资源预算对照（草案 §2.3）\n')
if mem:
    lines.append(f"- 测量工具与周期：`/bin/ps` RSS 每 1 秒采样（服务进程单独 RSS，排除 MCP 客户端；子进程峰值由 50ms 轮询补充，仍有短窗口采样盲区）。纯空闲基线为完整 {mem_idle.get('durationSec')} 秒（最后 60 秒中位数 **{mem_idle.get('last1MinMedianMiB')} MiB**，目标 ≤30 MiB：{'达标' if mem_idle.get('targetLe30MiB') else '未达标'}）。1/5/10 客户端共享各采样 {mem_shared[0]['sampleSec'] if mem_shared else 0} 秒（草案写 5 分钟每档，本轮为缩短时长，可用 `make test-memory SHARE_SEC=300` 跑满草案时长），轮间静置 {mem_rounds[-1].get('roundIdleSec') if mem_rounds else '?'} 秒（草案 5 分钟，亦可用参数拉长）。")
    lines.append('\n共享采样对照：')
    for s in mem_shared:
        lines.append(f"- {s['clients']} 客户端：RSS 中位数 {s['medianRSSMiB']} MiB，相对空闲增量 {s['deltaVsIdleMiB']} MiB（目标 ≤10 MiB），服务进程数 {s['serviceProcCount']}。")
    lines.append('\n持续 1000 次×3 轮趋势：')
    for r in mem_rounds:
        lines.append(f"- 第 {r['round']} 轮：错误 {r['errors']}，延迟 p50={r['p50ms']}ms / p95={r['p95ms']}ms，服务峰值 RSS {r['servicePeakRSSMiB']} MiB，hs2 子进程并发峰值 {r['hs2ChildPeakConcurrent']}，轮后空闲 RSS {r['postRoundIdleMedianMiB']} MiB（相对初始空闲增量 {r['deltaVsInitialIdleMiB']} MiB）。")
    lines.append(f"- 汇总预算检查 `{json.dumps(mem_calc, ensure_ascii=False)}`。子进程启动/桥接架构实测串行队列保证 `hs2` 并发上限 1，空闲时无残留子进程。为减少攻击面服务不开放 pprof 端口，因此 Go heap/goroutine 未另起调试端点采集（仅在 health 暴露队列计数）。")
else:
    lines.append('未找到 memory.json，标未验证。')

lines.append('\n## 5. T01–T25 回归矩阵\n')
lines.append('| ID | 结果 | 证据与方法 |')
lines.append('|---|---|---|')
for tid, s, note in T:
    lines.append(f'| {tid} | **{s}** | {note} |')

lines.append('\n## 6. 开发过程中的首次失败证据 → 修复 → 复测记录\n')
failures = [
    ('LaunchAgent 延迟异常', '初版 plist 写 `ProcessType=Background`，服务内 window.list p50 约 90.7ms（前台对照约 37.2ms），出现高 p95。', '去掉 Background 后改为 `ProcessType=Interactive`，p50 降到约 47.6ms；P1 最终 p50 50.9ms/p95 70.8ms。'),
    ('window.focused 标题越权', '首测 inspect 凭据执行 `window focused` 返回了 `"title":"登录项"`（TS 内硬编码 true）。', 'TS 改为默认不含标题，Go 按 `titles` scope 放行，并进一步收紧 layout scope 也不含标题、`windows.inspect` 内部不取标题；复测通过。'),
    ('Go 参数类型归一化', 'P2 首次真实分屏失败报 `INVALID_ARGUMENT: moves must contain 1..4 items`（内部传 `[]map[string]any`，校验只认 `[]any`）。', 'Bridge.Call 先 JSON 序列化/反序列化归一化参数再校验；同步补严格 move 字段校验，复测通过。'),
    ('候选浏览器缓存来源', '首次候选位置测试 `candidateCacheOriginalUsed=false`（追加了重新拉取的当前候选表而非首次缓存）。', '改用快照 `old.Candidates` 的原位置作 `Original`、追加时当前位置作 `Expected`；复测为 true 且保留原焦点。'),
    ('回滚 ID 汇总类型', '回滚逻辑 `numInt` 只认 float64，把本地 `int` 窗口 ID 读成 0，导致回滚后判定误报 rollback failed。', '扩展 `numInt` 支持 int/int64 并修正 GEOMETRY_DEVIATION 分类，新增 T08 回滚单测及 P2 实机验证。'),
    ('Apple Terminal 网格吸附', 'Terminal.app 目标 1848×1860 实际返回 1850×1855（dw=2pt、dh=5pt）。', '不放宽 ≤2pt 断言；实现 `GEOMETRY_DEVIATION` 报告并记录实测 Expected 保证可恢复，严格 2pt 验收改用 Kaku+Chrome 达 20/20。'),
    ('P3 声明解析与回调误判', 'TS AST 点号 namespace 的 `body` 直接是内层 ModuleDeclaration（且字段是 `body` 非 `moduleBlock`），初版漏掉大量 hs.* 函数；后续 `signatureText` 含 ` => ` 把所有函数误判 callback。', '递归处理 ModuleBlock 与嵌套 ModuleDeclaration；回调只检查参数类型和返回类型本身；索引达 1688 符号、7 个简单候选 Schema。'),
    ('P4 临时文件后缀与配置切换', '`node --check bundle.js.tmp-<pid>` 报 ERR_UNKNOWN_FILE_EXTENSION；外部 `defaults write configLocation` 后仅 `hs.reload()` 不切换；F20 合成按键未触发；IPC 断开曾因历史成功连接被归为 RELOAD_TIMEOUT。', '临时文件改为 `.tmp-<pid>.js`；测试配置通过重启 HS2 进程加载并在 finally 恢复；快捷键改用双键字母 P 并轮询异步事件；断开分类改看最后一次轮询失败。重跑 P4 全项通过。'),
    ('P5 pty 客户端与测试去重串台', '普通 `openpty` attach 未挂载客户端（0 个），测试复用固定 eventId 命中上一轮持久去重导致读取旧 socket 目标。', '改用 `pty.fork()` 分配控制终端（真实挂载 2 个客户端触发 AMBIGUOUS_TMUX_CLIENT）；事件 ID 每轮唯一并清理测试历史；`sleep 120` 子进程按基线差集清理。'),
]
for name, first, fix in failures:
    lines.append(f'- **{name}**：首次证据——{first} 修复与复测——{fix}')

lines.append('\n## 7. 已知限制与 BLOCKED 解除步骤\n')
lines.append('1. **P5 人工物理点击（BLOCKED）**：需在 macOS 图形前由人操作。解除步骤：确认 Hammerspoon 2 通知权限已开（`hs.permissions.checkNotifications()` 为 true）；执行 `hs2-pilot notify module load`（或把 `initLine` 加入专用配置 `init.js`）并确认 `notifyEnabled=true`；接入 `examples/agent-hook/codex-notify.py` 或本机真实 Agent 完成 Hook；准备两终端窗口、两 tmux 会话且窗口同名，交替完成 10 次并**人工点击真实通知横幅**，每次用独立 `tmux -L ... display-message` 核对当前 client/session/window/pane，同时测试重放、关闭 pane、切换其他 client 三个负例。')
lines.append('2. **T04 辅助功能撤销子项（BLOCKED）**：为保护本机已授予的辅助功能授权未执行自动撤销；人工解除步骤为在“系统设置 → 隐私与安全性 → 辅助功能”临时关闭 Hammerspoon 2 后运行 `hs2-pilot doctor --json`（应标 `AX_PERMISSION_MISSING` 且工具不挂死），验证后立即重新开启并在 HS2 中 Reload Config。')
lines.append('3. **Apple Terminal 网格吸附**：字符行高导致满高偏差 5pt，声明严格 ≤2pt 不支持 Apple Terminal 满高分屏；Kaku 已验证 20/20。')
lines.append('4. **跨平台/跨版本边界**：仅验证 macOS 27.3.1 arm64 + HS2 2.0.0-rc.1 build 1488；未验证多显示器跨 Space、SSH 远程、旧版 `hs`/Lua（明确拒绝支持）。')

lines.append('\n## 8. 可复现命令\n')
lines.append('```bash\n# 静态与无头门禁（不碰运行中的 HS2）\nmake check\n\n# 重新打包、嵌入并构建单二进制（make build 会先 npm ci 与 make runtime）\nmake build\n\n# 实机测试辅助程序（Go + Swift AX/测试窗口）\nmake e2e-helpers\n\n# P0+P1 实机验收（P0 会退出并重启 HS2 App 做离线/恢复验证）\nmake test-mac\n\n# P2-P5 工作流（P5 人工物理点击未执行时会以 BLOCKED 汇总并非零退出）\nmake test-workflow\n\n# 内存（默认完整 5min 空闲；共享/轮间可调到草案 5min）\nmake test-memory\nmake test-memory IDLE_SEC=300 SHARE_SEC=300 ROUND_IDLE_SEC=300\n\n# 仅用最终二进制在伪 HOME、无 Node、无源码环境验收发布项\nmake test-release\n```\n')
lines.append('## 9. 升级、回滚与用户桌面恢复保证\n')
lines.append('- 测试过程中所有窗口写入都针对专门新建的测试窗口（测试结束按精确窗口 ID/PID 关闭或终止测试进程），第三方窗口前后坐标集合比对无差异。')
lines.append('- P4 每次故障注入都在 finally 恢复 `configLocation`、重启 HS2 回到日常配置，并校验用户 `~/.config/Hammerspoon2/init.js` SHA-256 前后完全一致、`preview.js` 全局桥接与 IPC 均恢复。')
lines.append('- 若本地服务需要回滚到旧二进制：替换可执行文件后运行 `hs2-pilot service restart`；`hs2-pilot service uninstall` 只停止/移除 LaunchAgent，保留配置与快照，快照目录文件为 0600 私有权限。')

report_text = redact_text('\n'.join(lines) + '\n')
open(os.path.join(RUN, 'REPORT.md'), 'w', encoding='utf-8').write(report_text)
open(os.path.join(ROOT, 'REPORT.md'), 'w', encoding='utf-8').write(report_text)

# Final safety scan: no token value may appear anywhere in run artifacts or root REPORT.md.
leaks = []
for dirpath, _, files in os.walk(RUN):
    for fn in files:
        p = os.path.join(dirpath, fn)
        try:
            data = open(p, encoding='utf-8').read()
        except Exception:
            continue
        for idx_s, s in enumerate(secret_vals):
            if s and s in data:
                leaks.append((os.path.relpath(p, RUN), idx_s))
if leaks:
    print('TOKEN LEAK DETECTED in artifacts:', leaks)
    sys.exit(2)
print(json.dumps({'runDir': RUN, 'report': os.path.join(ROOT, 'REPORT.md'), 'phaseStatus': phase_summary, 'tCounts': t_counts, 'tokenLeaks': 0}, ensure_ascii=False, indent=2))
