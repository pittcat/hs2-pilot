#!/usr/bin/env python3
"""Window-level E2E for hs2_layout_preview without Neovim or synthetic key presses.

Exit code is 0 iff autoPass is true, else 1.
"""
import json, os, re, signal, subprocess, sys, time

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
BIN = os.path.join(ROOT, 'hs2-pilot')
CFG = os.path.expanduser('~/Library/Application Support/hs2-pilot')
CRED = os.path.join(CFG, 'credentials')
OUT_DIR = sys.argv[1] if len(sys.argv) > 1 else os.path.join(ROOT, 'artifacts/preview-run')
os.makedirs(OUT_DIR, exist_ok=True)

nonce = 'pve2e' + str(os.getpid())
marker = nonce
html_path = f'/tmp/{nonce}-preview.html'
tty_path = f'/tmp/{nonce}.tty'
uri = 'file://' + html_path
cfg_path = os.path.join(CFG, 'config.json')
cfg_bytes_original = open(cfg_path, 'rb').read()
cfg_original = json.loads(cfg_bytes_original.decode())

results = {'steps': {}, 'negativeChecks': [], 'autoPass': False}
trace = []

def cli(args, token='layout.token', timeout=20):
    cmd = [BIN] + args + ['--json']
    if token:
        cmd += ['--token-file', os.path.join(CRED, token)]
    p = subprocess.run(cmd, capture_output=True, text=True, timeout=timeout)
    try:
        d = json.loads(p.stdout)
    except Exception:
        d = {'raw': p.stdout[:200], 'stderr': p.stderr[:200]}
    trace.append({'cmd': args, 'exit': p.returncode, 'code': d.get('code'), 'ok': d.get('ok')})
    return p.returncode, d

def hs2_eval(expr):
    r = subprocess.run(['hs2', '--no-prompt'], input=expr + '\n', text=True, capture_output=True, timeout=5)
    if r.returncode != 0:
        return None
    try:
        return json.loads(r.stdout.strip())
    except Exception:
        return None

def list_windows():
    rc, d = cli(['window', 'list'], token='inspect.token')
    return d.get('windows') or []

def win_frame(wid):
    for w in list_windows():
        if w['id'] == wid:
            return w['frame']
    return None

def focused_id():
    _, foc = cli(['window', 'focused'], token='inspect.token')
    return (foc.get('window') or {}).get('id')

def preview_status():
    rc, d = cli(['layout', 'preview', '--action', 'status'])
    return rc, d

def max_frame_diff(a, b):
    if not a or not b:
        return None
    return max(abs(a[k] - b[k]) for k in ('x', 'y', 'w', 'h'))

def wait_stable(fn, timeout=20, interval=0.5, extra_cond=None, key_fn=None):
    deadline = time.time() + timeout
    prev_key = None
    stable = 0
    last = None
    while time.time() < deadline:
        last = fn()
        key = key_fn(last) if key_fn else last
        if last is not None and key == prev_key:
            stable += 1
            if stable >= 2 and (extra_cond is None or extra_cond(last)):
                return True, last
        else:
            stable = 0
        prev_key = key
        time.sleep(interval)
    return False, last

t_id = None
baseline_term_ids = set()

try:
    cfg = dict(cfg_original)
    cfg['layoutEnabled'] = True
    cfg['previewEnabled'] = True
    json.dump(cfg, open(cfg_path, 'w'), indent=2)
    os.chmod(cfg_path, 0o600)
    subprocess.run([BIN, 'service', 'restart', '--json'], check=True, capture_output=True, timeout=30)

    bridge_probe = hs2_eval('JSON.stringify({chromePreview: typeof globalThis.__chromePreview})')
    results['bridgeProbe'] = bridge_probe
    if not bridge_probe or bridge_probe.get('chromePreview') != 'function':
        results['fatalError'] = 'PREVIEW_BRIDGE_NOT_LOADED'
        raise RuntimeError('PREVIEW_BRIDGE_NOT_LOADED')

    rc_s0, st0 = preview_status()
    results['initialStatus'] = st0
    if rc_s0 != 0 or st0.get('state') not in (None, 'idle'):
        results['fatalError'] = 'PREVIEW_BRIDGE_NOT_IDLE_AT_START'
        raise RuntimeError('PREVIEW_BRIDGE_NOT_IDLE_AT_START: ' + json.dumps(st0, ensure_ascii=False))

    with open(html_path, 'w') as f:
        f.write(f'<html><head><meta charset="utf-8"><title>{nonce}</title></head><body><h1>Preview E2E {nonce}</h1></body></html>\n')

    baseline_term_ids = {w['id'] for w in list_windows() if w['bundleId'] == 'com.apple.Terminal'}
    subprocess.run(
        ['osascript', '-e', f'tell application "Terminal" to do script "tty > {tty_path}; exec -a {marker} sleep 180"'],
        check=True, capture_output=True, timeout=15,
    )

    t_win = None
    source_tty = None
    for _ in range(60):
        time.sleep(0.25)
        cands = [w for w in list_windows() if w['bundleId'] == 'com.apple.Terminal' and w['id'] not in baseline_term_ids]
        if len(cands) == 1 and os.path.exists(tty_path):
            t_win = cands[0]
            tty_txt = open(tty_path).read().strip()
            if re.match(r'^/dev/ttys[0-9]+$', tty_txt):
                source_tty = tty_txt
                break
    assert t_win is not None and source_tty is not None, 'dedicated Terminal window or tty not resolved uniquely'
    t_id = t_win['id']
    results['targetWindow'] = {'id': t_id, 'pid': t_win['pid'], 'sourceTty': source_tty}

    screens = cli(['screen', 'list'], token='inspect.token')[1].get('screens') or []
    scr = next((s for s in screens if s.get('uuid') == (t_win.get('screen') or {}).get('uuid')), screens[0])
    uf = scr['frame']
    target_w = round(uf['w'] * 0.8)
    target_h = round(uf['h'] * 0.8)
    target_x = round(uf['x'] + (uf['w'] - target_w) / 2)
    target_y = round(uf['y'] + (uf['h'] - target_h) / 2)
    mv_res = hs2_eval(f'var w=hs.window.forID({t_id}); if(!w) throw new Error("window gone"); JSON.stringify({{moved: w.moveAndResize(new HSRect({target_x},{target_y},{target_w},{target_h}), 0)}})')
    results['moveInitialResult'] = mv_res
    time.sleep(0.6)
    hs2_eval(f'if(hs.window.forID({t_id})) hs.window.forID({t_id}).focus(); "ok"')
    time.sleep(0.5)
    focus_before = focused_id()
    frame0 = win_frame(t_id)
    results['frame0'] = frame0
    assert frame0 and focus_before == t_id, f'initial frame/focus not confirmed: {frame0} focus={focus_before}'
    assert abs(frame0['w'] - target_w) <= 5, f'initial width not applied: {frame0} vs {target_w}'

    rc_save, save_d = cli(['layout', 'save', '--window-ids', str(t_id)])
    snap_id = save_d.get('snapshotId')
    results['snapshotId'] = snap_id
    assert rc_save == 0 and snap_id, save_d

    neg_cases = [
        ('openMissingSourceTty', ['layout', 'preview', '--action', 'open', '--uri', uri]),
        ('openBadSourceTty', ['layout', 'preview', '--action', 'open', '--uri', uri, '--source-tty', '/tmp/notty']),
        ('exitWithSourceTty', ['layout', 'preview', '--action', 'exit', '--source-tty', '/dev/ttys001']),
        ('openRemoteUri', ['layout', 'preview', '--action', 'open', '--uri', 'https://example.com/preview.html', '--source-tty', source_tty]),
    ]
    neg_all_ok = True
    for label, args in neg_cases:
        f_before = win_frame(t_id)
        rc_n, d_n = cli(args)
        f_after = win_frame(t_id)
        ok = rc_n != 0 and d_n.get('code') == 'INVALID_ARGUMENT' and f_before == f_after
        neg_all_ok = neg_all_ok and ok
        results['negativeChecks'].append({'name': label, 'exit': rc_n, 'code': d_n.get('code'), 'frameUnchanged': f_before == f_after, 'ok': ok})
    assert neg_all_ok, 'negative preview checks failed'

    hs2_eval(f'if(hs.window.forID({t_id})) hs.window.forID({t_id}).focus(); "ok"')
    time.sleep(0.5)
    focus_pre_open = focused_id()
    results['focusBeforeOpen'] = focus_pre_open
    assert focus_pre_open == t_id, f'target window not focused before open: {focus_pre_open}'

    rc_open, open_d = cli(['layout', 'preview', '--action', 'open', '--uri', uri, '--source-tty', source_tty], timeout=30)
    results['openResult'] = {'exit': rc_open, 'response': open_d}
    assert rc_open == 0 and open_d.get('ok') is not False and open_d.get('accepted') is not False, open_d

    def open_state():
        rc, st = preview_status()
        fr = win_frame(t_id)
        return {'state': st.get('state'), 'status': st, 'frame': fr}

    def open_ready(cur):
        return cur.get('state') in ('split', 'maximized') and cur.get('frame') is not None and max_frame_diff(cur['frame'], frame0) is not None and abs(cur['frame']['w'] - frame0['w']) > 5

    open_ok, open_last = wait_stable(open_state, timeout=30, interval=0.5, extra_cond=open_ready, key_fn=lambda c: (c.get('state'), json.dumps(c.get('frame'), sort_keys=True)))
    frame_after_open = (open_last or {}).get('frame')
    open_state_val = (open_last or {}).get('state')
    results['steps']['open'] = {
        'ok': bool(open_ok), 'state': open_state_val, 'frame': frame_after_open,
        'status': (open_last or {}).get('status'), 'widthChangedFromFrame0': bool(frame_after_open and abs(frame_after_open['w'] - frame0['w']) > 5),
    }

    rc_exit, exit_d = cli(['layout', 'preview', '--action', 'exit'], timeout=30)
    results['exitResult'] = {'exit': rc_exit, 'response': exit_d}

    def exit_state():
        rc, st = preview_status()
        return {'state': st.get('state'), 'status': st, 'frame': win_frame(t_id)}

    exit_ok, exit_last = wait_stable(exit_state, timeout=25, interval=0.5, extra_cond=lambda c: c.get('state') == 'idle' and c.get('frame') is not None, key_fn=lambda c: (c.get('state'), json.dumps(c.get('frame'), sort_keys=True)))
    auto_restore_frame = (exit_last or {}).get('frame')
    results['exitSettled'] = bool(exit_ok)
    results['autoRestoreFrameAfterExit'] = auto_restore_frame
    results['autoRestoreStatus'] = (exit_last or {}).get('status')
    results['autoRestoreDeviationFromFrame0'] = max_frame_diff(auto_restore_frame, frame0)

    rc_res, res_d = cli(['layout', 'restore', '--snapshot-id', snap_id], timeout=30)
    results['restoreResult'] = {'exit': rc_res, 'response': res_d}
    _, frame_after_restore = wait_stable(lambda: win_frame(t_id), timeout=10, interval=0.4)
    restore_diff = max_frame_diff(frame_after_restore, frame0)
    results['frameAfterRestore'] = frame_after_restore
    results['restoreMaxDiffPt'] = restore_diff
    results['restoreWithinTolerance'] = bool(rc_res == 0 and frame_after_restore is not None and restore_diff is not None and restore_diff <= 5)

    results['coreAssertions'] = {
        'negativeAllOk': neg_all_ok,
        'openOk': bool(open_ok and results['steps']['open']['widthChangedFromFrame0']),
        'exitOk': bool(rc_exit == 0 and exit_ok and auto_restore_frame is not None),
        'restoreOk': results['restoreWithinTolerance'],
    }
except Exception as e:
    import traceback
    results['fatalError'] = results.get('fatalError') or repr(e)
    results['traceback'] = traceback.format_exc()
finally:
    cleanup = {}
    try:
        rc_st, st_d = preview_status()
        if rc_st == 0 and st_d.get('state') not in (None, 'idle'):
            cli(['layout', 'preview', '--action', 'exit'], timeout=15)
            time.sleep(2)
        cleanup['previewIdleAtEnd'] = True
    except Exception:
        cleanup['previewIdleAtEnd'] = False
    if t_id is None:
        try:
            cur = [w['id'] for w in list_windows() if w['bundleId'] == 'com.apple.Terminal' and w['id'] not in baseline_term_ids]
            t_id_to_close = cur
        except Exception:
            t_id_to_close = []
    else:
        t_id_to_close = [t_id]
    try:
        out_pids = subprocess.run(['pgrep', '-f', f'^{marker}'], capture_output=True, text=True).stdout.split()
        for sp in out_pids:
            args = subprocess.run(['ps', '-p', sp, '-o', 'args='], capture_output=True, text=True).stdout.strip()
            if args.startswith(marker):
                os.kill(int(sp), signal.SIGKILL)
        deadline_busy = time.time() + 5
        while time.time() < deadline_busy:
            probe = subprocess.run(['osascript', '-e', 'tell application "Terminal" to get busy of every window'], capture_output=True, text=True, timeout=5)
            if probe.returncode != 0 or 'true' not in probe.stdout.lower():
                break
            time.sleep(0.2)
        if t_id_to_close:
            conds = ' or '.join(f'id is {wid}' for wid in t_id_to_close)
            subprocess.run(['osascript', '-e', f'tell application "Terminal" to close (every window whose {conds}) saving no'], capture_output=True, timeout=10)
        closed_ok = False
        for _ in range(20):
            time.sleep(0.25)
            cur_ids = {w['id'] for w in list_windows()}
            if not any(wid in cur_ids for wid in t_id_to_close):
                closed_ok = True
                break
        cleanup['testWindowClosed'] = closed_ok
    except Exception:
        cleanup['testWindowClosed'] = False
    for p in (html_path, tty_path):
        try:
            if os.path.exists(p):
                os.remove(p)
        except Exception:
            pass
    try:
        open(cfg_path, 'wb').write(cfg_bytes_original)
        os.chmod(cfg_path, 0o600)
        subprocess.run([BIN, 'service', 'restart', '--json'], check=True, capture_output=True, timeout=30)
        time.sleep(0.5)
        rc_h, health = cli(['health'], token='inspect.token')
        cleanup['configRestored'] = open(cfg_path, 'rb').read() == cfg_bytes_original
        cleanup['serviceHealthyAfterRestore'] = rc_h == 0 and health.get('ok') is not False
    except Exception as e:
        cleanup['configRestored'] = False
        cleanup['serviceHealthyAfterRestore'] = False
        cleanup['restoreError'] = repr(e)
    results['cleanup'] = cleanup
    ca = results.get('coreAssertions') or {}
    results['autoPass'] = bool(
        not results.get('fatalError')
        and ca.get('negativeAllOk') is True
        and ca.get('openOk') is True
        and ca.get('exitOk') is True
        and ca.get('restoreOk') is True
        and cleanup.get('testWindowClosed') is True
        and cleanup.get('configRestored') is True
        and cleanup.get('serviceHealthyAfterRestore') is True
    )
    json.dump(results, open(os.path.join(OUT_DIR, 'results.json'), 'w'), ensure_ascii=False, indent=2)
    with open(os.path.join(OUT_DIR, 'trace.jsonl'), 'w') as f:
        for t in trace:
            f.write(json.dumps(t, ensure_ascii=False) + '\n')
    print(json.dumps({'autoPass': results['autoPass'], 'fatalError': results.get('fatalError'), 'outDir': OUT_DIR}, ensure_ascii=False))
    sys.exit(0 if results['autoPass'] else 1)
