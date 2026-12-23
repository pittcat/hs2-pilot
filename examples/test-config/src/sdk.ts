export type ResourceKind = 'hotkey' | 'watcher' | 'timer';

export interface SDKResourceInfo {
  id: string;
  kind: string;
  description: string;
  registeredAt: number;
  triggerCount: number;
  lastTriggeredAt: number | null;
  active: boolean;
}

interface DevAPIBridge {
  registerResource(kind: ResourceKind, id: string, description: string, handle: unknown): unknown;
  markTriggered(id: string, data?: Record<string, unknown>): boolean;
  stopResources(): boolean;
  emit(type: string, name: string, data?: unknown, source?: string, extra?: Record<string, unknown>): unknown;
  wrapCallback(resourceId: string, fn: (...args: never[]) => unknown): (...args: never[]) => unknown;
  log(level: string, stage: string, message: string, data?: unknown, stack?: string[] | null, extra?: Record<string, unknown>): unknown;
}

function bridge(): DevAPIBridge {
  const g = globalThis as unknown as Record<string, unknown>;
  const api = g.__hs2PilotDevAPI as DevAPIBridge | undefined;
  if (!api || typeof api.registerResource !== 'function') {
    throw new Error('hs2-pilot dev bootstrap SDK bridge is not available; run inside isolated dev test init.js');
  }
  return api;
}

export interface DevSDK {
  register<T>(kind: ResourceKind, id: string, description: string, handle: T): T;
  markTriggered(id: string, data?: Record<string, unknown>): boolean;
  emit(type: string, name: string, data?: unknown): unknown;
  stop(): void;
  wrap<A extends unknown[]>(resourceId: string, fn: (...args: A) => unknown): (...args: A) => unknown;
}

export const sdk: DevSDK = {
  register<T>(kind: ResourceKind, id: string, description: string, handle: T): T {
    bridge().registerResource(kind, id, description, handle);
    return handle;
  },
  markTriggered(id: string, data?: Record<string, unknown>): boolean {
    return bridge().markTriggered(id, data);
  },
  emit(type: string, name: string, data?: unknown): unknown {
    return bridge().emit(type, name, data === undefined ? null : data, 'script');
  },
  stop(): void {
    bridge().stopResources();
  },
  wrap<A extends unknown[]>(resourceId: string, fn: (...args: A) => unknown): (...args: A) => unknown {
    const wrapped = bridge().wrapCallback(resourceId, fn as unknown as (...args: never[]) => unknown);
    return wrapped as unknown as (...args: A) => unknown;
  },
};
