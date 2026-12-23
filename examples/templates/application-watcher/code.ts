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
  const listener = function (app: HSApplication | null): void {
    api.markTriggered('app-launch-watcher', { source: 'script', bundleId: app ? app.bundleID : null, pid: app ? app.pid : 0 });
  };
  const wrapped = api.wrapCallback('app-launch-watcher', listener) as (app: HSApplication | null) => void;
  const handle = {
    stop: function (): void {
      hs.application.off('didLaunch', wrapped);
    },
  };
  hs.application.on('didLaunch', wrapped);
  api.registerResource('watcher', 'app-launch-watcher', 'hs.application didLaunch listener', handle);
  return { buildId: opts.buildId || BUILD_ID, listeners: 1 };
}

export function stop(): void {
  devAPI().stopResources();
}
