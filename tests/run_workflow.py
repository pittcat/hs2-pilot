#!/usr/bin/env python3
"""Run P2, P2-preview, P3, P4 and P5 E2E scripts and summarize pass / fail.

Exit 0 iff every phase script exits 0; statuses are only pass or fail (no blocked special case).
"""
import json, os, subprocess, sys, time

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
run_id = time.strftime('workflow-%Y%m%d-%H%M%S')
base = os.path.join(ROOT, 'artifacts', run_id)
os.makedirs(base, exist_ok=True)

env = {
    'runId': run_id,
    'startedAt': time.strftime('%Y-%m-%dT%H:%M:%S%z'),
    'uname': list(os.uname()),
    'gitHead': subprocess.run(['git', 'rev-parse', 'HEAD'], cwd=ROOT, capture_output=True, text=True).stdout.strip(),
}
json.dump(env, open(os.path.join(base, 'environment.json'), 'w'), indent=2)

steps = [
    ('P2', [sys.executable, os.path.join(ROOT, 'tests/p2_e2e.py'), os.path.join(base, 'p2')]),
    ('P2-preview', [sys.executable, os.path.join(ROOT, 'tests/preview_e2e.py'), os.path.join(base, 'p2-preview')]),
    ('P3', [sys.executable, os.path.join(ROOT, 'tests/p3_e2e.py'), os.path.join(base, 'p3')]),
    ('P4', [sys.executable, os.path.join(ROOT, 'tests/p4_e2e.py'), os.path.join(base, 'p4')]),
    ('P5', [sys.executable, os.path.join(ROOT, 'tests/p5_e2e.py'), os.path.join(base, 'p5')]),
]

summary = []
for name, cmd in steps:
    p = subprocess.run(cmd, cwd=ROOT, capture_output=True, text=True)
    status = 'pass' if p.returncode == 0 else 'fail'
    summary.append({'phase': name, 'exitCode': p.returncode, 'status': status, 'outputDir': cmd[-1]})
    json.dump(summary, open(os.path.join(base, 'summary.json'), 'w'), indent=2)
    with open(os.path.join(base, 'workflow.log'), 'a') as f:
        f.write(f'=== {name} exit={p.returncode} ===\n' + p.stdout[-6000:] + '\n' + p.stderr[-2000:] + '\n')

counts = {s: sum(1 for x in summary if x['status'] == s) for s in ('pass', 'fail')}
result = {
    'runId': run_id, 'counts': counts, 'steps': summary,
    'notIncludedInGate': {
        'systemBannerPhysicalClick': 'manual_observation',
        'attachedTmuxClientSwitch': 'not_run (Go unit tests cover multi-client selection)',
        'neovimLeaderFm': 'not_run (Neovim entry belongs to Space-Vim tests)',
    },
}
print(json.dumps(result, ensure_ascii=False, indent=2))
sys.exit(0 if counts['fail'] == 0 else 1)
