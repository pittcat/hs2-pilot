interface PendingNotify {
  notification: HSNotification;
  createdAt: number;
}

interface EnqueuePayload {
  item: { eventId: string; projectAlias?: string; windowId?: number; title?: string };
  url: string;
  token: string;
}

function makeController() {
  const pending: Record<string, PendingNotify> = {};
  const inFlight: Record<string, boolean> = {};
  let stopped = false;
  let activeConfig: { url: string; token: string } | null = null;

  const enqueue = (payload: EnqueuePayload): Record<string, unknown> => {
    if (stopped) return { queued: false, reason: 'module stopped' };
    const item = payload.item || ({} as EnqueuePayload['item']);
    if (!item.eventId || typeof item.eventId !== 'string') return { queued: false, reason: 'invalid eventId' };
    if (pending[item.eventId]) return { queued: true, duplicate: true };
    activeConfig = { url: payload.url, token: payload.token };
    const title = typeof item.title === 'string' && item.title.length > 0 ? item.title : ((item.projectAlias || 'Agent') + ' 完成');
    const perm = hs.permissions.checkNotifications();
    const n = hs.notify.create({
      title: title,
      subtitle: 'Hammerspoon 2 · hs2-pilot',
      body: '点击回到对应终端与 tmux 目标',
      sound: false,
      threadIdentifier: 'hs2-pilot-agent',
      userInfo: { eventId: item.eventId },
      callback: function (response: HSNotificationResponse) {
        if (response && response.actionIdentifier && response.actionIdentifier !== 'DEFAULT') return;
        const eventId = (response && response.userInfo && response.userInfo.eventId) ? String(response.userInfo.eventId) : item.eventId;
        if (inFlight[eventId] || stopped) return;
        inFlight[eventId] = true;
        const cfg = activeConfig;
        const clear = () => {
          delete inFlight[eventId];
          if (pending[eventId]) {
            try { pending[eventId].notification.withdraw(); } catch (_) {}
            delete pending[eventId];
          }
        };
        if (!cfg) { clear(); return; }
        hs.http.post(cfg.url.replace(/\/mcp$/, '') + '/v1/notify/clicked', JSON.stringify({ eventId: eventId }), {
          'Authorization': 'Bearer ' + cfg.token,
          'Content-Type': 'application/json',
        }).then(function () { clear(); }, function () { clear(); });
      },
    });
    if (!n) {
      return { queued: false, reason: 'hs.notify.create returned null', permission: perm };
    }
    pending[item.eventId] = { notification: n, createdAt: Date.now() };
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
