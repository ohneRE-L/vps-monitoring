import React, { useEffect, useState } from 'react';
import { ArrowLeft, Plus, Terminal, FolderOpen, CheckCircle2, XCircle, Clock, Trash2, RefreshCw, ArrowUpRight } from 'lucide-react';
import { AuthUser, AvailabilityReport, MetricPoint, NetworkCheck, ServerNode } from '../types';
import { apiFetch, formatBytes, formatUptime } from '../api';
import { AlertRules } from './AlertRules';
import { Incident } from './Incident';
import { METRICS } from './SparkChart';
import { ChartBoard } from './ChartBoard';
import { OutgoingTraffic, readPinnedTraffic, writePinnedTraffic } from './OutgoingTraffic';

interface ServerDetailViewProps {
  user: AuthUser;
  server: ServerNode;
  paused: boolean;
  onBack: () => void;
  onOpenTerminal: () => void;
  onOpenFiles: () => void;
}

export const ServerDetailView: React.FC<ServerDetailViewProps> = ({
  user,
  server,
  paused,
  onBack,
  onOpenTerminal,
  onOpenFiles,
}) => {
  const [history, setHistory] = useState<MetricPoint[]>([]);
  const [period, setPeriod] = useState<'15m' | '1h' | '6h' | '24h'>('15m');
  const [checks, setChecks] = useState<NetworkCheck[]>([]);
  const [checkType, setCheckType] = useState<'tcp' | 'http' | 'icmp' | 'service'>('tcp');
  const [checkTarget, setCheckTarget] = useState(server.ip_address);
  const [checkPort, setCheckPort] = useState('80');

  const [refresh, setRefresh] = useState(0);
  const [metricsFailed, setMetricsFailed] = useState(false);
  const [checksFailed, setChecksFailed] = useState(false);
  const [error, setError] = useState('');
  const [trafficPinned, setTrafficPinned] = useState(() => readPinnedTraffic(user.id).includes(server.id));
  const [availDays, setAvailDays] = useState<7 | 30>(7);
  const [availability, setAvailability] = useState<AvailabilityReport>();
  const [availFailed, setAvailFailed] = useState(false);
  const hasSample = Boolean(server.latest);
  const [openIncident, setOpenIncident] = useState<number>();
  const loadData = () => setRefresh(n => n+1);

  useEffect(() => {
    const controller = new AbortController();
    setAvailFailed(false);
    setAvailability(undefined);
    let timer: number;
    const load = async () => {
      try {
        const data = await apiFetch<AvailabilityReport>(`/api/servers/${server.id}/availability?days=${availDays}`, { signal: controller.signal });
        if (controller.signal.aborted) return;
        setAvailability(data);
        setAvailFailed(false);
      } catch {
        if (!controller.signal.aborted) setAvailFailed(true);
      }
      if (!paused && !controller.signal.aborted) timer = window.setTimeout(load, 60_000);
    };
    void load();
    return () => { controller.abort(); window.clearTimeout(timer); };
  }, [server.id, server.status, hasSample, availDays, refresh, paused]);

  const toggleTrafficPin = () => {
    const current = readPinnedTraffic(user.id);
    const next = current.includes(server.id)
      ? current.filter(id => id !== server.id)
      : [...current, server.id];
    if (!writePinnedTraffic(user.id, next)) {
      setError('Браузер не сохранил закреплённый блок трафика.');
      return;
    }
    setError('');
    setTrafficPinned(next.includes(server.id));
  };

  useEffect(() => { setHistory([]); }, [server.id, period]);
  useEffect(() => {
    const controller = new AbortController();
    const base = '/api/servers/' + server.id;
    let timer: number;
    const load = async () => {
      const options = { signal: AbortSignal.any([controller.signal, AbortSignal.timeout(15000)]) };
      await Promise.allSettled([
        apiFetch<MetricPoint[]>(base + '/metrics?period=' + period, options).then(rows => {
          if (!controller.signal.aborted) { setHistory(rows); setMetricsFailed(false); }
        }).catch(() => { if (!controller.signal.aborted) setMetricsFailed(true); }),
        apiFetch<NetworkCheck[]>(base + '/checks', options).then(rows => {
          if (!controller.signal.aborted) { setChecks(rows); setChecksFailed(false); }
        }).catch(() => { if (!controller.signal.aborted) setChecksFailed(true); }),
      ]);
      if (!paused && !controller.signal.aborted) timer = window.setTimeout(load, 4000);
    };
    void load();
    return () => { controller.abort(); clearTimeout(timer); };
  }, [server.id, period, paused, refresh]);

  const addCheck = async (e: React.FormEvent) => {
    e.preventDefault();
    await apiFetch(`/api/servers/${server.id}/checks`, {
      method: 'POST',
      body: JSON.stringify({
        check_type: checkType,
        target: checkTarget,
        port: parseInt(checkPort, 10) || 0,
      }),
    });
    loadData();
  };

  const deleteCheck = async (checkId: number) => {
    await apiFetch(`/api/checks/${checkId}`, { method: 'DELETE' });
    loadData();
  };

  const [runningChecks, setRunningChecks] = useState(false);
  const runChecksNow = async () => {
    setError('');
    setRunningChecks(true);
    try {
      await apiFetch(`/api/servers/${server.id}/checks/run`, { method: 'POST' });
      await loadData();
    } catch { setError('Не удалось выполнить проверки'); } finally {
      setRunningChecks(false);
    }
  };

  const t = server.status === 'offline' ? undefined : server.latest;
  const seconds = { '15m': 900, '1h': 3600, '6h': 21600, '24h': 86400 }[period];

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div className="flex min-w-0 flex-wrap items-center gap-3 [overflow-wrap:anywhere]">
          <button
            onClick={onBack}
            className="flex min-h-10 shrink-0 cursor-pointer items-center gap-1.5 whitespace-nowrap rounded-lg border border-[var(--border-strong)] bg-[var(--bg-surface)] px-3 py-2 text-sm text-[var(--text-secondary)] transition-colors hover:bg-[var(--bg-muted)] hover:text-[var(--text-primary)]"
          >
            <ArrowLeft className="h-4 w-4" />
            Назад
          </button>
          <div>
            <h1 className="text-[22px] font-semibold tracking-tight text-[var(--text-primary)]">{server.name}</h1>
            <p className="font-mono text-[13px] text-[var(--text-muted)]">
              {server.hostname || '—'} · {server.ip_address} · {server.os_name} {server.os_version} · Агент v
              {server.agent_ver || '1.0.0'}
            </p>
          </div>
        </div>

        {user.role !== 'Viewer' && (
          <div className="flex flex-wrap items-center gap-2">
            <a href="#outgoing-traffic" className="soft-btn min-h-10 text-sm">
              <ArrowUpRight className="text-[var(--accent-text)]" />
              Трафик
            </a>
            <button
              onClick={onOpenTerminal}
              className="flex min-h-10 cursor-pointer items-center gap-2 rounded-lg border border-[var(--border-strong)] bg-[var(--bg-surface)] px-3.5 py-2 text-sm font-medium text-[var(--text-primary)] transition-colors hover:border-[var(--accent-border)]"
            >
              <Terminal className="h-4 w-4 text-[var(--accent-text)]" />
              Веб-консоль
            </button>
            <button
              onClick={onOpenFiles}
              className="flex min-h-10 cursor-pointer items-center gap-2 rounded-lg border border-[var(--border-strong)] bg-[var(--bg-surface)] px-3.5 py-2 text-sm font-medium text-[var(--text-primary)] transition-colors hover:border-[var(--accent-border)]"
            >
              <FolderOpen className="h-4 w-4 text-[var(--accent-text)]" />
              Файловый менеджер
            </button>
          </div>
        )}
      </div>

      {server.status === 'offline' && <p className="data-error">{checks.some(c=>c.status==='ok' && c.check_type!=='service') ? 'Внешняя проверка прошла. Нет свежих данных от агента.' : 'Нет связи с агентом.'} На графиках архивные данные.
        {server.last_seen_at && ' Последний отклик ' + new Date(server.last_seen_at).toLocaleString('ru-RU')}</p>}
      {metricsFailed && <p role="alert" className="data-error">Не удалось обновить историю. <button onClick={loadData}>Повторить</button></p>}
      {checksFailed && <p role="alert" className="data-error">Результаты проверок недоступны. <button onClick={loadData}>Повторить</button></p>}
      {error && <p role="alert" className="data-error">{error}</p>}
      {/* System Summary Strip */}
      <div className="grid grid-cols-2 divide-y divide-[var(--border-subtle)] rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-surface)] sm:grid-cols-4 sm:divide-x sm:divide-y-0">
        <div className="px-4 py-3.5">
          <div className="text-[13px] text-[var(--text-secondary)]">Нагрузка (1/5/15 мин)</div>
          <div className="mt-1 text-base font-semibold tabular-nums text-[var(--text-primary)]">
            {t ? `${t.load_avg_1.toFixed(2)} / ${t.load_avg_5.toFixed(2)} / ${t.load_avg_15.toFixed(2)}` : '—'}
          </div>
        </div>
        <div className="px-4 py-3.5">
          <div className="text-[13px] text-[var(--text-secondary)]">Время работы</div>
          <div className="mt-1 text-base font-semibold tabular-nums text-[var(--text-primary)]">
            {t ? formatUptime(t.uptime_sec) : '—'}
          </div>
        </div>
        <div className="px-4 py-3.5">
          <div className="text-[13px] text-[var(--text-secondary)]">Процессы</div>
          <div className="mt-1 text-base font-semibold tabular-nums text-[var(--text-primary)]">
            {t?.process_count ?? '—'}
          </div>
        </div>
        <div className="px-4 py-3.5">
          <div className="text-[13px] text-[var(--text-secondary)]">Подкачка</div>
          <div className="mt-1 text-base font-semibold tabular-nums text-[var(--text-primary)]">
            {t ? `${Math.round(t.swap_used_mb)} / ${Math.round(t.swap_total_mb)} МБ` : '—'}
          </div>
        </div>
      </div>

      {t?.agent_mem_mb != null && <div className="flex flex-wrap gap-x-5 gap-y-1 text-sm tabular-nums text-[var(--text-secondary)]">
        <strong>Агент</strong><span>CPU {t.agent_cpu_percent?.toFixed(2)}%</span><span>RAM {t.agent_mem_mb.toFixed(1)} МБ</span>
        <span>В буфере {t.buffered_samples} из 512</span><span>Потеряно {t.dropped_samples}</span>
        {t.mem_available_mb != null && <span>Доступно памяти {(t.mem_available_mb / 1024).toFixed(1)} ГБ</span>}
      </div>}
      {/* Telemetry Charts + Period Selector */}
      <ChartBoard title="Графики телеметрии" storageKey={'infrapulse_detail_layout_' + user.id}
        charts={(['cpu', 'ram', 'net', 'disk_io'] as const).map(metric => ({
          id: metric, metric, history, period: seconds, current: t ? METRICS[metric].value(t) : undefined,
        }))}>
        <div
          role="radiogroup"
          aria-label="Период выборки"
          className="inline-flex flex-wrap rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-inset)] p-0.5 text-[13px]"
        >
          {(
            [
              ['15m', '15 мин'],
              ['1h', '1 час'],
              ['6h', '6 часов'],
              ['24h', '24 часа'],
            ] as const
          ).map(([val, label]) => (
            <button
              key={val}
              type="button"
              role="radio"
              aria-checked={period === val}
              onClick={() => setPeriod(val)}
              className={`cursor-pointer rounded-md px-2 sm:px-3 py-1.5 transition-colors ${
                period === val
                  ? 'bg-[var(--bg-surface)] font-semibold text-[var(--accent-text)] shadow-xs'
                  : 'text-[var(--text-secondary)] hover:text-[var(--text-primary)]'
              }`}
            >
              {label}
            </button>
          ))}
        </div>
      </ChartBoard>

      {user.role !== 'Viewer' && (
        <OutgoingTraffic
          serverId={server.id}
          offline={server.status === 'offline'}
          paused={paused}
          pinned={trafficPinned}
          onTogglePin={toggleTrafficPin}
        />
      )}

      {user.role === 'Administrator' && <AlertRules serverId={server.id} />}
      {/* Per-Core CPU & Disk Partitions */}
      {((t?.per_core_cpu && t.per_core_cpu.length > 0) || (t?.disks && t.disks.length > 0)) && (
        <div className="grid gap-4 md:grid-cols-2">
          {t?.per_core_cpu && t.per_core_cpu.length > 0 && (
            <section className="rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-surface)] p-5">
              <h2 className="mb-3 text-base font-semibold text-[var(--text-primary)]">
                Поядерная загрузка CPU ({t.per_core_cpu.length})
              </h2>
              <div className="grid grid-cols-2 gap-x-5 gap-y-3 sm:grid-cols-3 lg:grid-cols-2 xl:grid-cols-3">
                {t.per_core_cpu.map((val, idx) => {
                  const barColor =
                    val > 90
                      ? 'var(--status-err-solid)'
                      : val > 75
                      ? 'var(--status-warn-solid)'
                      : 'var(--chart-cpu)';
                  return (
                    <div key={idx} className="min-w-0">
                      <div className="mb-1 flex items-center justify-between gap-2 text-[13px] tabular-nums">
                        <span className="whitespace-nowrap text-[var(--text-secondary)]">Ядро {idx}</span>
                        <span className="whitespace-nowrap font-medium text-[var(--text-primary)]">
                          {val.toFixed(1)}%
                        </span>
                      </div>
                      <div className="h-1.5 overflow-hidden rounded-full bg-[var(--bg-inset)]">
                        <div
                          className="h-full rounded-full"
                          style={{ width: `${Math.min(100, Math.max(0, val))}%`, backgroundColor: barColor }}
                        />
                      </div>
                    </div>
                  );
                })}
              </div>
            </section>
          )}

          {t?.disks && t.disks.length > 0 && (
            <section className="rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-surface)] p-5">
              <h2 className="mb-3 text-base font-semibold text-[var(--text-primary)]">Разделы дисков</h2>
              <div className="space-y-3">
                {t.disks.map((d) => {
                  const barColor =
                    d.used_percent > 90
                      ? 'var(--status-err-solid)'
                      : d.used_percent > 75
                      ? 'var(--status-warn-solid)'
                      : 'var(--chart-ram)';
                  return (
                    <div key={d.mountpoint}>
                      <div className="mb-1 flex justify-between text-[13px] tabular-nums">
                        <span className="font-mono text-[var(--text-primary)]">{d.mountpoint}</span>
                        <span className="text-[var(--text-secondary)]">
                        {d.used_gb.toFixed(1)} / {d.total_gb.toFixed(1)} ГБ ({d.used_percent.toFixed(1)}%)
                        </span>
                      </div>
                      {d.free_bytes != null && <p className="mb-1 text-right text-xs text-[var(--text-muted)]">Свободно {formatBytes(d.free_bytes)}</p>}
                      <div className="h-1.5 overflow-hidden rounded-full bg-[var(--bg-inset)]">
                        <div
                          className="h-full rounded-full"
                          style={{ width: `${Math.min(100, Math.max(0, d.used_percent))}%`, backgroundColor: barColor }}
                        />
                      </div>
                    </div>
                  );
                })}
              </div>
            </section>
          )}
        </div>
      )}

      <div className="grid grid-cols-1 gap-6 lg:grid-cols-2">
        {/* Top Processes */}
        <section className="rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-surface)] p-5">
          <h2 className="mb-3 text-base font-semibold text-[var(--text-primary)]">Активные процессы</h2>
          <div className="overflow-x-auto">
            <table className="w-full text-left text-sm">
              <thead>
                <tr className="border-b border-[var(--border-subtle)] text-[13px] font-medium text-[var(--text-secondary)]">
                  <th className="py-2 pr-3">PID</th>
                  <th className="py-2 pr-3">Процесс</th>
                  <th className="py-2 pr-3 text-right">CPU %</th>
                  <th className="py-2 text-right">RAM (МБ)</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-[var(--border-subtle)] tabular-nums">
                {(t?.top_processes ?? []).map((p) => (
                  <tr key={p.pid} className="text-[var(--text-secondary)]">
                    <td className="py-2 pr-3 font-mono text-[13px] text-[var(--text-muted)]">{p.pid}</td>
                    <td className="py-2 pr-3 font-medium text-[var(--text-primary)]">{p.name}</td>
                    <td className="py-2 pr-3 text-right">{p.cpu_percent.toFixed(1)}%</td>
                    <td className="py-2 text-right">{p.mem_mb.toFixed(1)}</td>
                  </tr>
                ))}
                {(!t?.top_processes || t.top_processes.length === 0) && (
                  <tr>
                    <td colSpan={4} className="py-6 text-center text-sm text-[var(--text-muted)]">
                      {server.status === 'offline' ? 'Нет связи с агентом' : 'Ожидание данных от агента…'}
                    </td>
                  </tr>
                )}
              </tbody>
            </table>
          </div>
        </section>

        {/* Network Availability Checks */}
        <section className="rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-surface)] p-5">
          <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
            <h2 className="text-base font-semibold text-[var(--text-primary)]">Проверки доступности</h2>
            {user.role !== 'Viewer' && (
              <button
                onClick={runChecksNow}
                disabled={runningChecks}
                className="flex min-h-8 cursor-pointer items-center gap-1.5 rounded-lg border border-[var(--border-strong)] px-3 py-1 text-[13px] font-medium text-[var(--text-primary)] transition-colors hover:border-[var(--accent-border)] hover:text-[var(--accent-text)] disabled:opacity-50"
              >
                <RefreshCw className={`h-3.5 w-3.5 ${runningChecks ? 'animate-spin' : ''}`} />
                {runningChecks ? 'Проверка…' : 'Проверить сейчас'}
              </button>
            )}
          </div>

          <div className="divide-y divide-[var(--border-subtle)]">
            {checks.map((c) => (
              <div key={c.id} className="flex items-center justify-between gap-3 py-2.5 text-sm">
                <div className="min-w-0 flex-1">
                  <div className="flex items-center gap-2.5">
                    {c.status === 'ok' ? (
                      <CheckCircle2 className="h-4 w-4 shrink-0 text-[var(--status-ok)]" />
                    ) : c.status === 'fail' ? (
                      <XCircle className="h-4 w-4 shrink-0 text-[var(--status-err)]" />
                    ) : (
                      <Clock className="h-4 w-4 shrink-0 text-[var(--text-muted)]" />
                    )}
                    <span className="w-16 shrink-0 text-[13px] font-semibold uppercase text-[var(--text-secondary)]">
                      {c.check_type}
                    </span>
                    <span className="truncate font-mono text-[13px] text-[var(--text-primary)]">
                      {c.target}
                      {c.check_type === 'tcp' && c.port > 0 ? `:${c.port}` : ''}
                    </span>
                  </div>
                  {c.error_message && (
                    <div className="mt-1 truncate pl-6 font-mono text-[13px] text-[var(--status-err)]" title={c.error_message}>
                      {c.error_message}
                    </div>
                  )}
                </div>
                <div className="flex shrink-0 items-center gap-2">
                  <span className="text-[13px] tabular-nums text-[var(--text-secondary)]">
                    {c.latency_ms.toFixed(0)} мс
                  </span>
                  {user.role === 'Administrator' && (
                    <button
                      onClick={() => { setError(''); deleteCheck(c.id).catch(() => setError('Не удалось удалить проверку')); }}
                      title="Удалить проверку"
                      aria-label={`Удалить проверку ${c.target}`}
                      className="flex h-8 w-8 cursor-pointer items-center justify-center rounded-md text-[var(--text-muted)] transition-colors hover:bg-[var(--status-err-soft)] hover:text-[var(--status-err)]"
                    >
                      <Trash2 className="h-3.5 w-3.5" />
                    </button>
                  )}
                </div>
              </div>
            ))}
            {checks.length === 0 && (
              <div className="py-5 text-center text-sm text-[var(--text-muted)]">
                Проверки не настроены.{user.role === 'Administrator' && ' Добавьте проверку ниже.'}
              </div>
            )}
          </div>

          {user.role === 'Administrator' && (
            <form onSubmit={e => { setError(''); addCheck(e).catch(() => setError('Не удалось добавить проверку')); }} className="mt-4 flex flex-wrap gap-2 border-t border-[var(--border-subtle)] pt-4">
              <select
                aria-label="Тип проверки"
                value={checkType}
                onChange={(e) => setCheckType(e.target.value as 'tcp' | 'http' | 'icmp' | 'service')}
                className="w-full rounded-lg border border-[var(--border-strong)] bg-[var(--bg-inset)] px-2.5 py-2 text-[13px] text-[var(--text-primary)] sm:w-auto"
              >
                <option value="tcp">TCP</option>
                <option value="http">HTTP</option>
                <option value="icmp">ICMP</option>
                <option value="service">Systemd служба</option>
              </select>
              <input
                type="text"
                aria-label={checkType === 'service' ? 'Имя службы' : 'Адрес для проверки'}
                value={checkTarget}
                onChange={(e) => setCheckTarget(e.target.value)}
                placeholder={checkType === 'service' ? 'Имя службы (например nginx)' : 'Адрес или URL'}
                className="min-w-36 grow basis-full rounded-lg border border-[var(--border-strong)] bg-[var(--bg-inset)] px-3 py-2 font-mono text-[13px] text-[var(--text-primary)] sm:basis-40"
                required
              />
              {checkType === 'tcp' && (
                <input
                  type="number"
                  aria-label="Порт TCP"
                  min={1}
                  max={65535}
                  required
                  value={checkPort}
                  onChange={(e) => setCheckPort(e.target.value)}
                  placeholder="Порт"
                  className="w-24 rounded-lg border border-[var(--border-strong)] bg-[var(--bg-inset)] px-2.5 py-2 text-[13px] tabular-nums text-[var(--text-primary)]"
                />
              )}
              <button
                type="submit"
                className="flex cursor-pointer items-center gap-1.5 rounded-lg bg-[var(--accent)] px-3.5 py-2 text-[13px] font-semibold text-[var(--accent-fg)] hover:bg-[var(--accent-hover)]"
              >
                <Plus className="h-4 w-4" />
                Добавить
              </button>
            </form>
          )}
        </section>
      </div>

      <section className="rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-surface)] p-5">
        <div className="mb-3 flex flex-wrap items-center justify-between gap-3">
          <h2 className="text-base font-semibold text-[var(--text-primary)]">История доступности</h2>
          <div className="view-switch" role="group" aria-label="Период отчёта доступности">
            {([7, 30] as const).map(d => (
              <button type="button" key={d} aria-pressed={availDays === d} onClick={() => setAvailDays(d)}>
                {d} дней
              </button>
            ))}
          </div>
        </div>
        {availFailed && <p role="alert" className="data-error">Не удалось загрузить отчёт доступности.</p>}
        {availability?.uptime_percent === null ? (
          <p role="status" className="text-sm text-[var(--text-muted)]">
            Нет данных агента за выбранный период.
            {availability.check_outage_count > 0 && ' Сбоев внешних проверок за период — ' + availability.check_outage_count + '.'}
          </p>
        ) : availability ? (
          <div className="space-y-4">
            <div className="grid grid-cols-2 divide-y divide-[var(--border-subtle)] rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-inset)] sm:grid-cols-4 sm:divide-x sm:divide-y-0">
              <div className="px-4 py-3">
                <div className="text-[13px] text-[var(--text-secondary)]">
                  {availability.unknown_sec > 0 ? 'Доступность за время наблюдения' : 'Доступность'}
                </div>
                <div className="mt-1 text-base font-semibold tabular-nums" style={{ color: availability.uptime_percent >= 99 ? 'var(--status-ok)' : availability.uptime_percent >= 95 ? 'var(--status-warn)' : 'var(--status-err)' }}>
                  {availability.uptime_percent.toFixed(2)}%
                </div>
              </div>
              <div className="px-4 py-3">
                <div className="text-[13px] text-[var(--text-secondary)]">Суммарный простой</div>
                <div className="mt-1 text-base font-semibold tabular-nums text-[var(--text-primary)]">
                  {availability.downtime_sec ? formatUptime(availability.downtime_sec) : '0 с'}
                </div>
              </div>
              <div className="px-4 py-3">
                <div className="text-[13px] text-[var(--text-secondary)]">Макс. простой</div>
                <div className="mt-1 text-base font-semibold tabular-nums text-[var(--text-primary)]">
                  {availability.longest_outage_sec ? formatUptime(availability.longest_outage_sec) : '0 с'}
                </div>
              </div>
              <div className="px-4 py-3">
                <div className="text-[13px] text-[var(--text-secondary)]">Отключения / проверки</div>
                <div className="mt-1 text-base font-semibold tabular-nums text-[var(--text-primary)]">
                  {availability.outage_count} / {availability.check_outage_count}
                </div>
              </div>
            </div>
            {availability.unknown_sec > 0 && (
              <p className="text-sm text-[var(--text-muted)]">Без данных за период — {formatUptime(availability.unknown_sec)}</p>
            )}
            {availability.outages.length > 0 ? (
              <div className="divide-y divide-[var(--border-subtle)] text-sm">
                {availability.outages.map(o => (
                  <div key={o.id} className="flex flex-wrap items-center justify-between gap-2 py-2.5">
                    <button type="button" className="cursor-pointer text-left font-medium text-[var(--text-primary)] hover:text-[var(--accent-text)] hover:underline"
                      onClick={() => setOpenIncident(o.id)}>
                      {new Date(o.started_at).toLocaleString('ru-RU')} — {o.ended_at ? new Date(o.ended_at).toLocaleString('ru-RU') : 'идёт сейчас'}
                    </button>
                    <span className="tabular-nums text-[13px] text-[var(--text-secondary)]">
                      {formatUptime(o.duration_sec)}
                    </span>
                  </div>
                ))}
              </div>
            ) : (
              <p className="text-sm text-[var(--text-muted)]">Отключений агента за выбранные {availability.days} дней не зафиксировано.</p>
            )}
          </div>
        ) : !availFailed && <p className="text-sm text-[var(--text-muted)]">Расчёт…</p>}
      </section>

      {openIncident && <Incident id={openIncident} user={user} close={() => setOpenIncident(undefined)} refresh={loadData} />}
    </div>
  );
};
