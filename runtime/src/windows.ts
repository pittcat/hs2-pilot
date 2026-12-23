import { PilotError, Rect } from './types';
import { requireBool, requireFinite, requireInt } from './protocol';

export interface RectJSON {
  x: number;
  y: number;
  w: number;
  h: number;
}

function plainRect(r: HSRect | null): RectJSON | null {
  if (!r) return null;
  return { x: r.x, y: r.y, w: r.w, h: r.h };
}

function frameClose(a: RectJSON | null, b: RectJSON, tolerance: number): boolean {
  if (!a) return false;
  return Math.abs(a.x - b.x) <= tolerance && Math.abs(a.y - b.y) <= tolerance && Math.abs(a.w - b.w) <= tolerance && Math.abs(a.h - b.h) <= tolerance;
}

function rectOut(r: Rect): HSRect {
  return new HSRect(r.x, r.y, r.w, r.h);
}

export function windowJSON(w: HSWindow, includeTitle: boolean): Record<string, unknown> {
  const sc = w.screen;
  const app = w.application;
  const spaces = w.spaces ? w.spaces.map(function (s) { return s.id; }) : [];
  const out: Record<string, unknown> = {
    id: w.id,
    pid: w.pid,
    app: app ? app.name : null,
    bundleId: app ? app.bundleID : null,
    frame: plainRect(w.frame),
    screen: sc ? { id: sc.id, uuid: sc.uuid, name: sc.name, frame: plainRect(sc.frame) } : null,
    minimized: !!w.isMinimized,
    fullscreen: !!w.isFullscreen,
    visible: !!w.isVisible,
    standard: !!w.isStandard,
    focused: !!w.isFocused,
    subrole: w.subrole || null,
    spaceIds: spaces,
  };
  if (includeTitle) out.title = w.title;
  return out;
}

export function listWindows(args: Record<string, unknown>): Record<string, unknown>[] {
  const pid = 'pid' in args ? requireInt(args.pid, 'pid', 1, 10000000) : undefined;
  const includeTitle = 'includeTitle' in args ? requireBool(args.includeTitle, 'includeTitle') : false;
  const out: Record<string, unknown>[] = [];
  const all = hs.window.allWindows();
  for (let i = 0; i < all.length; i++) {
    const w = all[i];
    if (!w.isStandard) continue;
    if (pid !== undefined && w.pid !== pid) continue;
    out.push(windowJSON(w, includeTitle));
  }
  return out;
}

export function focusedWindow(args: Record<string, unknown>): Record<string, unknown> | null {
  const includeTitle = 'includeTitle' in args ? requireBool(args.includeTitle, 'includeTitle') : false;
  const w = hs.window.focusedWindow();
  return w ? windowJSON(w, includeTitle) : null;
}

export function listScreens(): Record<string, unknown>[] {
  return hs.screen.all().map(function (s) {
    return {
      id: s.id,
      uuid: s.uuid,
      name: s.name,
      frame: plainRect(s.frame),
      fullFrame: plainRect(s.fullFrame),
      coordinateUnit: 'pt',
    };
  });
}

export function inspectWindows(ids: number[]): Record<string, unknown> {
  const items: (Record<string, unknown> | null)[] = [];
  for (const id of ids) {
    const w = hs.window.forID(id);
    items.push(w ? windowJSON(w, false) : null);
  }
  const f = hs.window.focusedWindow();
  return { windows: items, focusedId: f ? f.id : null, focusedSpaceId: hs.screen.focusedSpace() ? hs.screen.focusedSpace()!.id : null };
}

export function focusWindow(args: Record<string, unknown>): Record<string, unknown> {
  const id = requireInt(args.id, 'id', 1, 2147483647);
  const w = hs.window.forID(id);
  if (!w) throw new PilotError('WINDOW_NOT_FOUND', 'window ' + id + ' does not exist');
  if ('pid' in args && w.pid !== requireInt(args.pid, 'pid', 1, 10000000)) {
    throw new PilotError('WINDOW_IDENTITY_MISMATCH', 'window pid changed');
  }
  const accepted = w.focus();
  return { id: id, accepted: accepted };
}

export function splitRects(args: Record<string, unknown>): Record<string, RectJSON> {
  const x = requireFinite(args.x, 'x');
  const y = requireFinite(args.y, 'y');
  const w = requireFinite(args.w, 'w');
  const h = requireFinite(args.h, 'h');
  const ratio = requireFinite(args.ratio, 'ratio');
  const leftW = Math.round(w * ratio);
  return {
    left: { x: x, y: y, w: leftW, h: h },
    right: { x: x + leftW, y: y, w: w - leftW, h: h },
  };
}

export function applyFrames(args: Record<string, unknown>): Record<string, unknown> {
  const moves = args.moves as Record<string, unknown>[];
  const skipMatching = args.skipMatching === true;
  const tolerance = args.tolerance === undefined ? 2 : requireFinite(args.tolerance, 'tolerance');
  const results: Record<string, unknown>[] = [];
  let stopped = false;
  for (const m of moves) {
    const id = requireInt(m.id, 'id', 1, 2147483647);
    const target = m.target as Rect;
    const item: Record<string, unknown> = { id: id, target: target, applied: false, skipped: false };
    if (stopped) {
      item.status = 'not_attempted';
      results.push(item);
      continue;
    }
    const w = hs.window.forID(id);
    if (!w) {
      item.status = 'window_not_found';
      results.push(item);
      stopped = true;
      continue;
    }
    if ('pid' in m && w.pid !== m.pid) {
      item.status = 'pid_changed';
      results.push(item);
      stopped = true;
      continue;
    }
    if (!w.isStandard || w.isMinimized || w.isFullscreen) {
      item.status = 'window_state_invalid';
      results.push(item);
      stopped = true;
      continue;
    }
    if (typeof m.screenUuid === 'string' && (!w.screen || w.screen.uuid !== m.screenUuid)) {
      item.status = 'screen_changed';
      results.push(item);
      stopped = true;
      continue;
    }
    const before = plainRect(w.frame);
    item.before = before;
    if (m.expected && !frameClose(before, m.expected as RectJSON, tolerance)) {
      item.status = 'conflict_frame_changed';
      item.actual = before;
      results.push(item);
      stopped = true;
      continue;
    }
    if (skipMatching && frameClose(before, target, tolerance)) {
      item.status = 'already_at_target';
      item.skipped = true;
      item.actual = before;
      results.push(item);
      continue;
    }
    const moved = w.moveAndResize(rectOut(target), 0);
    const after = plainRect(w.frame);
    item.moved = moved;
    item.actual = after;
    const within = frameClose(after, target, tolerance);
    item.deviation = after ? {
      dx: Math.abs(after.x - target.x), dy: Math.abs(after.y - target.y),
      dw: Math.abs(after.w - target.w), dh: Math.abs(after.h - target.h),
    } : null;
    item.ok = moved && within;
    item.status = item.ok ? 'applied' : 'deviation';
    if (!item.ok) stopped = true;
    results.push(item);
  }
  const f = hs.window.focusedWindow();
  return { results: results, focusedId: f ? f.id : null };
}

export function previewBridge(args: Record<string, unknown>): unknown {
  const fn = (globalThis as unknown as Record<string, unknown>).__chromePreview;
  if (typeof fn !== 'function') {
    throw new PilotError('PREVIEW_UNAVAILABLE', 'globalThis.__chromePreview is not loaded in HS2 config');
  }
  const action = args.action as string;
  const payload: Record<string, unknown> = {
    version: 1,
    request_id: 'hs2p-' + Date.now() + '-' + Math.floor(Math.random() * 100000),
    instance_id: 'hs2-pilot',
    action: action,
  };
  if (action === 'open') {
    payload.uri = args.uri;
    if (args.source !== undefined) payload.source = args.source;
  }
  const result = (fn as (p: unknown) => unknown)(payload);
  if (result && typeof result === 'object' && (result as { accepted?: unknown }).accepted === false) {
    const reason = (result as { reason?: unknown }).reason;
    throw new PilotError('PREVIEW_REJECTED', typeof reason === 'string' && reason.length > 0 ? reason : 'preview bridge rejected request');
  }
  return result;
}

export function devScenario(args: Record<string, unknown>): Record<string, unknown> {
  const action = args.action as string;
  const params = (args.params || {}) as Record<string, unknown>;
  const g = globalThis as unknown as Record<string, unknown>;
  const st = (g.__hs2PilotDev || {}) as Record<string, unknown>;
  const mod = (g.__hs2PilotDevModule || null) as { testTrigger?: () => number; SCENARIO_CATALOG?: unknown } | null;
  if (action === 'discover') {
    const trig = mod && typeof mod.testTrigger === 'function' ? mod.testTrigger : (g.__hs2PilotTestTrigger as (() => number) | undefined);
    return {
      ok: true, runtimeId: st.runtimeId || null, buildId: st.buildId || null, ready: !!st.ready,
      hasTestTrigger: typeof trig === 'function',
      catalog: mod && mod.SCENARIO_CATALOG ? mod.SCENARIO_CATALOG : (st.scenarioCatalog || null),
      capabilities: st.capabilities || null,
    };
  }
  if (action === 'preflight') {
    return { ok: true, ready: !!st.ready, runtimeId: st.runtimeId || null, scenario: params.scenario || null };
  }
  if (action === 'act') {
    const sub = params.subAction as string;
    if (sub === 'hotkey-direct') {
      const fn = mod && typeof mod.testTrigger === 'function' ? mod.testTrigger : (g.__hs2PilotTestTrigger as (() => number) | undefined);
      if (typeof fn !== 'function') throw new PilotError('SCENARIO_TRIGGER_UNAVAILABLE', 'test bundle does not expose a direct hotkey test trigger');
      const count = fn.call(mod);
      return { ok: true, source: 'direct', count: count };
    }
    if (sub === 'hotkey-physical') {
      hs.eventtap.keyStroke(['ctrl', 'alt', 'shift'], 'p');
      return { ok: true, source: 'physical', sent: true };
    }
    if (sub === 'close-test-window') {
      const wid = requireInt(params.windowId, 'windowId', 1, 2147483647);
      const w = hs.window.forID(wid);
      if (!w) return { ok: false, closed: false, id: wid, reason: 'window_not_found' };
      const closed = w.close();
      return { ok: closed, closed: closed, id: wid };
    }
  }
  return { ok: true, action: action };
}

export function healthData(): Record<string, unknown> {
  const f = hs.window.focusedWindow();
  return {
    ipcListening: hs.ipc.isListening,
    accessibility: hs.permissions.checkAccessibility(),
    screenRecording: hs.permissions.checkScreenRecording(),
    notifications: hs.permissions.checkNotifications(),
    eventPosting: hs.permissions.checkEventPosting(),
    configDir: (hs as unknown as Record<string, unknown>).configDir || null,
    focusedWindowId: f ? f.id : null,
    screenCount: hs.screen.all().length,
  };
}
