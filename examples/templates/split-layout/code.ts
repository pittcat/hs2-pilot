declare const __HS2PILOT_BUILD_ID__: string;

interface DevAPI {
  registerResource(kind: string, id: string, description: string, handle: unknown): unknown;
  markTriggered(id: string, data?: Record<string, unknown>): boolean;
  wrapCallback(resourceId: string, fn: (...args: any[]) => any): (...args: any[]) => any;
  stopResources(): boolean;
}

function devAPI(): DevAPI {
  return (globalThis as unknown as Record<string, unknown>).__hs2PilotDevAPI as DevAPI;
}

interface FrameVal { x: number; y: number; w: number; h: number; }

let saved: { leftId: number; rightId: number; left: FrameVal; right: FrameVal } | null = null;

function rectOut(f: HSRect): FrameVal {
  return { x: f.x, y: f.y, w: f.w, h: f.h };
}

export function applySplit(leftId: number, rightId: number, ratio?: number): boolean {
  const left = hs.window.forID(leftId);
  const right = hs.window.forID(rightId);
  if (!left || !right || leftId === rightId) return false;
  const sc = left.screen;
  if (!sc) return false;
  const area = sc.frame;
  const lf = left.frame;
  const rf = right.frame;
  if (!lf || !rf) return false;
  saved = { leftId: leftId, rightId: rightId, left: rectOut(lf), right: rectOut(rf) };
  const r = ratio || 0.5;
  const lw = Math.round(area.w * r);
  const okL = left.moveAndResize(new HSRect(area.x, area.y, lw, area.h), 0);
  const okR = right.moveAndResize(new HSRect(area.x + lw, area.y, area.w - lw, area.h), 0);
  left.focus();
  return okL && okR;
}

export function restoreOriginalFrames(): boolean {
  if (!saved) return false;
  const s = saved;
  const left = hs.window.forID(s.leftId);
  const right = hs.window.forID(s.rightId);
  if (!left || !right) return false;
  const okL = left.moveAndResize(new HSRect(s.left.x, s.left.y, s.left.w, s.left.h), 0);
  const okR = right.moveAndResize(new HSRect(s.right.x, s.right.y, s.right.w, s.right.h), 0);
  saved = null;
  return okL && okR;
}

export const BUILD_ID = typeof __HS2PILOT_BUILD_ID__ === 'string' ? __HS2PILOT_BUILD_ID__ : 'unversioned';

export function start(opts: { buildId?: string } = {}): { buildId: string; listeners: number } {
  const api = devAPI();
  const onPress = api.wrapCallback('split-toggle', function () {
    let ok = false;
    if (saved) {
      ok = restoreOriginalFrames();
    } else {
      const focused = hs.window.focusedWindow();
      const wins = hs.window.orderedWindows().filter((w: HSWindow) => w.isStandard && !w.isMinimized && !w.isFullscreen);
      if (wins.length >= 2) {
        const first = focused && wins.some((w: HSWindow) => w.id === focused.id) ? focused : wins[0];
        const second = wins.find((w: HSWindow) => w.id !== first.id) || wins[1];
        ok = applySplit(first.id, second.id, 0.5);
      }
    }
    api.markTriggered('split-toggle', { source: 'physical', ok: ok });
  });
  const hk = hs.hotkey.bind(['ctrl', 'alt', 'shift'], 'l', onPress);
  if (!hk) throw new Error('failed to bind hotkey for split-layout');
  api.registerResource('hotkey', 'split-toggle', 'ctrl-alt-shift-l toggle two-window split', hk);
  return { buildId: opts.buildId || BUILD_ID, listeners: 1 };
}

export function stop(): void {
  devAPI().stopResources();
}
