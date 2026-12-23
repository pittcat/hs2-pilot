#!/usr/bin/env python3
"""Release acceptance using ONLY the final binary (T16, T17, T18, T21, T23, T24, T25).

Runs a clean binary in a synthetic HOME with a minimal PATH that contains hs2 (via symlink) but NO Node
and NO repository/source files. Main LaunchAgent is stopped before and restored afterwards.
"""
import json, os, shutil, signal, subprocess, sys, tempfile, time

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
MAIN_BIN = os.path.join(ROOT, 'hs2-pilot')
CFG_REAL = os.path.join(os.path.expanduser('~'), 'Library', 'Application Support', 'hs2-pilot')
CRED_REAL = os.path.join(CFG_REAL, 'credentials')
RESULTS_DIR = os.path.join(ROOT, 'artifacts/release-e2e')
os.makedirs(RESULTS_DIR, exist_ok=True)
CLEAN = tempfile.mkdtemp(prefix='hs2p-clean-release-')
FAKE_HOME = os.path.join(CLEAN, 'home')
WORK = os.path.join(CLEAN, 'work')
HS2BIN_DIR = os.path.join(CLEAN, 'hs2bin')
os.makedirs(FAKE_HOME)
os.makedirs(WORK)
os.makedirs(HS2BIN_DIR)

real_hs2 = shutil.which('hs2') or '/opt/homebrew/bin/hs2'
os.symlink(real_hs2, os.path.join(HS2BIN_DIR, 'hs2'))
clean_bin = os.path.join(CLEAN, 'bin', 'hs2-pilot')
os.makedirs(os.path.dirname(clean_bin))
shutil.copy2(MAIN_BIN, clean_bin)
os.chmod(clean_bin, 0o755)

# Deliberately no node_modules, no tools dir, and no Node on PATH.
env = {
    'HOME': FAKE_HOME,
    'PATH': HS2BIN_DIR + ':/usr/bin:/bin:/usr/sbin:/sbin',
    'LANG': 'en_US.UTF-8',
    'LC_ALL': 'en_US.UTF-8',
}
assert shutil.which('node', path=env['PATH']) is None, 'node must not be in clean PATH'
assert shutil.which('hs2', path=env['PATH']) is not None

res = {'checks': {}}
tw = None
la_stopped = False

def run_clean(args, expect=None, timeout=30, extra_env=None):
    e = dict(env)
    if extra_env:
        e.update(extra_env)
    p = subprocess.run([clean_bin] + args, cwd=WORK, env=e, capture_output=True, text=True, timeout=timeout)
    try:
        d = json.loads(p.stdout)
    except Exception:
        d = None
    if expect is not None and p.returncode != expect:
        raise AssertionError(f'clean {args} exit {p.returncode} expected {expect}: {p.stdout[:500]} {p.stderr[:300]}')
    return p.returncode, d, p.stdout

def layout_ok(token_file):
    # Use two dedicated testwindows in clean env via layout token.
    global tw
    tw = subprocess.Popen([os.path.join(ROOT, 'build/testwindows')], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    time.sleep(1.6)
    rc, wl, _ = run_clean(['window', 'list', '--token-file', token_file, '--json'])
    ids = [w['id'] for w in wl.get('windows', []) if w.get('pid') == tw.pid]
    assert len(ids) == 2, wl
    rc, sv, _ = run_clean(['layout', 'save', '--window-ids', f'{ids[0]},{ids[1]}', '--token-file', token_file, '--json'], expect=0)
    rc, sp, _ = run_clean(['layout', 'split', '--left', str(ids[0]), '--right', str(ids[1]), '--ratio', '0.55', '--snapshot-id', sv['snapshotId'], '--token-file', token_file, '--json'], expect=0)
    rc, rs, _ = run_clean(['layout', 'restore', '--snapshot-id', sv['snapshotId'], '--token-file', token_file, '--json'], expect=0)
    rc, rs2, _ = run_clean(['layout', 'restore', '--snapshot-id', sv['snapshotId'], '--token-file', token_file, '--json'], expect=0)
    tw.terminate()
    tw.wait(timeout=5)
    tw = None
    return {'splitOk': sp.get('status') == 'split', 'restoreStatus': rs.get('status'), 'secondAlreadyRestored': rs2.get('alreadyRestored')}

try:
    # T23 stale/tampered artifact checks BEFORE touching running daemon (never restart daemon here).
    baseline = subprocess.run(['node', 'tools/build-runtime.mjs', '--check'], cwd=ROOT, capture_output=True, text=True)
    pilot_path = os.path.join(ROOT, 'internal/assets/pilot.js')
    orig_pilot = open(pilot_path, 'rb').read()
    try:
        with open(pilot_path, 'wb') as f:
            f.write(b'tampered-bundle')
        tampered = subprocess.run(['node', 'tools/build-runtime.mjs', '--check'], cwd=ROOT, capture_output=True, text=True)
    finally:
        with open(pilot_path, 'wb') as f:
            f.write(orig_pilot)
    after_restore = subprocess.run(['node', 'tools/build-runtime.mjs', '--check'], cwd=ROOT, capture_output=True, text=True)
    # Changing TS source changes bundleId; restoring source reproduces original bundleId byte-for-byte.
    main_ts_path = os.path.join(ROOT, 'runtime/src/main.ts')
    orig_ts = open(main_ts_path, 'rb').read()
    orig_manifest = json.load(open(os.path.join(ROOT, 'internal/assets/manifest.json')))
    new_bundle_id = None
    try:
        with open(main_ts_path, 'wb') as f:
            f.write(orig_ts.replace(b"'hs2-typescript'", b"'hs2-typescript-rebuild'"))
        subprocess.run(['node', 'tools/build-runtime.mjs'], cwd=ROOT, check=True, capture_output=True)
        new_bundle_id = json.load(open(os.path.join(ROOT, 'internal/assets/manifest.json')))['bundleId']
    finally:
        with open(main_ts_path, 'wb') as f:
            f.write(orig_ts)
        subprocess.run(['node', 'tools/build-runtime.mjs'], cwd=ROOT, check=True, capture_output=True)
    repro_bundle_id = json.load(open(os.path.join(ROOT, 'internal/assets/manifest.json')))['bundleId']
    res['checks']['T23_artifacts'] = {
        'baselineCheckOK': baseline.returncode == 0,
        'tamperedRejected': tampered.returncode != 0,
        'restoredCheckOK': after_restore.returncode == 0,
        'sourceChangeChangedBundleId': new_bundle_id is not None and new_bundle_id != orig_manifest['bundleId'],
        'rebuildReproducible': repro_bundle_id == orig_manifest['bundleId'],
    }

    # Stop main LaunchAgent before clean binary registers its own LaunchAgent with fake HOME.
    subprocess.run([MAIN_BIN, 'service', 'stop', '--json'], capture_output=True, text=True, timeout=30)
    la_stopped = True

    # T18: only binary and --help, no repo reading.
    rc, _, help_txt = run_clean(['--help'], expect=0)
    _, _, help_eq = run_clean(['help'], expect=0)
    res['checks']['T18_helpOfflineExact'] = ('hs2-pilot doctor --json' in help_txt and help_txt == help_eq and 'Streamable HTTP' in help_txt)

    # doctor before config init must identify CONFIG_MISSING and SERVICE_OFFLINE and exit nonzero without installing.
    rc_doc, doc, _ = run_clean(['doctor', '--json'], expect=None)
    codes_doc = {it['code'] for it in doc.get('items', [])}
    res['checks']['T18_doctorBeforeInstall'] = {'exit': rc_doc, 'codes': sorted(codes_doc)}

    run_clean(['config', 'init', '--json'], expect=0)
    cfg_dir_fake = os.path.join(FAKE_HOME, 'Library', 'Application Support', 'hs2-pilot')
    modes = {p: oct(os.stat(p).st_mode & 0o777) for p in [cfg_dir_fake, os.path.join(cfg_dir_fake, 'config.json')]}
    res['checks']['configPrivateModes'] = modes

    # T25 service install from --help and CLI read/list flow in clean env (no Node on PATH).
    rc_st, st, _ = run_clean(['service', 'install', '--json'], expect=0, timeout=40)
    run_clean(['service', 'status', '--json'], expect=0)
    rc_wl, wl, _ = run_clean(['window', 'list', '--json'], expect=0)
    _, _, skill_txt = run_clean(['skill', 'show'], expect=0)
    sk_dir = os.path.join(CLEAN, 'exported-skills')
    run_clean(['skill', 'install', '--dir', sk_dir, '--json'], expect=0)
    target_skill = os.path.join(sk_dir, 'hs2-pilot', 'SKILL.md')
    with open(target_skill, 'a') as f:
        f.write('\nlocal modification\n')
    rc_mod, d_mod, _ = run_clean(['skill', 'install', '--dir', sk_dir, '--json'], expect=1)
    modified_preserved = open(target_skill).read().endswith('local modification\n')

    # mcp config --json gives URL + token file without leaking token value; real MCP client connects with that token.
    _, mc, mc_raw = run_clean(['mcp', 'config', '--json'], expect=0)
    inspect_token_path = mc['tokenFile']
    inspect_tok_val = open(inspect_token_path).read().strip()
    mcp_helper = subprocess.run([os.path.join(ROOT, 'build/e2ehelper'), '-mode', 'call', '-tool', 'hs2_health', '-token-file', inspect_token_path], capture_output=True, text=True, timeout=20)
    mcp_h = json.loads(mcp_helper.stdout)

    # T21: CLI vs MCP permission and business error code parity on identical credential.
    cli_rc_t, cli_err_t, _ = run_clean(['window', 'list', '--include-title', '--token-file', inspect_token_path, '--json'], expect=1)
    mcp_p = subprocess.run([os.path.join(ROOT, 'build/e2ehelper'), '-mode', 'call', '-tool', 'hs2_window_list', '-token-file', inspect_token_path, '-args', '{"includeTitle":true}'], capture_output=True, text=True, timeout=20)
    mcp_r = json.loads(mcp_p.stdout)
    mcp_err_code = ((mcp_r.get('structured') or {}).get('code'))
    # Compare health core fields between CLI and MCP on same identity.
    _, cli_health, _ = run_clean(['health', '--token-file', inspect_token_path, '--json'], expect=0)
    mcp_hp = subprocess.run([os.path.join(ROOT, 'build/e2ehelper'), '-mode', 'call', '-tool', 'hs2_health', '-token-file', inspect_token_path], capture_output=True, text=True, timeout=20)
    mcp_health = json.loads(mcp_hp.stdout).get('structured') or {}

    # T25 no-Node layout workflow end-to-end using layout credential from clean binary's generated files.
    layout_tok_file = os.path.join(cfg_dir_fake, 'credentials', 'layout.token')
    run_clean(['config', 'set', '--layout-enabled=true', '--json'], expect=0)
    run_clean(['service', 'restart', '--json'], expect=0, timeout=40)
    t25_layout = layout_ok(layout_tok_file)

    # api index without Node/tools must fail cleanly and NOT break window tools afterwards.
    rc_api, api_err, _ = run_clean(['api', 'index', '--json'], expect=None)
    _, wl_after_api, _ = run_clean(['window', 'list', '--json'], expect=0)

    # T24: run calls, reload HS2 (without restarting Go daemon), then query and restore snapshot.
    tw = subprocess.Popen([os.path.join(ROOT, 'build/testwindows')], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    time.sleep(1.6)
    _, wl_t24, _ = run_clean(['window', 'list', '--token-file', layout_tok_file, '--json'])
    ids24 = [w['id'] for w in wl_t24.get('windows', []) if w.get('pid') == tw.pid]
    _, sv24, _ = run_clean(['layout', 'save', '--window-ids', f'{ids24[0]},{ids24[1]}', '--token-file', layout_tok_file, '--json'], expect=0)
    run_clean(['layout', 'split', '--left', str(ids24[0]), '--right', str(ids24[1]), '--ratio', '0.5', '--snapshot-id', sv24['snapshotId'], '--token-file', layout_tok_file, '--json'], expect=0)
    daemon_pid_before = subprocess.run(['pgrep', '-x', 'hs2-pilot'], capture_output=True, text=True).stdout.strip().splitlines()[0]
    subprocess.run(['hs2', '--no-prompt'], input='hs.reload(); "reload"\n', capture_output=True, text=True, timeout=5)
    time.sleep(3.0)
    run_clean(['window', 'list', '--token-file', layout_tok_file, '--json'], expect=0, timeout=30)
    rc_r24, r24, _ = run_clean(['layout', 'restore', '--snapshot-id', sv24['snapshotId'], '--token-file', layout_tok_file, '--json'], expect=0)
    daemon_pid_after = subprocess.run(['pgrep', '-x', 'hs2-pilot'], capture_output=True, text=True).stdout.strip().splitlines()[0]
    tw.terminate()
    tw.wait(timeout=5)
    tw = None

    # T17: two Agent connections, close one, other continues; restart service and reconnect.
    lt_fake = layout_tok_file
    p_res = subprocess.run([os.path.join(ROOT, 'build/e2ehelper'), '-mode', 'resilience', '-token-file', lt_fake, '-url', mc['url']], capture_output=True, text=True, timeout=40)
    t17_res = json.loads(p_res.stdout)
    # Repeat install/start still one daemon process.
    run_clean(['service', 'install', '--json'], expect=0, timeout=40)
    pids_hs2p = [x for x in subprocess.run(['pgrep', '-x', 'hs2-pilot'], capture_output=True, text=True).stdout.split() if x.strip()]
    # Uninstall clean service (preserves config and snapshots in fake HOME).
    run_clean(['service', 'uninstall', '--json'], expect=0, timeout=30)
    snapshots_kept = os.path.isdir(os.path.join(cfg_dir_fake, 'snapshots'))

    res['checks'].update({
        'T25_cleanBinaryNoNode': {'windowCount': wl.get('count'), 'layoutWorkflow': t25_layout, 'serviceUninstalledKeptConfigSnapshots': snapshots_kept},
        'skillExport': {'contentNonEmpty': 'hs2-pilot' in skill_txt, 'modifiedRejectedPreserved': rc_mod == 1 and d_mod.get('code') == 'SKILL_MODIFIED' and modified_preserved},
        'mcpConfigAndRealClient': {'url': mc['url'], 'envName': mc['auth']['env'], 'noTokenInOutput': inspect_tok_val not in mc_raw, 'mcpHealthOK': not mcp_h.get('isError')},
        'T21_parity': {'cliCode': cli_err_t.get('code'), 'mcpCode': mcp_err_code, 'sameForbiddenCode': cli_err_t.get('code') == mcp_err_code == 'FORBIDDEN', 'healthBundleMatch': cli_health.get('bundleId') == mcp_health.get('bundleId'), 'healthHs2PathMatch': cli_health.get('hs2Path') == mcp_health.get('hs2Path')},
        'apiToolchainMissingIsolated': {'apiIndexExit': rc_api, 'code': (api_err or {}).get('code'), 'windowListStillWorks': wl_after_api.get('count', 0) >= 1},
        'T24_reloadHS2WithoutDaemonRestart': {'restoreExit': rc_r24, 'restoreStatus': r24.get('status'), 'daemonPidUnchanged': daemon_pid_before == daemon_pid_after},
        'T17_multiClientLifecycle': {**t17_res, 'processCountAfterRepeatInstall': len(pids_hs2p), 'uninstallDone': True},
    })
except Exception as e:
    import traceback
    res['fatalError'] = repr(e)
    res['traceback'] = traceback.format_exc()
finally:
    if tw is not None:
        try:
            tw.kill()
        except Exception:
            pass
    # Uninstall clean LaunchAgent via launchctl bootout directly in case clean binary failed earlier.
    subprocess.run(['/bin/launchctl', 'bootout', f'gui/{os.getuid()}/local.hs2-pilot.daemon'], capture_output=True, timeout=10)
    # Restore main LaunchAgent unconditionally.
    subprocess.run([MAIN_BIN, 'service', 'install', '--json'], capture_output=True, text=True, timeout=40)
    subprocess.run([MAIN_BIN, 'service', 'restart', '--json'], capture_output=True, text=True, timeout=40)
    res['mainServiceRestored'] = subprocess.run([MAIN_BIN, 'service', 'status', '--json'], capture_output=True, text=True, timeout=15).returncode == 0
    # Remove clean temp directory after collecting summaries.
    shutil.rmtree(CLEAN, ignore_errors=True)

checks = res.get('checks', {})
res['pass'] = (res.get('fatalError') is None and res['mainServiceRestored']
               and all([
                   checks.get('T23_artifacts', {}).get('baselineCheckOK'),
                   checks.get('T23_artifacts', {}).get('tamperedRejected'),
                   checks.get('T23_artifacts', {}).get('sourceChangeChangedBundleId'),
                   checks.get('T23_artifacts', {}).get('rebuildReproducible'),
                   checks.get('T18_helpOfflineExact'),
                   checks.get('skillExport', {}).get('modifiedRejectedPreserved'),
                   checks.get('mcpConfigAndRealClient', {}).get('mcpHealthOK'),
                   checks.get('mcpConfigAndRealClient', {}).get('noTokenInOutput'),
                   checks.get('T21_parity', {}).get('sameForbiddenCode'),
                   checks.get('T21_parity', {}).get('healthBundleMatch'),
                   checks.get('T25_cleanBinaryNoNode', {}).get('layoutWorkflow', {}).get('splitOk'),
                   checks.get('T25_cleanBinaryNoNode', {}).get('serviceUninstalledKeptConfigSnapshots'),
                   checks.get('apiToolchainMissingIsolated', {}).get('apiIndexExit', 0) != 0,
                   checks.get('T24_reloadHS2WithoutDaemonRestart', {}).get('restoreStatus') == 'restored',
                   checks.get('T24_reloadHS2WithoutDaemonRestart', {}).get('daemonPidUnchanged'),
                   checks.get('T17_multiClientLifecycle', {}).get('ok'),
                   checks.get('T17_multiClientLifecycle', {}).get('processCountAfterRepeatInstall') == 1,
               ]))
json.dump(res, open(os.path.join(RESULTS_DIR, 'results.json'), 'w'), ensure_ascii=False, indent=2)
print(json.dumps(res, ensure_ascii=False, indent=2))
sys.exit(0 if res['pass'] else 1)
