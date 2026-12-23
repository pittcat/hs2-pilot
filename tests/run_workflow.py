#!/usr/bin/env python3
"""Run P2–P5 E2E scripts and summarize pass / fail / blocked without hiding non-zero exits.

Exit 0 only when all phase scripts exit 0. P5 uses exit code 20 to denote a BLOCKED manual gate
(its automated subchecks have already passed), which is reported as blocked and causes non-zero exit.
"""
import json, os, subprocess, sys, time

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
run_id = time.strftime('workflow-%Y%m%d-%H%M%S')
base = os.path.join(ROOT, 'artifacts', run_id)
os.makedirs(base, exist_ok=True)

steps = [
    ('P2', [sys.executable, os.path.join(ROOT, 'tests/p2_e2e.py'), os.path.join(base, 'p2')], 0),
    ('P3', [sys.executable, os.path.join(ROOT, 'tests/p3_e2e.py'), os.path.join(base, 'p3')], 0),
    ('P4', [sys.executable, os.path.join(ROOT, 'tests/p4_e2e.py'), os.path.join(base, 'p4')], 0),
    ('P5', [sys.executable, os.path.join(ROOT, 'tests/p5_e2e.py'), os.path.join(base, 'p5')], 0),
]

summary = []
for name, cmd, _ in steps:
    p = subprocess.run(cmd, cwd=ROOT, capture_output=True, text=True)
    status = 'pass' if p.returncode == 0 else ('blocked' if (name == 'P5' and p.returncode == 20) else 'fail')
    summary.append({'phase': name, 'exitCode': p.returncode, 'status': status, 'outputDir': cmd[-1]})
    json.dump(summary, open(os.path.join(base, 'summary.json'), 'w'), indent=2)
    with open(os.path.join(base, 'workflow.log'), 'a') as f:
        f.write(f'=== {name} exit={p.returncode} ===\n' + p.stdout[-6000:] + '\n' + p.stderr[-2000:] + '\n')

counts = {s: sum(1 for x in summary if x['status'] == s) for s in ('pass', 'fail', 'blocked')}
print(json.dumps({'runId': run_id, 'counts': counts, 'steps': summary}, ensure_ascii=False, indent=2))
sys.exit(0 if counts['fail'] == 0 and counts['blocked'] == 0 else 1)
