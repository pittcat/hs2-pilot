#!/usr/bin/env python3
import http.client, json, os, pty, signal, subprocess, sys, tempfile, time

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
BIN = os.path.join(ROOT, 'hs2-pilot')
CFG = os.path.expanduser('~/Library/Application Support/hs2-pilot')
CRED = os.path.join(CFG, 'credentials')
OUT_DIR = sys.argv[1] if len(sys.argv) > 1 else os.path.join(ROOT, 'artifacts/p5-run')
os.makedirs(OUT_DIR, exist_ok=True)

sock = 'hs2pe2e' + str(os.getpid())[-5:]
socket_key = sock
tmux_bin = '/opt/homebrew/bin/tmux'
results = {'notificationPermissionAtStart': None, 'note': 'Physical human tap gate is separate from callback-endpoint tests.'}
EP = 'ev' + str(os.getpid()) + '-'
win_marker_global = 'hs2p5m' + str(os.getpid())
base_sleeps = set(subprocess.run(['pgrep', '-f', '^sleep 120$'], capture_output=True, text=True).stdout.split())
trace = []
module_path = None
kaku_ids = []
pty_procs = []
pty_pids = []
cfg_original = json.load(open(os.path.join(CFG, 'config.json')))

def cli(args, token='notify.token', timeout=20):
    cmd = [BIN] + args + ['--json']
    if token:
        cmd += ['--token-file', os.path.join(CRED, token)]
    p = subprocess.run(cmd, capture_output=True, text=True, timeout=timeout)
    try:
        d = json.loads(p.stdout)
    except Exception:
        d = {'raw': p.stdout[:200]}
    trace.append({'cmd': args, 'exit': p.returncode, 'code': d.get('code'), 'ok': d.get('ok')})
    return p.returncode, d

def http_call(path, payload, token=None, origin=None):
    body = json.dumps(payload).encode()
    c = http.client.HTTPConnection('127.0.0.1', 17321, timeout=15)
    headers = {'Content-Type': 'application/json'}
    if token is not None:
        headers['Authorization'] = 'Bearer ' + token
    if origin:
        headers['Origin'] = origin
    c.request('POST', path, body=body, headers=headers)
    r = c.getresponse()
    raw = r.read()
    c.close()
    try:
        return r.status, json.loads(raw)
    except Exception:
        return r.status, {'raw': raw[:200].decode(errors='replace')}

def run_tmux(*args):
    p = subprocess.run([tmux_bin, '-L', sock] + list(args), capture_output=True, text=True, timeout=5)
    return p.returncode, p.stdout.strip()

def hs2_eval(expr):
    r = subprocess.run(['hs2', '--no-prompt'], input=expr + '\n', text=True, capture_output=True, timeout=5)
    if r.returncode != 0:
        return None
    try:
        return json.loads(r.stdout.strip())
    except Exception:
        return None

try:
    perm_probe = hs2_eval('JSON.stringify({perm:hs.permissions.checkNotifications()})')
    perm = bool(perm_probe and perm_probe.get('perm'))
    results['notificationPermissionAtStart'] = perm

    cli(['token', 'create', '--name', 'notify', '--scopes', 'inspect,notify', '--force'], token=None)
    cfg = dict(cfg_original)
    cfg['notifyEnabled'] = True
    cfg['allowedTmuxServers'] = sorted(set(list(cfg.get('allowedTmuxServers', ['default'])) + [sock]))
    json.dump(cfg, open(os.path.join(CFG, 'config.json'), 'w'), indent=2)
    os.chmod(os.path.join(CFG, 'config.json'), 0o600)
    subprocess.run([BIN, 'service', 'restart', '--json'], check=True, capture_output=True, text=True, timeout=30)

    # Export and load resident callback module in current HS2 runtime.
    nmod_dir = tempfile.mkdtemp(prefix='hs2p-nmod-')
    _, exp = cli(['notify', 'module', 'export', '--dir', nmod_dir], token=None)
    module_path = exp['path']
    rc, ld = cli(['notify', 'module', 'load', '--path', module_path], token=None)
    assert rc == 0 and ld.get('ok') is True, ld

    # Create tmux test server with two sessions, same window name, multiple panes.
    rc, outA = run_tmux('new-session', '-d', '-s', 'sessA', '-n', 'sameWin', '-x', '120', '-y', '40', '-P', '-F', '#{session_id} #{window_id} #{pane_id}')
    partsA = outA.split()
    sessA, winA_id, paneA = partsA[0], partsA[1], partsA[2]
    rc, outA2 = run_tmux('split-window', '-t', sessA, '-P', '-F', '#{pane_id}')
    paneA2 = outA2.split()[0]
    rc, outB = run_tmux('new-session', '-d', '-s', 'sessB', '-n', 'sameWin', '-x', '120', '-y', '40', '-P', '-F', '#{session_id} #{window_id} #{pane_id}')
    partsB = outB.split()
    sessB, winB_id, paneB = partsB[0], partsB[1], partsB[2]

    # Open two dedicated Terminal windows with a unique per-run shell argv[0] marker (clean close + exact cleanup).
    win_marker = 'hs2p5m' + str(os.getpid())
    baseline_term_ids = {w['id'] for w in cli(['window', 'list'], token='layout.token')[1]['windows'] if w['bundleId'] == 'com.apple.Terminal'}
    subprocess.run(['osascript', '-e', f'tell application "Terminal" to do script "exec -a {win_marker}_0 sleep 180"'], check=True, capture_output=True, timeout=15)
    subprocess.run(['osascript', '-e', f'tell application "Terminal" to do script "exec -a {win_marker}_1 sleep 180"'], check=True, capture_output=True, timeout=15)
    for _ in range(40):
        time.sleep(0.25)
        wl = cli(['window', 'list'], token='layout.token')[1]['windows']
        cand = [w['id'] for w in wl if w['bundleId'] == 'com.apple.Terminal' and w['frame']['h'] > 200]
        # Pick two newest terminal windows not in pre-existing baseline ID 1261 when possible
        ids = sorted(set(cand) - baseline_term_ids, reverse=True)
        if len(ids) >= 2:
            kaku_ids = ids[:2]
            break
    assert len(kaku_ids) == 2, kaku_ids
    kaku_ids = kaku_ids[:2]

    # Security on /v1/events and /v1/notify/clicked.
    click_secret = open(os.path.join(CFG, 'notify-click-secret')).read().strip()
    inspect_tok = open(os.path.join(CRED, 'inspect.token')).read().strip()
    notify_tok = open(os.path.join(CRED, 'notify.token')).read().strip()
    st_noauth, _ = http_call('/v1/events', {'eventId': 'sec1'}, token=None)
    st_wrongscope, _ = http_call('/v1/events', {'eventId': 'sec2'}, token=inspect_tok)
    st_badorigin, _ = http_call('/v1/events', {'eventId': 'sec3'}, token=notify_tok, origin='https://evil.example')
    st_badclick, _ = http_call('/v1/notify/clicked', {'eventId': EP + 'sec'}, token='bad-secret')
    results['security'] = {'noAuth': st_noauth, 'inspectScopeOnEvents': st_wrongscope, 'badOrigin': st_badorigin, 'badClickSecret': st_badclick}

    # Invalid server whitelist & extra field & shell injection strings rejected.
    rc_b1, b1 = http_call('/v1/events', {'eventId': 'bad-srv', 'projectAlias': 'p', 'windowId': kaku_ids[0], 'tmux': {'server': 'default; touch /tmp/pwned', 'session': sessA, 'window': winA_id, 'pane': paneA}}, token=notify_tok)
    rc_b2, b2 = http_call('/v1/events', {'eventId': 'bad-extra', 'projectAlias': 'p', 'windowId': kaku_ids[0], 'cmd': 'touch /tmp/pwned'}, token=notify_tok)
    results['inputHardening'] = {'nonWhitelistServerCode': b1.get('code'), 'extraFieldStatus': rc_b2, 'noCommandFileCreated': not os.path.exists('/tmp/pwned')}

    # Two events for two targets; system notification permission false -> history-only status, no failure to store history.
    ev1 = {'eventId': EP + 'target-A', 'projectAlias': 'projA', 'windowId': kaku_ids[0], 'tmux': {'server': sock, 'session': sessA, 'window': winA_id, 'pane': paneA}}
    ev2 = {'eventId': EP + 'target-B', 'projectAlias': 'projB', 'windowId': kaku_ids[1], 'tmux': {'server': sock, 'session': sessB, 'window': winB_id, 'pane': paneB}}
    st_e1, r_e1 = http_call('/v1/events', ev1, token=notify_tok)
    st_e2, r_e2 = http_call('/v1/events', ev2, token=notify_tok)
    results['eventDelivery'] = {'e1': r_e1, 'e2': r_e2}

    # Deduplicate repeated notifications.
    dup_results = [http_call('/v1/events', ev1, token=notify_tok)[1] for _ in range(5)]
    rc_h, hist = cli(['notify', 'history', '--limit', '100'])
    itemsA = [x for x in hist.get('items', []) if x['eventId'] == ev1['eventId']]
    results['dedup'] = {'allMarkedDuplicate': all(d.get('duplicate') is True for d in dup_results), 'historyEntriesForEventA': len(itemsA)}

    # Local history via MCP tool works without notification permission.
    p = subprocess.run([os.path.join(ROOT, 'build/e2ehelper'), '-mode', 'call', '-tool', 'hs2_notify_history', '-token-file', os.path.join(CRED, 'notify.token'), '-args', '{"limit":10}'], capture_output=True, text=True)
    mcp_hist = json.loads(p.stdout)
    results['mcpHistoryTool'] = {'isError': mcp_hist.get('isError'), 'hasItems': bool((mcp_hist.get('structured') or {}).get('items') is not None)}

    # Resident callback survives client exit and reload of module start() disposes cleanly.
    chk1 = hs2_eval("JSON.stringify({alive:typeof globalThis.__hs2PilotNotify==='object'})")
    # Run an MCP client call in a separate process that exits, then check module still alive in HS2.
    subprocess.run([os.path.join(ROOT, 'build/e2ehelper'), '-mode', 'call', '-tool', 'hs2_health', '-token-file', os.path.join(CFG, 'credentials', 'inspect.token')], capture_output=True, text=True)
    chk2 = hs2_eval("JSON.stringify({alive:typeof globalThis.__hs2PilotNotify==='object'})")
    results['callbackSurvivesClientExit'] = bool(chk1 and chk2 and chk1.get('alive') and chk2.get('alive'))

    # Callback HTTP endpoint jump verification (explicitly NOT counted as physical human tap): alternating 4 simulated taps between A and B.
    cb_jumps = []
    for i in range(4):
        target_ev, target_win = (ev1['eventId'], kaku_ids[0]) if i % 2 == 0 else (ev2['eventId'], kaku_ids[1])
        st_cb, r_cb = http_call('/v1/notify/clicked', {'eventId': target_ev}, token=click_secret)
        time.sleep(0.2)
        _, foc = cli(['window', 'focused'], token='inspect.token')
        fid = (foc.get('window') or {}).get('id')
        cb_jumps.append({'i': i, 'http': st_cb, 'jumpedFlag': r_cb.get('jumped'), 'focusedId': fid, 'targetWin': target_win, 'match': fid == target_win})
    results['callbackEndpointAlternatingJumps'] = cb_jumps

    # Two real tmux clients attached via pty to session A -> ambiguity must fail without jumping.
    master_fds = []
    for _ in range(2):
        cpid, mfd = pty.fork()
        if cpid == 0:
            os.environ['TERM'] = 'xterm-256color'
            os.execv(tmux_bin, [tmux_bin, '-L', sock, 'attach-session', '-t', sessA])
        pty_pids.append(cpid)
        master_fds.append(mfd)
    for _ in range(40):
        _, clout = run_tmux('list-clients', '-t', sessA, '-F', '#{client_name}')
        clients = [l for l in clout.splitlines() if l.strip()]
        if len(clients) >= 2:
            break
        time.sleep(0.2)
    # Focus window A first as scene, then click old A notification -> must not jump/switch client.
    hs2_eval(f'hs.window.forID({kaku_ids[0]}).focus(); "ok"')
    time.sleep(0.6)
    _, foc_before = cli(['window', 'focused'], token='inspect.token')
    fb_id = (foc_before.get('window') or {}).get('id')
    st_amb, r_amb = http_call('/v1/notify/clicked', {'eventId': ev1['eventId']}, token=click_secret)
    time.sleep(0.3)
    _, foc_after = cli(['window', 'focused'], token='inspect.token')
    fa_id = (foc_after.get('window') or {}).get('id')
    results['T15_multipleClientsAmbiguous'] = {'attachedClients': len(clients), 'httpStatus': st_amb, 'code': r_amb.get('code'), 'focusUnchanged': fa_id == fb_id}
    for cp in list(pty_pids):
        try:
            os.kill(cp, signal.SIGKILL)
            os.waitpid(cp, 0)
        except Exception:
            pass
    pty_pids.clear()
    for fd in master_fds:
        try:
            os.close(fd)
        except Exception:
            pass
    pty_procs.clear()

    # T15 closed pane: create a sacrificial pane in sessB, record event for it, kill pane, click -> must fail before jumping.
    _, sacPaneOut = run_tmux('split-window', '-t', sessB, '-P', '-F', '#{pane_id}')
    sacPane = sacPaneOut.strip()
    evSac = {'eventId': EP + 'sac-pane', 'projectAlias': 'sac', 'windowId': kaku_ids[0], 'tmux': {'server': sock, 'session': sessB, 'window': winB_id, 'pane': sacPane}}
    # ev1 was already clicked_jumped but event allowed regardless status; create event with fresh windowId
    http_call('/v1/events', evSac, token=notify_tok)
    run_tmux('kill-pane', '-t', sacPane)
    st_dead, r_dead = http_call('/v1/notify/clicked', {'eventId': EP + 'sac-pane'}, token=click_secret)
    results['T15_closedPaneRejected'] = {'httpStatus': st_dead, 'code': r_dead.get('code')}

    # T15 closed target window: terminate a dedicated helper process so its window is provably gone.
    tw_closed = subprocess.Popen([os.path.join(ROOT, 'build/testwindows')], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    third_kaku = None
    try:
        for _ in range(40):
            time.sleep(0.2)
            wl = cli(['window', 'list'], token='layout.token')[1]['windows']
            cand = [w['id'] for w in wl if w['pid'] == tw_closed.pid]
            if cand:
                third_kaku = cand[0]
                break
        assert third_kaku is not None, 'helper window for close test did not appear'
        evClosedWin = {'eventId': EP + 'closed-win', 'projectAlias': 'closedw', 'windowId': third_kaku, 'tmux': {'server': sock, 'session': sessA, 'window': winA_id, 'pane': paneA}}
        st_ev, r_ev = http_call('/v1/events', evClosedWin, token=notify_tok)
        tw_closed.terminate()
        tw_closed.wait(timeout=5)
        time.sleep(0.4)
        hs2_eval(f'hs.window.forID({kaku_ids[1]}).focus(); "ok"')
        time.sleep(0.6)
        st_cw, r_cw = http_call('/v1/notify/clicked', {'eventId': EP + 'closed-win'}, token=click_secret)
        _, foc_cw = cli(['window', 'focused'], token='inspect.token')
        results['T15_closedWindowNoWrongJump'] = {'eventAccepted': st_ev == 200, 'httpStatus': st_cw, 'code': r_cw.get('code'), 'message': r_cw.get('message'), 'focusedAfter': (foc_cw.get('window') or {}).get('id'), 'otherWindowId': kaku_ids[1]}
    finally:
        if tw_closed.poll() is None:
            tw_closed.kill()
            tw_closed.wait(timeout=5)

    # Unbind resident callbacks: stop() withdraws notifications and removes global binding.
    cli(['notify', 'module', 'unload', '--path', module_path], token=None)
    unbound = hs2_eval('JSON.stringify({t:typeof globalThis.__hs2PilotNotify})')
    results['moduleUnbind'] = unbound
    module_path = None  # already unloaded

    results['physicalHumanTapGate'] = {
        'status': 'BLOCKED',
        'reason': f'System notification permission measured as {perm} (refreshed from UNUserNotificationCenter during test), but acceptance criterion requires manual human click on real macOS notifications in 10 alternations, which an automated agent must not fake.',
        'unblockSteps': [
            'In HS2 console run hs.permissions.requestNotifications() and click Allow in macOS dialog (or System Settings > Notifications > Hammerspoon 2).',
            'Run: hs2-pilot notify module load --path <exported notify-module.js>',
            'Load a real local Agent completion hook (e.g. Codex/Kimi hook calling POST /v1/events with notify Bearer token and tmux coordinates).',
            'Execute 10 alternating human taps across 2 terminal windows / 2 sessions / same window name and independently verify tmux pane via tmux display-message.',
        ],
    }
except Exception as e:
    import traceback
    results['fatalError'] = repr(e)
    results['traceback'] = traceback.format_exc()
finally:
    # Unload module if still loaded.
    if module_path:
        try:
            cli(['notify', 'module', 'unload', '--path', module_path], token=None)
        except Exception:
            pass
    # Kill pty tmux clients and server.
    for cp in pty_pids:
        try:
            os.kill(cp, signal.SIGKILL)
            os.waitpid(cp, 0)
        except Exception:
            pass
    try:
        run_tmux('kill-server')
    except Exception:
        pass
    # Close ONLY this test's Terminal windows by exact run marker, then ensure child sleep processes exit.
    try:
        subprocess.run(['osascript', '-e', f'tell application "Terminal" to close (every window whose name contains "{win_marker_global}") saving no'], capture_output=True, timeout=10)
    except Exception:
        pass
    try:
        out_pids = subprocess.run(['pgrep', '-f', win_marker_global], capture_output=True, text=True).stdout.split()
        for sp in out_pids:
            cmdline = subprocess.run(['ps', '-p', sp, '-o', 'command='], capture_output=True, text=True).stdout
            if win_marker_global in cmdline and 'tests/p5_e2e.py' not in cmdline:
                os.kill(int(sp), signal.SIGKILL)
    except Exception:
        pass
    try:
        cur = cli(['window', 'list'], token='layout.token')[1].get('windows', [])
        base_set = locals().get('baseline_term_ids', {1261})
        for w in cur:
            if w['bundleId'] == 'com.apple.Terminal' and w['id'] in kaku_ids and w['id'] not in base_set:
                hs2_eval(f'var w=hs.window.forID({w["id"]}); if(w) w.close(); "ok"')
    except Exception:
        pass
    # Remove this test's own entries from persisted history/dedup (keep other history).
    try:
        hp = os.path.join(CFG, 'notify-history.json')
        if os.path.exists(hp):
            h = [x for x in json.load(open(hp)) if not str(x.get('eventId', '')).startswith(EP)]
            json.dump(h, open(hp, 'w'))
            os.chmod(hp, 0o600)
        dp = os.path.join(CFG, 'notify-dedup.json')
        if os.path.exists(dp):
            d = {k: v for k, v in json.load(open(dp)).items() if not k.startswith(EP)}
            json.dump(d, open(dp, 'w'))
            os.chmod(dp, 0o600)
        now_sleeps = subprocess.run(['pgrep', '-f', '^sleep 120$'], capture_output=True, text=True).stdout.split()
        for sp in now_sleeps:
            if sp not in base_sleeps:
                os.kill(int(sp), signal.SIGKILL)
    except Exception:
        pass
    # Restore config and restart service.
    try:
        json.dump(cfg_original, open(os.path.join(CFG, 'config.json'), 'w'), indent=2)
        os.chmod(os.path.join(CFG, 'config.json'), 0o600)
        subprocess.run([BIN, 'service', 'restart', '--json'], capture_output=True, timeout=30)
    except Exception:
        pass
    json.dump(results, open(os.path.join(OUT_DIR, 'results.json'), 'w'), ensure_ascii=False, indent=2)
    with open(os.path.join(OUT_DIR, 'trace.jsonl'), 'w') as f:
        for t in trace:
            f.write(json.dumps(t, ensure_ascii=False) + '\n')
    auto_ok = (not results.get('fatalError')
        and results.get('security') == {'noAuth': 401, 'inspectScopeOnEvents': 403, 'badOrigin': 403, 'badClickSecret': 401}
        and (results.get('dedup') or {}).get('historyEntriesForEventA') == 1
        and results.get('callbackSurvivesClientExit') is True
        and all(j.get('match') for j in results.get('callbackEndpointAlternatingJumps', [])) and len(results.get('callbackEndpointAlternatingJumps', [])) == 4
        and (results.get('T15_multipleClientsAmbiguous') or {}).get('code') == 'AMBIGUOUS_TMUX_CLIENT'
        and (results.get('moduleUnbind') or {}).get('t') == 'undefined'
        and (results.get('T15_closedWindowNoWrongJump') or {}).get('code') == 'TERMINAL_WINDOW_GONE'
        and (results.get('T15_closedWindowNoWrongJump') or {}).get('focusedAfter') == (results.get('T15_closedWindowNoWrongJump') or {}).get('otherWindowId')
        and (results.get('T15_closedPaneRejected') or {}).get('code') in ('TMUX_PANE_GONE', 'TMUX_MAPPING_CHANGED'))
    results['automatedPass'] = auto_ok
    json.dump(results, open(os.path.join(OUT_DIR, 'results.json'), 'w'), ensure_ascii=False, indent=2)
    print(json.dumps(results, ensure_ascii=False, indent=2))
    sys.exit(0 if (auto_ok and (results.get('physicalHumanTapGate') or {}).get('status') != 'BLOCKED') else (20 if auto_ok else 1))
