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

export const BUILD_ID = typeof __HS2PILOT_BUILD_ID__ === 'string' ? __HS2PILOT_BUILD_ID__ : 'unversioned';

function focusNextWindow(): boolean {
  const cur = hs.window.focusedWindow();
  const wins = hs.window.orderedWindows().filter((w: HSWindow) => w.isStandard && !w.isMinimized && !w.isFullscreen);
  if (wins.length === 0) return false;
  let next = wins[0];
  if (cur) {
    const idx = wins.findIndex((w: HSWindow) => w.id === cur.id);
    next = wins[(idx + 1) % wins.length];
  }
  return next.focus();
}

export function start(opts: { buildId?: string } = {}): { buildId: string; listeners: number } {
  const api = devAPI();
  const onPress = api.wrapCallback('focus-next-window', function () {
    const ok = focusNextWindow();
    api.markTriggered('focus-next-window', { source: 'physical', focusedAccepted: ok });
  });
  const hk = hs.hotkey.bind(['ctrl', 'alt', 'shift'], 'o', onPress);
  if (!hk) throw new Error('failed to bind hotkey for hotkey-focus');
  api.registerResource('hotkey', 'focus-next-window', 'ctrl-alt-shift-o focus next standard window', hk);
  return { buildId: opts.buildId || BUILD_ID, listeners: 1 };
}

export function stop(): void {
  devAPI().stopResources();
}
