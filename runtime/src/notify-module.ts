interface PendingNotify {
  notification: HSNotification;
  createdAt: number;
  callback: (response: HSNotificationResponse) => void;
}

interface EnqueuePayload {
  item: { eventId: string; projectAlias?: string; windowId?: number; title?: string };
  url: string;
  token: string;
}

interface CallbackDiagnostic {
  eventId: string;
  actionCategory: string;
  at: number;
  responseStatus: string | number;
}

function makeController() {
  const pending: Record<string, PendingNotify> = {};
  const inFlight: Record<string, boolean> = {};
  const callbacks: CallbackDiagnostic[] = [];
  let stopped = false;
  let activeConfig: { url: string; token: string } | null = null;

  const record = (entry: CallbackDiagnostic): void => {
    callbacks.push(entry);
    if (callbacks.length > 16) callbacks.shift();
  };

  const enqueue = (payload: EnqueuePayload): Record<string, unknown> => {
    if (stopped) return { queued: false, reason: 'module stopped' };
    const item = payload.item || ({} as EnqueuePayload['item']);
    if (!item.eventId || typeof item.eventId !== 'string') return { queued: false, reason: 'invalid eventId' };
    if (pending[item.eventId]) return { queued: true, duplicate: true };
    activeConfig = { url: payload.url, token: payload.token };
    const title = typeof item.title === 'string' && item.title.length > 0 ? item.title : ((item.projectAlias || 'Agent') + ' 完成');
    const perm = hs.permissions.checkNotifications();
    const onResponse = (response: HSNotificationResponse): void => {
      const rawAction = response && response.actionIdentifier ? String(response.actionIdentifier) : 'DEFAULT';
      const defaultAction = rawAction === 'DEFAULT';
      const eventId = (response && response.userInfo && response.userInfo.eventId) ? String(response.userInfo.eventId) : item.eventId;
      const diag: CallbackDiagnostic = { eventId: eventId, actionCategory: defaultAction ? 'default' : 'non_default', at: Date.now(), responseStatus: 'pending' };
      if (!defaultAction) {
        diag.responseStatus = 'ignored_non_default';
        record(diag);
        return;
      }
      if (inFlight[eventId] || stopped) {
        diag.responseStatus = 'ignored_duplicate_or_stopped';
        record(diag);
        return;
      }
      inFlight[eventId] = true;
      record(diag);
      const cfg = activeConfig;
      const clear = () => {
        delete inFlight[eventId];
        if (pending[eventId]) {
          try { pending[eventId].notification.withdraw(); } catch (_) {}
          delete pending[eventId];
        }
      };
      if (!cfg) { diag.responseStatus = 'no_config'; clear(); return; }
      hs.http.post(cfg.url.replace(/\/mcp$/, '') + '/v1/notify/clicked', JSON.stringify({ eventId: eventId }), {
        'Authorization': 'Bearer ' + cfg.token,
        'Content-Type': 'application/json',
      }).then(function (resp: { status?: number }) {
        diag.responseStatus = resp && typeof resp.status === 'number' ? resp.status : 'unknown';
        clear();
      }, function () { diag.responseStatus = 'network_error'; clear(); });
    };
    const n = hs.notify.create({
      title: title,
      subtitle: 'Hammerspoon 2 · hs2-pilot',
      body: '点击回到对应终端与 tmux 目标',
      sound: false,
      threadIdentifier: 'hs2-pilot-agent',
      userInfo: { eventId: item.eventId },
      callback: onResponse,
    });
    if (!n) {
      return { queued: false, reason: 'hs.notify.create returned null', permission: perm };
    }
    pending[item.eventId] = { notification: n, createdAt: Date.now(), callback: onResponse };
    n.send();
    const keys = Object.keys(pending);
    if (keys.length > 200) {
      const oldest = keys[0];
      try { pending[oldest].notification.withdraw(); } catch (_) {}
      delete pending[oldest];
    }
    return { queued: true, permission: perm, pendingCount: Object.keys(pending).length };
  };

  return {
    enqueue: enqueue,
    invokeCallbackForTest: function (eventId: string, actionIdentifier?: string): Record<string, unknown> {
      if (stopped) return { invoked: false, reason: 'module stopped' };
      const p = pending[eventId];
      if (!p) return { invoked: false, reason: 'not pending' };
      const action = actionIdentifier || 'DEFAULT';
      p.callback({ actionIdentifier: action, userInfo: { eventId: eventId } } as unknown as HSNotificationResponse);
      return { invoked: true };
    },
    diagnostics: function () {
      const ids = Object.keys(pending);
      return { stopped: stopped, pendingCount: ids.length, pendingEventIds: ids, callbacks: callbacks.slice() };
    },
    stop: function () {
      stopped = true;
      for (const k of Object.keys(pending)) {
        try { pending[k].notification.withdraw(); } catch (_) {}
        delete pending[k];
      }
      delete (globalThis as unknown as Record<string, unknown>).__hs2PilotNotify;
      return true;
    },
  };
}

export function start(): { started: boolean } {
  const g = globalThis as unknown as Record<string, unknown>;
  const prev = g.__hs2PilotNotify as { stop?: () => void } | undefined;
  if (prev && typeof prev.stop === 'function') {
    try { prev.stop(); } catch (_) {}
  }
  g.__hs2PilotNotify = makeController();
  return { started: true };
}
