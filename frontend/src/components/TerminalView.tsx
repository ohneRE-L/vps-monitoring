import React, { useState } from 'react';
import { Terminal, Play, ShieldAlert } from 'lucide-react';
import { AuthUser, ServerNode } from '../types';
import { apiFetch } from '../api';

interface TerminalViewProps {
  user: AuthUser;
  servers: ServerNode[];
  selectedServerId: number | null;
  onSelectServer: (id: number) => void;
}

interface CmdHistoryItem {
  command: string;
  exit_code: number;
  stdout: string;
  stderr: string;
  duration_ms: number;
  error?: string;
}

export const TerminalView: React.FC<TerminalViewProps> = ({
  user,
  servers,
  selectedServerId,
  onSelectServer,
}) => {
  const [command, setCommand] = useState('uptime');
  const [running, setRunning] = useState(false);
  const [history, setHistory] = useState<CmdHistoryItem[]>([]);
  const [confirmPending, setConfirmPending] = useState<string | null>(null);
  const [errorMsg, setErrorMsg] = useState('');

  const targetId = selectedServerId ?? servers[0]?.id ?? null;
  const targetServer = servers.find((s) => s.id === targetId);
  const isWindows = targetServer?.os_name?.toLowerCase().includes('windows') ?? false;
  const presets = isWindows
    ? ['whoami', 'hostname', 'tasklist | more', 'netstat -an | findstr LISTENING']
    : ['uptime', 'df -h', 'free -m', 'ps aux --sort=-%cpu | head -n 10'];

  const exec = async (cmdText: string, confirmed = false) => {
    if (!targetId) return;
    setRunning(true);
    setErrorMsg('');
    try {
      const res = await apiFetch<CmdHistoryItem>(`/api/servers/${targetId}/exec`, {
        method: 'POST',
        body: JSON.stringify({ command: cmdText, confirmed }),
      });
      setHistory((prev) => [{ ...res, command: cmdText }, ...prev]);
      setConfirmPending(null);
    } catch (err) {
      const e = err as Error & { requires_confirmation?: boolean };
      if (e.requires_confirmation) {
        setConfirmPending(cmdText);
      } else {
        setErrorMsg(e.message);
      }
    } finally {
      setRunning(false);
    }
  };

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div>
          <h2 className="text-xl font-semibold text-slate-100">Удалённое выполнение команд</h2>
          <p className="text-sm text-slate-400">
            {user.role === 'Operator'
              ? 'Режим Operator: разрешены безопасные диагностические команды (df, free, uptime, ps, systemctl status, docker ps)'
              : 'Полный административный доступ с подтверждением опасных операций и записью в аудит'}
          </p>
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

      {errorMsg && (
        <div className="rounded-lg border border-red-500/40 bg-red-500/10 px-4 py-2.5 text-sm text-red-300">
          {errorMsg}
        </div>
      )}

      {confirmPending && (
        <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-amber-500/50 bg-amber-500/10 p-4">
          <div className="flex items-center gap-2.5 text-sm text-amber-200">
            <ShieldAlert className="h-5 w-5 shrink-0 text-amber-400" />
            <span>
              Команда <code className="rounded bg-black/30 px-1.5 py-0.5 font-mono">{confirmPending}</code> отмечена как
              потенциально опасная. Подтвердить выполнение?
            </span>
          </div>
          <div className="flex gap-2">
            <button
              onClick={() => setConfirmPending(null)}
              className="cursor-pointer rounded-lg border border-slate-600 px-3 py-1.5 text-xs text-slate-300"
            >
              Отмена
            </button>
            <button
              onClick={() => exec(confirmPending, true)}
              className="cursor-pointer rounded-lg bg-red-500 px-3 py-1.5 text-xs font-semibold text-white hover:bg-red-400"
            >
              Подтвердить и выполнить
            </button>
          </div>
        </div>
      )}

      <form
        onSubmit={(e) => {
          e.preventDefault();
          exec(command, false);
        }}
        className="flex gap-2"
      >
        <div className="relative flex-1">
          <Terminal className="pointer-events-none absolute top-3 left-3.5 h-4 w-4 text-emerald-400" />
          <input
            type="text"
            value={command}
            onChange={(e) => setCommand(e.target.value)}
            placeholder="Введите команду, например: df -h"
            className="w-full rounded-lg border border-slate-600 bg-[#0F172A] py-2.5 pr-4 pl-10 font-mono text-sm text-slate-100 outline-none focus:border-emerald-500"
          />
        </div>
        <button
          type="submit"
          disabled={running || !targetId}
          className="flex cursor-pointer items-center gap-2 rounded-lg bg-[#22C55E] px-5 py-2.5 text-sm font-semibold text-slate-950 hover:bg-emerald-400 disabled:opacity-50"
        >
          <Play className="h-4 w-4" />
          {running ? 'Выполнение...' : 'Выполнить'}
        </button>
      </form>

      <div className="flex flex-wrap gap-1.5">
        {presets.map((p) => (
          <button
            key={p}
            type="button"
            onClick={() => setCommand(p)}
            className="cursor-pointer rounded-md border border-slate-700 bg-[#1B2336] px-2.5 py-1 font-mono text-xs text-slate-300 transition hover:border-emerald-500/50 hover:text-emerald-400"
          >
            {p}
          </button>
        ))}
      </div>

      <div className="space-y-3">
        {history.map((item, idx) => (
          <div key={idx} className="rounded-xl border border-slate-700/80 bg-[#0B1120] p-4 font-mono text-xs">
            <div className="mb-2 flex items-center justify-between border-b border-slate-800 pb-2">
              <span className="font-semibold text-emerald-400">$ {item.command}</span>
              <span className="tabular-nums text-slate-400">
                exit={item.exit_code} · {item.duration_ms} мс
              </span>
            </div>
            {item.stdout && <pre className="whitespace-pre-wrap text-slate-200">{item.stdout}</pre>}
            {item.stderr && <pre className="mt-1 whitespace-pre-wrap text-red-400">{item.stderr}</pre>}
            {item.error && <pre className="mt-1 whitespace-pre-wrap text-amber-400">{item.error}</pre>}
          </div>
        ))}
      </div>
    </div>
  );
};
