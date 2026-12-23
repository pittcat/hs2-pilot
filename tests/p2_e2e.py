#!/usr/bin/env python3
import json, os, shutil, signal, subprocess, sys, tempfile, time

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
BIN = os.path.join(ROOT, 'hs2-pilot')
CRED = os.path.expanduser('~/Library/Application Support/hs2-pilot/credentials')
AXPROBE = os.path.join(ROOT, 'build/axprobe')
LAYOUT_TOKEN = os.path.join(CRED, 'layout.token')
INSPECT_TOKEN = os.path.join(CRED, 'inspect.token')
OUT_DIR = sys.argv[1] if len(sys.argv) > 1 else os.path.join(ROOT, 'artifacts/p2-run')
os.makedirs(OUT_DIR, exist_ok=True)

nonce = 'hs2p' + str(int(time.time())) + str(os.getpid())[-4:]
md_path = f'/tmp/{nonce}.md'
html_path = f'/tmp/{nonce}.html'
profile_dir = tempfile.mkdtemp(prefix='hs2p-chrome-')
with open(md_path, 'w') as f:
    f.write('# hs2-pilot P2 preview\n\n```lua\nlocal ok = true\n```\n')
with open(html_path, 'w') as f:
    f.write(f'<html><head><meta charset="utf-8"><title>{nonce}-preview</title></head><body><h1>Markdown Preview</h1><pre>{nonce}</pre></body></html>\n')

trace = []
results = {'startedAt': time.time(), 'nonce': nonce}

def run_cli(args, token=LAYOUT_TOKEN, expect=None, timeout=25):
    cmd = [BIN] + args + ['--token-file', token, '--json']
    t0 = time.perf_counter()
    p = subprocess.run(cmd, capture_output=True, text=True, timeout=timeout)
    ms = round((time.perf_counter() - t0) * 1000, 1)
    try:
        data = json.loads(p.stdout)
    except Exception:
        data = {'parseError': p.stdout[:300], 'stderr': p.stderr[:300]}
    trace.append({'cmd': args, 'exit': p.returncode, 'ms': ms, 'code': (data or {}).get('code'), 'ok': (data or {}).get('ok')})
    if expect is not None and p.returncode != expect:
        raise AssertionError(f'CLI {args} exit {p.returncode} expected {expect}: {data}')
    return p.returncode, data

def hs2_eval(expr):
    p = subprocess.run(['hs2', '--no-prompt'], input=expr + '\n', text=True, capture_output=True, timeout=5)
    if p.returncode != 0:
        raise RuntimeError('hs2 eval failed: ' + p.stdout[:200])
    return json.loads(p.stdout.strip())

def ax_windows(pids):
    p = subprocess.run([AXPROBE] + [str(x) for x in pids], capture_output=True, text=True, timeout=5)
    return json.loads(p.stdout)

def find_ax_for_id(winfo, ax_list, tol=20):
    # Match standard AX window by nearest frame to current HS window list info when unique, or exact position.
    f = winfo['frame']
    best = None
    bestd = 1e9
    pool = ax_list
    for a in pool:
        if a['pid'] != winfo['pid'] or a.get('subrole') not in ('AXStandardWindow', ''):
            continue
        d = abs(a['x'] - f['x']) + abs(a['y'] - f['y']) + abs(a['w'] - f['w']) + abs(a['h'] - f['h'])
        if d < bestd:
            best, bestd = a, d
    return best if best is not None and bestd < 60 else None

def frame4_match(actual, target, tol=2.0):
    return all(abs(actual[k] - target[k]) <= tol for k in ('x', 'y', 'w', 'h'))

def max_diff(actual, target):
    return {k: round(abs(actual[k] - target[k]), 2) for k in ('x', 'y', 'w', 'h')}

term_pid = None
chrome_pid = None
snap_id = None
left_id = right_id = None

try:
    _, before_all = run_cli(['window', 'list'], token=INSPECT_TOKEN, expect=0)
    # 1. Dedicated Kaku terminal window with nvim --clean (user's terminal app; tracked by exact ID).
    before_kaku = {w['id'] for w in before_all['windows'] if w['bundleId'] == 'fun.tw93.kaku'}
    subprocess.run(['/Applications/Kaku.app/Contents/MacOS/kaku', 'start', '--', '/Users/pittcat/.local/share/bob/nvim-bin/nvim', '--clean', md_path], check=True, capture_output=True, timeout=15)
    term_win = None
    for _ in range(40):
        time.sleep(0.25)
        _, wl = run_cli(['window', 'list'], token=INSPECT_TOKEN)
        cand = [w for w in wl['windows'] if w['bundleId'] == 'fun.tw93.kaku' and w['id'] not in before_kaku]
        if cand:
            term_win = cand[-1]
            break
    assert term_win, 'new Kaku test window did not appear'
    left_id, term_pid = term_win['id'], term_win['pid']

    # 2. Dedicated Chrome instance/window with isolated user-data-dir (never touches daily Chrome).
    subprocess.run(['open', '-na', 'Google Chrome', '--args', '--user-data-dir=' + profile_dir, '--no-first-run', '--no-default-browser-check', '--new-window', 'file://' + html_path], check=True, timeout=15)
    chrome_win = None
    for _ in range(50):
        time.sleep(0.25)
        pg = subprocess.run(['pgrep', '-f', '--', '--user-data-dir=' + profile_dir], capture_output=True, text=True).stdout.split()
        if pg:
            pids = {int(x) for x in pg}
            _, wl = run_cli(['window', 'list'], token=INSPECT_TOKEN)
            cand = [w for w in wl['windows'] if w['pid'] in pids and w.get('title', '') is not None and nonce in str(w.get('title') or '')]
            if not cand:
                # Match any window owned by these pids after 3s
                cand = [w for w in wl['windows'] if w['pid'] in pids and w['frame']['w'] > 200 and w['frame']['h'] > 200]
            if cand:
                chrome_win = cand[0]
                chrome_pid = chrome_win['pid']
                break
    assert chrome_win and chrome_pid, 'isolated Chrome preview window not found'
    right_id = chrome_win['id']
    results['targets'] = {'leftId': left_id, 'leftPid': term_pid, 'rightId': right_id, 'rightPid': chrome_pid}

    # Save one terminal, move browser elsewhere (simulate preview reposition), then append using cached candidate original position.
    _, s1 = run_cli(['layout', 'save', '--window-ids', str(left_id)], expect=0)
    snap_id = s1['snapshotId']
    orig_right_frame = dict(chrome_win['frame'])
    hs2_eval(f'var w=hs.window.forID({right_id}); w.moveAndResize(new HSRect(w.frame.x+90, w.frame.y+60, w.frame.w, w.frame.h),0); JSON.stringify({{ok:1}})')
    time.sleep(0.3)
    _, s2 = run_cli(['layout', 'save', '--window-ids', str(right_id), '--snapshot-id', snap_id], expect=0)
    snap_path = os.path.join(os.path.expanduser('~/Library/Application Support/hs2-pilot'), 'snapshots', 'layout', snap_id + '.json')
    saved = json.load(open(snap_path))
    rec_right = [r for r in saved['windows'] if r['id'] == right_id][0]
    results['candidateCacheOriginalUsed'] = frame4_match(rec_right['original'], orig_right_frame, 2.0)
    results['snapshotFileMode'] = oct(os.stat(snap_path).st_mode & 0o777)
    results['pendingStatusAfterAppend'] = s2['status']

    # Verify AX probe baseline matches HS frames within tolerance for our windows.
    ax0 = ax_windows([term_pid, chrome_pid])
    results['axBaselineCount'] = len(ax0)

    # Baseline third window untouched check: snapshot all other standard windows frames via AX (only current-space pids)
    other_pids = sorted({w['pid'] for w in before_all['windows'] if w['pid'] not in (term_pid, chrome_pid)})
    third_before = ax_windows(other_pids[:12])

    rounds = []
    split_lat = []
    restore_lat = []
    for r in range(20):
        t0 = time.perf_counter()
        rc, sp = run_cli(['layout', 'split', '--left', str(left_id), '--right', str(right_id), '--ratio', '0.55', '--snapshot-id', snap_id])
        split_lat.append(round((time.perf_counter() - t0) * 1000, 1))
        time.sleep(0.25)
        # Independent AX readback
        axl = ax_windows([term_pid, chrome_pid])
        left_ax = min(axl, key=lambda a: abs(a['x'] - sp['left']['target']['x']) + abs(a['y'] - sp['left']['target']['y'])) if len(axl) >= 2 and 'left' in sp else None
        left_target = sp.get('left', {}).get('target')
        right_target = sp.get('right', {}).get('target')
        _, wl_now = run_cli(['window', 'list'], token=INSPECT_TOKEN)
        left_cur = next((w for w in wl_now['windows'] if w['id'] == left_id), None)
        right_cur = next((w for w in wl_now['windows'] if w['id'] == right_id), None)
        # Find AX windows closest to current positions to measure independent geometry
        left_ax = find_ax_for_id(left_cur, axl) if left_cur else None
        right_ax = find_ax_for_id(right_cur, axl) if right_cur else None

        _, dry = run_cli(['layout', 'restore', '--snapshot-id', snap_id, '--dry-run'], expect=0)
        _, after_dry = run_cli(['window', 'list'], token=INSPECT_TOKEN)
        # Dry run must not move windows
        frames_unchanged = all(a['frame'] == b['frame'] for a in (left_cur, right_cur) for b in after_dry['windows'] if b['id'] == a['id'])

        t1 = time.perf_counter()
        rc_r, rp = run_cli(['layout', 'restore', '--snapshot-id', snap_id])
        restore_lat.append(round((time.perf_counter() - t1) * 1000, 1))
        time.sleep(0.15)
        axr = ax_windows([term_pid, chrome_pid])
        lc2 = next((w for w in run_cli(['window', 'list'], token=INSPECT_TOKEN)[1]['windows'] if w['id'] == left_id), None)
        rc2 = next((w for w in run_cli(['window', 'list'], token=INSPECT_TOKEN)[1]['windows'] if w['id'] == right_id), None)
        l_ax_r = find_ax_for_id(lc2, axr) if lc2 else None
        r_ax_r = find_ax_for_id(rc2, axr) if rc2 else None
        _, foc = run_cli(['window', 'focused'], token=INSPECT_TOKEN)
        focus_after = foc.get('window', {}).get('id') if foc.get('window') else None

        item = {
            'round': r + 1, 'splitExit': rc, 'splitCode': sp.get('code'), 'restoreExit': rc_r,
            'dryReady': dry.get('ready'), 'dryNoSideEffect': frames_unchanged,
            'axLeftDiffOnSplit': max_diff({'x': left_ax['x'], 'y': left_ax['y'], 'w': left_ax['w'], 'h': left_ax['h']}, left_target) if (left_ax and left_target) else None,
            'axRightDiffOnSplit': max_diff({'x': right_ax['x'], 'y': right_ax['y'], 'w': right_ax['w'], 'h': right_ax['h']}, right_target) if (right_ax and right_target) else None,
            'axLeftRestoreDiff': max_diff({'x': l_ax_r['x'], 'y': l_ax_r['y'], 'w': l_ax_r['w'], 'h': l_ax_r['h']}, rec_right and [w for w in saved['windows'] if w['id'] == left_id][0]['original']) if l_ax_r else None,
            'axRightRestoreDiff': max_diff({'x': r_ax_r['x'], 'y': r_ax_r['y'], 'w': r_ax_r['w'], 'h': r_ax_r['h']}, orig_right_frame) if r_ax_r else None,
            'focusExpectedOriginal': saved['originalFocusId'], 'focusAfterRestore': focus_after,
        }
        rounds.append(item)

    # T09: restart daemon while split, then restore twice.
    _, _ = run_cli(['layout', 'split', '--left', str(left_id), '--right', str(right_id), '--ratio', '0.55', '--snapshot-id', snap_id], expect=0)
    subprocess.run([BIN, 'service', 'restart', '--json'], check=True, capture_output=True, text=True, timeout=30)
    time.sleep(0.5)
    _, t9_first = run_cli(['layout', 'restore', '--snapshot-id', snap_id], expect=0)
    _, t9_second = run_cli(['layout', 'restore', '--snapshot-id', snap_id], expect=0)
    results['T09_restartThenRestoreTwice'] = {'first': t9_first, 'secondAlready': t9_second.get('alreadyRestored')}

    # T10: manual move after split -> CONFLICT and scene preserved.
    run_cli(['layout', 'split', '--left', str(left_id), '--right', str(right_id), '--ratio', '0.55', '--snapshot-id', snap_id], expect=0)
    hs2_eval(f'var w=hs.window.forID({right_id}); w.moveAndResize(new HSRect(w.frame.x+37, w.frame.y+21, w.frame.w, w.frame.h),0); JSON.stringify({{ok:1}})')
    time.sleep(0.2)
    _, after_manual = run_cli(['window', 'list'], token=INSPECT_TOKEN)
    right_manual_frame = next(w['frame'] for w in after_manual['windows'] if w['id'] == right_id)
    rc_c, c10 = run_cli(['layout', 'restore', '--snapshot-id', snap_id])
    _, after_conflict = run_cli(['window', 'list'], token=INSPECT_TOKEN)
    right_after_conflict = next(w['frame'] for w in after_conflict['windows'] if w['id'] == right_id)
    results['T10_manualMoveConflict'] = {'exitCode': rc_c, 'code': c10.get('code'), 'scenePreserved': right_manual_frame == right_after_conflict}
    # Move back to expected split target so a clean restore completes.
    exp_right = next(w for w in saved['windows'] if w['id'] == right_id)
    # Use dryRun expected from snapshot Expected via layout restore? Restore conflict by design until restored manually.
    # Move manually back via original candidate target position directly to clean up scene, then mark snapshot expected via restore:
    # Expected after split is right half; use Split target formula to reposition:
    area = right_cur['screen']['frame']
    lw = round(area['w'] * 0.55)
    right_target = {'x': area['x'] + lw, 'y': area['y'], 'w': area['w'] - lw, 'h': area['h']}
    hs2_eval(f'var w=hs.window.forID({right_id}); w.moveAndResize(new HSRect({right_target["x"]},{right_target["y"]},{right_target["w"]},{right_target["h"]}),0); JSON.stringify({{ok:1}})')
    time.sleep(0.2)
    run_cli(['layout', 'restore', '--snapshot-id', snap_id], expect=0)

    # T06: two concurrent clients splitting same windows with separate snapshots -> serial success or conflict, no cross-overwrite.
    _, sa = run_cli(['layout', 'save', '--window-ids', str(left_id) + ',' + str(right_id)], expect=0)
    _, sb = run_cli(['layout', 'save', '--window-ids', str(left_id) + ',' + str(right_id)], expect=0)
    pa = subprocess.Popen([BIN, 'layout', 'split', '--left', str(left_id), '--right', str(right_id), '--ratio', '0.5', '--snapshot-id', sa['snapshotId'], '--token-file', LAYOUT_TOKEN, '--json'], stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
    pb = subprocess.Popen([BIN, 'layout', 'split', '--left', str(left_id), '--right', str(right_id), '--ratio', '0.6', '--snapshot-id', sb['snapshotId'], '--token-file', LAYOUT_TOKEN, '--json'], stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
    oa, _ = pa.communicate(timeout=30)
    ob, _ = pb.communicate(timeout=30)
    ja, jb = json.loads(oa), json.loads(ob)
    run_cli(['layout', 'restore', '--snapshot-id', sa['snapshotId']], expect=None)
    # Restore sb snapshot as well so geometry clean
    run_cli(['layout', 'restore', '--snapshot-id', sb['snapshotId']], expect=None)
    results['T06_concurrentSplit'] = {'aCode': ja.get('code') or ('ok' if ja.get('ok') else None), 'bCode': jb.get('code') or ('ok' if jb.get('ok') else None)}

    third_after = ax_windows(other_pids[:12])
    # Compare every third window that still exists at same position/size (user may change focus; frame must not change)
    def keyframes(lst):
        return sorted([(round(a['x'], 1), round(a['y'], 1), round(a['w'], 1), round(a['h'], 1)) for a in lst])
    # Compare subset of third windows matching count by set difference
    bset = set(keyframes(third_before))
    aset = set(keyframes(third_after))
    results['thirdWindowFrameDiffCount'] = {'missingCount': len(bset - aset), 'addedCount': len(aset - bset)}

    # Summarize 20-round pass against <=2pt on independent AX fields.
    def ok_le2(d):
        return d is not None and all(v <= 2.0 for v in d.values())
    split_le2_left = sum(1 for x in rounds if ok_le2(x['axLeftDiffOnSplit']))
    split_le2_right = sum(1 for x in rounds if ok_le2(x['axRightDiffOnSplit']))
    restore_le2_left = sum(1 for x in rounds if ok_le2(x['axLeftRestoreDiff']))
    restore_le2_right = sum(1 for x in rounds if ok_le2(x['axRightRestoreDiff']))
    focus_ok = sum(1 for x in rounds if x['focusAfterRestore'] == x['focusExpectedOriginal'])
    results['summary'] = {
        'rounds': len(rounds), 'splitExitOk': sum(1 for x in rounds if x['splitExit'] == 0), 'restoreExitOk': sum(1 for x in rounds if x['restoreExit'] == 0),
        'dryNoSideEffectCount': sum(1 for x in rounds if x['dryNoSideEffect']),
        'axSplitLe2pt': {'left': split_le2_left, 'right': split_le2_right},
        'axRestoreLe2pt': {'left': restore_le2_left, 'right': restore_le2_right},
        'focusRestoredExact': focus_ok,
        'splitP50ms': sorted(split_lat)[10], 'restoreP50ms': sorted(restore_lat)[10],
    }
    results['rounds'] = rounds
except Exception as e:
    results['fatalError'] = repr(e)
    import traceback
    results['traceback'] = traceback.format_exc()
finally:
    # Restore/cleanup ONLY self-created test windows.
    try:
        if snap_id and left_id and right_id:
            run_cli(['layout', 'restore', '--snapshot-id', snap_id])
    except Exception:
        pass
    # Close ONLY the dedicated Kaku test window by exact tracked window ID (verified in list first).
    try:
        if left_id:
            _, cur = run_cli(['window', 'list'], token=INSPECT_TOKEN)
            target_w = next((w for w in cur.get('windows', []) if w['id'] == left_id and w['bundleId'] == 'fun.tw93.kaku'), None)
            if target_w:
                subprocess.run(['hs2', '--no-prompt'], input=f'var w=hs.window.forID({left_id}); if (w) w.close(); "done"\n', text=True, capture_output=True, timeout=5)
    except Exception:
        pass
    # Terminate isolated Chrome instance processes matching profile path.
    try:
        pids = subprocess.run(['pgrep', '-f', '--', '--user-data-dir=' + profile_dir], capture_output=True, text=True).stdout.split()
        for p in pids:
            try:
                os.kill(int(p), signal.SIGTERM)
            except Exception:
                pass
    except Exception:
        pass
    results['finishedAt'] = time.time()
    json.dump(results, open(os.path.join(OUT_DIR, 'results.json'), 'w'), ensure_ascii=False, indent=2)
    with open(os.path.join(OUT_DIR, 'trace.jsonl'), 'w') as f:
        for t in trace:
            f.write(json.dumps(t, ensure_ascii=False) + '\n')
    print(json.dumps({k: results.get(k) for k in ('targets', 'candidateCacheOriginalUsed', 'T09_restartThenRestoreTwice', 'T10_manualMoveConflict', 'T06_concurrentSplit', 'thirdWindowFrameDiffCount', 'summary', 'fatalError')}, ensure_ascii=False, indent=2))

def _p2_ok():
    s = results.get('summary') or {}
    t9 = results.get('T09_restartThenRestoreTwice') or {}
    t10 = results.get('T10_manualMoveConflict') or {}
    t6 = results.get('T06_concurrentSplit') or {}
    tw = results.get('thirdWindowFrameDiffCount') or {}
    return (not results.get('fatalError')
        and s.get('rounds') == 20 and s.get('splitExitOk') == 20 and s.get('restoreExitOk') == 20
        and s.get('dryNoSideEffectCount') == 20
        and (s.get('axSplitLe2pt') or {}).get('left') == 20 and (s.get('axSplitLe2pt') or {}).get('right') == 20
        and (s.get('axRestoreLe2pt') or {}).get('left') == 20 and (s.get('axRestoreLe2pt') or {}).get('right') == 20
        and s.get('focusRestoredExact') == 20 and results.get('candidateCacheOriginalUsed') is True
        and results.get('snapshotFileMode') == '0o600'
        and t9.get('secondAlready') is True and t10.get('code') == 'CONFLICT' and t10.get('scenePreserved') is True
        and {t6.get('aCode'), t6.get('bCode')} == {'ok', 'CONFLICT'}
        and tw.get('missingCount') == 0 and tw.get('addedCount') == 0)

results['pass'] = _p2_ok()
json.dump(results, open(os.path.join(OUT_DIR, 'results.json'), 'w'), ensure_ascii=False, indent=2)
sys.exit(0 if results['pass'] else 1)
