import { useEffect, useState } from 'react';
import { Activity, LayoutDashboard, Terminal, FolderOpen, ArrowRightLeft, Bell, Users, ScrollText,
  LogOut, Pause, Play, Menu, X, Radio, WifiOff, CircleAlert } from 'lucide-react';
import { AuthUser, PublicConfig, roleLabels } from './types';
import { apiFetch, getStoredToken, setStoredToken } from './api';
import { useMonitoring } from './useMonitoring';
import { useTheme, type Theme } from './theme';
import { Dialog } from './components/Dialog';
import { ThemeToggle } from './components/ThemeToggle';
import { LoginView } from './components/LoginView';
import { DashboardView } from './components/DashboardView';
import { ServerDetailView } from './components/ServerDetailView';
import { TerminalView } from './components/TerminalView';
import { FileManagerView } from './components/FileManagerView';
import { P2PTransferView } from './components/P2PTransferView';
import { AlertsView, AuditLogsView, UsersRBACView } from './components/AlertsUsersAuditViews';

type NavTab = 'dashboard' | 'detail' | 'terminal' | 'files' | 'p2p' | 'alerts' | 'users' | 'audit';


const navigation = [
  { id: 'dashboard', label: 'Обзор узлов', Icon: LayoutDashboard },
  { id: 'terminal', label: 'Веб-консоль', Icon: Terminal },
  { id: 'files', label: 'Файлы', Icon: FolderOpen },
  { id: 'p2p', label: 'Передача файлов', Icon: ArrowRightLeft },
  { id: 'alerts', label: 'Уведомления', Icon: Bell },
  { id: 'users', label: 'Пользователи', Icon: Users },
  { id: 'audit', label: 'Журнал аудита', Icon: ScrollText },
] as const;

function canVisit(role: AuthUser['role'], tab: NavTab) {
  if (tab === 'dashboard' || tab === 'detail' || tab === 'alerts') return true;
  if (tab === 'audit' || tab === 'users') return role === 'Administrator';
  return role !== 'Viewer';
}

export function App() {
  const [theme, setTheme] = useTheme();
  const [user, setUser] = useState<AuthUser | null>(null);
  const [config, setConfig] = useState<PublicConfig>({});
  const [checking, setChecking] = useState(!!getStoredToken());
  const [failed, setFailed] = useState(false);
  const [retry, setRetry] = useState(0);

  useEffect(() => {
    const controller = new AbortController();
    const options = { signal: AbortSignal.any([controller.signal, AbortSignal.timeout(15000)]) };
    const expired = () => setUser(null);
    window.addEventListener('session-expired', expired);
    apiFetch<PublicConfig>('/api/config', options).then(setConfig).catch(() => {});
    if (getStoredToken()) {
      setChecking(true);
      apiFetch<AuthUser>('/api/auth/me', options).then(setUser).catch(() => {
        if (!controller.signal.aborted) setFailed(!!getStoredToken());
      }).finally(() => { if (!controller.signal.aborted) setChecking(false); });
    }
    return () => {
      controller.abort();
      window.removeEventListener('session-expired', expired);
    };
  }, [retry]);

  if (checking || failed) return (
    <div className="grid min-h-dvh place-items-center">
      {checking ? 'Загрузка InfraPulse…' : (
        <div role="alert" className="space-y-3 text-center">
          <p>Не удалось подключиться к серверу.</p>
          <button className="soft-btn" onClick={() => { setFailed(false); setRetry(n => n+1); }}>Повторить</button>
        </div>
      )}
    </div>
  );

  if (!user) return <LoginView accounts={config.demo_accounts} onLogin={setUser} theme={theme} onThemeChange={setTheme} />;

  return <Workspace key={user.id} user={user} port={config.port} theme={theme} setTheme={setTheme} logout={() => {
    void apiFetch('/api/auth/logout', { method: 'POST' }).catch(() => {});
    setStoredToken(null);
    setUser(null);
  }} />;
}

// Unmount all session-specific state, sockets and requests on sign-out.
function Workspace({ user, theme, setTheme, logout, port }: {
  user: AuthUser; theme: Theme; setTheme: (theme: Theme) => void; logout: () => void; port?: number;
}) {
  const [selected, setSelected] = useState<NavTab>('dashboard');
  const [menu, setMenu] = useState(false);
  const [selectedServerId, setSelectedServerId] = useState<number | null>(null);
  const live = useMonitoring(user.id);
  const { paused, connection, summary, lastUpdate } = live;
  const servers = live.servers ?? [];
  const node = servers.find(s => s.id === selectedServerId);
  const tab = canVisit(user.role, selected) && (selected !== 'detail' || node) ? selected : 'dashboard';
  const page = navigation.find(item => item.id === (tab === 'detail' ? 'dashboard' : tab))!;
  const connected = connection === 'open';
  const status = paused ? 'Пауза' : connection === 'lost' ? 'Нет связи' : !connected ? 'Подключение…'
    : lastUpdate ? lastUpdate.toLocaleTimeString('ru-RU') : 'В сети';

  const navigate = (id: NavTab) => {
    setMenu(false);
    setSelected(id);
    window.scrollTo(0, 0);
  };
  return (
    <>
      <header className="app-bar">
        <div className="app-width bar-content">
          <button className="icon-btn menu-trigger" onClick={() => setMenu(true)} aria-label="Открыть меню" aria-expanded={menu}>
            <Menu />{!!summary?.total && <span className="notice-dot" />}
          </button>
          <button className="brand" aria-label="InfraPulse, на главную" onClick={() => navigate('dashboard')}>
            <span className="brand-mark"><Activity /></span>InfraPulse
          </button>
          <div className="page-name">{page.label}</div>
          <div className="stream-box" data-state={paused ? 'paused' : connection}>
            {connected || paused ? <Radio /> : <WifiOff />}
            {connected && !paused && lastUpdate && <span className="stream-label">Обновлено в</span>}
            <span>{status}</span>
          </div>
          <button className="icon-btn" onClick={() => live.setPaused(!paused)}
            aria-label={paused ? 'Возобновить поток' : 'Поставить поток на паузу'}
            title={paused ? 'Возобновить поток' : 'Поставить поток на паузу'}>
            {paused ? <Play /> : <Pause />}
          </button>
          <ThemeToggle theme={theme} onChange={setTheme} compact />
        </div>
      </header>
      {menu && (
        <Dialog label="Главное меню" onClose={() => setMenu(false)} drawer>
          <div className="flex h-full flex-col gap-5 p-4">
            <div className="flex items-center justify-between">
              <div className="brand"><span className="brand-mark"><Activity /></span>InfraPulse</div>
              <button className="icon-btn" onClick={() => setMenu(false)} aria-label="Закрыть меню"><X /></button>
            </div>
            <nav aria-label="Основная навигация" className="space-y-1">
              {navigation.filter(item => canVisit(user.role, item.id)).map(({id, Icon, label}) => (
                <button key={id} onClick={() => navigate(id)} aria-current={page.id === id ? 'page' : undefined}>
                  <Icon /> {label}
                  {id === 'alerts' && !!summary?.total && <b className="ml-auto">{summary.total}</b>}
                </button>
              ))}
            </nav>
            <div className="mt-auto flex items-center justify-between border-t border-[var(--border-subtle)] py-4">
              <div className="min-w-0"><b className="block truncate">{user.username}</b>
                <span className="text-sm text-[var(--text-secondary)]">{roleLabels[user.role]}</span>
              </div>
              <button className="icon-btn" onClick={logout} aria-label="Выйти из системы" title="Выйти"><LogOut /></button>
            </div>
          </div>
        </Dialog>
      )}
      <main className="app-width content">
        {connection === 'lost' && !paused && <div role="status" className="data-error">
          <WifiOff /> Связь прервана. Повторяем подключение.
          {lastUpdate && ' Последние данные в ' + lastUpdate.toLocaleTimeString('ru-RU')}
        </div>}
        {([['серверы', live.serverError, live.serverTime], ['уведомления', live.alertError, live.alertTime]] as const)
          .map(([name, error, time]) => error && (
            <div key={name} className="data-error" role="alert">
              <CircleAlert /> Не удалось загрузить {name}.{time && ' Последняя загрузка в ' + time.toLocaleTimeString('ru-RU')}
              <button onClick={live.refresh} className="underline">Повторить</button>
            </div>
          ))}
        {tab === 'dashboard' && <DashboardView user={user} servers={servers} summary={summary}
          loading={!live.servers} failed={live.serverError} port={port} paused={paused}
          onSelectServer={id => { setSelectedServerId(id); navigate('detail'); }}
          onOpenAlerts={() => navigate('alerts')} onRefresh={live.refresh} />}
        {tab === 'detail' && node && <ServerDetailView key={node.id} user={user} server={node} paused={paused}
          onBack={() => navigate('dashboard')} onOpenTerminal={() => navigate('terminal')} onOpenFiles={() => navigate('files')} />}
        {tab === 'terminal' && <TerminalView key={node?.id ?? servers[0]?.id} user={user} servers={servers} selectedServerId={node?.id ?? null} onSelectServer={setSelectedServerId} />}
        {tab === 'files' && <FileManagerView key={node?.id ?? servers[0]?.id} servers={servers} selectedServerId={node?.id ?? null} onSelectServer={setSelectedServerId} />}
        {tab === 'p2p' && <P2PTransferView user={user} servers={servers} />}
        {tab === 'alerts' && <AlertsView user={user} summary={summary} onRefresh={live.refreshAlerts} />}
        {tab === 'users' && <UsersRBACView />}
        {tab === 'audit' && <AuditLogsView user={user} />}
      </main>
    </>
  );
}

export default App;
