import React, { useEffect, useState } from 'react';
import { Folder, FileText, ArrowUp, FolderPlus, Trash2, Download, Upload, Pencil } from 'lucide-react';
import { FileEntry, ServerNode } from '../types';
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
  const isWindows = targetServer?.os_name?.toLowerCase().includes('windows') ?? false;
  const defaultRoot = isWindows ? 'C:\\' : '/';
  const [currentPath, setCurrentPath] = useState(defaultRoot);
  const [entries, setEntries] = useState<FileEntry[]>([]);
  const [error, setError] = useState('');
  const [loading, setLoading] = useState(false);

  const loadDir = async (dirPath: string) => {
    if (!targetId) return;
    setLoading(true);
    setError('');
    try {
      const res = await apiFetch<{ ok: boolean; entries?: FileEntry[]; error?: string }>(
        `/api/servers/${targetId}/files`,
        {
          method: 'POST',
          body: JSON.stringify({ op: 'list', path: dirPath }),
        }
      );
      if (!res.ok) {
        setError(res.error || 'Ошибка чтения каталога');
      } else {
        const sorted = (res.entries ?? []).sort((a, b) => Number(b.is_dir) - Number(a.is_dir) || a.name.localeCompare(b.name));
        setEntries(sorted);
        setCurrentPath(dirPath);
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Ошибка соединения с агентом');
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    if (targetId) {
      setCurrentPath(defaultRoot);
      loadDir(defaultRoot);
    }
  }, [targetId, defaultRoot]);

  const goUp = () => {
    const sep = currentPath.includes('\\') ? '\\' : '/';
    const parts = currentPath.replace(/[\\/]+$/, '').split(sep);
    if (parts.length <= 1) return;
    parts.pop();
    const parent = parts.join(sep) || sep;
    loadDir(parent.endsWith(':') ? parent + '\\' : parent);
  };

  const handleCreateDir = async () => {
    const name = prompt('Имя новой папки:');
    if (!name || !targetId) return;
    const sep = currentPath.includes('\\') ? '\\' : '/';
    const full = currentPath.endsWith(sep) ? currentPath + name : currentPath + sep + name;
    await apiFetch(`/api/servers/${targetId}/files`, {
      method: 'POST',
      body: JSON.stringify({ op: 'mkdir', path: full }),
    });
    loadDir(currentPath);
  };

  const handleDelete = async (entry: FileEntry) => {
    if (!targetId || !confirm(`Удалить «${entry.name}»?`)) return;
    const res = await apiFetch<{ ok: boolean; error?: string }>(`/api/servers/${targetId}/files`, {
      method: 'POST',
      body: JSON.stringify({ op: 'delete', path: entry.path }),
    });
    if (!res.ok) {
      setError(res.error || 'Удаление запрещено');
    } else {
      loadDir(currentPath);
    }
  };

  const handleDownload = async (entry: FileEntry) => {
    if (!targetId) return;
    const res = await apiFetch<{ ok: boolean; data_b64?: string; error?: string }>(`/api/servers/${targetId}/files`, {
      method: 'POST',
      body: JSON.stringify({ op: 'read', path: entry.path }),
    });
    if (!res.ok || !res.data_b64) {
      setError(res.error || 'Ошибка скачивания');
      return;
    }
    const bytes = Uint8Array.from(atob(res.data_b64), (c) => c.charCodeAt(0));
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
    let newPath = input;
    if (!input.includes('/') && !input.includes('\\')) {
      const sep = entry.path.includes('\\') ? '\\' : '/';
      const idx = entry.path.lastIndexOf(sep);
      const parent = idx >= 0 ? entry.path.slice(0, idx + 1) : '';
      newPath = parent + input;
    }
    const res = await apiFetch<{ ok: boolean; error?: string }>(`/api/servers/${targetId}/files`, {
      method: 'POST',
      body: JSON.stringify({ op: 'rename', path: entry.path, new_path: newPath }),
    });
    if (!res.ok) {
      setError(res.error || 'Ошибка переименования/перемещения');
    } else {
      loadDir(currentPath);
    }
  };

  const handleUpload = (e: React.ChangeEvent<HTMLInputElement>) => {
    const input = e.target;
    const file = input.files?.[0];
    if (!file || !targetId) return;
    const reader = new FileReader();
    reader.onload = async () => {
      try {
        const result = typeof reader.result === 'string' ? reader.result : '';
        const b64 = result.includes(',') ? result.split(',')[1] : result;
        const sep = currentPath.includes('\\') ? '\\' : '/';
        const targetPath = currentPath.endsWith(sep) ? currentPath + file.name : currentPath + sep + file.name;
        const res = await apiFetch<{ ok: boolean; error?: string }>(`/api/servers/${targetId}/files`, {
          method: 'POST',
          body: JSON.stringify({ op: 'write', path: targetPath, data_b64: b64 }),
        });
        if (!res.ok) setError(res.error || 'Ошибка загрузки');
        else loadDir(currentPath);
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
          <h2 className="text-xl font-semibold text-slate-100">Файловый менеджер</h2>
          <p className="text-sm text-slate-400">Управление файловой системой с защитой системных путей</p>
        </div>
        <select
          value={targetId ?? ''}
          onChange={(e) => onSelectServer(Number(e.target.value))}
          className="rounded-lg border border-slate-600 bg-[#1B2336] px-3 py-2 text-sm text-slate-100"
        >
          {servers.map((s) => (
            <option key={s.id} value={s.id}>
              {s.name} ({s.status})
            </option>
          ))}
        </select>
      </div>

      <div className="flex flex-wrap items-center gap-2 rounded-xl border border-slate-700/70 bg-[#1B2336] p-3">
        <button
          onClick={goUp}
          className="cursor-pointer rounded-lg border border-slate-600 px-2.5 py-1.5 text-xs text-slate-200 hover:bg-slate-800"
        >
          <ArrowUp className="h-4 w-4" />
        </button>
        <input
          type="text"
          value={currentPath}
          onChange={(e) => setCurrentPath(e.target.value)}
          onKeyDown={(e) => e.key === 'Enter' && loadDir(currentPath)}
          className="min-w-48 flex-1 rounded-lg border border-slate-600 bg-[#0F172A] px-3 py-1.5 font-mono text-xs text-slate-100"
        />
        <button
          onClick={() => loadDir(currentPath)}
          className="cursor-pointer rounded-lg bg-slate-700 px-3 py-1.5 text-xs font-medium text-slate-100 hover:bg-slate-600"
        >
          Открыть
        </button>
        <button
          onClick={handleCreateDir}
          className="flex cursor-pointer items-center gap-1.5 rounded-lg border border-slate-600 px-3 py-1.5 text-xs text-slate-200 hover:bg-slate-800"
        >
          <FolderPlus className="h-3.5 w-3.5" />
          Папка
        </button>
        <label className="flex cursor-pointer items-center gap-1.5 rounded-lg bg-[#22C55E] px-3 py-1.5 text-xs font-semibold text-slate-950 hover:bg-emerald-400">
          <Upload className="h-3.5 w-3.5" />
          Загрузить
          <input type="file" onChange={handleUpload} className="hidden" />
        </label>
      </div>

      {error && (
        <div className="rounded-lg border border-red-500/40 bg-red-500/10 px-4 py-2 text-sm text-red-300">
          {error}
        </div>
      )}

      <div className="overflow-hidden rounded-xl border border-slate-700/70 bg-[#1B2336]">
        <table className="w-full text-left text-xs">
          <thead>
            <tr className="border-b border-slate-700 bg-[#272F42]/50 text-slate-400">
              <th className="px-4 py-2.5">Имя</th>
              <th className="px-4 py-2.5">Размер</th>
              <th className="px-4 py-2.5">Права</th>
              <th className="px-4 py-2.5 text-right">Действия</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-slate-800">
            {loading ? (
              <tr>
                <td colSpan={4} className="px-4 py-8 text-center text-slate-400">
                  Загрузка каталога...
                </td>
              </tr>
            ) : (
              entries.map((entry) => (
                <tr key={entry.path} className="hover:bg-slate-800/40">
                  <td className="px-4 py-2.5">
                    {entry.is_dir ? (
                      <button
                        onClick={() => loadDir(entry.path)}
                        className="flex cursor-pointer items-center gap-2 font-medium text-emerald-400 hover:underline"
                      >
                        <Folder className="h-4 w-4" />
                        {entry.name}
                      </button>
                    ) : (
                      <span className="flex items-center gap-2 text-slate-200">
                        <FileText className="h-4 w-4 text-slate-400" />
                        {entry.name}
                      </span>
                    )}
                  </td>
                  <td className="px-4 py-2.5 font-mono tabular-nums text-slate-400">
                    {entry.is_dir ? '—' : formatBytes(entry.size)}
                  </td>
                  <td className="px-4 py-2.5 font-mono text-slate-400">{entry.mode}</td>
                  <td className="px-4 py-2.5 text-right">
                    <div className="inline-flex items-center gap-1">
                      {!entry.is_dir && (
                        <button
                          onClick={() => handleDownload(entry)}
                          title="Скачать"
                          className="cursor-pointer rounded p-1 text-slate-400 hover:bg-slate-700 hover:text-slate-100"
                        >
                          <Download className="h-3.5 w-3.5" />
                        </button>
                      )}
                      <button
                        onClick={() => handleRename(entry)}
                        title="Переименовать"
                        className="cursor-pointer rounded p-1 text-slate-400 hover:bg-slate-700 hover:text-slate-100"
                      >
                        <Pencil className="h-3.5 w-3.5" />
                      </button>
                      <button
                        onClick={() => handleDelete(entry)}
                        title="Удалить"
                        className="cursor-pointer rounded p-1 text-slate-400 hover:bg-red-500/20 hover:text-red-400"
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
