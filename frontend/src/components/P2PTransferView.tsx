import React, { useEffect, useState } from 'react';
import { ArrowRightLeft, Send, ShieldCheck, RefreshCw } from 'lucide-react';
import { FileTransferItem, ServerNode } from '../types';
import { apiFetch, formatBytes } from '../api';

interface P2PTransferViewProps {
  servers: ServerNode[];
}

export const P2PTransferView: React.FC<P2PTransferViewProps> = ({ servers }) => {
  const [transfers, setTransfers] = useState<FileTransferItem[]>([]);
  const [srcId, setSrcId] = useState<number>(servers[0]?.id ?? 1);
  const [dstId, setDstId] = useState<number>(servers[1]?.id ?? servers[0]?.id ?? 1);
  const [srcPath, setSrcPath] = useState('');
  const [dstPath, setDstPath] = useState('');
  const [error, setError] = useState('');
  const [submitting, setSubmitting] = useState(false);

  const load = async () => {
    const list = await apiFetch<FileTransferItem[]>('/api/transfers');
    setTransfers(list);
  };

  useEffect(() => {
    load();
    const t = setInterval(load, 3000);
    return () => clearInterval(t);
  }, []);

  const handleStart = async (e: React.FormEvent) => {
    e.preventDefault();
    setError('');
    setSubmitting(true);
    try {
      await apiFetch('/api/transfers', {
        method: 'POST',
        body: JSON.stringify({
          source_server_id: Number(srcId),
          target_server_id: Number(dstId),
          source_path: srcPath,
          target_path: dstPath,
        }),
      });
      setSrcPath('');
      setDstPath('');
      load();
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Ошибка запуска передачи');
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div>
          <h2 className="text-xl font-semibold text-slate-100">Межсерверная передача файлов (Agent-to-Agent)</h2>
          <p className="text-sm text-slate-400">
            Прямой защищённый канал TLS 1.3 между агентами с проверкой целостности SHA-256 без транзита через сервер
          </p>
        </div>
        <button
          onClick={load}
          className="flex cursor-pointer items-center gap-1.5 rounded-lg border border-slate-700 bg-[#1B2336] px-3 py-2 text-xs text-slate-300 hover:bg-slate-800"
        >
          <RefreshCw className="h-3.5 w-3.5" />
          Обновить
        </button>
      </div>

      {error && (
        <div className="rounded-lg border border-red-500/40 bg-red-500/10 px-4 py-2.5 text-sm text-red-300">
          {error}
        </div>
      )}

      <form
        onSubmit={handleStart}
        className="grid gap-4 rounded-xl border border-slate-700/70 bg-[#1B2336] p-5 md:grid-cols-2"
      >
        <div>
          <label className="mb-1 block text-xs font-medium text-slate-300">Сервер-источник</label>
          <select
            value={srcId}
            onChange={(e) => setSrcId(Number(e.target.value))}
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
          <label className="mb-1 block text-xs font-medium text-slate-300">Сервер-приёмник</label>
          <select
            value={dstId}
            onChange={(e) => setDstId(Number(e.target.value))}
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
          <label className="mb-1 block text-xs font-medium text-slate-300">Путь к файлу на источнике</label>
          <input
            type="text"
            placeholder="/var/backups/backup.tar.gz"
            value={srcPath}
            onChange={(e) => setSrcPath(e.target.value)}
            className="w-full rounded-lg border border-slate-600 bg-[#0F172A] px-3 py-2 font-mono text-sm text-slate-100"
            required
          />
        </div>

        <div>
          <label className="mb-1 block text-xs font-medium text-slate-300">Путь назначения на приёмнике</label>
          <input
            type="text"
            placeholder="/var/backups/backup.tar.gz"
            value={dstPath}
            onChange={(e) => setDstPath(e.target.value)}
            className="w-full rounded-lg border border-slate-600 bg-[#0F172A] px-3 py-2 font-mono text-sm text-slate-100"
            required
          />
        </div>

        <div className="flex items-center justify-between md:col-span-2">
          <span className="flex items-center gap-1.5 text-xs text-slate-400">
            <ShieldCheck className="h-4 w-4 text-emerald-400" />
            Одноразовый TLS-сертификат + сессионный токен + SHA-256
          </span>
          <button
            type="submit"
            disabled={submitting}
            className="flex cursor-pointer items-center gap-2 rounded-lg bg-[#22C55E] px-5 py-2 text-sm font-semibold text-slate-950 hover:bg-emerald-400 disabled:opacity-50"
          >
            <Send className="h-4 w-4" />
            {submitting ? 'Запуск...' : 'Запустить передачу'}
          </button>
        </div>
      </form>

      <div className="overflow-hidden rounded-xl border border-slate-700/70 bg-[#1B2336]">
        <table className="w-full text-left text-xs">
          <thead>
            <tr className="border-b border-slate-700 bg-[#272F42]/50 text-slate-400">
              <th className="px-4 py-2.5">Маршрут</th>
              <th className="px-4 py-2.5">Файлы</th>
              <th className="px-4 py-2.5">Размер</th>
              <th className="px-4 py-2.5">SHA-256</th>
              <th className="px-4 py-2.5">Статус</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-slate-800">
            {transfers.map((tr) => (
              <tr key={tr.id}>
                <td className="px-4 py-3 font-medium text-slate-200">
                  <span className="inline-flex items-center gap-1.5">
                    {tr.source_server_name} <ArrowRightLeft className="h-3.5 w-3.5 text-emerald-400" />{' '}
                    {tr.target_server_name}
                  </span>
                </td>
                <td className="px-4 py-3 font-mono text-slate-300">
                  <div>{tr.source_path}</div>
                  <div className="text-slate-500">→ {tr.target_path}</div>
                </td>
                <td className="px-4 py-3 font-mono tabular-nums text-slate-300">{formatBytes(tr.file_size)}</td>
                <td className="px-4 py-3 font-mono text-slate-400">
                  {tr.sha256 ? `${tr.sha256.slice(0, 14)}…` : '—'}
                </td>
                <td className="px-4 py-3">
                  <span
                    className={`rounded-full px-2 py-0.5 text-xs font-medium ${
                      tr.status === 'completed'
                        ? 'bg-emerald-500/15 text-emerald-400'
                        : tr.status === 'failed'
                        ? 'bg-red-500/15 text-red-400'
                        : 'bg-amber-500/15 text-amber-400'
                    }`}
                  >
                    {tr.status}
                  </span>
                  {tr.error_message && <div className="mt-1 text-red-400">{tr.error_message}</div>}
                </td>
              </tr>
            ))}
            {transfers.length === 0 && (
              <tr>
                <td colSpan={5} className="px-4 py-8 text-center text-slate-500">
                  История межсерверных передач пуста
                </td>
              </tr>
            )}
          </tbody>
        </table>
      </div>
    </div>
  );
};
