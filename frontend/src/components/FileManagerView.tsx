import React, { useEffect, useRef, useState } from 'react';
import { Folder, FileText, ArrowUp, FolderPlus, Trash2, Download, Upload, Pencil } from 'lucide-react';
import { FileEntry, ServerNode, statusLabels } from '../types';
import { apiFetch, formatBytes } from '../api';

interface FileManagerViewProps {
  servers: ServerNode[];
  selectedServerId: number | null;
  onSelectServer: (id: number) => void;
}

export const FileManagerView: React.FC<FileManagerViewProps> = ({
  servers,
  selectedServerId,
  onSelectServer,
}) => {
  const targetId = selectedServerId ?? servers[0]?.id ?? null;
  const targetServer = servers.find((s) => s.id === targetId);
  const defaultRoot = '.';
  const request = useRef<AbortController | null>(null);
  const [loadedPath, setLoadedPath] = useState('');
  const [currentPath, setCurrentPath] = useState(defaultRoot);
  const [entries, setEntries] = useState<FileEntry[]>([]);
  const [error, setError] = useState('');
  const [loading, setLoading] = useState(false);

  const loadDir = async (dirPath: string) => {
    if (!targetId) return;
    request.current?.abort();
    const controller = new AbortController();
    request.current = controller;
    setLoading(true);
    setEntries([]);
    setLoadedPath('');
    setCurrentPath(dirPath);
    setError('');
    try {
      const res = await apiFetch<{ ok: boolean; entries?: FileEntry[]; error?: string }>(
        `/api/servers/${targetId}/files`,
        {
          method: 'POST',
          signal: controller.signal,
          body: JSON.stringify({ op: 'list', path: dirPath }),
        }
      );
      if (controller.signal.aborted) return;
      if (!res.ok) {
        setError(res.error || 'Ошибка чтения каталога');
      } else {
        const sorted = (res.entries ?? []).sort(
          (a, b) => Number(b.is_dir) - Number(a.is_dir) || a.name.localeCompare(b.name)
        );
        setEntries(sorted);
        setLoadedPath(dirPath);
      }
    } catch (err) {
      if (!controller.signal.aborted) setError(err instanceof Error ? err.message : 'Ошибка соединения с агентом');
    } finally {
      if (!controller.signal.aborted) setLoading(false);
    }
  };

  useEffect(() => {
    if (targetId) void loadDir(defaultRoot);
    return () => request.current?.abort();
  }, [targetId]);

  const ready = !loading && loadedPath === currentPath;
  const goUp = () => {
    const pos = currentPath.lastIndexOf('/');
    loadDir(pos > 0 ? currentPath.slice(0, pos) : '.');
  };

  const childPath = (name:string) => currentPath === '.' ? name : currentPath + '/' + name;
  const changeFile = async (body:object) => {
    const current = request.current;
    if (!ready || !current || current.signal.aborted) return;
    try {
      const res = await apiFetch<{ok:boolean;error?:string}>(`/api/servers/${targetId}/files`, {
        method:'POST', body:JSON.stringify(body), signal:current.signal,
      });
      if (current.signal.aborted) return;
      if (!res.ok) setError(res.error || 'Ошибка операции');
      else void loadDir(currentPath);
    } catch (error) {
      if (!current.signal.aborted) setError(error instanceof Error ? error.message : 'Ошибка операции');
    }
  };

  const handleCreateDir = async () => {
    const name = prompt('Имя новой папки');
    if (name) await changeFile({op:'mkdir',path:childPath(name)});
  };

  const handleDelete = async (entry: FileEntry) => {
    if (confirm(`Удалить «${entry.path}» на сервере «${targetServer?.name}»?`)) {
      await changeFile({op:'delete',path:entry.path});
    }
  };

  const handleDownload = async (entry: FileEntry) => {
    if (!targetId) return;
    const current = request.current;
    if (!current || !ready) return;
    const res = await apiFetch<{ ok: boolean; data_b64?: string; error?: string }>(`/api/servers/${targetId}/files`, {
      method: 'POST', signal:current.signal,
      body: JSON.stringify({ op: 'read', path: entry.path }),
    }).catch((e:Error) => ({ok:false,error:e.message,data_b64:undefined}));
    if (current.signal.aborted) return;
    if (!res.ok) {
      setError(res.error || 'Ошибка скачивания');
      return;
    }
    const bytes = Uint8Array.from(atob(res.data_b64 ?? ''), (c) => c.charCodeAt(0));
    const blob = new Blob([bytes]);
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = entry.name;
    a.click();
    URL.revokeObjectURL(url);
  };

  const handleRename = async (entry: FileEntry) => {
    if (!targetId) return;
    const input = prompt('Новое имя или полный путь (для перемещения):', entry.name);
    if (!input || input === entry.name || input === entry.path) return;
    await changeFile({op:'rename',path:entry.path,new_path:input.includes('/') ? input : childPath(input)});
  };

  const handleUpload = (e: React.ChangeEvent<HTMLInputElement>) => {
    const input = e.target;
    const file = input.files?.[0];
    if (!file || !targetId) return;
    if (file.size > 10 * 1024 * 1024) { setError('Для файлов больше 10 МиБ используйте P2P'); input.value=''; return; }
    const reader = new FileReader();
    reader.onload = async () => {
      try {
        const result = typeof reader.result === 'string' ? reader.result : '';
        const b64 = result.includes(',') ? result.split(',')[1] : result;
        await changeFile({op:'write', path:childPath(file.name),data_b64:b64});
      } finally {
        input.value = '';
      }
    };
    reader.onerror = () => {
      setError('Не удалось прочитать файл');
      input.value = '';
    };
    reader.readAsDataURL(file);
  };

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div>
          <h1 className="text-[22px] font-semibold tracking-tight text-[var(--text-primary)]">Файловый менеджер</h1>
          <p className="text-sm text-[var(--text-secondary)]">Рабочий каталог агента · используйте относительные пути</p>
        </div>
        <select
          aria-label="Выбор сервера"
          value={targetId ?? ''}
          onChange={(e) => onSelectServer(Number(e.target.value))}
          className="rounded-lg border border-[var(--border-strong)] bg-[var(--bg-surface)] px-3.5 py-2 text-sm text-[var(--text-primary)]"
        >
          {servers.map((s) => (
            <option key={s.id} value={s.id}>
              {s.name} ({statusLabels[s.status]})
            </option>
          ))}
        </select>
      </div>

      <div className="flex flex-wrap items-center gap-2 rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-surface)] p-3">
        <button
          disabled={!ready || currentPath === '.'}
          onClick={goUp}
          title="Вверх"
          aria-label="Перейти на уровень вверх"
          className="flex h-9 w-9 cursor-pointer items-center justify-center rounded-lg border border-[var(--border-strong)] text-[var(--text-secondary)] hover:bg-[var(--bg-muted)] hover:text-[var(--text-primary)]"
        >
          <ArrowUp className="h-4 w-4" />
        </button>
        <input
          type="text"
          value={currentPath}
          onChange={(e) => setCurrentPath(e.target.value)}
          onKeyDown={(e) => e.key === 'Enter' && loadDir(currentPath)}
          className="min-w-48 flex-1 rounded-lg border border-[var(--border-strong)] bg-[var(--bg-inset)] px-3 py-1.5 font-mono text-[13px] text-[var(--text-primary)]"
        />
        <button
          onClick={() => loadDir(currentPath)}
          className="cursor-pointer rounded-lg border border-[var(--border-strong)] px-3 py-1.5 text-[13px] font-medium text-[var(--text-primary)] hover:bg-[var(--bg-muted)]"
        >
          Открыть
        </button>
        <button
          disabled={!ready}
          onClick={handleCreateDir}
          className="flex cursor-pointer items-center gap-1.5 rounded-lg border border-[var(--border-strong)] px-3 py-1.5 text-[13px] text-[var(--text-primary)] hover:bg-[var(--bg-muted)]"
        >
          <FolderPlus className="h-4 w-4" />
          Папка
        </button>
        <label className="flex cursor-pointer items-center gap-1.5 rounded-lg bg-[var(--accent)] px-3.5 py-1.5 text-[13px] font-semibold text-[var(--accent-fg)] hover:bg-[var(--accent-hover)]">
          <Upload className="h-4 w-4" />
          Загрузить
          <input type="file" disabled={!ready} onChange={handleUpload} className="hidden" />
        </label>
      </div>

      {error && (
        <div className="rounded-lg border border-[var(--status-err-border)] bg-[var(--status-err-soft)] px-4 py-2.5 text-sm text-[var(--status-err)]">
          {error}
        </div>
      )}

      <div className="overflow-x-auto rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-surface)]">
        <table className="w-full text-left text-sm">
          <thead>
            <tr className="border-b border-[var(--border-subtle)] bg-[var(--bg-muted)]/60 text-[13px] font-medium text-[var(--text-secondary)]">
              <th className="px-4 py-2.5">Имя</th>
              <th className="px-4 py-2.5">Размер</th>
              <th className="px-4 py-2.5">Права</th>
              <th className="px-4 py-2.5 text-right">Действия</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-[var(--border-subtle)]">
            {loading ? (
              <tr>
                <td colSpan={4} className="px-4 py-8 text-center text-sm text-[var(--text-muted)]">
                  Загрузка каталога…
                </td>
              </tr>
            ) : !ready || entries.length === 0 ? (
              <tr>
                <td colSpan={4} className="px-4 py-8 text-center text-sm text-[var(--text-muted)]">
                  {ready ? 'Каталог пуст' : 'Откройте каталог для просмотра'}
                </td>
              </tr>
            ) : (
              entries.map((entry) => (
                <tr key={entry.path} className="transition-colors hover:bg-[var(--bg-surface-hover)]">
                  <td className="px-4 py-2.5">
                    {entry.is_dir ? (
                      <button
                        onClick={() => loadDir(entry.path)}
                        className="flex cursor-pointer items-center gap-2 font-medium text-[var(--accent-text)] hover:underline"
                      >
                        <Folder className="h-4 w-4 shrink-0" />
                        {entry.name}
                      </button>
                    ) : (
                      <span className="flex items-center gap-2 text-[var(--text-primary)]">
                        <FileText className="h-4 w-4 shrink-0 text-[var(--text-muted)]" />
                        {entry.name}
                      </span>
                    )}
                  </td>
                  <td className="px-4 py-2.5 text-[13px] tabular-nums text-[var(--text-secondary)]">
                    {entry.is_dir ? '—' : formatBytes(entry.size)}
                  </td>
                  <td className="px-4 py-2.5 font-mono text-[13px] text-[var(--text-muted)]">{entry.mode}</td>
                  <td className="px-4 py-2.5 text-right">
                    <div className="inline-flex items-center gap-1">
                      {!entry.is_dir && (
                        <button
                          onClick={() => handleDownload(entry)}
                          title="Скачать"
                          aria-label={`Скачать ${entry.name}`}
                          className="flex h-8 w-8 cursor-pointer items-center justify-center rounded-md text-[var(--text-secondary)] hover:bg-[var(--bg-muted)] hover:text-[var(--text-primary)]"
                        >
                          <Download className="h-3.5 w-3.5" />
                        </button>
                      )}
                      <button
                        onClick={() => handleRename(entry)}
                        title="Переименовать / переместить"
                        aria-label={`Переименовать ${entry.name}`}
                        className="flex h-8 w-8 cursor-pointer items-center justify-center rounded-md text-[var(--text-secondary)] hover:bg-[var(--bg-muted)] hover:text-[var(--text-primary)]"
                      >
                        <Pencil className="h-3.5 w-3.5" />
                      </button>
                      <button
                        onClick={() => handleDelete(entry)}
                        title="Удалить"
                        aria-label={`Удалить ${entry.name}`}
                        className="flex h-8 w-8 cursor-pointer items-center justify-center rounded-md text-[var(--text-secondary)] hover:bg-[var(--status-err-soft)] hover:text-[var(--status-err)]"
                      >
                        <Trash2 className="h-3.5 w-3.5" />
                      </button>
                    </div>
                  </td>
                </tr>
              ))
            )}
          </tbody>
        </table>
      </div>
    </div>
  );
};
