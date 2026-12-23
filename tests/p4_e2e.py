#!/usr/bin/env python3
import hashlib, json, os, shutil, subprocess, sys, tempfile, time

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
BIN = os.path.join(ROOT, 'hs2-pilot')
CRED = os.path.expanduser('~/Library/Application Support/hs2-pilot/credentials')
OUT_DIR = sys.argv[1] if len(sys.argv) > 1 else os.path.join(ROOT, 'artifacts/p4-run')
os.makedirs(OUT_DIR, exist_ok=True)

orig_cfg_loc = subprocess.check_output(['defaults', 'read', 'net.tenshu.Hammerspoon-2', 'configLocation'], text=True).strip()
daily_init = os.path.expanduser('~/.config/Hammerspoon2/init.js')
daily_init_sha = hashlib.sha256(open(daily_init, 'rb').read()).hexdigest()
test_dir = tempfile.mkdtemp(prefix='hs2p-devtest-')
os.chmod(test_dir, 0o700)

results = {'originalConfigLocation': orig_cfg_loc, 'dailyInitShaBefore': daily_init_sha, 'reloads': []}
trace = []
cfg_loc_switched = False

def restart_hs2():
    subprocess.run(['osascript', '-e', 'tell application "Hammerspoon 2" to quit'], capture_output=True, timeout=10)
    for _ in range(50):
        if subprocess.run(['pgrep', '-x', 'Hammerspoon 2'], capture_output=True).returncode != 0:
            break
        time.sleep(0.2)
    if subprocess.run(['pgrep', '-x', 'Hammerspoon 2'], capture_output=True).returncode == 0:
        subprocess.run(['pkill', '-x', 'Hammerspoon 2'], capture_output=True)
        time.sleep(1)
    subprocess.run(['open', '-a', 'Hammerspoon 2'], check=True, timeout=15)
    for _ in range(80):
        time.sleep(0.25)
        r = subprocess.run(['hs2', '--no-prompt'], input='JSON.stringify({ok:true,ipc:hs.ipc.isListening})\n', text=True, capture_output=True, timeout=3)
        if r.returncode == 0 and '"ipc":true' in r.stdout:
            return True
    return False

def cli(args, token=None, timeout=40):
    cmd = [BIN] + args + ['--json']
    if token:
        cmd += ['--token-file', token]
    p = subprocess.run(cmd, capture_output=True, text=True, timeout=timeout)
    try:
        d = json.loads(p.stdout)
    except Exception:
        d = {'raw': p.stdout[:300], 'stderr': p.stderr[:300]}
    trace.append({'cmd': args, 'exit': p.returncode, 'code': d.get('code'), 'ok': d.get('ok')})
    return p.returncode, d

def dev_status():
    _, d = cli(['dev', 'status'], token=os.path.join(CRED, 'dev.token'))
    return d

def write_entry(name, mode):
    path = os.path.join(test_dir, 'project', 'src', name)
    with open(path, 'w') as f:
        f.write("export { BUILD_ID } from './bundle';\nimport { startWith } from './bundle';\nexport function start(opts: { buildId?: string } = {}) { return startWith('" + mode + "', opts); }\n")

try:
    rc, setup = cli(['dev', 'setup', '--test-dir', test_dir])
    assert rc == 0, setup
    results['setupBuildId'] = setup['buildId']
    cli(['config', 'set', '--dev-enabled=true'])
    subprocess.run([BIN, 'service', 'restart', '--json'], check=True, capture_output=True, text=True)

    subprocess.run(['defaults', 'write', 'net.tenshu.Hammerspoon-2', 'configLocation', '-string', setup['initPath']], check=True)
    cfg_loc_switched = True
    assert restart_hs2(), 'HS2 failed to come up on test config'
    init_build = setup['buildId']
    for _ in range(20):
        st = dev_status()
        if (st.get('runtime') or {}).get('ready'):
            break
        time.sleep(0.3)
    assert (st.get('runtime') or {}).get('buildId') == init_build, st

    # 10 consecutive reloads with server-generated buildIds.
    seen_runtimes = set()
    last_good_build_id = None
    for i in range(1, 11):
        rc, b = cli(['dev', 'build'])
        assert rc == 0 and b.get('deployed') is False and b.get('built') is True, b
        bid = b['buildId']
        if i == 10:
            last_good_build_id = bid
        rc, r = cli(['dev', 'reload', '--expected-build-id', bid], token=os.path.join(CRED, 'dev.token'))
        results['reloads'].append({'i': i, 'exit': rc, 'buildId': r.get('buildId'), 'runtimeId': r.get('runtimeId'), 'listeners': r.get('listeners'), 'verifiedWindowQuery': r.get('verifiedWindowQuery'), 'code': r.get('code'), 'data': r.get('details')})
        assert rc == 0 and r.get('reloaded') is True and r.get('verifiedWindowQuery') is True, r
        seen_runtimes.add(r['runtimeId'])
    results['lastGoodBuildId'] = last_good_build_id
    results['uniqueRuntimeIdsOver10Reloads'] = len(seen_runtimes)

    # Physical hotkey once after 10 reloads -> exactly one event read via incremental cursor, no duplicate on re-poll.
    _, d0 = cli(['dev', 'diagnostics', '--limit', '50'], token=os.path.join(CRED, 'dev.token'))
    cursor0 = d0.get('nextCursor')
    subprocess.run(['hs2', '--no-prompt'], input="hs.eventtap.keyStroke(['ctrl','alt','shift'], 'p'); JSON.stringify({sent:true})\n", text=True, capture_output=True, timeout=5)
    evs = []
    cur = cursor0
    for i in range(12):
        time.sleep(0.3)
        args = ['dev', 'diagnostics', '--limit', '50', '--stage', 'event'] + (['--after', cur] if cur else [])
        _, diag = cli(args, token=os.path.join(CRED, 'dev.token'))
        evs.extend([e for e in diag.get('items', []) if e.get('stage') == 'event'])
        if diag.get('nextCursor'):
            cur = diag['nextCursor']
        if len(evs) >= 1 and i >= 3:
            break
    _, diag_again = cli(['dev', 'diagnostics', '--after', cursor0, '--limit', '50', '--stage', 'event'], token=os.path.join(CRED, 'dev.token'))
    results['T14_hotkeyAfter10Reloads'] = {
        'eventCount': len(evs), 'events': evs, 'repeatQueryCount': len(diag_again.get('items', [])),
        'homePathLeakedInDiag': '/Users/pittcat' in json.dumps(diag.get('items', [])),
    }

    # U3: semantic business events distinguish physical vs direct trigger with one event per action; inventory counts active hotkeys.
    _, inv1 = cli(['dev', 'inventory'], token=os.path.join(CRED, 'dev.token'))
    _, ev0 = cli(['dev', 'events', '--type', 'hotkey', '--limit', '100'], token=os.path.join(CRED, 'dev.token'))
    c_phys = ev0.get('nextCursor')
    subprocess.run(['hs2', '--no-prompt'], input="hs.eventtap.keyStroke(['ctrl','alt','shift'], 'p'); JSON.stringify({sent:true})\n", text=True, capture_output=True, timeout=5)
    phys_items = []
    phys_next = c_phys
    for _ in range(10):
        time.sleep(0.3)
        _, ep = cli(['dev', 'events', '--after', phys_next, '--type', 'hotkey'], token=os.path.join(CRED, 'dev.token'))
        phys_items.extend(ep.get('items', []))
        phys_next = ep.get('nextCursor') or phys_next
        if phys_items:
            break
    time.sleep(0.5)
    _, ep_late = cli(['dev', 'events', '--after', phys_next, '--type', 'hotkey'], token=os.path.join(CRED, 'dev.token'))
    phys_late = ep_late.get('items', [])
    _, ev1 = cli(['dev', 'events', '--after', phys_next, '--type', 'hotkey'], token=os.path.join(CRED, 'dev.token'))
    dir_cur = ev1.get('nextCursor') or phys_next
    # Also advance past phys_late if any
    if phys_late and ev1.get('nextCursor'):
        dir_cur = ev1['nextCursor']
    subprocess.run(['hs2', '--no-prompt'], input='(globalThis.__hs2PilotTestTrigger ? globalThis.__hs2PilotTestTrigger() : 0); JSON.stringify({ok:true})\n', text=True, capture_output=True, timeout=5)
    dir_items = []
    dir_next = dir_cur
    for _ in range(10):
        time.sleep(0.3)
        _, ed = cli(['dev', 'events', '--after', dir_next, '--type', 'hotkey'], token=os.path.join(CRED, 'dev.token'))
        dir_items.extend(ed.get('items', []))
        dir_next = ed.get('nextCursor') or dir_next
        if dir_items:
            break
    _, inv2 = cli(['dev', 'inventory'], token=os.path.join(CRED, 'dev.token'))
    tc1 = (inv1.get('resources') or [{}])[0].get('triggerCount', 0)
    tc2 = (inv2.get('resources') or [{}])[0].get('triggerCount', 0)
    results['U3InventoryAndEvents'] = {
        'hotkeyCountAfter10Reloads': (inv1.get('counts') or {}).get('hotkey'),
        'coverage': inv1.get('coverage'),
        'physicalCount': len(phys_items) + len(phys_late), 'physicalSources': [e.get('source') for e in phys_items],
        'directCount': len(dir_items), 'directSources': [e.get('source') for e in dir_items],
        'triggerDelta': tc2 - tc1,
    }

    # TS compile error via relative entry + path traversal rejection.
    bad_ts = os.path.join(test_dir, 'project', 'src', 'broken.ts')
    with open(bad_ts, 'w') as f:
        f.write('const wrongType: number = "pure-type-error-not-syntax"; export const broken = wrongType;\n')
    rc_build, bfail = cli(['dev', 'build', '--entry', 'src/broken.ts'])
    st_after_build_fail = dev_status()
    rc_trav, btrav = cli(['dev', 'build', '--entry', '../outside.ts'])
    results['TSCompileFailure'] = {
        'exit': rc_build, 'code': bfail.get('code'), 'runningBuildIdStill': ((st_after_build_fail.get('runtime') or {}).get('buildId')),
        'stillGood': ((st_after_build_fail.get('runtime') or {}).get('buildId') == last_good_build_id),
        'diagCount': len((bfail.get('details') or {}).get('diagnostics') or []),
        'travExit': rc_trav, 'travCode': btrav.get('code'),
    }

    # Candidate syntax check failure (corrupted JS candidate rejected before deployment).
    cand_path = os.path.join(test_dir, 'project', 'dist', 'bundle.js')
    good_cand_backup = open(cand_path, 'rb').read()
    with open(cand_path, 'w') as f:
        f.write('function ((( broken syntax {{{\n')
    os.chmod(cand_path, 0o600)
    rc_syn, synfail = cli(['dev', 'reload', '--expected-build-id', 'bad-syntax-js'], token=os.path.join(CRED, 'dev.token'))
    st_after_syn = dev_status()
    with open(cand_path, 'wb') as f:
        f.write(good_cand_backup)
    os.chmod(cand_path, 0o600)
    results['CandidateSyntaxFailure'] = {'exit': rc_syn, 'code': synfail.get('code'), 'stage': (synfail.get('details') or {}).get('stage'), 'runningUntouched': ((st_after_syn.get('runtime') or {}).get('buildId') == last_good_build_id)}

    # Runtime exception injection -> automatic rollback and verified reload of previous bundle.
    write_entry('fail_init.ts', 'runtime-fail')
    rc_rb, b_rb = cli(['dev', 'build', '--entry', 'src/fail_init.ts'])
    assert rc_rb == 0, b_rb
    rc_rf, rfail = cli(['dev', 'reload', '--expected-build-id', b_rb['buildId']], token=os.path.join(CRED, 'dev.token'))
    time.sleep(0.5)
    st_rf = dev_status()
    results['RuntimeFailureRollback'] = {
        'exit': rc_rf, 'code': rfail.get('code'), 'detailsStage': (rfail.get('details') or {}).get('stage'),
        'previousRestoredFromDisk': (rfail.get('details') or {}).get('previousRestoredFromDisk'),
        'rollbackReloadVerified': (rfail.get('details') or {}).get('rollbackReloadVerified'),
        'statusBuildIdAfter': ((st_rf.get('runtime') or {}).get('buildId')),
    }

    # Wrong buildId injection -> BUILD_ID_MISMATCH and rollback.
    rc_ob, b_ob = cli(['dev', 'build'])
    assert rc_ob == 0, b_ob
    rc_wb, wbfail = cli(['dev', 'reload', '--expected-build-id', 'expected-build-id-X'], token=os.path.join(CRED, 'dev.token'))
    time.sleep(0.5)
    st_wb = dev_status()
    results['WrongBuildIdRollback'] = {
        'exit': rc_wb, 'code': wbfail.get('code'), 'rollbackReloadVerified': (wbfail.get('details') or {}).get('rollbackReloadVerified'),
        'statusBuildIdAfter': ((st_wb.get('runtime') or {}).get('buildId')),
    }

    # U2 callback exception -> source map mapped TS location + diagnose finding + debug export.
    write_entry('fail_cb.ts', 'callback-fail')
    rc_cb, b_cb = cli(['dev', 'build', '--entry', 'src/fail_cb.ts'])
    assert rc_cb == 0, b_cb
    rc_cbr, cbr = cli(['dev', 'reload', '--expected-build-id', b_cb['buildId']], token=os.path.join(CRED, 'dev.token'))
    assert rc_cbr == 0 and cbr.get('verifiedWindowQuery') is True, cbr
    subprocess.run(['hs2', '--no-prompt'], input='(globalThis.__hs2PilotTestTrigger ? globalThis.__hs2PilotTestTrigger() : 0); JSON.stringify({triggered:true})\n', text=True, capture_output=True, timeout=5)
    time.sleep(0.4)
    _, diag_cb = cli(['dev', 'diagnostics', '--level', 'error', '--stage', 'callback'], token=os.path.join(CRED, 'dev.token'))
    _, diag_cb_out = cli(['dev', 'diagnose', '--build-id', b_cb['buildId'], '--include-state'], token=os.path.join(CRED, 'dev.token'))
    _, exp_out = cli(['dev', 'debug', 'export'], token=os.path.join(CRED, 'dev.token'))
    cb_findings = [f for f in diag_cb_out.get('findings', []) if f.get('code') == 'CALLBACK_THROWN']
    cb_items = diag_cb.get('items', [])
    mapped_item = next((e for e in cb_items if e.get('sourceMapped')), None)
    results['CallbackErrorDiagnosis'] = {
        'items': len(cb_items), 'sourceMapped': bool(mapped_item), 'mappedStack': mapped_item.get('stack') if mapped_item else None,
        'diagVerdict': diag_cb_out.get('verdict'), 'diagStage': diag_cb_out.get('failureStage'), 'cbFinding': len(cb_findings),
        'evidenceCount': len(cb_findings[0].get('evidence', [])) if cb_findings else 0,
        'exportComplete': exp_out.get('complete'), 'exportManifest': exp_out.get('manifestPath'),
    }

    # Restore a clean normal running build first so IPC failure restores a known-good previous version.
    rc_norm, b_norm = cli(['dev', 'build'])
    assert rc_norm == 0, b_norm
    rc_normr, normr = cli(['dev', 'reload', '--expected-build-id', b_norm['buildId']], token=os.path.join(CRED, 'dev.token'))
    assert rc_normr == 0, normr
    pre_ipc_build_id = b_norm['buildId']
    # IPC disconnect injection: business calls hs.ipc.stop(); Manager restores files externally; external process restart recovers.
    write_entry('fail_ipc.ts', 'ipc-stop')
    rc_ib, b_ib = cli(['dev', 'build', '--entry', 'src/fail_ipc.ts'])
    assert rc_ib == 0, b_ib
    rc_ip, ipfail = cli(['dev', 'reload', '--expected-build-id', b_ib['buildId']], token=os.path.join(CRED, 'dev.token'), timeout=45)
    results['preIPCBuildId'] = pre_ipc_build_id
    results['IPCDisconnect'] = {
        'exit': rc_ip, 'code': ipfail.get('code'),
        'previousRestoredFromDisk': (ipfail.get('details') or {}).get('previousRestoredFromDisk'),
        'rollbackReloadVerifiedByBridge': (ipfail.get('details') or {}).get('rollbackReloadVerified'),
        'manualStepsProvided': bool((ipfail.get('details') or {}).get('manualRecovery')),
    }
    results['hs2RestartedForIPCRecovery'] = restart_hs2()
    for _ in range(30):
        st_ip = dev_status()
        if (st_ip.get('runtime') or {}).get('ready'):
            break
        time.sleep(0.4)
    results['IPCRecoveredBuildId'] = (st_ip.get('runtime') or {}).get('buildId')

    # After recovery run one real P2 split/restore cycle on two dedicated standard windows.
    tw = subprocess.Popen([os.path.join(ROOT, 'build/testwindows')], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    try:
        time.sleep(1.5)
        _, wl = cli(['window', 'list'], token=os.path.join(CRED, 'layout.token'))
        ids = [w['id'] for w in wl.get('windows', []) if w.get('pid') == tw.pid]
        assert len(ids) >= 2, wl
        rc_s, sv = cli(['layout', 'save', '--window-ids', f'{ids[0]},{ids[1]}'], token=os.path.join(CRED, 'layout.token'))
        rc_sp, sp = cli(['layout', 'split', '--left', str(ids[0]), '--right', str(ids[1]), '--ratio', '0.55', '--snapshot-id', sv['snapshotId']], token=os.path.join(CRED, 'layout.token'))
        rc_rs, rs = cli(['layout', 'restore', '--snapshot-id', sv['snapshotId']], token=os.path.join(CRED, 'layout.token'))
        results['P2AfterP4Recovery'] = {'saveExit': rc_s, 'splitExit': rc_sp, 'restoreExit': rc_rs, 'status': rs.get('status')}
    finally:
        tw.terminate()
        tw.wait(timeout=5)

except Exception as e:
    import traceback
    results['fatalError'] = repr(e)
    results['traceback'] = traceback.format_exc()
finally:
    subprocess.run(['defaults', 'write', 'net.tenshu.Hammerspoon-2', 'configLocation', '-string', orig_cfg_loc], check=False)
    results['dailyHs2Restarted'] = restart_hs2()
    chk = subprocess.run(['hs2', '--no-prompt'], input='JSON.stringify({ipc:hs.ipc.isListening, preview:typeof globalThis.__chromePreview})\n', capture_output=True, text=True, timeout=5)
    results['dailyRuntimeCheck'] = chk.stdout.strip()
    results['dailyInitUnchanged'] = (hashlib.sha256(open(daily_init, 'rb').read()).hexdigest() == daily_init_sha)
    cli(['config', 'set', '--dev-enabled=false'])
    subprocess.run([BIN, 'service', 'restart', '--json'], capture_output=True, text=True)
    shutil.rmtree(test_dir, ignore_errors=True)
    json.dump(results, open(os.path.join(OUT_DIR, 'results.json'), 'w'), ensure_ascii=False, indent=2)
    with open(os.path.join(OUT_DIR, 'trace.jsonl'), 'w') as f:
        for t in trace:
            f.write(json.dumps(t, ensure_ascii=False) + '\n')

def _p4_ok():
    r = results
    cb = r.get('CallbackErrorDiagnosis') or {}
    return (not r.get('fatalError')
        and r.get('uniqueRuntimeIdsOver10Reloads') == 10
        and (r.get('T14_hotkeyAfter10Reloads') or {}).get('eventCount') == 1
        and (r.get('T14_hotkeyAfter10Reloads') or {}).get('repeatQueryCount') == 1
        and (r.get('U3InventoryAndEvents') or {}).get('hotkeyCountAfter10Reloads') == 1
        and (r.get('U3InventoryAndEvents') or {}).get('physicalCount') == 1
        and (r.get('U3InventoryAndEvents') or {}).get('physicalSources') == ['physical']
        and (r.get('U3InventoryAndEvents') or {}).get('directCount') == 1
        and (r.get('U3InventoryAndEvents') or {}).get('directSources') == ['direct']
        and (r.get('U3InventoryAndEvents') or {}).get('triggerDelta') == 2
        and (r.get('TSCompileFailure') or {}).get('stillGood') is True and (r.get('TSCompileFailure') or {}).get('code') == 'CONFIG_BUILD_FAILED'
        and (r.get('TSCompileFailure') or {}).get('diagCount', 0) >= 1
        and (r.get('TSCompileFailure') or {}).get('travCode') == 'INVALID_ARGUMENT' and (r.get('TSCompileFailure') or {}).get('travExit') == 2
        and (r.get('CandidateSyntaxFailure') or {}).get('code') == 'SYNTAX_CHECK_FAILED'
        and (r.get('RuntimeFailureRollback') or {}).get('rollbackReloadVerified') is True
        and (r.get('WrongBuildIdRollback') or {}).get('code') == 'BUILD_ID_MISMATCH'
        and cb.get('sourceMapped') is True and cb.get('cbFinding') == 1 and cb.get('diagVerdict') == 'failed' and cb.get('exportComplete') is True
        and (r.get('IPCDisconnect') or {}).get('code') == 'IPC_UNREACHABLE'
        and (r.get('IPCDisconnect') or {}).get('previousRestoredFromDisk') is True
        and r.get('IPCRecoveredBuildId') == r.get('preIPCBuildId')
        and (r.get('P2AfterP4Recovery') or {}).get('status') == 'restored'
        and r.get('dailyInitUnchanged') is True and r.get('dailyHs2Restarted') is True)

results['pass'] = _p4_ok()
json.dump(results, open(os.path.join(OUT_DIR, 'results.json'), 'w'), ensure_ascii=False, indent=2)
print(json.dumps(results, ensure_ascii=False, indent=2))
sys.exit(0 if results['pass'] else 1)
