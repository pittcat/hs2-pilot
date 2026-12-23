#!/usr/bin/env python3
"""Codex `notify` completion hook -> hs2-pilot local event endpoint.

Configure in Codex config.toml (window ID chosen locally by the user, never trusted from event JSON):
  [mcp_servers...] # unrelated; root-level key in config.toml:
  notify = ["python3", "/abs/path/codex-notify.py", "--project", "my-project", "--window-id", "123", "--tmux-server", "default", "--tmux-pane-from-env"]
"""
import argparse
import hashlib
import json
import os
import subprocess
import sys
import time
import urllib.request


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument('--project', required=True)
    ap.add_argument('--window-id', type=int, required=True)
    ap.add_argument('--tmux-server', default='default')
    ap.add_argument('--tmux-pane-from-env', action='store_true')
    ap.add_argument('--token-file', default='')
    opts, rest = ap.parse_known_args()
    raw_event = {}
    for arg in reversed(rest):
        if arg.startswith('{'):
            try:
                raw_event = json.loads(arg)
                break
            except Exception:
                pass
    etype = str(raw_event.get('type') or '')
    if etype and etype != 'agent-turn-complete':
        return

    cfg_dir = os.environ.get('HS2_PILOT_CONFIG_DIR') or os.path.join(os.path.expanduser('~'), 'Library', 'Application Support', 'hs2-pilot')
    token_file = opts.token_file or os.path.join(cfg_dir, 'credentials', 'notify.token')
    with open(token_file, 'r', encoding='utf-8') as f:
        token = f.read().strip()
    cfg_path = os.path.join(cfg_dir, 'config.json')
    with open(cfg_path, 'r', encoding='utf-8') as f:
        url = json.load(f)['listenAddr']

    event_id = str(raw_event.get('turn-id') or raw_event.get('thread-id') or '')
    if not event_id:
        event_id = 'codex-' + hashlib.sha256(json.dumps(raw_event, sort_keys=True).encode()).hexdigest()[:16]
    payload = {
        'eventId': 'codex-' + event_id[:100],
        'projectAlias': opts.project,
        'windowId': opts.window_id,
    }

    if opts.tmux_pane_from_env:
        pane = os.environ.get('TMUX_PANE', '')
        if pane.startswith('%'):
            tmux_bin = '/opt/homebrew/bin/tmux' if os.path.exists('/opt/homebrew/bin/tmux') else '/usr/bin/tmux'
            args = [tmux_bin] + (['-S', os.environ['TMUX'].split(',')[0]] if opts.tmux_server != 'default' and os.environ.get('TMUX') else [])
            p = subprocess.run(args + ['display-message', '-p', '-t', pane, '#{session_id} #{window_id} #{pane_id}'], capture_output=True, text=True, timeout=3)
            if p.returncode == 0 and len(p.stdout.split()) == 3:
                sess, win, pan = p.stdout.split()
                payload['tmux'] = {'server': opts.tmux_server, 'session': sess, 'window': win, 'pane': pan}

    req = urllib.request.Request('http://' + url + '/v1/events', data=json.dumps(payload).encode(), method='POST')
    req.add_header('Authorization', 'Bearer ' + token)
    req.add_header('Content-Type', 'application/json')
    with urllib.request.urlopen(req, timeout=5) as resp:
        resp.read()


if __name__ == '__main__':
    main()
