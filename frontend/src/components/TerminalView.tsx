import React, { useState } from 'react';
import { Terminal, Play, ShieldAlert } from 'lucide-react';
import { AuthUser, ServerNode, statusLabels } from '../types';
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
  const [confirmPending, setConfirmPending] = useState<{command:string; token:string} | null>(null);
  const [errorMsg, setErrorMsg] = useState('');

  const targetId = selectedServerId ?? servers[0]?.id ?? null;
  const targetServer = servers.find((s) => s.id === targetId);
  const isWindows = targetServer?.os_name?.toLowerCase().includes('windows') ?? false;
  const presets = isWindows
    ? ['whoami', 'hostname', 'tasklist', 'netstat -an']
    : ['uptime', 'df -h', 'free -m', 'ps aux'];

  const exec = async (cmdText: string, confirmation?: string) => {
    if (!targetId || running) return;
    setConfirmPending(null);
    setRunning(true);
    setErrorMsg('');
    try {
      const res = await apiFetch<CmdHistoryItem>(`/api/servers/${targetId}/exec`, {
        method: 'POST',
        body: JSON.stringify({ command: cmdText, confirmation }),
      });
      setHistory((prev) => [{ ...res, command: cmdText }, ...prev]);
      setConfirmPending(null);
    } catch (err) {
      const e = err as Error & { confirmation?: string };
      if (e.confirmation) {
        setConfirmPending({command:cmdText,token:e.confirmation});
      } else {
        setErrorMsg(e.message);
      }
    } finally {
      setRunning(false);
    }
  };

  return (
    <div className="space-y-5">
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div>
          <h1 className="text-[22px] font-semibold tracking-tight text-[var(--text-primary)]">
            Удалённое выполнение команд
          </h1>
          <p className="text-sm text-[var(--text-secondary)]">
            {user.role === 'Operator'
              ? 'Оператор · доступны диагностические команды'
              : 'Для команд вне списка диагностики требуется разрешение агента и подтверждение.'}
          </p>
        </div>

        <select
          aria-label="Выбор целевого сервера"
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

      {errorMsg && (
        <div className="rounded-lg border border-[var(--status-err-border)] bg-[var(--status-err-soft)] px-4 py-2.5 text-sm text-[var(--status-err)]">
          {errorMsg}
        </div>
      )}

      {confirmPending && (
        <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-[var(--status-warn-border)] bg-[var(--status-warn-soft)] p-4">
          <div className="flex items-center gap-2.5 text-sm text-[var(--status-warn)]">
            <ShieldAlert className="h-5 w-5 shrink-0" />
            <span>
              Выполнить на сервере <b>{targetServer?.name}</b> команду <code className="rounded bg-[var(--bg-inset)] px-1.5 py-0.5 font-mono text-[var(--text-primary)]">{confirmPending.command}</code>?
            </span>
          </div>
          <div className="flex gap-2">
            <button
              onClick={() => setConfirmPending(null)}
              className="cursor-pointer rounded-lg border border-[var(--border-strong)] bg-[var(--bg-surface)] px-3.5 py-1.5 text-[13px] text-[var(--text-secondary)] hover:bg-[var(--bg-muted)]"
            >
              Отмена
            </button>
            <button
              onClick={() => exec(confirmPending.command, confirmPending.token)}
              className="cursor-pointer rounded-lg bg-[var(--status-err-solid)] px-3.5 py-1.5 text-[13px] font-semibold text-white hover:opacity-90"
            >
              Подтвердить и выполнить
            </button>
          </div>
        </div>
      )}

      <form
        onSubmit={(e) => {
          e.preventDefault();
          exec(command);
        }}
        className="flex gap-2"
      >
        <div className="relative flex-1">
          <Terminal className="pointer-events-none absolute top-3 left-3.5 h-4 w-4 text-[var(--accent-text)]" />
          <input
            type="text"
            value={command}
            onChange={(e) => { setConfirmPending(null); setCommand(e.target.value); }}
            placeholder="Введите команду, например: df -h"
            className="w-full rounded-lg border border-[var(--border-strong)] bg-[var(--bg-surface)] py-2.5 pr-4 pl-10 font-mono text-sm text-[var(--text-primary)]"
          />
        </div>
        <button
          type="submit"
          disabled={running || !targetId}
          className="flex min-h-10 cursor-pointer items-center gap-2 rounded-lg bg-[var(--accent)] px-5 py-2.5 text-sm font-semibold text-[var(--accent-fg)] transition-colors hover:bg-[var(--accent-hover)] disabled:opacity-50"
        >
          <Play className="h-4 w-4" />
          {running ? 'Выполнение…' : 'Выполнить'}
        </button>
      </form>

      <div className="flex flex-wrap items-center gap-2 text-[13px]">
        <span className="text-[var(--text-muted)]">Быстрые команды:</span>
        {presets.map((p) => (
          <button
            key={p}
            type="button"
            onClick={() => { setConfirmPending(null); setCommand(p); }}
            className="cursor-pointer rounded-md border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2.5 py-1 font-mono text-[13px] text-[var(--text-secondary)] transition-colors hover:border-[var(--accent-border)] hover:text-[var(--accent-text)]"
          >
            {p}
          </button>
        ))}
      </div>

      <div className="space-y-3">
        {history.map((item, idx) => (
          <div
            key={idx}
            className="rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-term)] p-4 font-mono text-[13px]"
          >
            <div className="mb-2 flex items-center justify-between border-b border-white/10 pb-2">
              <span className="font-semibold text-[var(--text-term-prompt)]">$ {item.command}</span>
              <span className="tabular-nums text-[var(--text-term-muted)]">
                exit={item.exit_code} · {item.duration_ms} мс
              </span>
            </div>
            {item.stdout && <pre className="whitespace-pre-wrap text-[var(--text-term)]">{item.stdout}</pre>}
            {item.stderr && <pre className="mt-1 whitespace-pre-wrap text-[var(--text-term-err)]">{item.stderr}</pre>}
            {item.error && <pre className="mt-1 whitespace-pre-wrap text-[var(--text-term-warn)]">{item.error}</pre>}
          </div>
        ))}
        {history.length === 0 && (
          <div className="rounded-xl border border-dashed border-[var(--border-strong)] bg-[var(--bg-surface)] p-6 text-center text-sm text-[var(--text-muted)]">
            Введите команду или выберите шаблон выше для выполнения на выбранном узле.
          </div>
        )}
      </div>
    </div>
  );
};
