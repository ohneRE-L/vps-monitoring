import React, { useEffect, useRef, useState } from 'react';
import { ArrowRightLeft, Check, Folder, File as FileIcon, FolderOpen, Send, ShieldCheck, RefreshCw, X } from 'lucide-react';
import { AuthUser, FileEntry, FileTransferItem, ServerNode } from '../types';
import { apiFetch, formatBytes } from '../api';
import { Dialog } from './Dialog';

interface P2PTransferViewProps {
  user: AuthUser;
  servers: ServerNode[];
}

const statusLabels: Record<FileTransferItem['status'], string> = {
  awaiting_approval: 'Ожидает подтверждения',
  pending: 'Ожидание',
  transferring: 'Передача',
  cancel_requested: 'Отмена запрошена',
  cancel_unknown: 'Результат отмены неизвестен',
  cancelled: 'Отменено',
  completed: 'Завершено',
  failed: 'Ошибка',
  rejected: 'Отклонено',
};

const statusColor = (status: FileTransferItem['status']) =>
  status === 'completed'
    ? 'var(--status-ok)'
    : status === 'failed' || status === 'rejected'
    ? 'var(--status-err)'
    : status === 'awaiting_approval' || status === 'cancelled'
    ? 'var(--status-info)'
    : 'var(--status-warn)';

export const P2PTransferView: React.FC<P2PTransferViewProps> = ({ user, servers }) => {
  const isAdmin = user.role === 'Administrator';
  const [transfers, setTransfers] = useState<FileTransferItem[]>([]);
  const [srcId, setSrcId] = useState<number>(servers[0]?.id ?? 1);
  const [dstId, setDstId] = useState<number>(servers[1]?.id ?? servers[0]?.id ?? 1);
  const [srcPath, setSrcPath] = useState('');
  const [dstPath, setDstPath] = useState('');
  const [replace, setReplace] = useState(false);
  const [notice, setNotice] = useState('');
  const [error, setError] = useState('');
  const [submitting, setSubmitting] = useState(false);
  const [busyId, setBusyId] = useState<number>();
  const [pickerOpen, setPickerOpen] = useState(false);
  const [pickerPath, setPickerPath] = useState('.');
  const [pickerEntries, setPickerEntries] = useState<FileEntry[]>([]);
  const [pickerError, setPickerError] = useState('');
  const [pickerLoading, setPickerLoading] = useState(false);
  const prevBytesRef = useRef<Map<number, { bytes: number; time: number }>>(new Map());
  const [speeds, setSpeeds] = useState<Record<number, number>>({});

  useEffect(() => {
    if (!servers.length) return;
    if (!servers.some(s => s.id === srcId)) setSrcId(servers[0].id);
    if (!servers.some(s => s.id === dstId)) setDstId(servers[1]?.id ?? servers[0].id);
  }, [servers, srcId, dstId]);

  const load = async (signal?: AbortSignal) => {
    try {
      const list = await apiFetch<FileTransferItem[]>('/api/transfers', { signal });
      if (signal?.aborted) return;
      const now = Date.now();
      const nextSpeeds: Record<number, number> = {};
      for (const tr of list) {
        const bytes = tr.bytes_transferred ?? 0;
        const prev = prevBytesRef.current.get(tr.id);
        if (tr.status === 'transferring' && prev && now > prev.time && bytes > prev.bytes) {
          nextSpeeds[tr.id] = ((bytes - prev.bytes) * 1000) / (now - prev.time);
        }
        prevBytesRef.current.set(tr.id, { bytes, time: now });
      }
      setSpeeds(nextSpeeds);
      setTransfers(list);
    } catch {
      if (!signal?.aborted) setError('Не удалось загрузить историю передач');
    }
  };

  useEffect(() => {
    const controller = new AbortController();
    void load(controller.signal);
    const t = setInterval(() => void load(controller.signal), 2000);
    return () => { controller.abort(); clearInterval(t); };
  }, []);

  const browseSource = async (dir: string) => {
    setPickerPath(dir);
    setPickerError('');
    setPickerLoading(true);
    try {
      const res = await apiFetch<{ ok: boolean; entries?: FileEntry[]; error?: string }>(`/api/servers/${srcId}/files`, {
        method: 'POST',
        body: JSON.stringify({ op: 'list', path: dir }),
      });
      if (!res.ok) throw new Error(res.error || 'Не удалось прочитать каталог');
      setPickerEntries([...(res.entries ?? [])].sort((a, b) => Number(b.is_dir) - Number(a.is_dir) || a.name.localeCompare(b.name)));
    } catch (err) {
      setPickerEntries([]);
      setPickerError(err instanceof Error ? err.message : 'Ошибка загрузки каталога');
    } finally {
      setPickerLoading(false);
    }
  };

  const handleStart = async (e: React.FormEvent) => {
    e.preventDefault();
    setError('');
    setNotice('');
    setSubmitting(true);
    try {
      const request = {
        source_server_id: Number(srcId),
        target_server_id: Number(dstId),
        source_path: srcPath,
        target_path: dstPath,
        replace,
      };
      const send = (confirmation?: string) => apiFetch<{ status: string }>('/api/transfers', {
        method: 'POST',
        body: JSON.stringify({ ...request, confirmation }),
      });
      let res: { status: string };
      try {
        res = await send();
      } catch (err) {
        const token = (err as { confirmation?: string }).confirmation;
        if (!token) throw err;
        const name = servers.find(s => s.id === dstId)?.name;
        if (!confirm(`Заменить существующий файл или папку «${dstPath}» на сервере «${name}»?`)) return;
        res = await send(token);
      }
      if (res.status === 'awaiting_approval') {
        setNotice('Запрос отправлен и ожидает подтверждения администратором.');
      }
      setSrcPath('');
      setDstPath('');
      setReplace(false);
      await load();
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Ошибка запуска передачи');
    } finally {
      setSubmitting(false);
    }
  };

  const approveTransfer = async (tr: FileTransferItem) => {
    setError('');
    setNotice('');
    setBusyId(tr.id);
    try {
      const send = (confirmation?: string, forceReplace?: boolean) => apiFetch(`/api/transfers/${tr.id}/approve`, {
        method: 'POST',
        body: JSON.stringify({ confirmation, replace: forceReplace }),
      });
      try {
        await send(undefined, tr.replace_existing);
      } catch (err) {
        const token = (err as { confirmation?: string }).confirmation;
        if (!token) throw err;
        if (!confirm(`Подтвердить передачу с заменой «${tr.target_path}» на сервере «${tr.target_server_name}»?`)) return;
        await send(token, true);
      }
      await load();
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Не удалось подтвердить передачу');
    } finally {
      setBusyId(undefined);
    }
  };

  const rejectTransfer = async (tr: FileTransferItem) => {
    const reason = prompt(`Причина отклонения запроса №${tr.id} (необязательно):`, '');
    if (reason === null) return;
    setError('');
    setBusyId(tr.id);
    try {
      await apiFetch(`/api/transfers/${tr.id}/reject`, {
        method: 'POST',
        body: JSON.stringify({ reason }),
      });
      await load();
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Не удалось отклонить запрос');
    } finally {
      setBusyId(undefined);
    }
  };

  const cancelTransfer = async (id: number) => {
    setError('');
    setBusyId(id);
    try {
      await apiFetch(`/api/transfers/${id}/cancel`, { method: 'POST' });
      await load();
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Не удалось отменить передачу');
    } finally {
      setBusyId(undefined);
    }
  };

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div>
          <h1 className="text-[22px] font-semibold tracking-tight text-[var(--text-primary)]">
            Передача файлов и директорий
          </h1>
          <p className="text-sm text-[var(--text-secondary)]">
            Прямой защищённый канал TLS 1.3 между агентами с проверкой целостности SHA-256
          </p>
        </div>
        <button
          type="button"
          onClick={() => void load()}
          className="flex min-h-9 cursor-pointer items-center gap-1.5 rounded-lg border border-[var(--border-strong)] bg-[var(--bg-surface)] px-3 py-1.5 text-[13px] font-medium text-[var(--text-primary)] hover:bg-[var(--bg-muted)]"
        >
          <RefreshCw className="h-3.5 w-3.5" />
          Обновить
        </button>
      </div>

      {error && (
        <div role="alert" className="rounded-lg border border-[var(--status-err-border)] bg-[var(--status-err-soft)] px-4 py-2.5 text-sm text-[var(--status-err)]">
          {error}
        </div>
      )}
      {notice && (
        <div role="status" className="rounded-lg border border-[var(--accent-border)] bg-[var(--accent-soft)] px-4 py-2.5 text-sm text-[var(--accent-text)]">
          {notice}
        </div>
      )}

      <form
        onSubmit={handleStart}
        className="grid gap-4 rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-surface)] p-5 md:grid-cols-2"
      >
        <div>
          <label htmlFor="p2p-src-srv" className="mb-1.5 block text-[13px] font-medium text-[var(--text-secondary)]">Сервер-источник</label>
          <select
            id="p2p-src-srv"
            value={srcId}
            onChange={(e) => setSrcId(Number(e.target.value))}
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
          <label htmlFor="p2p-dst-srv" className="mb-1.5 block text-[13px] font-medium text-[var(--text-secondary)]">Сервер-приёмник</label>
          <select
            id="p2p-dst-srv"
            value={dstId}
            onChange={(e) => setDstId(Number(e.target.value))}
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
          <label htmlFor="p2p-src-path" className="mb-1.5 block text-[13px] font-medium text-[var(--text-secondary)]">
            Путь к файлу или папке на источнике
          </label>
          <div className="flex gap-2">
            <input
              id="p2p-src-path"
              type="text"
              placeholder="/var/www/app или backups/file.tar.gz"
              value={srcPath}
              onChange={(e) => setSrcPath(e.target.value)}
              className="min-w-0 flex-1 rounded-lg border border-[var(--border-strong)] bg-[var(--bg-inset)] px-3 py-2 font-mono text-sm text-[var(--text-primary)]"
              required
            />
            <button
              type="button"
              onClick={() => { setPickerOpen(true); void browseSource('.'); }}
              className="soft-btn shrink-0 text-[13px]"
              title="Выбрать из каталога агента"
            >
              <FolderOpen />
              Выбрать
            </button>
          </div>
        </div>

        <div>
          <label htmlFor="p2p-dst-path" className="mb-1.5 block text-[13px] font-medium text-[var(--text-secondary)]">
            Путь назначения на приёмнике
          </label>
          <input
            id="p2p-dst-path"
            type="text"
            placeholder="/opt/backups/app или backups/file.tar.gz"
            value={dstPath}
            onChange={(e) => setDstPath(e.target.value)}
            className="w-full rounded-lg border border-[var(--border-strong)] bg-[var(--bg-inset)] px-3 py-2 font-mono text-sm text-[var(--text-primary)]"
            required
          />
        </div>

        <label className="flex items-center gap-2 text-[13px] text-[var(--text-secondary)] md:col-span-2">
          <input
            type="checkbox"
            checked={replace}
            onChange={(e) => setReplace(e.target.checked)}
          />
          Разрешить замену существующего файла или папки (атомарно после проверки SHA-256)
        </label>

        <div className="flex flex-wrap items-center justify-between gap-3 md:col-span-2">
          <span className="flex items-center gap-1.5 text-[13px] text-[var(--text-secondary)]">
            <ShieldCheck className="h-4 w-4 shrink-0 text-[var(--accent-text)]" />
            {isAdmin
              ? 'Администратор: любые пути и папки (в пределах прав ОС агента)'
              : 'Передача выполнится только после подтверждения администратором'}
          </span>
          <button
            type="submit"
            disabled={submitting || srcId === dstId}
            className="flex min-h-10 cursor-pointer items-center gap-2 rounded-lg bg-[var(--accent)] px-5 py-2 text-sm font-semibold text-[var(--accent-fg)] hover:bg-[var(--accent-hover)] disabled:opacity-50"
          >
            <Send className="h-4 w-4" />
            {submitting
              ? 'Отправка…'
              : srcId === dstId
              ? 'Выберите разные серверы'
              : isAdmin
              ? 'Запустить передачу'
              : 'Отправить запрос'}
          </button>
        </div>
      </form>

      <div className="overflow-x-auto rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-surface)]">
        <table className="w-full text-left text-sm">
          <thead>
            <tr className="border-b border-[var(--border-subtle)] bg-[var(--bg-muted)]/60 text-[13px] font-medium text-[var(--text-secondary)]">
              <th className="px-4 py-2.5">Маршрут</th>
              <th className="px-4 py-2.5">Пути</th>
              <th className="px-4 py-2.5">Размер</th>
              <th className="px-4 py-2.5">SHA-256</th>
              <th className="px-4 py-2.5">Статус</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-[var(--border-subtle)]">
            {transfers.map((tr) => {
              const isOwner = tr.initiated_by === user.id;
              const canCancel =
                (isAdmin && ['awaiting_approval', 'pending', 'transferring'].includes(tr.status)) ||
                (isOwner && tr.status === 'awaiting_approval') ||
                (isOwner && user.role === 'Operator' && ['pending', 'transferring'].includes(tr.status));
              return (
                <tr key={tr.id}>
                  <td className="px-4 py-3 font-medium text-[var(--text-primary)]">
                    <span className="inline-flex items-center gap-1.5">
                      {tr.source_server_name} <ArrowRightLeft className="h-3.5 w-3.5 text-[var(--accent-text)]" />{' '}
                      {tr.target_server_name}
                    </span>
                    {tr.requested_by_name && (
                      <div className="mt-0.5 text-[13px] font-normal text-[var(--text-muted)]">
                        {tr.requested_by_name}
                        {tr.approved_by_name && tr.approved_by_name !== tr.requested_by_name
                          ? ` · подтвердил ${tr.approved_by_name}`
                          : ''}
                      </div>
                    )}
                  </td>
                  <td className="px-4 py-3 font-mono text-[13px] text-[var(--text-primary)]">
                    <div>
                      {tr.entry_type === 'dir' && <span className="font-sans text-[var(--text-muted)]">Папка · </span>}
                      {tr.source_path}
                    </div>
                    <div className="text-[var(--text-muted)]">→ {tr.target_path}</div>
                  </td>
                  <td className="px-4 py-3 text-[13px] tabular-nums text-[var(--text-secondary)]">
                    <div>{formatBytes(tr.file_size)}</div>
                    {(tr.status === 'transferring' || tr.status === 'pending') && tr.file_size > 0 && (() => {
                      const done = tr.bytes_transferred ?? 0;
                      const pct = Math.min(100, Math.round((done * 100) / tr.file_size));
                      const speed = speeds[tr.id];
                      return (
                        <div className="mt-1 min-w-28 space-y-1">
                          <div className="h-1.5 overflow-hidden rounded-full bg-[var(--bg-inset)]">
                            <div className="h-full rounded-full bg-[var(--accent)]" style={{ width: pct + '%' }} />
                          </div>
                          <div className="text-[13px] text-[var(--text-muted)]">
                            {formatBytes(done)} ({pct}%){speed ? ` · ${formatBytes(speed)}/с` : ''}
                          </div>
                        </div>
                      );
                    })()}
                  </td>
                  <td className="px-4 py-3 font-mono text-[13px] text-[var(--text-muted)]">
                    {tr.sha256 ? `${tr.sha256.slice(0, 14)}…` : '—'}
                  </td>
                  <td className="px-4 py-3 text-[13px]">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="font-medium" style={{ color: statusColor(tr.status) }}>
                        {tr.status === 'completed' && tr.cancel_requested ? 'Завершено до отмены' : statusLabels[tr.status]}
                      </span>
                      {isAdmin && tr.status === 'awaiting_approval' && (
                        <>
                          <button
                            type="button"
                            disabled={busyId === tr.id}
                            onClick={() => void approveTransfer(tr)}
                            className="inline-flex cursor-pointer items-center gap-1 rounded-md bg-[var(--accent)] px-2.5 py-1 text-[13px] font-medium text-[var(--accent-fg)] hover:bg-[var(--accent-hover)] disabled:opacity-50"
                          >
                            <Check className="h-3.5 w-3.5" />
                            Подтвердить
                          </button>
                          <button
                            type="button"
                            disabled={busyId === tr.id}
                            onClick={() => void rejectTransfer(tr)}
                            className="cursor-pointer rounded-md border border-[var(--border-strong)] px-2 py-1 text-[13px] text-[var(--text-secondary)] hover:bg-[var(--status-err-soft)] hover:text-[var(--status-err)] disabled:opacity-50"
                          >
                            Отклонить
                          </button>
                        </>
                      )}
                      {canCancel && !(isAdmin && tr.status === 'awaiting_approval') && (
                        <button
                          type="button"
                          disabled={busyId === tr.id}
                          onClick={() => void cancelTransfer(tr.id)}
                          className="cursor-pointer rounded-md border border-[var(--border-strong)] px-2 py-0.5 text-[13px] text-[var(--text-secondary)] hover:bg-[var(--status-err-soft)] hover:text-[var(--status-err)] disabled:opacity-50"
                        >
                          Отменить
                        </button>
                      )}
                    </div>
                    {tr.error_message && <div className="mt-1 text-[var(--status-err)]">{tr.error_message}</div>}
                    {tr.rejection_reason && <div className="mt-1 text-[var(--text-secondary)]">Причина: {tr.rejection_reason}</div>}
                  </td>
                </tr>
              );
            })}
            {transfers.length === 0 && (
              <tr>
                <td colSpan={5} className="px-4 py-8 text-center text-sm text-[var(--text-muted)]">
                  История межсерверных передач пуста
                </td>
              </tr>
            )}
          </tbody>
        </table>
      </div>

      {pickerOpen && (
        <Dialog label="Выбор файла или папки на сервере-источнике" onClose={() => setPickerOpen(false)}>
          <div className="card-modal space-y-3 p-5">
            <div className="flex items-center justify-between gap-2">
              <h3 className="text-base font-semibold text-[var(--text-primary)]">
                Каталог агента ({servers.find(s => s.id === srcId)?.name})
              </h3>
              <button type="button" className="icon-btn" aria-label="Закрыть окно" onClick={() => setPickerOpen(false)}>
                <X />
              </button>
            </div>
            <div className="flex flex-wrap items-center justify-between gap-2 text-[13px]">
              <span className="truncate font-mono text-[var(--text-secondary)]">{pickerPath === '.' ? '/' : pickerPath}</span>
              <div className="flex items-center gap-2">
                {pickerPath !== '.' && (
                  <>
                    <button
                      type="button"
                      className="soft-btn shrink-0 text-[13px]"
                      onClick={() => {
                        setSrcPath(pickerPath);
                        if (!dstPath) setDstPath(pickerPath);
                        setPickerOpen(false);
                      }}
                    >
                      Выбрать эту папку
                    </button>
                    <button
                      type="button"
                      className="soft-btn shrink-0 text-[13px]"
                      onClick={() => {
                        const parts = pickerPath.split('/');
                        parts.pop();
                        void browseSource(parts.join('/') || '.');
                      }}
                    >
                      Вверх
                    </button>
                  </>
                )}
              </div>
            </div>
            {pickerError && <p role="alert" className="data-error">{pickerError}</p>}
            <div className="max-h-72 divide-y divide-[var(--border-subtle)] overflow-y-auto rounded-lg border border-[var(--border-subtle)]">
              {pickerLoading ? (
                <p className="p-4 text-sm text-[var(--text-muted)]">Загрузка…</p>
              ) : pickerEntries.length ? pickerEntries.map(entry => (
                <button
                  key={entry.path}
                  type="button"
                  onClick={() => {
                    if (entry.is_dir) { void browseSource(entry.path); return; }
                    setSrcPath(entry.path);
                    if (!dstPath) setDstPath(entry.path);
                    setPickerOpen(false);
                  }}
                  className="flex w-full cursor-pointer items-center justify-between gap-2 px-3 py-2 text-left text-sm hover:bg-[var(--bg-muted)]"
                >
                  <span className="flex min-w-0 items-center gap-2">
                    {entry.is_dir ? <Folder className="h-4 w-4 shrink-0 text-[var(--accent-text)]" /> : <FileIcon className="h-4 w-4 shrink-0 text-[var(--text-muted)]" />}
                    <span className="truncate font-mono text-[13px]">{entry.name}</span>
                  </span>
                  {!entry.is_dir && <span className="shrink-0 text-[13px] tabular-nums text-[var(--text-muted)]">{formatBytes(entry.size)}</span>}
                </button>
              )) : (
                <p className="p-4 text-sm text-[var(--text-muted)]">Каталог пуст</p>
              )}
            </div>
          </div>
        </Dialog>
      )}
    </div>
  );
};
