import React, { useState } from 'react';
import {
  Server,
  Plus,
  Trash2,
  Pencil,
  Activity,
  Network,
  AlertTriangle,
  Copy,
  Check,
  X,
} from 'lucide-react';
import { AlertItem, AuthUser, ServerNode } from '../types';
import { apiFetch, formatUptime } from '../api';
import { PinnedChartsSection } from './PinnedChartsSection';

interface DashboardViewProps {
  user: AuthUser;
  servers: ServerNode[];
  alerts: AlertItem[];
  onSelectServer: (id: number) => void;
  onRefresh: () => void;
}

const StatusBadge: React.FC<{ status: ServerNode['status'] }> = ({ status }) => {
  const map = {
    online: 'border-emerald-500/40 bg-emerald-500/15 text-emerald-400',
    warning: 'border-amber-500/40 bg-amber-500/15 text-amber-400',
    offline: 'border-red-500/40 bg-red-500/15 text-red-400',
  };
  const labels = {
    online: 'Online',
    warning: 'Warning',
    offline: 'Offline',
  };
  return (
    <span className={`inline-flex items-center gap-1.5 rounded-full border px-2.5 py-0.5 text-xs font-medium ${map[status]}`}>
      <span
        className={`h-1.5 w-1.5 rounded-full ${
          status === 'online' ? 'bg-emerald-400' : status === 'warning' ? 'bg-amber-400' : 'bg-red-400'
        }`}
      />
      {labels[status]}
    </span>
  );
};

const MetricBar: React.FC<{ label: string; value: number; detail: string }> = ({ label, value, detail }) => {
  const clamped = Math.min(100, Math.max(0, value));
  const barColor =
    clamped > 90 ? 'bg-red-500' : clamped > 75 ? 'bg-amber-500' : 'bg-emerald-500';
  return (
    <div>
      <div className="mb-1 flex items-center justify-between text-xs">
        <span className="text-slate-400">{label}</span>
        <span className="font-mono tabular-nums text-slate-200">{detail}</span>
      </div>
      <div className="h-1.5 w-full overflow-hidden rounded-full bg-slate-800">
        <div className={`h-full rounded-full transition-all duration-300 ${barColor}`} style={{ width: `${clamped}%` }} />
      </div>
    </div>
  );
};

export const DashboardView: React.FC<DashboardViewProps> = ({
  user,
  servers,
  alerts,
  onSelectServer,
  onRefresh,
}) => {
  const [showAdd, setShowAdd] = useState(false);
  const [editingServer, setEditingServer] = useState<ServerNode | null>(null);
  const [newName, setNewName] = useState('');
  const [newIP, setNewIP] = useState('');
  const [createdAgent, setCreatedAgent] = useState<{
    agent_uid: string;
    agent_token: string;
    ip_address: string;
  } | null>(null);
  const [copied, setCopied] = useState(false);

  const onlineCount = servers.filter((s) => s.status === 'online').length;
  const warningCount = servers.filter((s) => s.status === 'warning').length;
  const offlineCount = servers.filter((s) => s.status === 'offline').length;
  const activeAlerts = alerts.filter((a) => a.status === 'active').length;

  const handleAddServer = async (e: React.FormEvent) => {
    e.preventDefault();
    if (editingServer) {
      await apiFetch(`/api/servers/${editingServer.id}`, {
        method: 'PUT',
        body: JSON.stringify({ name: newName, ip_address: newIP }),
      });
      setEditingServer(null);
      setShowAdd(false);
      setNewName('');
      setNewIP('');
      onRefresh();
      return;
    }
    const res = await apiFetch<{ agent_uid: string; agent_token: string; ip_address: string }>('/api/servers', {
      method: 'POST',
      body: JSON.stringify({ name: newName, ip_address: newIP }),
    });
    setCreatedAgent(res);
    setNewName('');
    setNewIP('');
    onRefresh();
  };

  const openEditModal = (e: React.MouseEvent, srv: ServerNode) => {
    e.stopPropagation();
    setCreatedAgent(null);
    setEditingServer(srv);
    setNewName(srv.name);
    setNewIP(srv.ip_address);
    setShowAdd(true);
  };

  const handleDelete = async (e: React.MouseEvent, id: number, name: string) => {
    e.stopPropagation();
    if (!confirm(`Удалить сервер «${name}» и всю его историю метрик?`)) return;
    await apiFetch(`/api/servers/${id}`, { method: 'DELETE' });
    onRefresh();
  };

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div>
          <h2 className="text-xl font-semibold text-slate-100">Обзор инфраструктуры</h2>
          <p className="text-sm text-slate-400">Непрерывный Push-мониторинг узлов в реальном времени</p>
        </div>
        {user.role === 'Administrator' && (
          <button
            onClick={() => {
              setCreatedAgent(null);
              setEditingServer(null);
              setNewName('');
              setNewIP('');
              setShowAdd(true);
            }}
            className="flex cursor-pointer items-center gap-2 rounded-lg bg-[#22C55E] px-4 py-2 text-sm font-semibold text-slate-950 transition hover:bg-emerald-400"
          >
            <Plus className="h-4 w-4" />
            Добавить сервер
          </button>
        )}
      </div>

      {/* KPI Summary */}
      <div className="grid grid-cols-2 gap-4 lg:grid-cols-4">
        <div className="rounded-xl border border-slate-700/70 bg-[#1B2336] p-4">
          <div className="text-xs font-medium text-slate-400">Всего серверов</div>
          <div className="mt-1 font-mono text-2xl font-bold tabular-nums text-slate-100">{servers.length}</div>
        </div>
        <div className="rounded-xl border border-emerald-500/25 bg-[#1B2336] p-4">
          <div className="text-xs font-medium text-emerald-400">В сети (Online)</div>
          <div className="mt-1 font-mono text-2xl font-bold tabular-nums text-emerald-400">{onlineCount}</div>
        </div>
        <div className="rounded-xl border border-amber-500/25 bg-[#1B2336] p-4">
          <div className="text-xs font-medium text-amber-400">Предупреждения (Warning)</div>
          <div className="mt-1 font-mono text-2xl font-bold tabular-nums text-amber-400">{warningCount}</div>
        </div>
        <div className="rounded-xl border border-red-500/25 bg-[#1B2336] p-4">
          <div className="text-xs font-medium text-red-400">Недоступны / Алерты</div>
          <div className="mt-1 font-mono text-2xl font-bold tabular-nums text-red-400">
            {offlineCount} / {activeAlerts}
          </div>
        </div>
      </div>

      {/* Active Alerts Strip */}
      {activeAlerts > 0 && (
        <div className="rounded-xl border border-amber-500/40 bg-amber-500/10 px-4 py-3">
          <div className="flex items-center gap-2 text-sm font-medium text-amber-300">
            <AlertTriangle className="h-4 w-4 shrink-0" />
            <span>Активные инциденты ({activeAlerts}):</span>
            <span className="truncate text-amber-200/90">
              {alerts.find((a) => a.status === 'active')?.message}
            </span>
          </div>
        </div>
      )}

      {/* Pinned Custom Charts */}
      <PinnedChartsSection servers={servers} />

      {/* Server Cards Grid */}
      <div className="grid gap-4 md:grid-cols-2 xl:grid-cols-3">
        {servers.map((srv) => {
          const t = srv.latest;
          return (
            <div
              key={srv.id}
              onClick={() => onSelectServer(srv.id)}
              className="group cursor-pointer rounded-xl border border-slate-700/70 bg-[#1B2336] p-5 transition hover:border-emerald-500/50 hover:bg-[#1E293B]"
            >
              <div className="mb-4 flex items-start justify-between gap-3">
                <div className="flex items-center gap-3">
                  <div className="flex h-10 w-10 items-center justify-center rounded-lg border border-slate-700 bg-[#272F42] text-slate-200">
                    <Server className="h-5 w-5" />
                  </div>
                  <div>
                    <h3 className="font-semibold text-slate-100 group-hover:text-emerald-400 transition">
                      {srv.name}
                    </h3>
                    <div className="font-mono text-xs text-slate-400">
                      {srv.ip_address} · {srv.os_name} · v{srv.agent_ver || '1.0.0'}
                    </div>
                  </div>
                </div>
                <div className="flex items-center gap-2">
                  <StatusBadge status={srv.status} />
                  {user.role === 'Administrator' && (
                    <>
                      <button
                        onClick={(e) => openEditModal(e, srv)}
                        title="Редактировать сервер"
                        className="cursor-pointer rounded p-1 text-slate-500 transition hover:bg-slate-700/70 hover:text-slate-200"
                      >
                        <Pencil className="h-4 w-4" />
                      </button>
                      <button
                        onClick={(e) => handleDelete(e, srv.id, srv.name)}
                        title="Удалить сервер"
                        className="cursor-pointer rounded p-1 text-slate-500 transition hover:bg-red-500/15 hover:text-red-400"
                      >
                        <Trash2 className="h-4 w-4" />
                      </button>
                    </>
                  )}
                </div>
              </div>

              <div className="space-y-3">
                <MetricBar
                  label="CPU"
                  value={t?.cpu_percent ?? 0}
                  detail={t ? `${t.cpu_percent.toFixed(1)}% (${srv.cpu_cores || '—'} ядер)` : '—'}
                />
                <MetricBar
                  label="RAM"
                  value={t?.mem_percent ?? 0}
                  detail={
                    t
                      ? `${t.mem_percent.toFixed(1)}% (${Math.round(t.mem_used_mb)}/${Math.round(t.mem_total_mb)} МБ)`
                      : '—'
                  }
                />
                <MetricBar
                  label="Диск"
                  value={t?.disk_percent ?? 0}
                  detail={
                    t
                      ? `${t.disk_percent.toFixed(1)}% (${t.disk_used_gb.toFixed(1)}/${t.disk_total_gb.toFixed(1)} ГБ)`
                      : '—'
                  }
                />
              </div>

              <div className="mt-4 flex items-center justify-between border-t border-slate-700/60 pt-3 text-xs text-slate-400 tabular-nums">
                <span className="flex items-center gap-1">
                  <Network className="h-3.5 w-3.5" />
                  {t ? `↓${t.net_rx_mbps.toFixed(2)} ↑${t.net_tx_mbps.toFixed(2)} МБ/с` : 'Нет потока'}
                </span>
                <span className="flex items-center gap-2">
                  {t && <span>{t.process_count} проц.</span>}
                  <span className="flex items-center gap-1">
                    <Activity className="h-3.5 w-3.5" />
                    {formatUptime(t?.uptime_sec ?? srv.uptime_sec)}
                  </span>
                </span>
              </div>
            </div>
          );
        })}
      </div>

      {/* Add Server Modal */}
      {showAdd && (
        <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/60 p-4 backdrop-blur-sm">
          <div className="w-full max-w-lg rounded-2xl border border-slate-700 bg-[#1B2336] p-6 shadow-2xl">
            <div className="mb-4 flex items-center justify-between">
              <h3 className="text-lg font-semibold text-slate-100">
                {editingServer ? 'Редактирование сервера' : 'Регистрация нового сервера'}
              </h3>
              <button
                onClick={() => {
                  setShowAdd(false);
                  setEditingServer(null);
                }}
                className="cursor-pointer rounded p-1 text-slate-400 hover:bg-slate-700 hover:text-slate-100"
              >
                <X className="h-5 w-5" />
              </button>
            </div>

            {!createdAgent ? (
              <form onSubmit={handleAddServer} className="space-y-4">
                <div>
                  <label className="mb-1 block text-xs font-medium text-slate-300">Символьное имя узла</label>
                  <input
                    type="text"
                    placeholder="например: VPS-02 (Production)"
                    value={newName}
                    onChange={(e) => setNewName(e.target.value)}
                    className="w-full rounded-lg border border-slate-600 bg-[#0F172A] px-3 py-2 text-sm text-slate-100 outline-none focus:border-emerald-500"
                    required
                  />
                </div>
                <div>
                  <label className="mb-1 block text-xs font-medium text-slate-300">IP-адрес</label>
                  <input
                    type="text"
                    placeholder="192.168.1.50"
                    value={newIP}
                    onChange={(e) => setNewIP(e.target.value)}
                    className="w-full rounded-lg border border-slate-600 bg-[#0F172A] px-3 py-2 font-mono text-sm text-slate-100 outline-none focus:border-emerald-500"
                    required
                  />
                </div>
                <div className="flex justify-end gap-2 pt-2">
                  <button
                    type="button"
                    onClick={() => {
                      setShowAdd(false);
                      setEditingServer(null);
                    }}
                    className="cursor-pointer rounded-lg border border-slate-600 px-4 py-2 text-sm text-slate-300 hover:bg-slate-800"
                  >
                    Отмена
                  </button>
                  <button
                    type="submit"
                    className="cursor-pointer rounded-lg bg-[#22C55E] px-4 py-2 text-sm font-semibold text-slate-950 hover:bg-emerald-400"
                  >
                    {editingServer ? 'Сохранить' : 'Создать и выпустить токен'}
                  </button>
                </div>
              </form>
            ) : (() => {
              const wsProto = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
              const wsHost =
                window.location.port === '5173'
                  ? `${window.location.hostname}:8080`
                  : window.location.host;
              const wsUrl = `${wsProto}//${wsHost}/ws/agent`;
              const installCmd = `curl -fsSL https://raw.githubusercontent.com/ohneRE-L/vps-monitoring/main/deploy/install-agent.sh | sudo bash -s -- -s ${wsUrl} -u ${createdAgent.agent_uid} -t ${createdAgent.agent_token} -l ${createdAgent.ip_address}`;
              const agentCmd = `server-agent -server ${wsUrl} -uid ${createdAgent.agent_uid} -token ${createdAgent.agent_token} -listen-ip ${createdAgent.ip_address}`;
              return (
                <div className="space-y-4">
                  <p className="text-sm text-emerald-300">
                    Узел зарегистрирован ({createdAgent.ip_address}). Установите агент как systemd-службу одной командой:
                  </p>
                  <div className="break-all rounded-lg border border-emerald-500/30 bg-[#0F172A] p-3 font-mono text-xs text-slate-200">
                    {installCmd}
                  </div>
                  <div className="flex justify-end">
                    <button
                      onClick={() => {
                        navigator.clipboard.writeText(installCmd);
                        setCopied(true);
                        setTimeout(() => setCopied(false), 2000);
                      }}
                      className="flex cursor-pointer items-center gap-1.5 rounded-lg bg-[#22C55E] px-3 py-1.5 text-xs font-semibold text-slate-950 hover:bg-emerald-400"
                    >
                      {copied ? <Check className="h-3.5 w-3.5" /> : <Copy className="h-3.5 w-3.5" />}
                      {copied ? 'Скопировано' : 'Копировать установщик'}
                    </button>
                  </div>
                  <div>
                    <div className="mb-1 text-xs text-slate-400">Или ручной запуск бинарника:</div>
                    <div className="break-all rounded-lg border border-slate-700 bg-[#0F172A] p-2.5 font-mono text-[11px] text-slate-300">
                      {agentCmd}
                    </div>
                  </div>
                  <p className="text-xs text-slate-400">
                    Примечание: в <code className="text-slate-300">-s</code> указан адрес центрального сервера. Если
                    панель открыта через <code className="text-slate-300">localhost</code>, замените его на внешний IP
                    или домен центрального сервера.
                  </p>
                  <div className="flex justify-end">
                    <button
                      onClick={() => setShowAdd(false)}
                      className="cursor-pointer rounded-lg border border-slate-600 px-4 py-2 text-sm text-slate-200 hover:bg-slate-800"
                    >
                      Готово
                    </button>
                  </div>
                </div>
              );
            })()}
          </div>
        </div>
      )}
    </div>
  );
};
