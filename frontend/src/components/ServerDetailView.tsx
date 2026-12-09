import React, { useEffect, useState } from 'react';
import { ArrowLeft, Plus, Terminal, FolderOpen, CheckCircle2, XCircle, Clock } from 'lucide-react';
import { AuthUser, MetricPoint, NetworkCheck, ServerNode } from '../types';
import { apiFetch, formatUptime } from '../api';
import { SparkChart } from './SparkChart';

interface ServerDetailViewProps {
  user: AuthUser;
  server: ServerNode;
  onBack: () => void;
  onOpenTerminal: () => void;
  onOpenFiles: () => void;
}

export const ServerDetailView: React.FC<ServerDetailViewProps> = ({
  user,
  server,
  onBack,
  onOpenTerminal,
  onOpenFiles,
}) => {
  const [history, setHistory] = useState<MetricPoint[]>([]);
  const [checks, setChecks] = useState<NetworkCheck[]>([]);
  const [checkType, setCheckType] = useState<'tcp' | 'http' | 'icmp'>('tcp');
  const [checkTarget, setCheckTarget] = useState(server.ip_address);
  const [checkPort, setCheckPort] = useState('80');

  const loadData = async () => {
    const [m, c] = await Promise.all([
      apiFetch<MetricPoint[]>(`/api/servers/${server.id}/metrics?limit=40`),
      apiFetch<NetworkCheck[]>(`/api/servers/${server.id}/checks`),
    ]);
    setHistory(m);
    setChecks(c);
  };

  useEffect(() => {
    loadData();
    const t = setInterval(loadData, 4000);
    return () => clearInterval(t);
  }, [server.id]);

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

  const t = server.latest;
  const cpuSeries = history.map((h) => h.cpu_percent);
  const ramSeries = history.map((h) => h.mem_percent);
  const netSeries = history.map((h) => h.net_rx_mbps + h.net_tx_mbps);
  const diskSeries = history.map((h) => h.disk_read_mbps + h.disk_write_mbps);

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div className="flex items-center gap-3">
          <button
            onClick={onBack}
            className="flex cursor-pointer items-center gap-1.5 rounded-lg border border-slate-700 bg-[#1B2336] px-3 py-2 text-sm text-slate-300 hover:bg-slate-800"
          >
            <ArrowLeft className="h-4 w-4" />
            Назад
          </button>
          <div>
            <h2 className="text-xl font-semibold text-slate-100">{server.name}</h2>
            <p className="font-mono text-xs text-slate-400">
              {server.hostname || '—'} · {server.ip_address} · {server.os_name} {server.os_version} · Agent v
              {server.agent_ver || '1.0.0'}
            </p>
          </div>
        </div>

        {user.role !== 'Viewer' && (
          <div className="flex items-center gap-2">
            <button
              onClick={onOpenTerminal}
              className="flex cursor-pointer items-center gap-2 rounded-lg border border-slate-600 bg-[#1B2336] px-3.5 py-2 text-sm font-medium text-slate-200 hover:border-emerald-500/50"
            >
              <Terminal className="h-4 w-4 text-emerald-400" />
              Веб-консоль
            </button>
            <button
              onClick={onOpenFiles}
              className="flex cursor-pointer items-center gap-2 rounded-lg border border-slate-600 bg-[#1B2336] px-3.5 py-2 text-sm font-medium text-slate-200 hover:border-emerald-500/50"
            >
              <FolderOpen className="h-4 w-4 text-emerald-400" />
              Файловый менеджер
            </button>
          </div>
        )}
      </div>

      {/* System Summary Strip */}
      <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
        <div className="rounded-xl border border-slate-700/70 bg-[#1B2336] p-3.5">
          <div className="text-xs text-slate-400">Load Average (1/5/15)</div>
          <div className="mt-1 font-mono text-sm font-semibold tabular-nums text-slate-100">
            {t ? `${t.load_avg_1.toFixed(2)} / ${t.load_avg_5.toFixed(2)} / ${t.load_avg_15.toFixed(2)}` : '—'}
          </div>
        </div>
        <div className="rounded-xl border border-slate-700/70 bg-[#1B2336] p-3.5">
          <div className="text-xs text-slate-400">Время работы (Uptime)</div>
          <div className="mt-1 font-mono text-sm font-semibold tabular-nums text-slate-100">
            {formatUptime(t?.uptime_sec ?? server.uptime_sec)}
          </div>
        </div>
        <div className="rounded-xl border border-slate-700/70 bg-[#1B2336] p-3.5">
          <div className="text-xs text-slate-400">Процессы</div>
          <div className="mt-1 font-mono text-sm font-semibold tabular-nums text-slate-100">
            {t?.process_count ?? '—'}
          </div>
        </div>
        <div className="rounded-xl border border-slate-700/70 bg-[#1B2336] p-3.5">
          <div className="text-xs text-slate-400">Swap</div>
          <div className="mt-1 font-mono text-sm font-semibold tabular-nums text-slate-100">
            {t ? `${Math.round(t.swap_used_mb)} / ${Math.round(t.swap_total_mb)} МБ` : '—'}
          </div>
        </div>
      </div>

      {/* 4 Live + Retrospective Charts */}
      <div className="grid gap-4 md:grid-cols-2">
        <SparkChart
          title="Загрузка CPU"
          valueLabel={t ? `${t.cpu_percent.toFixed(1)}%` : '—'}
          data={cpuSeries}
          maxVal={100}
          color="#22C55E"
          unit="%"
        />
        <SparkChart
          title="Использование RAM"
          valueLabel={t ? `${t.mem_percent.toFixed(1)}%` : '—'}
          data={ramSeries}
          maxVal={100}
          color="#38BDF8"
          unit="%"
        />
        <SparkChart
          title="Сетевой трафик (RX + TX)"
          valueLabel={t ? `${(t.net_rx_mbps + t.net_tx_mbps).toFixed(2)} МБ/с` : '—'}
          data={netSeries}
          maxVal={10}
          color="#A78BFA"
          unit="МБ/с"
        />
        <SparkChart
          title="Дисковый ввод/вывод (I/O)"
          valueLabel={t ? `${(t.disk_read_mbps + t.disk_write_mbps).toFixed(2)} МБ/с` : '—'}
          data={diskSeries}
          maxVal={20}
          color="#F59E0B"
          unit="МБ/с"
        />
      </div>

      <div className="grid gap-6 lg:grid-cols-2">
        {/* Top Processes */}
        <div className="rounded-xl border border-slate-700/70 bg-[#1B2336] p-5">
          <h3 className="mb-3 text-sm font-semibold text-slate-200">Активные процессы (Top)</h3>
          <div className="overflow-x-auto">
            <table className="w-full text-left text-xs">
              <thead>
                <tr className="border-b border-slate-700 text-slate-400">
                  <th className="py-2 pr-3">PID</th>
                  <th className="py-2 pr-3">Процесс</th>
                  <th className="py-2 pr-3 text-right">CPU %</th>
                  <th className="py-2 text-right">RAM (МБ)</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-slate-800 font-mono tabular-nums">
                {(t?.top_processes ?? []).map((p) => (
                  <tr key={p.pid} className="text-slate-300">
                    <td className="py-2 pr-3 text-slate-400">{p.pid}</td>
                    <td className="py-2 pr-3 font-sans font-medium text-slate-200">{p.name}</td>
                    <td className="py-2 pr-3 text-right">{p.cpu_percent.toFixed(1)}%</td>
                    <td className="py-2 text-right">{p.mem_mb.toFixed(1)}</td>
                  </tr>
                ))}
                {(!t?.top_processes || t.top_processes.length === 0) && (
                  <tr>
                    <td colSpan={4} className="py-4 text-center font-sans text-slate-500">
                      Нет данных о процессах (ожидание телеметрии агента)
                    </td>
                  </tr>
                )}
              </tbody>
            </table>
          </div>
        </div>

        {/* Network Availability Checks */}
        <div className="rounded-xl border border-slate-700/70 bg-[#1B2336] p-5">
          <h3 className="mb-3 text-sm font-semibold text-slate-200">Проверки доступности (ICMP / TCP / HTTP)</h3>
          <div className="space-y-2">
            {checks.map((c) => (
              <div
                key={c.id}
                className="flex items-center justify-between rounded-lg border border-slate-700/60 bg-[#0F172A]/70 px-3 py-2 text-xs"
              >
                <div className="flex items-center gap-2.5">
                  {c.status === 'ok' ? (
                    <CheckCircle2 className="h-4 w-4 text-emerald-400" />
                  ) : c.status === 'fail' ? (
                    <XCircle className="h-4 w-4 text-red-400" />
                  ) : (
                    <Clock className="h-4 w-4 text-slate-400" />
                  )}
                  <span className="rounded bg-slate-800 px-1.5 py-0.5 font-mono uppercase text-slate-300">
                    {c.check_type}
                  </span>
                  <span className="font-mono text-slate-200">
                    {c.target}
                    {c.port > 0 ? `:${c.port}` : ''}
                  </span>
                </div>
                <span className="font-mono tabular-nums text-slate-400">{c.latency_ms.toFixed(0)} мс</span>
              </div>
            ))}
          </div>

          {user.role === 'Administrator' && (
            <form onSubmit={addCheck} className="mt-4 flex flex-wrap gap-2 border-t border-slate-700/60 pt-4">
              <select
                value={checkType}
                onChange={(e) => setCheckType(e.target.value as 'tcp' | 'http' | 'icmp')}
                className="rounded-lg border border-slate-600 bg-[#0F172A] px-2.5 py-1.5 text-xs text-slate-200"
              >
                <option value="tcp">TCP</option>
                <option value="http">HTTP</option>
                <option value="icmp">ICMP</option>
              </select>
              <input
                type="text"
                value={checkTarget}
                onChange={(e) => setCheckTarget(e.target.value)}
                placeholder="Host или URL"
                className="min-w-36 flex-1 rounded-lg border border-slate-600 bg-[#0F172A] px-2.5 py-1.5 font-mono text-xs text-slate-200"
                required
              />
              {checkType === 'tcp' && (
                <input
                  type="number"
                  value={checkPort}
                  onChange={(e) => setCheckPort(e.target.value)}
                  placeholder="Порт"
                  className="w-20 rounded-lg border border-slate-600 bg-[#0F172A] px-2.5 py-1.5 font-mono text-xs text-slate-200"
                />
              )}
              <button
                type="submit"
                className="flex cursor-pointer items-center gap-1 rounded-lg bg-[#22C55E] px-3 py-1.5 text-xs font-semibold text-slate-950"
              >
                <Plus className="h-3.5 w-3.5" />
                Добавить
              </button>
            </form>
          )}
        </div>
      </div>
    </div>
  );
};
