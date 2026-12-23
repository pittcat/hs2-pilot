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

    # 10 consecutive reloads with distinct expectedBuildId
    seen_runtimes = set()
    for i in range(1, 11):
        bid = f'p4-good-{i:02d}'
        rc, b = cli(['dev', 'build', '--build-id', bid])
        assert rc == 0, b
        rc, r = cli(['dev', 'reload', '--expected-build-id', bid], token=os.path.join(CRED, 'dev.token'))
        results['reloads'].append({'i': i, 'exit': rc, 'buildId': r.get('buildId'), 'runtimeId': r.get('runtimeId'), 'listeners': r.get('listeners'), 'verifiedWindowQuery': r.get('verifiedWindowQuery'), 'code': r.get('code'), 'data': r.get('details')})
        assert rc == 0 and r.get('reloaded') is True and r.get('verifiedWindowQuery') is True, r
        seen_runtimes.add(r['runtimeId'])
    results['uniqueRuntimeIdsOver10Reloads'] = len(seen_runtimes)

    # T14: trigger real test hotkey ONCE after 10 reloads -> exactly one event.
    subprocess.run(['hs2', '--no-prompt'], input="hs.eventtap.keyStroke(['ctrl','alt','shift'], 'p'); JSON.stringify({sent:true})\n", text=True, capture_output=True, timeout=5)
    evs = []
    for _ in range(12):
        time.sleep(0.4)
        _, diag = cli(['dev', 'diagnostics', '--limit', '50'], token=os.path.join(CRED, 'dev.token'))
        evs = [e for e in diag.get('items', []) if e.get('stage') == 'event']
        if evs:
            break
    results['T14_hotkeyAfter10Reloads'] = {'eventCount': len(evs), 'events': evs, 'homePathLeakedInDiag': '/Users/pittcat' in json.dumps(diag.get('items', []))}

    # TS compile error (local build fails, candidate & running bundle untouched).
    bad_ts = os.path.join(test_dir, 'project', 'broken.ts')
    with open(bad_ts, 'w') as f:
        f.write('const wrongType: number = "pure-type-error-not-syntax"; export const broken = wrongType;\n')
    rc_build, bfail = cli(['dev', 'build', '--build-id', 'bad-ts-compile', '--entry', bad_ts])
    st_after_build_fail = dev_status()
    results['TSCompileFailure'] = {'exit': rc_build, 'code': bfail.get('code'), 'runningBuildIdStill': ((st_after_build_fail.get('runtime') or {}).get('buildId')), 'stillGood': ((st_after_build_fail.get('runtime') or {}).get('buildId') == 'p4-good-10')}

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
    results['CandidateSyntaxFailure'] = {'exit': rc_syn, 'code': synfail.get('code'), 'stage': (synfail.get('details') or {}).get('stage'), 'runningUntouched': ((st_after_syn.get('runtime') or {}).get('buildId') == 'p4-good-10')}

    # Runtime exception injection -> automatic rollback and verified reload of previous bundle.
    rc_rb, _ = cli(['dev', 'build', '--build-id', 'runtime-fail-1'])
    assert rc_rb == 0
    rc_rf, rfail = cli(['dev', 'reload', '--expected-build-id', 'runtime-fail-1'], token=os.path.join(CRED, 'dev.token'))
    time.sleep(0.5)
    st_rf = dev_status()
    results['RuntimeFailureRollback'] = {
        'exit': rc_rf, 'code': rfail.get('code'), 'detailsStage': (rfail.get('details') or {}).get('stage'),
        'previousRestoredFromDisk': (rfail.get('details') or {}).get('previousRestoredFromDisk'),
        'rollbackReloadVerified': (rfail.get('details') or {}).get('rollbackReloadVerified'),
        'statusBuildIdAfter': ((st_rf.get('runtime') or {}).get('buildId')),
    }

    # Wrong buildId injection -> BUILD_ID_MISMATCH and rollback.
    cli(['dev', 'build', '--build-id', 'actual-other-build'])
    rc_wb, wbfail = cli(['dev', 'reload', '--expected-build-id', 'expected-build-id-X'], token=os.path.join(CRED, 'dev.token'))
    time.sleep(0.5)
    st_wb = dev_status()
    results['WrongBuildIdRollback'] = {
        'exit': rc_wb, 'code': wbfail.get('code'), 'rollbackReloadVerified': (wbfail.get('details') or {}).get('rollbackReloadVerified'),
        'statusBuildIdAfter': ((st_wb.get('runtime') or {}).get('buildId')),
    }

    # IPC disconnect injection: business calls hs.ipc.stop(); Manager restores files externally; external process restart recovers.
    cli(['dev', 'build', '--build-id', 'ipc-stop-test'])
    rc_ip, ipfail = cli(['dev', 'reload', '--expected-build-id', 'ipc-stop-test'], token=os.path.join(CRED, 'dev.token'), timeout=45)
    results['IPCDisconnect'] = {
        'exit': rc_ip, 'code': ipfail.get('code'),
        'previousRestoredFromDisk': (ipfail.get('details') or {}).get('previousRestoredFromDisk'),
        'rollbackReloadVerifiedByBridge': (ipfail.get('details') or {}).get('rollbackReloadVerified'),
        'manualStepsProvided': bool((ipfail.get('details') or {}).get('manualRecovery')),
    }
    # Restart process externally (disk already has restored bundle.js) and verify recovery.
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
    json.dump(results, open(os.path.join(OUT_DIR, 'results.json'), 'w'), ensure_ascii=False, indent=2)
    with open(os.path.join(OUT_DIR, 'trace.jsonl'), 'w') as f:
        for t in trace:
            f.write(json.dumps(t, ensure_ascii=False) + '\n')

def _p4_ok():
    r = results
    return (not r.get('fatalError')
        and r.get('uniqueRuntimeIdsOver10Reloads') == 10
        and (r.get('T14_hotkeyAfter10Reloads') or {}).get('eventCount') == 1
        and (r.get('TSCompileFailure') or {}).get('stillGood') is True and (r.get('TSCompileFailure') or {}).get('code') == 'CONFIG_BUILD_FAILED'
        and (r.get('CandidateSyntaxFailure') or {}).get('code') == 'SYNTAX_CHECK_FAILED'
        and (r.get('RuntimeFailureRollback') or {}).get('rollbackReloadVerified') is True
        and (r.get('WrongBuildIdRollback') or {}).get('code') == 'BUILD_ID_MISMATCH'
        and (r.get('IPCDisconnect') or {}).get('code') == 'IPC_UNREACHABLE'
        and (r.get('IPCDisconnect') or {}).get('previousRestoredFromDisk') is True
        and r.get('IPCRecoveredBuildId') == 'p4-good-10'
        and (r.get('P2AfterP4Recovery') or {}).get('restoreStatus') == 'restored'
        and r.get('dailyInitUnchanged') is True and r.get('dailyHs2Restarted') is True)
results['pass'] = _p4_ok()
json.dump(results, open(os.path.join(OUT_DIR, 'results.json'), 'w'), ensure_ascii=False, indent=2)
print(json.dumps(results, ensure_ascii=False, indent=2))
sys.exit(0 if results['pass'] else 1)
