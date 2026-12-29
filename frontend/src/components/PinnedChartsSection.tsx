import React, { useEffect, useRef, useState } from 'react';
import { LineChart, Plus, X } from 'lucide-react';
import { apiFetch } from '../api';
import { MetricPoint, ServerNode, statusLabels } from '../types';
import { METRICS, type MetricKey } from './SparkChart';
import { ChartBoard } from './ChartBoard';
import { Dialog } from './Dialog';

export interface PinnedChart {
  id: string;
  serverId: number;
  metric: MetricKey;
}

const STORAGE_KEY = 'infrapulse_pinned_charts';
const metrics = Object.keys(METRICS) as MetricKey[];
type PickerMetric = MetricKey | 'traffic';

export function PinnedChartsSection({ servers, paused, loaded, userId, pinnedTraffic = [], onPinTraffic }: {
  servers: ServerNode[];
  paused: boolean;
  loaded: boolean;
  userId: number;
  pinnedTraffic?: number[];
  onPinTraffic?: (serverId: number) => void;
}) {
  const storageKey = STORAGE_KEY + '_' + userId;
  const [failed, setFailed] = useState(false);
  const [pinned, setPinned] = useState<PinnedChart[]>(() => {
    try {
      const raw = localStorage.getItem(storageKey) ?? localStorage.getItem(STORAGE_KEY);
      const data = raw && JSON.parse(raw);
      return Array.isArray(data) ? data.filter(item => item && Object.hasOwn(METRICS, item.metric)) : [];
    } catch {
      return [];
    }
  });
  const [histories, setHistories] = useState<Record<number, MetricPoint[]>>({});
  const [showPicker, setShowPicker] = useState(false);
  const [pickServerId, setPickServerId] = useState<number>(servers[0]?.id ?? 0);
  const [pickMetric, setPickMetric] = useState<PickerMetric>('cpu');
  const addedId = useRef<string | null>(null);
  const [saveFailed, setSaveFailed] = useState(false);

  useEffect(() => {
    try {
      localStorage.setItem(storageKey, JSON.stringify(pinned));
      setSaveFailed(false);
    } catch { setSaveFailed(true); }
    if (addedId.current) {
      document.getElementById('chart-' + addedId.current)?.scrollIntoView({ block: 'nearest' });
      addedId.current = null;
    }
  }, [pinned, storageKey]);

  useEffect(() => {
    if (servers.length && !servers.some(s => s.id === pickServerId)) {
      setPickServerId(servers[0].id);
    }
  }, [servers, pickServerId]);

  const uniqueServerIds = Array.from(new Set(pinned.map((p) => p.serverId))).filter((id) =>
    servers.some((s) => s.id === id)
  );

  useEffect(() => {
    if (uniqueServerIds.length === 0) return;

    const controller = new AbortController();
    let timer: number;
    const loadAll = async () => {
      const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(15000)]);
      const results = await Promise.allSettled(uniqueServerIds.map(async id => {
        const rows = await apiFetch<MetricPoint[]>('/api/servers/' + id + '/metrics?limit=40', { signal });
        return [id, rows] as const;
      }));
      if (controller.signal.aborted) return;
      setFailed(results.some(item => item.status === 'rejected'));
      setHistories(prev => ({ ...prev, ...Object.fromEntries(results.flatMap(r => r.status === 'fulfilled' ? [r.value] : [])) }));
      if (!paused) timer = window.setTimeout(loadAll, 4000);
    };
    void loadAll();
    return () => { controller.abort(); clearTimeout(timer); };
  }, [uniqueServerIds.join(','), paused]);

  const isPinned = (serverId: number, metric: MetricKey) =>
    pinned.some(item => item.serverId === serverId && item.metric === metric);

  const selectServer = (serverId: number) => {
    setPickServerId(serverId);
    setPickMetric(metrics.find(metric => !isPinned(serverId, metric)) ?? 'cpu');
  };

  const addChart = (e: React.FormEvent) => {
    e.preventDefault();
    if (!pickServerId) return;
    if (pickMetric === 'traffic') {
      onPinTraffic?.(pickServerId);
      setShowPicker(false);
      return;
    }
    const id = `${pickServerId}-${pickMetric}-${Date.now()}`;
    addedId.current = id;
    setPinned(prev => [...prev, { id, serverId: pickServerId, metric: pickMetric }]);
    setShowPicker(false);
  };
  const alreadyPinned = pickMetric === 'traffic'
    ? pinnedTraffic.includes(pickServerId)
    : isPinned(pickServerId, pickMetric);

  const removeChart = (id: string) => {
    setPinned((prev) => prev.filter((item) => item.id !== id));
  };

  if (!loaded || !servers.length) return null;
  const charts = pinned.flatMap(item => {
    const srv = servers.find(s => s.id === item.serverId);
    if (!srv) return [];
    const live = srv.status !== 'offline' && srv.latest;
    return [{
      id: item.id, metric: item.metric, serverName: srv.name,
      subtitle: srv.ip_address + ' · ' + statusLabels[srv.status] + (srv.status === 'offline' ? ' · Архив' : ''),
      history: histories[srv.id] ?? [], current: live ? METRICS[item.metric].value(live) : undefined,
      onRemove: () => removeChart(item.id),
    }];
  });
  return (
    <>
      {saveFailed && <p role="alert" className="data-error">Браузер не сохранил закреплённые графики.</p>}
      {failed && uniqueServerIds.length > 0 && <div role="alert" className="data-error">Не все графики обновились. Показаны последние доступные данные.</div>}
      <ChartBoard storageKey={storageKey + '_layout'} charts={charts}
        title={<><LineChart /> Закреплённые графики ({charts.length})</>}>
        <button className="soft-btn" onClick={() => { selectServer(pickServerId || servers[0].id); setShowPicker(true); }}>
          <Plus />Закрепить график
        </button>
      </ChartBoard>
      {showPicker && (
        <Dialog label="Закрепить график" onClose={() => setShowPicker(false)}>
          <div className="card-modal w-full max-w-md rounded-xl border border-[var(--border-strong)] bg-[var(--bg-surface)] p-6">
            <div className="mb-4 flex items-center justify-between">
              <h3 className="text-base font-semibold text-[var(--text-primary)]">Закрепить график</h3>
              <button
                type="button"
                onClick={() => setShowPicker(false)}
                aria-label="Закрыть окно"
                className="flex h-8 w-8 cursor-pointer items-center justify-center rounded-md text-[var(--text-secondary)] hover:bg-[var(--bg-muted)] hover:text-[var(--text-primary)]"
              >
                <X className="h-4 w-4" />
              </button>
            </div>

            <form onSubmit={addChart} className="space-y-4">
              <div>
                <label htmlFor="pin-server" className="mb-1.5 block text-[13px] font-medium text-[var(--text-secondary)]">Сервер</label>
                <select id="pin-server"
                  value={pickServerId}
                  onChange={(e) => selectServer(Number(e.target.value))}
                  className="w-full rounded-lg border border-[var(--border-strong)] bg-[var(--bg-inset)] px-3 py-2 text-sm text-[var(--text-primary)]"
                >
                  {servers.map((s) => (
                    <option key={s.id} value={s.id}>
                      {s.name} ({s.ip_address})
                    </option>
                  ))}
                </select>
              </div>

              <div>
                <label htmlFor="pin-metric" className="mb-1.5 block text-[13px] font-medium text-[var(--text-secondary)]">
                  Показатель (метрика)
                </label>
                <select id="pin-metric"
                  value={pickMetric}
                  onChange={(e) => setPickMetric(e.target.value as PickerMetric)}
                  className="w-full rounded-lg border border-[var(--border-strong)] bg-[var(--bg-inset)] px-3 py-2 text-sm text-[var(--text-primary)]"
                >
                  {metrics.map((k) => (
                    <option key={k} value={k}>
                      {METRICS[k].label}{isPinned(pickServerId, k) && ' · уже закреплено'}
                    </option>
                  ))}
                  {onPinTraffic && (
                    <option value="traffic">
                      Исходящий трафик по IP{pinnedTraffic.includes(pickServerId) && ' · уже закреплено'}
                    </option>
                  )}
                </select>
              </div>

              <div className="flex justify-end gap-2 pt-2">
                <button
                  type="button"
                  onClick={() => setShowPicker(false)}
                  className="cursor-pointer rounded-lg border border-[var(--border-strong)] px-4 py-2 text-sm text-[var(--text-secondary)] hover:bg-[var(--bg-muted)]"
                >
                  Отмена
                </button>
                <button
                  type="submit"
                  disabled={pickMetric === 'traffic' && alreadyPinned}
                  className="cursor-pointer rounded-lg bg-[var(--accent)] px-4 py-2 text-sm font-semibold text-[var(--accent-fg)] hover:bg-[var(--accent-hover)] disabled:opacity-50"
                >
                  {pickMetric === 'traffic'
                    ? alreadyPinned ? 'Уже закреплено' : 'Закрепить'
                    : alreadyPinned ? 'Добавить ещё' : 'Закрепить'}
                </button>
              </div>
            </form>
          </div>
        </Dialog>
      )}
    </>
  );
};
