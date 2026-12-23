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

export function start(opts: { buildId?: string } = {}): { buildId: string; listeners: number } {
  const api = devAPI();
  const filter = hs.windowfilter.create((w: HSWindow) => w.isStandard);
  if (!filter) throw new Error('failed to create window filter for window-watcher');
  const listener = function (win: HSWindow | null, _appName: string | null, event: string): void {
    api.markTriggered('window-created-watcher', { source: 'script', windowId: win ? win.id : 0, event: event });
  };
  const wrapped = api.wrapCallback('window-created-watcher', listener) as (win: HSWindow | null, appName: string | null, event: string) => void;
  const handle = {
    stop: function (): void {
      filter.off('windowCreated', wrapped);
      filter.pause();
    },
  };
  filter.on('windowCreated', wrapped);
  api.registerResource('watcher', 'window-created-watcher', 'windowfilter windowCreated listener', handle);
  return { buildId: opts.buildId || BUILD_ID, listeners: 1 };
}

export function stop(): void {
  devAPI().stopResources();
}
