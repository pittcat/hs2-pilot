export const PROTOCOL_VERSION = 1;

export interface ProtocolRequest {
  protocolVersion: number;
  requestId: string;
  op: string;
  args: Record<string, unknown>;
  bundleId?: string;
}

export interface ErrorBody {
  code: string;
  message: string;
  recovery?: string;
}

export interface ProtocolResponse {
  protocolVersion: number;
  requestId: string;
  bundleId: string;
  ok: boolean;
  data?: unknown;
  error?: ErrorBody;
}

export interface Rect {
  x: number;
  y: number;
  w: number;
  h: number;
}

export class PilotError extends Error {
  code: string;
  recovery?: string;

  constructor(code: string, message: string, recovery?: string) {
    super(message);
    this.code = code;
    this.recovery = recovery;
  }
}
