import React, { useEffect, useState } from 'react';
import {
  LayoutDashboard,
  Terminal,
  FolderOpen,
  ArrowRightLeft,
  Bell,
  Users,
  ScrollText,
  LogOut,
  Server,
  Radio,
  Pause,
  Play,
} from 'lucide-react';
import { AlertItem, AuthUser, ServerNode, TelemetryPayload } from './types';
import { apiFetch, getStoredToken, setStoredToken } from './api';
import { LoginView } from './components/LoginView';
import { DashboardView } from './components/DashboardView';
import { ServerDetailView } from './components/ServerDetailView';
import { TerminalView } from './components/TerminalView';
import { FileManagerView } from './components/FileManagerView';
import { P2PTransferView } from './components/P2PTransferView';
import { AlertsView, AuditLogsView, UsersRBACView } from './components/AlertsUsersAuditViews';

type NavTab = 'dashboard' | 'detail' | 'terminal' | 'files' | 'p2p' | 'alerts' | 'users' | 'audit';

export function App() {
  const [user, setUser] = useState<AuthUser | null>(null);
  const [checkingAuth, setCheckingAuth] = useState(true);
  const [tab, setTab] = useState<NavTab>('dashboard');
  const [servers, setServers] = useState<ServerNode[]>([]);
  const [alerts, setAlerts] = useState<AlertItem[]>([]);
  const [selectedServerId, setSelectedServerId] = useState<number | null>(null);
  const [livePaused, setLivePaused] = useState(false);
  const [wsConnected, setWsConnected] = useState(false);

  useEffect(() => {
    const tok = getStoredToken();
    if (!tok) {
      setCheckingAuth(false);
      return;
    }
    apiFetch<AuthUser>('/api/auth/me')
      .then(setUser)
      .catch(() => setStoredToken(null))
      .finally(() => setCheckingAuth(false));
  }, []);

  const loadData = async () => {
    if (!user) return;
    const [srvs, alrts] = await Promise.all([
      apiFetch<ServerNode[]>('/api/servers'),
      apiFetch<AlertItem[]>('/api/alerts'),
    ]);
    setServers(srvs);
    setAlerts(alrts);
  };

  useEffect(() => {
    if (!user) return;
    loadData();
  }, [user]);

  useEffect(() => {
    if (!user || livePaused) return;
    const tok = getStoredToken();
    if (!tok) return;
    const proto = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
    const wsUrl = `${proto}//${window.location.host}/ws/client?token=${encodeURIComponent(tok)}`;
    const ws = new WebSocket(wsUrl);

    ws.onopen = () => setWsConnected(true);
    ws.onclose = () => setWsConnected(false);
    ws.onmessage = (ev) => {
      try {
        const msg = JSON.parse(ev.data);
        if (msg.type === 'live_telemetry') {
          const t = msg.payload as TelemetryPayload;
          setServers((prev) =>
            prev.map((s) =>
              s.id === t.server_id
                ? {
                    ...s,
                    status: t.cpu_percent > 90 || t.mem_percent > 90 || t.disk_percent > 90 ? 'warning' : 'online',
                    uptime_sec: t.uptime_sec,
                    latest: t,
                  }
                : s
            )
          );
        } else if (msg.type === 'server_status') {
          const { server_id, status } = msg.payload;
          setServers((prev) => prev.map((s) => (s.id === server_id ? { ...s, status } : s)));
        } else if (msg.type === 'live_alert') {
          loadData();
        }
      } catch {
        // ignore malformed frame
      }
    };
    return () => ws.close();
  }, [user, livePaused]);

  if (checkingAuth) {
    return (
      <div className="flex min-h-dvh items-center justify-center bg-[#0F172A] text-sm text-slate-400">
        Загрузка InfraPulse...
      </div>
    );
  }

  if (!user) {
    return <LoginView onLogin={setUser} />;
  }

  const logout = async () => {
    await apiFetch('/api/auth/logout', { method: 'POST' }).catch(() => {});
    setStoredToken(null);
    setUser(null);
  };

  const selectedServer = servers.find((s) => s.id === selectedServerId) ?? null;

  const navItems: { id: NavTab; label: string; icon: React.ReactNode; roles: AuthUser['role'][] }[] = [
    { id: 'dashboard', label: 'Обзор узлов', icon: <LayoutDashboard className="h-4 w-4" />, roles: ['Administrator', 'Operator', 'Viewer'] },
    { id: 'terminal', label: 'Веб-консоль', icon: <Terminal className="h-4 w-4" />, roles: ['Administrator', 'Operator'] },
    { id: 'files', label: 'Файлы', icon: <FolderOpen className="h-4 w-4" />, roles: ['Administrator', 'Operator'] },
    { id: 'p2p', label: 'Agent-to-Agent', icon: <ArrowRightLeft className="h-4 w-4" />, roles: ['Administrator', 'Operator'] },
    { id: 'alerts', label: 'Уведомления', icon: <Bell className="h-4 w-4" />, roles: ['Administrator', 'Operator', 'Viewer'] },
    { id: 'users', label: 'Пользователи', icon: <Users className="h-4 w-4" />, roles: ['Administrator'] },
    { id: 'audit', label: 'Журнал аудита', icon: <ScrollText className="h-4 w-4" />, roles: ['Administrator'] },
  ];

  return (
    <div className="flex min-h-dvh flex-col bg-[#0F172A] text-slate-100 md:flex-row">
      {/* Sidebar */}
      <aside className="flex w-full shrink-0 flex-col border-b border-slate-800 bg-[#141B2D] p-4 md:w-64 md:border-r md:border-b-0">
        <div className="mb-6 flex items-center justify-between">
          <div className="flex items-center gap-2.5">
            <div className="flex h-9 w-9 items-center justify-center rounded-lg border border-emerald-500/30 bg-emerald-500/15 text-emerald-400">
              <Server className="h-5 w-5" />
            </div>
            <div>
              <div className="text-sm font-semibold tracking-tight">InfraPulse</div>
              <div className="text-[11px] text-slate-400">Go + PostgreSQL</div>
            </div>
          </div>
          <div className="flex items-center gap-2 md:hidden">
            <div className="text-right">
              <div className="text-xs font-medium text-slate-200">{user.username}</div>
              <div className="text-[10px] text-emerald-400">{user.role}</div>
            </div>
            <button
              onClick={logout}
              title="Выйти"
              className="cursor-pointer rounded-lg p-1.5 text-slate-400 hover:bg-slate-800 hover:text-red-400"
            >
              <LogOut className="h-4 w-4" />
            </button>
          </div>
        </div>

        <nav className="flex flex-1 flex-row gap-1 overflow-x-auto md:flex-col">
          {navItems
            .filter((item) => item.roles.includes(user.role))
            .map((item) => {
              const active = tab === item.id || (tab === 'detail' && item.id === 'dashboard');
              return (
                <button
                  key={item.id}
                  onClick={() => setTab(item.id)}
                  className={`flex shrink-0 cursor-pointer items-center gap-2.5 rounded-lg px-3 py-2 text-sm font-medium transition ${
                    active
                      ? 'bg-[#272F42] text-emerald-400'
                      : 'text-slate-400 hover:bg-slate-800/60 hover:text-slate-200'
                  }`}
                >
                  {item.icon}
                  <span>{item.label}</span>
                </button>
              );
            })}
        </nav>

        <div className="mt-4 hidden border-t border-slate-800 pt-4 md:block">
          <div className="mb-3 flex items-center justify-between text-xs">
            <span className="flex items-center gap-1.5 text-slate-400">
              <Radio className={`h-3.5 w-3.5 ${wsConnected && !livePaused ? 'text-emerald-400' : 'text-slate-500'}`} />
              {livePaused ? 'Пауза' : wsConnected ? 'Live-поток' : 'Переподкл...'}
            </span>
            <button
              onClick={() => setLivePaused((p) => !p)}
              title={livePaused ? 'Возобновить поток' : 'Пауза'}
              className="cursor-pointer rounded p-1 text-slate-400 hover:bg-slate-800 hover:text-slate-200"
            >
              {livePaused ? <Play className="h-3.5 w-3.5" /> : <Pause className="h-3.5 w-3.5" />}
            </button>
          </div>
          <div className="flex items-center justify-between">
            <div>
              <div className="text-xs font-medium text-slate-200">{user.username}</div>
              <div className="text-[11px] text-emerald-400">{user.role}</div>
            </div>
            <button
              onClick={logout}
              title="Выйти"
              className="cursor-pointer rounded-lg p-1.5 text-slate-400 hover:bg-slate-800 hover:text-red-400"
            >
              <LogOut className="h-4 w-4" />
            </button>
          </div>
        </div>
      </aside>

      {/* Main Content */}
      <main className="flex-1 overflow-y-auto p-4 sm:p-6 lg:p-8">
        {tab === 'dashboard' && (
          <DashboardView
            user={user}
            servers={servers}
            alerts={alerts}
            onSelectServer={(id) => {
              setSelectedServerId(id);
              setTab('detail');
            }}
            onRefresh={loadData}
          />
        )}

        {tab === 'detail' && selectedServer && (
          <ServerDetailView
            user={user}
            server={selectedServer}
            onBack={() => setTab('dashboard')}
            onOpenTerminal={() => setTab('terminal')}
            onOpenFiles={() => setTab('files')}
          />
        )}

        {tab === 'terminal' && (
          <TerminalView
            user={user}
            servers={servers}
            selectedServerId={selectedServerId}
            onSelectServer={setSelectedServerId}
          />
        )}

        {tab === 'files' && (
          <FileManagerView
            servers={servers}
            selectedServerId={selectedServerId}
            onSelectServer={setSelectedServerId}
          />
        )}

        {tab === 'p2p' && <P2PTransferView servers={servers} />}

        {tab === 'alerts' && <AlertsView user={user} alerts={alerts} onRefresh={loadData} />}

        {tab === 'users' && user.role === 'Administrator' && <UsersRBACView />}

        {tab === 'audit' && user.role === 'Administrator' && <AuditLogsView />}
      </main>
    </div>
  );
}

export default App;
