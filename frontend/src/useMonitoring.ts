import { useCallback, useEffect, useRef, useState } from 'react';
import { apiFetch, getStoredToken } from './api';
import type { AlertPage, ServerNode, TelemetryPayload } from './types';

const isSummary = (data: AlertPage) => Array.isArray(data?.items) && Number.isInteger(data.total);

function useResource<T>(path: string, valid: (data: T) => boolean) {
  const [data, setData] = useState<T>();
  const [failed, setFailed] = useState(false);
  const [loadedAt, setLoadedAt] = useState<Date>();
  const pending = useRef<AbortController | null>(null);
  const queued = useRef(false);
  const refresh = useCallback(async () => {
    // Let a slow response finish. Collapse a burst of socket events into one follow-up.
    if (pending.current) {
      queued.current = true;
      return;
    }
    const controller = new AbortController();
    pending.current = controller;
    do {
      queued.current = false;
      try {
        const result = await apiFetch<T>(path, { signal: AbortSignal.any([controller.signal, AbortSignal.timeout(15000)]) });
        if (controller.signal.aborted) return;
        if (!valid(result)) throw new Error('Неверный формат данных');
        setData(result);
        setFailed(false);
        setLoadedAt(new Date());
      } catch {
        if (controller.signal.aborted) return;
        setFailed(true);
      }
    } while (queued.current);
    pending.current = null;
  }, [path, valid]);
  useEffect(() => () => {
    pending.current?.abort();
    pending.current = null;
  }, []);
  return { data, setData, loadedAt, failed, refresh };
}

export const browserNotifyKey = (userId: number) => 'infrapulse_browser_notify_' + userId;

export function browserNotifyEnabled(userId: number): boolean {
  try { return localStorage.getItem(browserNotifyKey(userId)) === '1'; } catch { return false; }
}

export function useMonitoring(userId?: number) {
  const { data: servers, setData: setServers, failed: serverError, loadedAt: serverTime, refresh: refreshServers } =
    useResource<ServerNode[]>('/api/servers', Array.isArray);
  const { data: summary, failed: alertError, loadedAt: alertTime, refresh: refreshAlerts } =
    useResource<AlertPage>('/api/alerts?active=1&summary=1', isSummary);
  const [paused, setPaused] = useState(false);
  const [connection, setConnection] = useState<'connecting' | 'open' | 'lost'>('connecting');
  const [lastPacket, setLastPacket] = useState<Date>();
  const refresh = useCallback(() => {
    void refreshServers();
    void refreshAlerts();
  }, [refreshServers, refreshAlerts]);

  useEffect(() => {
    if (paused) return;
    if (serverError || alertError) {
      const timer = window.setInterval(() => {
        if (serverError) void refreshServers();
        if (alertError) void refreshAlerts();
      }, 10000);
      return () => clearInterval(timer);
    }
  }, [serverError, alertError, paused, refreshServers, refreshAlerts]);

  useEffect(() => {
    if (paused) return;
    let active = true;
    let retry: number | undefined;
    let socket: WebSocket | undefined;
    let attempt = 0;
    const connect = () => {
      const token = getStoredToken();
      if (!active || !token) return;
      const protocol = location.protocol === 'https:' ? 'wss:' : 'ws:';
      const ws = new WebSocket(protocol + '//' + location.host + '/ws/client?token=' + encodeURIComponent(token));
      socket = ws;
      ws.onopen = () => {
        if (!active) return;
        if (attempt > 0) refresh();
        attempt = 0;
        setConnection('open');
      };
      ws.onclose = () => {
        if (!active) return;
        if (getStoredToken() === token) void apiFetch('/api/auth/me').catch(() => {});
        setConnection('lost');
        retry = window.setTimeout(connect, Math.min(30000, 1000 * 2 ** attempt++));
      };
      ws.onmessage = ({ data }) => {
        if (!active) return;
        let msg;
        try { msg = JSON.parse(data); } catch { return; }
        if (!msg?.payload) return;
        if (msg.type === 'live_telemetry') {
          const t = msg.payload as TelemetryPayload & { status: ServerNode['status'] };
          setLastPacket(new Date());
          setServers(prev => prev?.map(s => s.id !== t.server_id || (s.latest && Date.parse(t.timestamp) < Date.parse(s.latest.timestamp)) ? s : {
            ...s, latest: t, is_connected: true, status: t.status ?? s.status,
            last_seen_at: t.timestamp, uptime_sec: t.uptime_sec,
          }));
        } else if (msg.type === 'server_status') {
          const { server_id, status, refresh } = msg.payload;
          if (refresh) { void refreshServers(); return; }
          setLastPacket(new Date());
          setServers(prev => prev?.map(s => s.id !== server_id ? s : {
            ...s, status, is_connected: status !== 'offline', latest: status === 'offline' ? undefined : s.latest,
          }));
        } else if (msg.type === 'live_alert') {
          void refreshAlerts();
          if (userId && msg.payload.message && typeof Notification !== 'undefined' &&
            Notification.permission === 'granted' && browserNotifyEnabled(userId)) {
            try { new Notification('InfraPulse', { body: msg.payload.message, tag: 'alert-' + (msg.payload.id ?? '') }); } catch { /* Ignored */ }
          }
        }
      };
    };
    setConnection('connecting');
    refresh();
    connect();
    return () => {
      active = false;
      clearTimeout(retry);
      socket?.close();
    };
  }, [paused, refresh, refreshServers, refreshAlerts, setServers, userId]);

  const lastUpdate = lastPacket && (!serverTime || lastPacket > serverTime) ? lastPacket : serverTime;
  return { servers, summary, paused, setPaused, connection, lastUpdate, serverError, alertError,
    serverTime, alertTime, refresh, refreshServers, refreshAlerts };
}
