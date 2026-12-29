import React, { useState } from 'react';
import { Plus, Trash2, Pencil, Copy, Check, X, ChevronDown, ChevronRight, LayoutGrid, List,
  CircleAlert, TriangleAlert, ArrowUpRight, Server } from 'lucide-react';
import { AlertPage, AuthUser, ServerNode, statusLabels } from '../types';
import { apiFetch, formatUptime } from '../api';
import { PinnedChartsSection } from './PinnedChartsSection';
import { OutgoingTraffic, readPinnedTraffic, writePinnedTraffic } from './OutgoingTraffic';
import { Dialog } from './Dialog';
import { Incident } from './Incident';

interface DashboardViewProps {
  user: AuthUser;
  servers: ServerNode[];
  summary?: AlertPage;
  onSelectServer: (id: number) => void;
  onOpenAlerts: () => void;
  onRefresh: () => void;
  loading: boolean;
  failed: boolean;
  port?: number;
  paused: boolean;
}

const priority = { offline: 0, warning: 1, online: 2 };
const viewKey = 'infrapulse_server_view';
const percent = new Intl.NumberFormat('ru-RU', { maximumFractionDigits: 1 });

function Gauge({ label, value }: { label: string; value: number }) {
  return (
    <span className="gauge" data-hot={value > 90}>
      <span className="gauge-name">{label}</span>
      <span className="meter"><span style={{ width: Math.min(100, Math.max(0, value)) + '%' }} /></span>
      <strong>{percent.format(value)}%</strong>
    </span>
  );
}

function Incidents({ summary, onOpen, onIncident }: { summary: AlertPage; onOpen: () => void; onIncident: (id:number) => void }) {
  const [expanded, setExpanded] = useState(false);
  const first = summary.items[0];
  if (!first) return null;
  const Icon = first.severity === 'critical' ? CircleAlert : TriangleAlert;
  const remaining = summary.total - 1;
  const plural = new Intl.PluralRules('ru').select(remaining);
  const noun = plural === 'one' ? 'инцидент' : plural === 'few' ? 'инцидента' : 'инцидентов';
  return (
    <section className="incident" data-severity={first.severity} aria-label="Активные инциденты">
      <button className="incident-title" onClick={() => remaining ? setExpanded(!expanded) : onIncident(first.id)}
        aria-expanded={remaining ? expanded : undefined}>
        <Icon />
        <span><b>{first.server_name}</b> · {first.message.replace(first.server_name + ': ', '')}</span>
        <span className="incident-count">{remaining ? expanded ? 'Свернуть' : 'Ещё ' + remaining + ' ' + noun : 'Подробнее'}</span>
        {remaining ? <ChevronDown className="arrow" /> : <ChevronRight />}
      </button>
      {expanded && remaining > 0 && <div className="incident-rest">
        {summary.items.map(a => <div key={a.id}><TriangleAlert /><button className="cursor-pointer text-left hover:underline" onClick={() => onIncident(a.id)}>{a.message}</button></div>)}
        <button className="soft-btn" onClick={onOpen}>Все активные инциденты ({summary.total}) <ArrowUpRight /></button>
      </div>}
    </section>
  );
}

function lastSeen(server: ServerNode) {
  if (!server.last_seen_at) return 'Агент ещё не подключался';
  const date = new Date(server.last_seen_at);
  const day = date.toDateString() === new Date().toDateString() ? '' : date.toLocaleDateString('ru-RU') + ' ';
  return 'Последний отклик ' + day + 'в ' + date.toLocaleTimeString('ru-RU');
}

export function DashboardView({
  user, servers, summary, onSelectServer, onRefresh, onOpenAlerts, failed, loading, paused, port,
}: DashboardViewProps) {
  const [layout, setLayout] = useState<'list' | 'cards'>(() => {
    try { return localStorage.getItem(viewKey) === 'cards' ? 'cards' : 'list'; } catch { return 'list'; }
  });
  const [expanded, setExpanded] = useState<number | null>(null);
  const [incident, setIncident] = useState<number>();
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState('');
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
  const [pinnedTraffic, setPinnedTraffic] = useState<number[]>(() => readPinnedTraffic(user.id));

  const savePinnedTraffic = (next: number[]) => {
    if (!writePinnedTraffic(user.id, next)) {
      setError('Браузер не сохранил закреплённый блок трафика.');
      return;
    }
    setError('');
    setPinnedTraffic(next);
  };

  const pinTraffic = (serverId: number) => {
    if (!pinnedTraffic.includes(serverId)) savePinnedTraffic([...pinnedTraffic, serverId]);
    requestAnimationFrame(() => document.getElementById('outgoing-traffic-' + serverId)?.scrollIntoView({ block: 'nearest' }));
  };

  const unpinTraffic = (serverId: number) => {
    savePinnedTraffic(pinnedTraffic.filter(id => id !== serverId));
  };


  const admin = user.role === 'Administrator';
  const ordered = [...servers].sort((a,b) => priority[a.status] - priority[b.status]);
  const totals = [
    ['Всего узлов', servers.length, 'all'],
    ['В норме', servers.filter(s => s.status === 'online').length, 'online'],
    ['Предупреждения', servers.filter(s => s.status === 'warning').length, 'warning'],
    ['Недоступны', servers.filter(s => s.status === 'offline').length, 'offline'],
  ] as const;

  const openForm = (server: ServerNode | null) => {
    setError('');
    setCopied(false);
    setCreatedAgent(null);
    setEditingServer(server);
    setNewName(server?.name ?? '');
    setNewIP(server?.ip_address ?? '');
    setShowAdd(true);
  };

  const handleAddServer = async (e: React.FormEvent) => {
    e.preventDefault();
    if (saving) return;
    setSaving(true);
    setError('');
    try {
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
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Ошибка сохранения');
    } finally { setSaving(false); }
  };

  const handleDelete = async (server: ServerNode) => {
    if (!confirm('Удалить сервер «' + server.name + '» и всю его историю метрик?')) return;
    setError('');
    try {
      await apiFetch('/api/servers/' + server.id, { method: 'DELETE' });
      setExpanded(null);
      onRefresh();
    } catch { setError('Не удалось удалить сервер'); }
  };

  return (
    <div className="overview">
      <h1 className="sr-only">Обзор узлов</h1>
      <div className="node-totals">
        {totals.map(([label, count, kind]) => (
          <div key={kind} data-kind={kind}><b>{loading ? '—' : count}</b><span>{label}</span></div>
        ))}
      </div>
      {summary && <Incidents summary={summary} onOpen={onOpenAlerts} onIncident={setIncident} />}
      {incident && <Incident id={incident} user={user} close={() => setIncident(undefined)} refresh={onRefresh} />}
      <div className="nodes-toolbar">
        <div className="view-switch" role="group" aria-label="Режим отображения серверов">
          {(['list', 'cards'] as const).map(mode => {
            const Icon = mode === 'list' ? List : LayoutGrid;
            return <button key={mode} aria-pressed={mode === layout} onClick={() => {
              setLayout(mode);
              try { localStorage.setItem(viewKey, mode); } catch { /* Private browsing */ }
            }}><Icon />{mode === 'list' ? 'Список' : 'Карточки'}</button>;
          })}
        </div>
        {admin && <button className="primary-btn" onClick={() => openForm(null)} aria-label="Добавить сервер">
          <Plus /><span>Добавить<span className="add-suffix"> сервер</span></span>
        </button>}
      </div>
      {error && !showAdd && <p role="alert" className="data-error">{error}</p>}
      {ordered.length ? (
        <section className={'nodes ' + layout} aria-label="Серверы">
          <div className="node-caption" aria-hidden="true">
            <span>Сервер</span><span>Состояние</span><span>CPU</span><span>RAM</span><span>Диск</span>
          </div>
          {ordered.map(srv => {
            const t = srv.status === 'offline' ? undefined : srv.latest;
            const open = expanded === srv.id;
            const warning = srv.status === 'warning' && t && Math.max(t.cpu_percent,t.mem_percent,t.disk_percent,...(t.disks ?? []).map(d=>d.used_percent)) > 90;
            return (
              <article key={srv.id} className="node" data-kind={srv.status}>
                <div className="node-data">
                  <div className="node-host">
                    <button className="node-name" aria-label={'Открыть ' + srv.name} onClick={() => onSelectServer(srv.id)}>{srv.name}</button>
                    <span>{srv.ip_address}</span>
                  </div>
                  <span className="node-status">{warning ? 'Перегрузка' : statusLabels[srv.status]}</span>
                  {t ? <>
                    <Gauge label="CPU" value={t.cpu_percent} />
                    <Gauge label="RAM" value={t.mem_percent} />
                    <Gauge label="Диск" value={t.disk_percent} />
                  </> : <span className="node-unavailable">{srv.status === 'offline' ? lastSeen(srv) : 'Ожидание данных…'}</span>}
                  <button className="node-expand" aria-label={(open ? 'Свернуть ' : 'Сведения и действия для ') + srv.name}
                    aria-expanded={open} aria-controls={'node-' + srv.id} onClick={() => setExpanded(open ? null : srv.id)}>
                    <ChevronDown className="arrow" />
                  </button>
                </div>
                <div className="node-meta" id={'node-' + srv.id} hidden={!open}>
                  <div className="node-facts">
                    <b>{srv.os_name} {srv.os_version}</b>
                    {srv.agent_ver && <span>Агент {srv.agent_ver}</span>}
                    {!!srv.cpu_cores && <span>Ядер CPU {srv.cpu_cores}</span>}
                    {!!srv.mem_total_mb && <span>{percent.format(srv.mem_total_mb/1024)} ГБ ОЗУ</span>}
                    {t && <>
                      <span>Диск {percent.format(t.disk_total_gb)} ГБ</span>
                      <span>В работе {formatUptime(t.uptime_sec)}</span>
                      <span>Процессов {t.process_count}</span>
                      <span>↓ {t.net_rx_mbps.toFixed(2)} ↑ {t.net_tx_mbps.toFixed(2)} МБ/с</span>
                    </>}
                  </div>
                  <div className="flex flex-wrap items-center gap-2">
                    <button className="soft-btn" onClick={() => onSelectServer(srv.id)}>Подробнее <ArrowUpRight /></button>
                    {admin && <>
                      <button className="icon-btn" onClick={() => openForm(srv)} aria-label={'Редактировать ' + srv.name} title="Редактировать сервер"><Pencil /></button>
                      <button className="icon-btn danger" onClick={() => handleDelete(srv)} aria-label={'Удалить ' + srv.name} title="Удалить сервер"><Trash2 /></button>
                    </>}
                  </div>
                </div>
              </article>
            );
          })}
        </section>
      ) : <div className="empty-nodes" role="status"><Server />
        {failed ? 'Список серверов недоступен' : loading ? 'Загрузка серверов…' : 'Серверов пока нет'}
      </div>}
      <PinnedChartsSection
        servers={servers}
        paused={paused}
        loaded={!loading}
        userId={user.id}
        pinnedTraffic={pinnedTraffic}
        onPinTraffic={user.role !== 'Viewer' ? pinTraffic : undefined}
      />
      {user.role !== 'Viewer' && !loading && pinnedTraffic.map(id => {
        const srv = servers.find(s => s.id === id);
        if (!srv) return null;
        return (
          <OutgoingTraffic
            key={srv.id}
            id={'outgoing-traffic-' + srv.id}
            serverId={srv.id}
            serverName={srv.name}
            offline={srv.status === 'offline'}
            paused={paused}
            onOpenServer={() => onSelectServer(srv.id)}
            onRemove={() => unpinTraffic(srv.id)}
          />
        );
      })}
      {showAdd && (
        <Dialog label={editingServer ? 'Редактирование сервера' : 'Регистрация нового сервера'} onClose={() => setShowAdd(false)}>
          <div className="card-modal w-full max-w-lg rounded-xl border border-[var(--border-strong)] bg-[var(--bg-surface)] p-6">
            <div className="mb-4 flex items-center justify-between">
              <h3 className="text-base font-semibold text-[var(--text-primary)]">
                {editingServer ? 'Редактирование сервера' : 'Регистрация нового сервера'}
              </h3>
              <button
                onClick={() => {
                  setShowAdd(false);
                  setEditingServer(null);
                }}
                aria-label="Закрыть окно"
                className="flex h-8 w-8 cursor-pointer items-center justify-center rounded-md text-[var(--text-secondary)] hover:bg-[var(--bg-muted)] hover:text-[var(--text-primary)]"
              >
                <X className="h-4 w-4" />
              </button>
            </div>

            {error && <p role="alert" className="mb-3 text-sm text-[var(--status-err)]">{error}</p>}
            {!createdAgent ? (
              <form onSubmit={handleAddServer} className="space-y-4">
                <div>
                  <label htmlFor="server-name" className="mb-1.5 block text-[13px] font-medium text-[var(--text-secondary)]">
                    Символьное имя узла
                  </label>
                  <input
                    id="server-name" type="text"
                    placeholder="например: VPS-02 (Production)"
                    value={newName}
                    onChange={(e) => setNewName(e.target.value)}
                    className="w-full rounded-lg border border-[var(--border-strong)] bg-[var(--bg-inset)] px-3.5 py-2 text-sm text-[var(--text-primary)]"
                    required
                  />
                </div>
                <div>
                  <label htmlFor="server-ip" className="mb-1.5 block text-[13px] font-medium text-[var(--text-secondary)]">
                    IP-адрес
                  </label>
                  <input
                    type="text"
                    id="server-ip" placeholder="192.168.1.50"
                    value={newIP}
                    onChange={(e) => setNewIP(e.target.value)}
                    className="w-full rounded-lg border border-[var(--border-strong)] bg-[var(--bg-inset)] px-3.5 py-2 font-mono text-sm text-[var(--text-primary)]"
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
                    className="cursor-pointer rounded-lg border border-[var(--border-strong)] px-4 py-2 text-sm text-[var(--text-secondary)] hover:bg-[var(--bg-muted)]"
                  >
                    Отмена
                  </button>
                  <button
                    type="submit"
                    className="cursor-pointer rounded-lg bg-[var(--accent)] px-4 py-2 text-sm font-semibold text-[var(--accent-fg)] hover:bg-[var(--accent-hover)]"
                  >
                    {editingServer ? 'Сохранить' : 'Создать и выпустить токен'}
                  </button>
                </div>
              </form>
            ) : (() => {
              const wsProto = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
              const wsHost =
                import.meta.env.DEV && port
                  ? `${window.location.hostname}:${port}`
                  : window.location.host;
              const wsUrl = `${wsProto}//${wsHost}/ws/agent`;
              const installCmd = `curl -fsSL https://raw.githubusercontent.com/ohneRE-L/vps-monitoring/main/deploy/install-agent.sh | sudo bash -s -- -s ${wsUrl} -u ${createdAgent.agent_uid} -t ${createdAgent.agent_token} -l ${createdAgent.ip_address}`;
              const agentCmd = `server-agent -server ${wsUrl} -uid ${createdAgent.agent_uid} -token ${createdAgent.agent_token} -listen-ip ${createdAgent.ip_address}`;
              return (
                <div className="space-y-4">
                  <p className="text-sm text-[var(--status-ok)]">
                    Узел зарегистрирован ({createdAgent.ip_address}). Установите агент как systemd-службу одной командой:
                  </p>
                  <div className="break-all rounded-lg border border-[var(--accent-border)] bg-[var(--bg-inset)] p-3 font-mono text-[13px] text-[var(--text-primary)]">
                    {installCmd}
                  </div>
                  <div className="flex justify-end">
                    <button
                      onClick={async () => {
                        try { await navigator.clipboard.writeText(installCmd); }
                        catch { setError('Не удалось скопировать. Выделите команду вручную.'); return; }
                        setCopied(true);
                        setTimeout(() => setCopied(false), 2000);
                      }}
                      className="flex cursor-pointer items-center gap-1.5 rounded-lg bg-[var(--accent)] px-3.5 py-2 text-sm font-semibold text-[var(--accent-fg)] hover:bg-[var(--accent-hover)]"
                    >
                      {copied ? <Check className="h-4 w-4" /> : <Copy className="h-4 w-4" />}
                      {copied ? 'Скопировано' : 'Копировать установщик'}
                    </button>
                  </div>
                  <div>
                    <div className="mb-1 text-[13px] text-[var(--text-secondary)]">Или ручной запуск бинарника:</div>
                    <div className="break-all rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-inset)] p-2.5 font-mono text-[13px] text-[var(--text-secondary)]">
                      {agentCmd}
                    </div>
                  </div>
                  <p className="text-[13px] text-[var(--text-muted)]">
                    В <code className="text-[var(--text-secondary)]">-s</code> указан адрес центрального сервера. Если
                    панель открыта через <code className="text-[var(--text-secondary)]">localhost</code>, замените его на
                    внешний IP или домен центрального сервера.
                  </p>
                  <div className="flex justify-end">
                    <button
                      onClick={() => setShowAdd(false)}
                      className="cursor-pointer rounded-lg border border-[var(--border-strong)] px-4 py-2 text-sm text-[var(--text-primary)] hover:bg-[var(--bg-muted)]"
                    >
                      Готово
                    </button>
                  </div>
                </div>
              );
            })()}
          </div>

        </Dialog>
      )}
    </div>
  );
}
