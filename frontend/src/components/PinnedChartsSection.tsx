import React, { useEffect, useState } from 'react';
import { LineChart, Plus, X } from 'lucide-react';
import { apiFetch } from '../api';
import { MetricPoint, ServerNode } from '../types';
import { SparkChart } from './SparkChart';

export type MetricKey = 'cpu' | 'ram' | 'disk' | 'net' | 'disk_io' | 'load';

export interface PinnedChart {
  id: string;
  serverId: number;
  metric: MetricKey;
}

const STORAGE_KEY = 'infrapulse_pinned_charts';

const METRIC_META: Record<
  MetricKey,
  {
    label: string;
    unit: string;
    maxVal: number;
    color: string;
    extract: (p: Pick<MetricPoint, 'cpu_percent' | 'mem_percent' | 'disk_percent' | 'net_rx_mbps' | 'net_tx_mbps' | 'disk_read_mbps' | 'disk_write_mbps' | 'load_avg_1'>) => number;
  }
> = {
  cpu: {
    label: 'Загрузка CPU',
    unit: '%',
    maxVal: 100,
    color: '#22C55E',
    extract: (p) => p.cpu_percent,
  },
  ram: {
    label: 'Использование RAM',
    unit: '%',
    maxVal: 100,
    color: '#38BDF8',
    extract: (p) => p.mem_percent,
  },
  disk: {
    label: 'Занятость диска',
    unit: '%',
    maxVal: 100,
    color: '#F59E0B',
    extract: (p) => p.disk_percent,
  },
  net: {
    label: 'Сетевой трафик (RX+TX)',
    unit: 'МБ/с',
    maxVal: 10,
    color: '#A78BFA',
    extract: (p) => p.net_rx_mbps + p.net_tx_mbps,
  },
  disk_io: {
    label: 'Дисковый I/O',
    unit: 'МБ/с',
    maxVal: 20,
    color: '#FB923C',
    extract: (p) => p.disk_read_mbps + p.disk_write_mbps,
  },
  load: {
    label: 'Load Average (1m)',
    unit: '',
    maxVal: 4,
    color: '#34D399',
    extract: (p) => p.load_avg_1,
  },
};

export const PinnedChartsSection: React.FC<{ servers: ServerNode[] }> = ({ servers }) => {
  const [pinned, setPinned] = useState<PinnedChart[]>(() => {
    try {
      const raw = localStorage.getItem(STORAGE_KEY);
      return raw ? JSON.parse(raw) : [];
    } catch {
      return [];
    }
  });
  const [histories, setHistories] = useState<Record<number, MetricPoint[]>>({});
  const [showPicker, setShowPicker] = useState(false);
  const [pickServerId, setPickServerId] = useState<number>(servers[0]?.id ?? 0);
  const [pickMetric, setPickMetric] = useState<MetricKey>('cpu');

  useEffect(() => {
    localStorage.setItem(STORAGE_KEY, JSON.stringify(pinned));
  }, [pinned]);

  useEffect(() => {
    if (!pickServerId && servers.length > 0) {
      setPickServerId(servers[0].id);
    }
  }, [servers, pickServerId]);

  const uniqueServerIds = Array.from(new Set(pinned.map((p) => p.serverId))).filter((id) =>
    servers.some((s) => s.id === id)
  );

  useEffect(() => {
    if (uniqueServerIds.length === 0) return;

    const loadAll = async () => {
      const entries = await Promise.all(
        uniqueServerIds.map(async (id) => {
          const pts = await apiFetch<MetricPoint[]>(`/api/servers/${id}/metrics?limit=40`).catch(() => []);
          return [id, pts] as const;
        })
      );
      setHistories(Object.fromEntries(entries));
    };

    loadAll();
    const timer = setInterval(loadAll, 4000);
    return () => clearInterval(timer);
  }, [uniqueServerIds.join(',')]);

  const addChart = (e: React.FormEvent) => {
    e.preventDefault();
    if (!pickServerId) return;
    setPinned((prev) => [
      ...prev,
      { id: `${pickServerId}-${pickMetric}-${Date.now()}`, serverId: pickServerId, metric: pickMetric },
    ]);
    setShowPicker(false);
  };

  const removeChart = (id: string) => {
    setPinned((prev) => prev.filter((item) => item.id !== id));
  };

  return (
    <section className="space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2">
          <LineChart className="h-4 w-4 text-emerald-400" />
          <h3 className="text-sm font-semibold text-slate-200">Выборочные графики показателей</h3>
        </div>
        <button
          type="button"
          onClick={() => setShowPicker(true)}
          disabled={servers.length === 0}
          className="flex cursor-pointer items-center gap-1.5 rounded-lg border border-slate-600 bg-[#1B2336] px-3 py-1.5 text-xs font-medium text-slate-200 transition hover:border-emerald-500/50 hover:text-emerald-400 disabled:opacity-50"
        >
          <Plus className="h-3.5 w-3.5" />
          Добавить график
        </button>
      </div>

      {pinned.length === 0 ? (
        <div className="rounded-xl border border-dashed border-slate-700/80 bg-[#1B2336]/40 px-4 py-5 text-center text-xs text-slate-400">
          Закрепите любые графики (CPU, RAM, Диск, Сеть) с разных серверов для сравнения на одном экране.
        </div>
      ) : (
        <div className="grid gap-4 md:grid-cols-2 xl:grid-cols-3">
          {pinned.map((item) => {
            const srv = servers.find((s) => s.id === item.serverId);
            if (!srv) return null;
            const meta = METRIC_META[item.metric];
            const pts = histories[srv.id] ?? [];
            const series = pts.map((p) => meta.extract(p));
            if (srv.latest) {
              series.push(meta.extract(srv.latest));
            }
            const currentVal = srv.latest
              ? meta.extract(srv.latest)
              : series.length > 0
              ? series[series.length - 1]
              : null;

            return (
              <SparkChart
                key={item.id}
                title={`${srv.name} · ${meta.label}`}
                subtitle={`${srv.ip_address} (${srv.status})`}
                valueLabel={currentVal !== null ? `${currentVal.toFixed(1)}${meta.unit ? ' ' + meta.unit : ''}` : '—'}
                data={series}
                maxVal={meta.maxVal}
                color={meta.color}
                unit={meta.unit}
                onRemove={() => removeChart(item.id)}
              />
            );
          })}
        </div>
      )}

      {showPicker && (
        <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/60 p-4 backdrop-blur-sm">
          <div className="w-full max-w-md rounded-2xl border border-slate-700 bg-[#1B2336] p-6 shadow-2xl">
            <div className="mb-4 flex items-center justify-between">
              <h3 className="text-base font-semibold text-slate-100">Добавить график на главный экран</h3>
              <button
                type="button"
                onClick={() => setShowPicker(false)}
                className="cursor-pointer rounded p-1 text-slate-400 hover:bg-slate-700 hover:text-slate-100"
              >
                <X className="h-4 w-4" />
              </button>
            </div>

            <form onSubmit={addChart} className="space-y-4">
              <div>
                <label className="mb-1 block text-xs font-medium text-slate-300">Сервер</label>
                <select
                  value={pickServerId}
                  onChange={(e) => setPickServerId(Number(e.target.value))}
                  className="w-full rounded-lg border border-slate-600 bg-[#0F172A] px-3 py-2 text-sm text-slate-100"
                >
                  {servers.map((s) => (
                    <option key={s.id} value={s.id}>
                      {s.name} ({s.ip_address})
                    </option>
                  ))}
                </select>
              </div>

              <div>
                <label className="mb-1 block text-xs font-medium text-slate-300">Показатель (метрика)</label>
                <select
                  value={pickMetric}
                  onChange={(e) => setPickMetric(e.target.value as MetricKey)}
                  className="w-full rounded-lg border border-slate-600 bg-[#0F172A] px-3 py-2 text-sm text-slate-100"
                >
                  {(Object.keys(METRIC_META) as MetricKey[]).map((k) => (
                    <option key={k} value={k}>
                      {METRIC_META[k].label}
                    </option>
                  ))}
                </select>
              </div>

              <div className="flex justify-end gap-2 pt-2">
                <button
                  type="button"
                  onClick={() => setShowPicker(false)}
                  className="cursor-pointer rounded-lg border border-slate-600 px-4 py-2 text-xs text-slate-300 hover:bg-slate-800"
                >
                  Отмена
                </button>
                <button
                  type="submit"
                  className="cursor-pointer rounded-lg bg-[#22C55E] px-4 py-2 text-xs font-semibold text-slate-950 hover:bg-emerald-400"
                >
                  Добавить на экран
                </button>
              </div>
            </form>
          </div>
        </div>
      )}
    </section>
  );
};
